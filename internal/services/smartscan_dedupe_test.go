package services

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

// fakeScanJobs stands in for scan_jobs: createScan records the names of the
// scans auto-progression creates and taken answers the stage check from them,
// the way SmartScanStageTaken does for a scan that is pending, running or ran
// within the window. Which rows count is tested against Postgres in
// internal/db's TestSmartScanStageTaken.
type fakeScanJobs struct {
	mu    sync.Mutex
	names []string
}

func (f *fakeScanJobs) createScan(_ context.Context, in db.CreateScanInput) (*db.Scan, error) {
	// Widen the window between the stage check and the insert so that a
	// missing lock shows up as a duplicate.
	time.Sleep(5 * time.Millisecond)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.names = append(f.names, in.Name)
	return &db.Scan{ID: uuid.New()}, nil
}

func (f *fakeScanJobs) taken(_ context.Context, name string, _ time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, n := range f.names {
		if n == name {
			return true, nil
		}
	}
	return false, nil
}

func (f *fakeScanJobs) queued() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.names...)
}

// stubEnqueuer accepts every scan without running it.
type stubEnqueuer struct {
	err error
}

func (e stubEnqueuer) Enqueue(_ context.Context, id uuid.UUID) (*db.Scan, error) {
	if e.err != nil {
		return nil, e.err
	}
	return &db.Scan{ID: id}, nil
}

// staticHostRepo serves fixed hosts and is safe for concurrent use, unlike
// mockSmartHostRepo, which records calls.
type staticHostRepo struct {
	hosts map[uuid.UUID]*db.Host
}

func (r *staticHostRepo) GetHost(_ context.Context, id uuid.UUID) (*db.Host, error) {
	return r.hosts[id], nil
}

func (r *staticHostRepo) ListHosts(
	_ context.Context, _ *db.HostFilters, _, _ int,
) ([]*db.Host, int64, error) {
	return nil, 0, nil
}

func (r *staticHostRepo) RecalculateKnowledgeScore(_ context.Context, _ uuid.UUID) error { return nil }

func (r *staticHostRepo) RefreshDeviceType(_ context.Context, _ uuid.UUID) error { return nil }

func newDedupeSvc(t *testing.T, jobs *fakeScanJobs, hosts ...*db.Host) *SmartScanService {
	t.Helper()
	byID := make(map[uuid.UUID]*db.Host, len(hosts))
	for _, h := range hosts {
		h.KnowledgeScore = 10
		byID[h.ID] = h
	}
	return &SmartScanService{
		logger:                discardLogger(),
		hostRepo:              &staticHostRepo{hosts: byID},
		scanRepo:              &mockSmartScanRepo{createScanFn: jobs.createScan},
		autoProgressEnabled:   true,
		autoProgressThreshold: AutoProgressDefaultThreshold,
		autoProgressWindow:    24 * time.Hour,
		hasOpenPortsFn:        func(_ context.Context, _ uuid.UUID) (bool, error) { return false, nil },
		hasServicesFn:         func(_ context.Context, _ uuid.UUID) (bool, error) { return false, nil },
		stageTakenFn:          jobs.taken,
		// A dispatcher keeps createAndQueueScan from starting a real scan.
		dispatcher: stubEnqueuer{},
	}
}

// TestReEvaluateHosts_ConcurrentHooksQueueStageOnce runs several post-scan
// evaluations of the same host at once, as overlapping scan completions do,
// and expects one scan to be queued.
func TestReEvaluateHosts_ConcurrentHooksQueueStageOnce(t *testing.T) {
	jobs := &fakeScanJobs{}
	host := hostUp("10.0.1.221")
	svc := newDedupeSvc(t, jobs, host)

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			svc.ReEvaluateHosts(nil, []uuid.UUID{host.ID})
		}()
	}
	wg.Wait()

	assert.Equal(t, []string{"Smart Scan: 10.0.1.221 [os_detection]"}, jobs.queued())
}

