//go:build integration

package services

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/profiles"
)

// Stand in for the dispatcher. Only the test advances the stored jobs.
type refreshDispatcher struct {
	repo   *db.ScanRepository
	queued chan uuid.UUID
}

func (d refreshDispatcher) Enqueue(ctx context.Context, id uuid.UUID) (*db.Scan, error) {
	if err := d.repo.QueueScan(ctx, id); err != nil {
		return nil, err
	}
	select {
	case d.queued <- id:
		return &db.Scan{ID: id}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestRefreshStoredInventory(t *testing.T) {
	inv := newStoredInventory(t)
	ctx := t.Context()
	networks := NewNetworkService(inv.db)
	network, err := networks.CreateNetwork(ctx, "fixture", "192.0.2.0/24", "", "tcp", true, true, "")
	require.NoError(t, err)
	inv.host("198.51.100.1")
	inv.host("192.0.2.1")
	inv.host("192.0.2.2")
	ignored := inv.host("192.0.2.3")
	inv.exec("UPDATE hosts SET ignore_scanning=true WHERE id=$1", ignored)
	dispatcher := refreshDispatcher{db.NewScanRepository(inv.db), make(chan uuid.UUID)}
	smart := NewSmartScanService(inv.db, profiles.NewManager(inv.db), dispatcher, discardLogger())
	discovered := make(chan struct{})
	svc := NewRefreshService(inv.db, smart, func(ctx context.Context, _ *db.Network) error {
		select {
		case <-discovered:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	svc.poll = time.Millisecond
	svc.Bind(ctx)
	defer svc.Shutdown(ctx)
	_, err = svc.Start(ctx, &network.ID)
	require.NoError(t, err)
	inv.host("192.0.2.4")
	close(discovered)

	seen := map[string]bool{}
	counts := map[string]int{}
	deadline := time.After(10 * time.Second)
	for {
		select {
		case <-svc.done:
			status := svc.Status()
			require.Equal(t, refreshDone, status.State)
			assert.Equal(t, 1, status.NetworksDone)
			assert.Equal(t, len(seen), status.ScansQueued)
			assert.Equal(t, len(seen), status.ScansFailed)
			assert.Equal(t, 1, counts["192.0.2.1"])
			assert.Equal(t, 1, counts["192.0.2.2"])
			assert.Greater(t, counts["192.0.2.4"], 1)
			assert.Len(t, counts, 3)
			return
		case id := <-dispatcher.queued:
			scan, err := dispatcher.repo.GetScan(ctx, id)
			require.NoError(t, err)
			require.False(t, seen[scan.Name], "stage repeated: %s", scan.Name)
			seen[scan.Name] = true
			counts[scan.Targets[0]]++
			if len(seen) == 3 {
				_, err = networks.AddExclusion(ctx, &network.ID, "192.0.2.1/32", "fixture")
				require.NoError(t, err)
				inv.exec("DELETE FROM hosts WHERE ip_address='192.0.2.2'")
			}
			require.NoError(t, dispatcher.repo.StopScan(ctx, id, "fixture failure"))
		case <-deadline:
			t.Fatalf("refresh did not finish: %+v", svc.Status())
		}
	}
}

// A job started before this refresh can finish between the batch lookup
// and the locked stage check. It still counts even if it failed.
func TestRefreshConcurrentJob(t *testing.T) {
	inv := newStoredInventory(t)
	ctx := t.Context()
	const ip = "192.0.2.8"
	host := inv.host(ip)
	job := uuid.New()
	name := smartScanName(ip, stagePortExpansion)
	inv.exec(`INSERT INTO scan_jobs(id,status,created_at,started_at,smart_stage,stage_address,
 address_period,execution_details)
 VALUES($1,'running',now()-interval '1 hour',now(),'port_expansion',$3::text::inet,0,
 jsonb_build_object('name',$2::text,'scan_targets',jsonb_build_array($3::text)))`, job, name, ip)
	store := db.NewRefreshRepository(inv.db)
	since := time.Now().Add(-time.Minute)
	jobs, err := store.Jobs(ctx, []uuid.UUID{host})
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{job}, jobs)
	require.NoError(t, db.NewScanRepository(inv.db).StopScan(ctx, job, "fixture failure"))
	smart := NewSmartScanService(inv.db, nil, stubEnqueuer{}, discardLogger())
	svc := NewRefreshService(inv.db, smart, nil)
	h, err := inv.hosts.GetHost(ctx, host)
	require.NoError(t, err)
	id, err := svc.queue(ctx, refreshStep{h, &ScanStage{Stage: stagePortExpansion}}, since)
	require.NoError(t, err)
	assert.Equal(t, uuid.Nil, id)
}

func TestRefreshWaitsOnlyForRequiredScans(t *testing.T) {
	inv := newStoredInventory(t)
	ctx := t.Context()
	const ip = "192.0.2.9"
	host := inv.host(ip)
	store := db.NewRefreshRepository(inv.db)
	add := func(source, stage string) uuid.UUID {
		job := uuid.New()
		inv.exec(`INSERT INTO scan_jobs(id,source,status,queued_at,smart_stage,stage_address,
 address_period,execution_details)
			VALUES($1,$2,'pending',now(),$5,$4::text::inet,0,
			jsonb_build_object('name',$3::text,'scan_targets',jsonb_build_array($4::text)))`,
			job, source, smartScanName(ip, stage), ip, stage)
		return job
	}
	for _, stage := range []string{stageFullTCP, stageTimingSample} {
		add(db.ScanSourceAuto, stage)
		covered, err := store.StageCovered(ctx, db.StageKey{Address: ip, Stage: stage}, time.Now())
		require.NoError(t, err)
		assert.True(t, covered)
	}
	want := []uuid.UUID{
		add(db.ScanSourceAPI, stageFullTCP),
		add(db.ScanSourceScheduled, stageFullTCP),
		add(db.ScanSourceAuto, stagePortExpansion),
	}
	jobs, err := store.Jobs(ctx, []uuid.UUID{host})
	require.NoError(t, err)
	assert.ElementsMatch(t, want, jobs)
}
