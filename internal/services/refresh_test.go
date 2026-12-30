package services

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	apierrors "github.com/anstrom/scanorama/internal/errors"
)

type refreshFixture struct {
	pollStates func() map[uuid.UUID]string
	networks   []*db.Network
	hosts      []uuid.UUID
	jobs       []uuid.UUID
	states     map[uuid.UUID]string
	history    []refreshAttempt
	discovery  string
	fail       bool
}

func (f *refreshFixture) ListNetworks(context.Context, db.NetworkFilters) ([]*db.Network, error) {
	return f.networks, nil
}

func (f *refreshFixture) GetNetworkByID(_ context.Context, id uuid.UUID) (*NetworkWithExclusions, error) {
	for _, network := range f.networks {
		if network.ID == id {
			return &NetworkWithExclusions{Network: network}, nil
		}
	}
	return nil, apierrors.ErrNotFound("network")
}

func (f *refreshFixture) Discovery(context.Context, uuid.UUID, time.Time) (string, error) {
	state := f.discovery
	if state == db.DiscoveryJobStatusRunning {
		f.discovery = db.DiscoveryJobStatusCompleted
	}
	return state, nil
}

func (f *refreshFixture) Hosts(context.Context, []uuid.UUID) ([]uuid.UUID, error) {
	return f.hosts, nil
}

func (f *refreshFixture) Jobs(context.Context, []uuid.UUID) ([]uuid.UUID, error) {
	jobs := f.jobs
	f.jobs = nil
	return jobs, nil
}

func (f *refreshFixture) ScanStates(context.Context, []uuid.UUID) (map[uuid.UUID]string, error) {
	if f.pollStates != nil {
		return f.pollStates(), nil
	}
	return f.states, nil
}

func (f *refreshFixture) queue(_ context.Context, step refreshStep, _ time.Time) (uuid.UUID, error) {
	id := uuid.New()
	f.history = append(f.history, refreshAttempt{step.host.ID, step.stage.key("")})
	f.states[id] = db.ScanJobStatusCompleted
	if f.fail {
		f.states[id] = db.ScanJobStatusFailed
	}
	return id, nil
}

func refreshSteps(ids []uuid.UUID, stage string) []refreshStep {
	steps := make([]refreshStep, 0, len(ids))
	for _, id := range ids {
		steps = append(steps, refreshStep{&db.Host{ID: id}, &ScanStage{Stage: stage}})
	}
	return steps
}

func testRefresh(t *testing.T) (*RefreshService, *refreshFixture) {
	t.Helper()
	f := &refreshFixture{
		networks: []*db.Network{{ID: uuid.New(), IsActive: true}},
		hosts:    []uuid.UUID{uuid.New()}, states: make(map[uuid.UUID]string),
	}
	s := &RefreshService{networks: f, store: f, logger: discardLogger(), poll: time.Millisecond,
		discover: func(context.Context, *db.Network) error { return nil },
		queue:    f.queue, plan: func(_ context.Context, ids []uuid.UUID) ([]refreshStep, error) {
			return refreshSteps(ids, stagePortExpansion), nil
		}, status: &RefreshStatus{State: refreshIdle}}
	s.Bind(t.Context())
	t.Cleanup(func() { s.Shutdown(context.Background()) })
	return s, f
}

func finishRefresh(t *testing.T, s *RefreshService) RefreshStatus {
	t.Helper()
	select {
	case <-s.done:
	case <-time.After(5 * time.Second):
		t.Fatal("refresh did not terminate")
	}
	status := s.Status()
	require.NotNil(t, status.FinishedAt)
	if status.State == refreshDone {
		assert.Equal(t, status.ScansQueued, status.ScansDone+status.ScansFailed)
	}
	return status
}

func TestRefreshNeverRepeatsStage(t *testing.T) {
	for _, tc := range []struct {
		name   string
		fail   bool
		failed int
	}{
		{"gap stays open", false, 0}, {"always fails", true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f := testRefresh(t)
			f.fail = tc.fail
			_, err := s.Start(t.Context(), nil)
			require.NoError(t, err)
			status := finishRefresh(t, s)
			assert.Equal(t, refreshDone, status.State)
			assert.Equal(t, tc.failed, status.ScansFailed)
			assert.Equal(t, 1, status.ScansQueued)
			assert.Len(t, f.history, 1)
		})
	}
}