// TestReEvaluateHosts_RepeatedHookQueuesStageOnce covers the sequential case:
// the evaluation that follows the auto scan's own completion must not queue
// the same stage again.
func TestReEvaluateHosts_RepeatedHookQueuesStageOnce(t *testing.T) {
	jobs := &fakeScanJobs{}
	host := hostUp("10.0.1.222")
	svc := newDedupeSvc(t, jobs, host)

	for range 3 {
		svc.ReEvaluateHosts(nil, []uuid.UUID{host.ID})
	}

	assert.Len(t, jobs.queued(), 1)
}

// TestReEvaluateHosts_DedupeIsPerHostAndStage verifies that other hosts, and
// another stage of the same host, still get their scans.
func TestReEvaluateHosts_DedupeIsPerHostAndStage(t *testing.T) {
	jobs := &fakeScanJobs{names: []string{"Smart Scan: 10.0.1.223 [os_detection]"}}
	named := hostUp("10.0.1.223")
	named.OSFamily = strPtr("Linux")
	named.Hostname = nil // OS known, no name: identity_enrichment
	other1 := hostUp("10.0.1.224")
	other2 := hostUp("10.0.1.225")
	svc := newDedupeSvc(t, jobs, named, other1, other2)

	var wg sync.WaitGroup
	for _, h := range []*db.Host{named, other1, other2} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			svc.ReEvaluateHosts(nil, []uuid.UUID{h.ID})
		}()
	}
	wg.Wait()

	assert.ElementsMatch(t, []string{
		"Smart Scan: 10.0.1.223 [os_detection]",
		"Smart Scan: 10.0.1.223 [identity_enrichment]",
		"Smart Scan: 10.0.1.224 [os_detection]",
		"Smart Scan: 10.0.1.225 [os_detection]",
	}, jobs.queued())
}

// TestReEvaluateHosts_StageCheckErrorSkipsQueue verifies that a failed stage
// check queues nothing rather than risking a duplicate.
func TestReEvaluateHosts_StageCheckErrorSkipsQueue(t *testing.T) {
	jobs := &fakeScanJobs{}
	host := hostUp("10.0.1.226")
	svc := newDedupeSvc(t, jobs, host)
	var gotName string
	var gotSince time.Time
	svc.stageTakenFn = func(_ context.Context, name string, since time.Time) (bool, error) {
		gotName, gotSince = name, since
		return false, errors.New("connection reset")
	}

	svc.ReEvaluateHosts(nil, []uuid.UUID{host.ID})

	assert.Empty(t, jobs.queued())
	assert.Equal(t, "Smart Scan: 10.0.1.226 [os_detection]", gotName)
	require.False(t, gotSince.IsZero())
	assert.WithinDuration(t, time.Now().Add(-24*time.Hour), gotSince, time.Minute,
		"the check must look back over the auto-progression window")
}

// TestCreateAndQueueScan_FailsUnqueuedScan verifies that a smart scan whose
// row was created but which could not be queued (dispatcher) or started (no
// dispatcher) is marked failed instead of staying pending forever.
func TestCreateAndQueueScan_FailsUnqueuedScan(t *testing.T) {
	scanID := uuid.New()
	tests := map[string]func(svc *SmartScanService){
		"enqueue fails": func(svc *SmartScanService) {
			svc.dispatcher = stubEnqueuer{err: errors.New("queue unavailable")}
		},
		"start fails": func(svc *SmartScanService) {
			svc.dispatcher = nil
			svc.scanRepo = &mockSmartScanRepo{
				createScanFn: func(_ context.Context, _ db.CreateScanInput) (*db.Scan, error) {
					return &db.Scan{ID: scanID}, nil
				},
				startScanFn: func(_ context.Context, _ uuid.UUID) error { return errors.New("conflict") },
			}
		},
	}
	for name, setup := range tests {
		t.Run(name, func(t *testing.T) {
			svc := &SmartScanService{
				logger: discardLogger(),
				scanRepo: &mockSmartScanRepo{
					createScanFn: func(_ context.Context, _ db.CreateScanInput) (*db.Scan, error) {
						return &db.Scan{ID: scanID}, nil
					},
				},
			}
			var failed []uuid.UUID
			svc.failUnqueuedFn = func(_ context.Context, id uuid.UUID) error {
				failed = append(failed, id)
				return nil
			}
			setup(svc)

			_, err := svc.createAndQueueScan(context.Background(), hostUp("10.0.1.227"),
				&ScanStage{Stage: stageOSDetection, ScanType: scanTypeSYN}, db.ScanSourceAuto)

			require.Error(t, err)
			assert.Equal(t, []uuid.UUID{scanID}, failed)
		})
	}
}

