package services

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

// A selection that is empty must not fall back to every host.
func TestQueueBatch_SelectedNothing(t *testing.T) {
	svc := newTestService(false, false)
	svc.hostRepo = &mockSmartHostRepo{
		listHostsFn: func(context.Context, *db.HostFilters, int, int) ([]*db.Host, int64, error) {
			t.Fatal("an empty selection must not list hosts")
			return nil, 0, nil
		},
	}
	got, err := svc.QueueBatch(context.Background(), BatchFilter{Selected: true, Stage: stageRefresh})
	require.NoError(t, err)
	assert.Equal(t, &BatchResult{Details: []BatchDetailEntry{}}, got)
}

func TestQueueBatch_SelectedRunsStageOutOfOrder(t *testing.T) {
	// No OS information, so the next gap is OS detection, not a refresh.
	up, down := hostUp("192.0.2.1"), hostUp("192.0.2.2")
	down.Status = "down"
	byID := map[uuid.UUID]*db.Host{up.ID: up, down.ID: down}

	var created []db.CreateScanInput
	svc := newTestService(false, false)
	svc.scanRepo = &mockSmartScanRepo{createScanFn: func(
		_ context.Context, in db.CreateScanInput,
	) (*db.Scan, error) {
		created = append(created, in)
		return &db.Scan{ID: uuid.New()}, nil
	}}
	svc.hostRepo = &mockSmartHostRepo{
		getHostFn: func(_ context.Context, id uuid.UUID) (*db.Host, error) { return byID[id], nil },
	}

	got, err := svc.QueueBatch(context.Background(), BatchFilter{
		Selected: true, Stage: stageRefresh, HostIDs: []uuid.UUID{up.ID, down.ID}, Limit: 2,
	})

	require.NoError(t, err)
	assert.Equal(t, 1, got.Queued)
	assert.Equal(t, 1, got.Skipped, "a host that is down is not scanned")
	assert.Equal(t, 1, got.Unavailable)
	require.Len(t, created, 1)
	assert.Equal(t, []string{"192.0.2.1"}, created[0].Targets)
	assert.Equal(t, refreshPorts, created[0].Ports)
}

// "The next step each host needs" picks no stage, and must still leave the
// hosts that are not up alone.
func TestQueueBatch_SelectedNextStepSkipsUnavailableHosts(t *testing.T) {
	down, ignored := hostUp("192.0.2.1"), hostUp("192.0.2.2")
	down.Status = "down"
	ignored.IgnoreScanning = true
	byID := map[uuid.UUID]*db.Host{down.ID: down, ignored.ID: ignored}

	svc := newTestService(false, false)
	svc.scanRepo = &mockSmartScanRepo{createScanFn: func(
		context.Context, db.CreateScanInput,
	) (*db.Scan, error) {
		t.Fatal("no scan may be queued")
		return nil, nil
	}}
	svc.hostRepo = &mockSmartHostRepo{
		getHostFn: func(_ context.Context, id uuid.UUID) (*db.Host, error) { return byID[id], nil },
	}

	// The ignored host is up, so only the ordinary rules skip it.
	got, err := svc.QueueBatch(context.Background(), BatchFilter{
		Selected: true, HostIDs: []uuid.UUID{down.ID, ignored.ID}, Limit: 2,
	})

	require.NoError(t, err)
	assert.Equal(t, 0, got.Queued)
	assert.Equal(t, 2, got.Skipped)
	assert.Equal(t, 2, got.Unavailable)
}

func TestQueueBatch_CountsHostsThatCouldNotBeQueued(t *testing.T) {
	host := hostUp("192.0.2.1")
	svc := newTestService(false, false)
	svc.scanRepo = &mockSmartScanRepo{createScanFn: func(
		context.Context, db.CreateScanInput,
	) (*db.Scan, error) {
		return nil, errors.New("database is down")
	}}
	svc.hostRepo = &mockSmartHostRepo{
		getHostFn: func(context.Context, uuid.UUID) (*db.Host, error) { return host, nil },
	}

	got, err := svc.QueueBatch(context.Background(), BatchFilter{
		Selected: true, Stage: stageRefresh, HostIDs: []uuid.UUID{host.ID}, Limit: 1,
	})

	require.NoError(t, err)
	assert.Equal(t, 0, got.Queued)
	assert.Equal(t, 1, got.Skipped)
	assert.Equal(t, 1, got.Failed)
}

func TestQueueBatch_CountsHostsThatCouldNotBeLoaded(t *testing.T) {
	svc := newTestService(false, false)
	svc.hostRepo = &mockSmartHostRepo{
		getHostFn: func(context.Context, uuid.UUID) (*db.Host, error) { return nil, errors.New("database is down") },
	}

	got, err := svc.QueueBatch(context.Background(), BatchFilter{
		Selected: true, HostIDs: []uuid.UUID{uuid.New(), uuid.New()}, Limit: 2,
	})

	require.NoError(t, err)
	assert.Equal(t, 0, got.Queued)
	assert.Equal(t, 2, got.Skipped)
	assert.Equal(t, 2, got.Failed)
}

func TestEvaluateSelectedStage(t *testing.T) {
	host := hostUp("192.0.2.1")
	svc := testPlan(t, newTestService(false, false), []*db.Host{host})
	selected := func(h *db.Host, stage string) *ScanStage {
		out := svc.evaluateBatchHost(t.Context(), h, nil, BatchFilter{Selected: true, Stage: stage})
		return out
	}
	for _, stage := range selectableStages {
		require.True(t, IsSelectableStage(stage))
		got := selected(host, stage)
		if stage == stageDeviceIdentification {
			continue // keeps its own rule
		}
		assert.Equal(t, stage, got.Stage)
		assert.Equal(t, reasonSelected, got.Reason)
	}
	assert.False(t, IsSelectableStage(stageFullTCP))
	assert.False(t, IsSelectableStage(""))
	assert.Equal(t, stageSkip, selected(host, stageFullTCP).Stage)

	ignored := hostUp("192.0.2.2")
	ignored.IgnoreScanning = true
	assert.Equal(t, stageSkip, selected(ignored, stageRefresh).Stage)
}
