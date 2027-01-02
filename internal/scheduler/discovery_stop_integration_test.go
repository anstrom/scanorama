//go:build integration

package scheduler

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Ullaakut/nmap/v4"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/api/handlers"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/discovery"
	"github.com/anstrom/scanorama/internal/nmapexec"
)

// Only the activity publisher loses access to the row.
type unreadableJobs struct{ *db.DiscoveryRepository }

func (unreadableJobs) GetDiscoveryJob(context.Context, uuid.UUID) (*db.DiscoveryJob, error) {
	return nil, errors.New("job lookup unavailable")
}

type discoveryFeed chan *handlers.DiscoveryUpdateMessage

func (f discoveryFeed) BroadcastDiscoveryUpdate(msg *handlers.DiscoveryUpdateMessage) error {
	f <- msg
	return nil
}

func (discoveryFeed) BroadcastScanUpdate(*handlers.ScanUpdateMessage) error       { return nil }
func (discoveryFeed) BroadcastHostStatusChange(*handlers.HostStatusMessage) error { return nil }

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for discovery")
		var zero T
		return zero
	}
}

type probe struct {
	ctx    context.Context
	result chan *nmapexec.Report
}

func controlledProbes(t *testing.T, abort <-chan struct{}) <-chan probe {
	t.Helper()
	calls := make(chan probe)
	nmapexec.SetForTest(t, func(ctx context.Context, _ string, _ ...nmap.Option) (*nmapexec.Report, []string, error) {
		p := probe{ctx, make(chan *nmapexec.Report, 1)}
		select {
		case calls <- p:
		case <-abort:
			return nil, nil, nmap.ErrScanInterrupt
		}
		select {
		case result := <-p.result:
			if result == nil {
				<-ctx.Done()
				return nil, nil, nmap.ErrScanInterrupt
			}
			return result, nil, nil
		case <-abort:
			return nil, nil, nmap.ErrScanInterrupt
		}
	})
	return calls
}

func TestScheduledDiscoveryStop(t *testing.T) {
	database := connectIntegrationDB(t)
	repo := db.NewDiscoveryRepository(database)
	networks := db.NewNetworkRepository(database)
	ctx := context.Background()
	network, err := networks.InsertNetwork(ctx, uuid.NewString(), "203.0.113.168/30", "", "ping", true, true, "")
	require.NoError(t, err)
	t.Cleanup(func() { _ = networks.DeleteNetwork(ctx, network.ID) })

	s := newIntegrationScheduler(t, database)
	calls := controlledProbes(t, s.ctx.Done())
	engine := discovery.NewEngine(database)
	s.discovery = engine
	feed := make(discoveryFeed, 8)
	engine.SetJobObserver(handlers.NewActivityPublisher(feed, slog.Default()).WithDiscoveries(unreadableJobs{repo}))
	h := handlers.NewDiscoveryHandler(repo, slog.Default(), nil).WithEngine(engine)
	router := mux.NewRouter()
	router.HandleFunc("/discovery/{id}/stop", h.StopDiscovery).Methods(http.MethodPost)
	var workers sync.WaitGroup
	stop := func(id string) int {
		response := make(chan int, 1)
		workers.Go(func() {
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/discovery/"+id+"/stop", nil))
			response <- w.Code
		})
		return receive(t, response)
	}

	defer func() {
		s.cancel()
		workers.Wait()
	}()
	start := func(fn func()) (string, probe) {
		t.Helper()
		workers.Go(fn)
		msg := receive(t, feed)
		require.Equal(t, "running", msg.Status)
		require.True(t, h.Runs().Running(uuid.MustParse(msg.JobID)))
		t.Cleanup(func() { _ = repo.DeleteDiscoveryJob(ctx, uuid.MustParse(msg.JobID)) })
		return msg.JobID, receive(t, calls)
	}
	scheduled := func() {
		s.runDiscoveryJob("scheduled", DiscoveryJobConfig{Network: "203.0.113.164/30", Method: "ping"})
	}
	beforeScan := func() {
		s.discoverBeforeScan(s.ctx, &ScanJobConfig{NetworkID: network.ID.String()})
	}
	checkStopped := func(id string) {
		t.Helper()
		msg := receive(t, feed)
		assert.Equal(t, id, msg.JobID)
		assert.Equal(t, "failed", msg.Status)
		assert.Equal(t, "stopped by user", msg.Error)
		assert.False(t, h.Runs().Running(uuid.MustParse(id)))
		row, err := repo.GetDiscoveryJob(ctx, uuid.MustParse(id))
		require.NoError(t, err)
		assert.Equal(t, "failed", row.Status)
		require.NotNil(t, row.ErrorMessage)
		assert.Equal(t, "stopped by user", *row.ErrorMessage)
	}

	const ip = "203.0.113.165"
	exists, err := repo.HostExistsByIP(ctx, ip)
	require.NoError(t, err)
	require.False(t, exists)
	hosts := db.NewHostRepository(database)
	t.Cleanup(func() {
		if host, getErr := hosts.GetByIP(ctx, db.IPAddr{IP: net.ParseIP(ip)}); getErr == nil {
			assert.NoError(t, hosts.DeleteHost(ctx, host.ID))
		}
	})
	answer := &nmapexec.Report{Run: nmap.Run{Hosts: []nmap.Host{{
		Status: nmap.Status{State: "up"}, Addresses: []nmap.Address{{Addr: ip, AddrType: "ipv4"}},
	}}}}
	firstID, first := start(scheduled)
	secondID, second := start(beforeScan)

	// A canceled sweep can still return answers. Deliver one after the HTTP response.
	require.Equal(t, http.StatusOK, stop(firstID))
	assert.ErrorIs(t, first.ctx.Err(), context.Canceled)
	first.result <- answer
	checkStopped(firstID)
	exists, err = repo.HostExistsByIP(ctx, ip)
	require.NoError(t, err)
	assert.False(t, exists, "a late answer must not write a host")
	require.NoError(t, second.ctx.Err())

	nextID, next := start(scheduled)
	require.NotEqual(t, firstID, nextID)
	second.result <- nil // this probe only returns on cancellation
	require.Equal(t, http.StatusOK, stop(secondID))
	checkStopped(secondID)
	assert.Equal(t, http.StatusConflict, stop(firstID))
	require.NoError(t, next.ctx.Err())
	next.result <- answer
	msg := receive(t, feed)
	assert.Equal(t, nextID, msg.JobID)
	assert.Equal(t, "completed", msg.Status)
	exists, err = repo.HostExistsByIP(ctx, ip)
	require.NoError(t, err)
	assert.True(t, exists, "the same answer is stored by the next run")
	assert.Equal(t, http.StatusConflict, stop(nextID))
}