// TestCreateAndQueueScan_QueuedScanNotFailed verifies that a successful
// enqueue leaves the scan alone.
func TestCreateAndQueueScan_QueuedScanNotFailed(t *testing.T) {
	svc := &SmartScanService{
		logger: discardLogger(),
		scanRepo: &mockSmartScanRepo{
			createScanFn: func(_ context.Context, _ db.CreateScanInput) (*db.Scan, error) {
				return &db.Scan{ID: uuid.New()}, nil
			},
		},
		dispatcher: stubEnqueuer{},
		failUnqueuedFn: func(_ context.Context, _ uuid.UUID) error {
			t.Fatal("a queued scan must not be marked failed")
			return nil
		},
	}
	_, err := svc.createAndQueueScan(context.Background(), hostUp("10.0.1.228"),
		&ScanStage{Stage: stageOSDetection, ScanType: scanTypeSYN}, db.ScanSourceAuto)
	require.NoError(t, err)
}

// TestCreateAndQueueScan_FailsUnqueuedScanWithCancelledContext verifies that
// the scan is still marked failed when the caller's context is already done
// (the enqueue may have failed because of it): failUnqueued uses its own.
func TestCreateAndQueueScan_FailsUnqueuedScanWithCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	var gotErr error
	called := false
	svc := &SmartScanService{
		logger: discardLogger(),
		scanRepo: &mockSmartScanRepo{
			createScanFn: func(_ context.Context, _ db.CreateScanInput) (*db.Scan, error) {
				return &db.Scan{ID: uuid.New()}, nil
			},
		},
		dispatcher: stubEnqueuer{err: context.Canceled},
		failUnqueuedFn: func(fctx context.Context, _ uuid.UUID) error {
			called = true
			gotErr = fctx.Err()
			return nil
		},
	}

	_, err := svc.createAndQueueScan(ctx, hostUp("10.0.1.229"),
		&ScanStage{Stage: stageOSDetection, ScanType: scanTypeSYN}, db.ScanSourceAuto)

	require.Error(t, err)
	require.True(t, called)
	assert.NoError(t, gotErr, "failUnqueued must not inherit the cancelled caller context")
}

// TestReEvaluateHosts_AfterIdentityScan evaluates a host the way the
// post-scan hook does once an identity scan and its enrichment are done
// (#1292). With a name stored the host moves on to the next stage; without
// one, the identity stage that just ran, whatever its source, is not queued
// again.
func TestReEvaluateHosts_AfterIdentityScan(t *testing.T) {
	tests := []struct {
		name     string
		hostname *string
		want     string // stage queued after the identity scan, "" for none
	}{
		{name: "name found", hostname: strPtr("nas.example.com"), want: stagePortExpansion},
		{name: "no name found", hostname: nil, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			jobs := &fakeScanJobs{}
			host := hostUp("10.0.1.230")
			host.Hostname = tt.hostname
			host.OSFamily = strPtr("linux")
			svc := newDedupeSvc(t, jobs, host)

			identity := smartScanName("10.0.1.230", stageIdentityEnrichment)
			jobs.names = []string{identity} // the identity scan that just ran

			svc.ReEvaluateHosts(nil, []uuid.UUID{host.ID})

			want := []string{identity}
			if tt.want != "" {
				want = append(want, smartScanName("10.0.1.230", tt.want))
			}
			assert.Equal(t, want, jobs.queued())
		})
	}
}
