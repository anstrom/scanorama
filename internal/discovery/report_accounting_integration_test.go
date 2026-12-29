//go:build integration

package discovery

import (
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

func TestStaleSightingCountsAsResponsiveOnly(t *testing.T) {
	ctx := t.Context()
	database := connectIntegrationDB(t)
	cidr, host := importNetwork(t, database)
	repo := db.NewDiscoveryRepository(database)
	require.NoError(t, repo.InsertDiscoveredHost(ctx, &db.DiscoveredHost{IPAddress: host(1),
		Status: db.HostStatusUp, Method: methodARP, MACAddress: "00:00:5e:00:53:41"}))
	started := time.Now().Add(-time.Minute)
	const adapter = "00:00:5e:00:53:42"
	engine := NewEngine(database)
	job, err := engine.ImportReport(ctx, ImportInput{
		Network: cidr, Method: methodARP, Report: sweepXML(started, host(1)+" "+adapter),
	})
	require.NoError(t, err)
	assert.Equal(t, 1, job.HostsResponsive)
	assert.Zero(t, job.HostsDiscovered)
	_, saved, err := engine.saveDiscoveredHostsInNetwork(ctx, cidr, []Result{{
		IPAddress: net.ParseIP(host(1)), MACAddress: adapter, Method: methodARP, Status: "up",
	}}, started)
	require.NoError(t, err)
	assert.Zero(t, saved)
}

func TestImportReport_FailedHostLookup(t *testing.T) {
	ctx := t.Context()
	database := connectIntegrationDB(t)
	cidr, host := importNetwork(t, database)
	repo := db.NewDiscoveryRepository(database)
	require.NoError(t, repo.InsertDiscoveredHost(ctx,
		&db.DiscoveredHost{IPAddress: host(2), Status: db.HostStatusUp, Method: methodARP}))
	lastKnownBefore(t, database, cidr, time.Hour)

	// Hide status_changed_at on this connection only. PostgreSQL rejects
	// the lookup, but the job can still be started and finished.
	database.SetMaxOpenConns(1)
	_, err := database.ExecContext(ctx, `CREATE TEMP VIEW hosts AS
		SELECT id, ip_address, status, ip_vacated FROM public.hosts`)
	require.NoError(t, err)
	engine := NewEngine(database)
	observer := newRecordingObserver()
	engine.SetJobObserver(observer)
	stored := make(chan struct{}, 1)
	engine.SetResultsStoredHook(func() { stored <- struct{}{} })

	job, err := engine.ImportReport(ctx, ImportInput{
		Network: cidr, Method: methodARP, Report: sweepXML(time.Now().Add(-time.Minute), host(1)),
	})

	const reason = "could not check for newer host state, so no hosts were saved"
	assert.Nil(t, job)
	assert.EqualError(t, err, reason)
	finished := observer.waitFinished(t)
	assert.EqualError(t, finished.err, reason)
	assert.Equal(t, db.DiscoveryJobStatusFailed, finished.job.Status)
	failed, err := repo.GetDiscoveryJob(ctx, finished.job.ID)
	require.NoError(t, err)
	assert.Equal(t, db.DiscoveryJobStatusFailed, failed.Status)
	require.NotNil(t, failed.ErrorMessage)
	assert.Equal(t, reason, *failed.ErrorMessage)
	assert.NotNil(t, failed.CompletedAt)
	assert.Equal(t, 1, failed.HostsResponsive)
	assert.Zero(t, failed.HostsDiscovered)
	_, err = database.ExecContext(ctx, `DROP VIEW pg_temp.hosts`)
	require.NoError(t, err)
	var count int
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT count(*) FROM hosts WHERE ip_address <<= $1::cidr`, cidr).Scan(&count))
	assert.Equal(t, 1, count)
	status, _, _, _ := hostRow(t, database, host(2))
	assert.Equal(t, db.HostStatusUp, status)
	select {
	case <-stored:
		t.Fatal("results hook ran after a failed lookup")
	case <-time.After(200 * time.Millisecond):
	}
}

func TestImportReport_CountsHostsWithNewerState(t *testing.T) {
	database := connectIntegrationDB(t)
	repo := db.NewDiscoveryRepository(database)
	for _, tc := range []struct {
		name  string
		saved int
	}{
		{"mixed", 1},
		{"all skipped", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			cidr, host := importNetwork(t, database)
			for _, n := range []int{1, 2} {
				require.NoError(t, repo.InsertDiscoveredHost(ctx,
					&db.DiscoveredHost{IPAddress: host(n), Status: db.HostStatusUp, Method: methodPing}))
			}
			lastKnownBefore(t, database, cidr, 2*time.Minute)
			_, err := database.ExecContext(ctx, `UPDATE hosts SET status = 'gone' WHERE ip_address = $1`, host(1))
			require.NoError(t, err)
			protectedRow := func() string {
				var row string
				require.NoError(t, database.QueryRowContext(ctx,
					`SELECT to_jsonb(h)::text FROM hosts h WHERE ip_address = $1`, host(1)).Scan(&row))
				return row
			}
			before := protectedRow()
			reported := []string{host(1)}
			if tc.saved != 0 {
				reported = append(reported, host(3))
			}
			engine := NewEngine(database)
			engine.exclusions = staticExclusions(host(4) + "/32")
			observer := newRecordingObserver()
			engine.SetJobObserver(observer)
			job, err := engine.ImportReport(ctx, ImportInput{
				Network: cidr, Method: methodARP,
				Report: sweepXML(time.Now().Add(-time.Minute), append(reported, host(4))...),
			})

			require.NoError(t, err)
			assert.Equal(t, before, protectedRow())
			require.Len(t, observer.started, 1)
			assert.Equal(t, job.ID, observer.started[0].ID)
			finished := observer.waitFinished(t)
			require.NoError(t, finished.err)
			stored, err := repo.GetDiscoveryJob(ctx, job.ID)
			require.NoError(t, err)
			for _, result := range []*db.DiscoveryJob{job, stored, &finished.job} {
				assert.Equal(t, job.ID, result.ID)
				assert.Equal(t, db.DiscoveryJobStatusCompleted, result.Status)
				assert.Equal(t, len(reported), result.HostsResponsive)
				assert.Equal(t, tc.saved, result.HostsDiscovered)
				assert.Nil(t, result.ErrorMessage)
			}
			if tc.saved != 0 {
				status, _, _, _ := hostRow(t, database, host(3))
				assert.Equal(t, db.HostStatusUp, status)
			}
			// The report had answers even if none may overwrite the inventory.
			diff, err := repo.GetDiscoveryDiff(ctx, job.ID)
			require.NoError(t, err)
			require.Len(t, diff.GoneHosts, 1)
			assert.Equal(t, host(2), diff.GoneHosts[0].IPAddress)
			assert.Empty(t, diff.ChangedHosts)
		})
	}
}