// A schedule stored by an older version still has settings that are no longer
// read.
func TestStoredDiscoveryScheduleWithOldSettingsCompletes(t *testing.T) {
	database := connectIntegrationDB(t)
	s := newIntegrationScheduler(t, database)
	s.discovery = discovery.NewEngine(database)
	const network = "2001:db8::42/128"
	job := insertScheduledJob(t, database, db.ScheduledJobTypeDiscovery, map[string]any{
		"network": network, "method": "tcp", "detect_os": true, "retry_on_error": true, "max_retries": 3,
		"notify_on_fail": true, "notify_emails": []string{"admin@example.com"},
		"options": map[string]string{"unused": "value"},
	})
	nmapexec.SetForTest(t, func(
		ctx context.Context, _ string, opts ...nmap.Option,
	) (*nmapexec.Report, []string, error) {
		scanner, err := nmap.NewScanner(append(opts, nmap.WithBinaryPath("/bin/true"))...)
		if err != nil {
			return nil, nil, err
		}
		assert.Contains(t, scanner.Args(), "-6")
		assert.NotContains(t, scanner.Args(), "-O")
		return &nmapexec.Report{Run: nmap.Run{Stats: nmap.Stats{Hosts: nmap.HostStats{Down: 1, Total: 1}}}}, nil, nil
	})
	t.Cleanup(func() {
		_, err := database.ExecContext(context.Background(),
			"DELETE FROM discovery_jobs WHERE network = $1::cidr", network)
		assert.NoError(t, err)
	})

	require.NoError(t, s.Start())
	t.Cleanup(s.Stop)
	require.NoError(t, s.RunNow(job.ID))
	require.Eventually(t, func() bool {
		var succeeded int
		err := database.GetContext(t.Context(), &succeeded,
			"SELECT success_count FROM scheduled_jobs WHERE id = $1", job.ID)
		return err == nil && succeeded == 1
	}, discoveryCleanupWait, discoveryCleanupPoll)
}