func TestRefreshBoundsIdentificationAcrossVariants(t *testing.T) {
	s, f := testRefresh(t)
	s.plan = func(_ context.Context, ids []uuid.UUID) ([]refreshStep, error) {
		steps := refreshSteps(ids, stageDeviceIdentification)
		steps[0].stage.variant = "ubiquiti.discovery"
		if len(f.history) > 0 {
			steps[0].stage.variant = db.VariantFull
		}
		return steps, nil
	}
	_, err := s.Start(t.Context(), nil)
	require.NoError(t, err)
	assert.Equal(t, 2, finishRefresh(t, s).ScansQueued)
}

func TestRefreshIgnoresHostDeletedAfterPlanning(t *testing.T) {
	s, f := testRefresh(t)
	f.hosts = append(f.hosts, uuid.New(), uuid.New())
	var attempts []uuid.UUID
	s.queue = func(ctx context.Context, step refreshStep, since time.Time) (uuid.UUID, error) {
		attempts = append(attempts, step.host.ID)
		if step.host.ID == f.hosts[0] {
			return uuid.Nil, fmt.Errorf("create scan: %w", apierrors.ErrNotFound("host"))
		}
		return f.queue(ctx, step, since)
	}
	_, err := s.Start(t.Context(), nil)
	require.NoError(t, err)
	status := finishRefresh(t, s)
	assert.Equal(t, refreshDone, status.State)
	assert.Equal(t, f.hosts, attempts)
	assert.Equal(t, 2, status.ScansQueued)
	assert.Equal(t, 2, status.ScansDone)
	assert.Zero(t, status.ScansFailed)
}

func TestRefreshCountsRejectedScanAndContinues(t *testing.T) {
	s, f := testRefresh(t)
	f.hosts = append(f.hosts, uuid.New())
	s.queue = func(ctx context.Context, step refreshStep, since time.Time) (uuid.UUID, error) {
		if step.host.ID == f.hosts[0] {
			return uuid.Nil, errors.New("could not create scan")
		}
		status := s.Status()
		assert.Equal(t, 1, status.ScansQueued)
		assert.Equal(t, 1, status.ScansFailed)
		return f.queue(ctx, step, since)
	}
	_, err := s.Start(t.Context(), nil)
	require.NoError(t, err)
	status := finishRefresh(t, s)
	assert.Equal(t, refreshDone, status.State)
	assert.Equal(t, 2, status.ScansQueued)
	assert.Equal(t, 1, status.ScansDone)
	assert.Equal(t, 1, status.ScansFailed)
}

func TestRefreshDiscoveryAndBatches(t *testing.T) {
	s, f := testRefresh(t)
	f.networks = append(f.networks, &db.Network{ID: uuid.New(), IsActive: true})
	f.hosts = nil
	s.discover = func(_ context.Context, n *db.Network) error {
		if n.ID == f.networks[0].ID {
			return errors.New("discovery failed")
		}
		for range MaxBatchLimit + 1 {
			f.hosts = append(f.hosts, uuid.New())
		}
		return nil
	}
	start, err := s.Start(t.Context(), nil)
	require.NoError(t, err)
	assert.Equal(t, refreshDiscovering, start.State)
	assert.Equal(t, 2, start.NetworksTotal)
	status := finishRefresh(t, s)
	assert.Equal(t, 1, status.NetworksFailed)
	assert.Equal(t, 1, status.NetworksDone)
	assert.Equal(t, MaxBatchLimit+1, status.ScansDone)
}

func TestRefreshDisappearingAndExcluded(t *testing.T) {
	s, f := testRefresh(t)
	f.hosts = append(f.hosts, uuid.New(), uuid.New())
	s.plan = func(_ context.Context, ids []uuid.UUID) ([]refreshStep, error) {
		if len(f.history) == 0 {
			return refreshSteps(ids, stageOSDetection), nil
		}
		// One vanished, one became excluded, and just the last has a next step.
		return refreshSteps(f.hosts[2:], stagePortExpansion), nil
	}
	_, err := s.Start(t.Context(), nil)
	require.NoError(t, err)
	assert.Equal(t, 4, finishRefresh(t, s).ScansDone)
	require.Len(t, f.history, 4)
	assert.Equal(t, refreshAttempt{f.hosts[2], db.StageKey{Stage: stagePortExpansion}}, f.history[3])
}

func TestRefreshJoinsExistingWork(t *testing.T) {
	s, f := testRefresh(t)
	f.discovery = db.DiscoveryJobStatusRunning
	s.discover = func(context.Context, *db.Network) error { t.Error("duplicate discovery"); return nil }
	job := uuid.New()
	f.jobs = []uuid.UUID{job}
	f.states[job] = db.ScanJobStatusFailed
	s.queue = func(context.Context, refreshStep, time.Time) (uuid.UUID, error) {
		assert.Empty(t, f.jobs)
		return uuid.Nil, nil
	}
	_, err := s.Start(t.Context(), nil)
	require.NoError(t, err)
	status := finishRefresh(t, s)
	assert.Equal(t, 1, status.NetworksDone)
	assert.Zero(t, status.ScansQueued)
	assert.Empty(t, f.history)
}

func TestRefreshStopAndShutdown(t *testing.T) {
	s, f := testRefresh(t)
	assert.Equal(t, refreshIdle, s.Stop(t.Context()).State)
	id := f.networks[0].ID
	started := make(chan struct{})
	s.discover = func(ctx context.Context, _ *db.Network) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}
	request, cancel := context.WithCancel(t.Context())
	status, err := s.Start(request, &id)
	cancel()
	require.NoError(t, err)
	assert.Equal(t, &id, status.NetworkID)
	<-started
	_, err = s.Start(t.Context(), nil)
	assert.True(t, apierrors.IsConflict(err))
	assert.Equal(t, refreshStopped, s.Stop(t.Context()).State)
	assert.Empty(t, f.history)
	s.discover = func(context.Context, *db.Network) error { return nil }
	s.queue = func(ctx context.Context, step refreshStep, since time.Time) (uuid.UUID, error) {
		id, err := f.queue(ctx, step, since)
		f.states[id] = db.ScanJobStatusPending
		return id, err
	}
	_, err = s.Start(t.Context(), nil)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return s.Status().ScansQueued == 1 }, time.Second, time.Millisecond)
	s.Shutdown(t.Context())
	assert.Equal(t, refreshStopped, s.Status().State)
	assert.Len(t, f.history, 1)
	_, err = s.Start(t.Context(), nil)
	require.Error(t, err)
}

func TestRefreshInvalidScopeAndRunFailure(t *testing.T) {
	s, f := testRefresh(t)
	id := uuid.New()
	_, err := s.Start(t.Context(), &id)
	assert.True(t, apierrors.IsNotFound(err))
	f.networks[0].IsActive = false
	_, err = s.Start(t.Context(), &f.networks[0].ID)
	assert.True(t, apierrors.IsCode(err, apierrors.CodeValidation))
	assert.Equal(t, refreshIdle, s.Status().State)
	f.networks[0].IsActive = true
	s.plan = func(context.Context, []uuid.UUID) ([]refreshStep, error) { return nil, errors.New("plan failed") }
	_, err = s.Start(t.Context(), nil)
	require.NoError(t, err)
	status := finishRefresh(t, s)
	assert.Equal(t, refreshFailed, status.State)
	assert.NotEmpty(t, status.Error)
}

func TestRefreshCountsSettledScansOnce(t *testing.T) {
	s, f := testRefresh(t)
	f.hosts = append(f.hosts, uuid.New(), uuid.New())
	first, second, removed := uuid.New(), uuid.New(), uuid.New()
	ids := []uuid.UUID{first, second, removed}
	s.queue = func(context.Context, refreshStep, time.Time) (uuid.UUID, error) {
		id := ids[0]
		ids = ids[1:]
		return id, nil
	}
	polls := 0
	f.pollStates = func() map[uuid.UUID]string {
		polls++
		states := map[uuid.UUID]string{first: db.ScanJobStatusCompleted, second: db.ScanJobStatusPending}
		if polls > 1 {
			status := s.Status()
			assert.Equal(t, 3, status.ScansQueued)
			assert.Equal(t, 1, status.ScansDone)
			assert.Equal(t, 1, status.ScansFailed)
			states[second] = db.ScanJobStatusCompleted
		}
		return states
	}
	_, err := s.Start(t.Context(), nil)
	require.NoError(t, err)
	status := finishRefresh(t, s)
	assert.Equal(t, 2, status.ScansDone)
	assert.Equal(t, 1, status.ScansFailed)
}
