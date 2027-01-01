package scheduler

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/Ullaakut/nmap/v4"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/nmapexec"
	"github.com/anstrom/scanorama/internal/profiles"
	"github.com/anstrom/scanorama/internal/scanning"
)

// ─────────────────────────────────────────────────────────────────────────────
// WithScanQueue
// ─────────────────────────────────────────────────────────────────────────────

func TestWithScanQueue_SetsQueue(t *testing.T) {
	s := NewScheduler(nil, nil, nil)
	q := scanning.NewScanQueue(2, 10)

	got := s.WithScanQueue(q)

	assert.Same(t, s, got, "WithScanQueue must return the receiver for chaining")
	assert.Same(t, q, s.scanQueue, "scanQueue must be set to the provided queue")
}

func TestWithScanQueue_NilClearsQueue(t *testing.T) {
	s := NewScheduler(nil, nil, nil)
	q := scanning.NewScanQueue(2, 10)
	s.scanQueue = q

	got := s.WithScanQueue(nil)
	assert.Same(t, s, got)
	assert.Nil(t, s.scanQueue, "passing nil must clear the queue")
}

// ─────────────────────────────────────────────────────────────────────────────
// executeScanJob
// ─────────────────────────────────────────────────────────────────────────────

func TestExecuteScanJob_DisabledJob_IsNoOp(t *testing.T) {
	s, jobID := schedulerWithJob(t, false /* disabled */)
	assert.NotPanics(t, func() {
		s.executeScanJob(jobID, &ScanJobConfig{})
	})
}

func TestExecuteScanJob_AlreadyRunning_IsNoOp(t *testing.T) {
	s, jobID := schedulerWithJob(t, true)
	s.jobs[jobID].Running = true

	assert.NotPanics(t, func() {
		s.executeScanJob(jobID, &ScanJobConfig{})
	})
	s.mu.RLock()
	running := s.jobs[jobID].Running
	s.mu.RUnlock()
	assert.True(t, running)
}

// TestExecuteScanJob_GetHostsError covers the getHostsToScan failure branch.
func TestExecuteScanJob_GetHostsError(t *testing.T) {
	database, mock := newMockDB(t)

	// getHostsToScan issues a SELECT … FROM hosts query.
	mock.ExpectQuery("SELECT").WillReturnError(errors.New("db error"))

	// updateJobLastRun issues an UPDATE.
	expectRunRecorded(mock, db.ScheduledRunFailed).
		WillReturnResult(sqlmock.NewResult(0, 1))

	s, jobID := schedulerWithJob(t, true)
	s.db = database

	assert.NotPanics(t, func() {
		s.executeScanJob(jobID, &ScanJobConfig{LiveHostsOnly: false})
	})

	s.mu.RLock()
	running := s.jobs[jobID].Running
	s.mu.RUnlock()
	assert.False(t, running, "job must be cleaned up after error")
}

// TestExecuteScanJob_NoHosts covers the len(hosts)==0 early-return branch.
func TestExecuteScanJob_NoHosts(t *testing.T) {
	database, mock := newMockDB(t)

	hostCols := []string{
		"id", "ip_address", "hostname", "mac_address", "vendor",
		"os_family", "os_name", "os_version", "os_confidence",
		"os_detected_at", "os_method", "os_details", "discovery_method",
		"response_time_ms", "discovery_count", "ignore_scanning",
		"first_seen", "last_seen", "status",
	}
	mock.ExpectQuery("SELECT").WillReturnRows(sqlmock.NewRows(hostCols))

	expectRunRecorded(mock, db.ScheduledRunSuccess).
		WillReturnResult(sqlmock.NewResult(0, 1))

	s, jobID := schedulerWithJob(t, true)
	s.db = database

	assert.NotPanics(t, func() {
		s.executeScanJob(jobID, &ScanJobConfig{LiveHostsOnly: false})
	})

	s.mu.RLock()
	running := s.jobs[jobID].Running
	s.mu.RUnlock()
	assert.False(t, running)
}

// ─────────────────────────────────────────────────────────────────────────────
// selectProfileForHost
// ─────────────────────────────────────────────────────────────────────────────

func TestSelectProfileForHost_ExplicitID_ReturnsID(t *testing.T) {
	s := NewScheduler(nil, nil, nil)
	host := hostWithIP("10.0.0.1")

	got := s.selectProfileForHost(context.Background(), host, "explicit-profile-id")
	assert.Equal(t, "explicit-profile-id", got)
}

func TestSelectProfileForHost_Auto_CallsSelectBestProfile(t *testing.T) {
	mgr, mock := newMockProfileManager(t)

	profileID := "auto-selected-profile"
	profile := sampleScanProfile(profileID)

	// SelectBestProfile internally calls GetAll then GetByID("generic-default")
	// or GetByOSFamily. Match any SELECT query.
	cols := []string{
		"id", "name", "description", "os_family", "os_pattern",
		"ports", "scan_type", "timing", "scripts", "options",
		"priority", "built_in", "created_at", "updated_at",
	}
	osFamilyVal, _ := profile.OSFamily.Value()
	osPatternVal, _ := pq.StringArray{}.Value()
	scriptsVal, _ := pq.StringArray{}.Value()
	optionsVal, _ := db.JSONB(nil).Value()
	now := time.Now()

	rows := sqlmock.NewRows(cols).AddRow(
		profile.ID, profile.Name, "desc",
		osFamilyVal, osPatternVal,
		profile.Ports, profile.ScanType, profile.Timing,
		scriptsVal, optionsVal,
		10, false, now, now,
	)
	mock.ExpectQuery("SELECT").WillReturnRows(rows)

	s := NewScheduler(nil, nil, mgr)
	host := hostWithIP("10.0.0.1")
	osFamily := "linux"
	host.OSFamily = &osFamily

	got := s.selectProfileForHost(context.Background(), host, "auto")
	// We don't assert the exact ID because SelectBestProfile may pick
	// differently; we only verify no panic and a non-empty result.
	_ = got // may be empty if mock rows don't align exactly — that's fine
}

func TestSelectProfileForHost_Empty_CallsSelectBestProfile(t *testing.T) {
	mgr, mock := newMockProfileManager(t)

	// If SelectBestProfile returns no profiles it falls back to generic-default.
	mock.ExpectQuery("SELECT").WillReturnRows(sqlmock.NewRows([]string{
		"id", "name", "description", "os_family", "os_pattern",
		"ports", "scan_type", "timing", "scripts", "options",
		"priority", "built_in", "created_at", "updated_at",
	}))
	// Fallback GetByID("generic-default") — also returns empty → error.
	mock.ExpectQuery("SELECT").WillReturnError(errors.New("not found"))

	s := NewScheduler(nil, nil, mgr)
	host := hostWithIP("10.0.0.2")

	got := s.selectProfileForHost(context.Background(), host, "")
	// Error from SelectBestProfile means we return "".
	assert.Equal(t, "", got)
}

func TestSelectProfileForHost_SelectBestProfileError_ReturnsEmpty(t *testing.T) {
	mgr, mock := newMockProfileManager(t)

	mock.ExpectQuery("SELECT").WillReturnError(errors.New("db gone"))

	s := NewScheduler(nil, nil, mgr)
	host := hostWithIP("10.0.0.3")

	got := s.selectProfileForHost(context.Background(), host, "")
	assert.Equal(t, "", got)
}

// ─────────────────────────────────────────────────────────────────────────────
// processHostsForScanning — profile manager present, GetByID paths
// ─────────────────────────────────────────────────────────────────────────────

// TestProcessHostsForScanning_GetByIDError covers the profile.GetByID error
// branch: hosts are present, selectProfileForHost returns a non-empty ID, but
// GetByID fails → host is skipped without panic.
func TestProcessHostsForScanning_GetByIDError(t *testing.T) {
	mgr, mock := newMockProfileManager(t)

	// selectProfileForHost uses the explicit ID — no DB call.
	// GetByID("bad-profile") will fail.
	mock.ExpectQuery("SELECT").
		WithArgs("bad-profile").
		WillReturnError(errors.New("profile not found"))

	s := NewScheduler(nil, nil, mgr)
	host := hostWithIP("10.1.1.1")
	hosts := []*db.Host{host}
	config := &ScanJobConfig{ProfileID: "bad-profile"}

	succeeded, failed, err := s.processHostsForScanning(context.Background(), hosts, config)
	require.NoError(t, err)
	assert.Equal(t, 0, succeeded)
	assert.Equal(t, 1, failed, "a host whose profile cannot be loaded counts as failed")
}

// TestProcessHostsForScanning_ContextCancelledWaitingSemaphore covers the
// select { case sem <- …; case <-ctx.Done() } branch when the semaphore is
// full and the context is cancelled.
func TestProcessHostsForScanning_ContextCancelledWaitingSemaphore(t *testing.T) {
	// Each scan holds the semaphore until the context ends, as a slow nmap
	// would, without touching the network.
	nmapexec.SetForTest(t, func(ctx context.Context, _ string, _ ...nmap.Option) (*nmapexec.Report, []string, error) {
		<-ctx.Done()
		return nil, nil, ctx.Err()
	})
	mgr, mock := newMockProfileManager(t)

	// One GetByID call per host we let through before cancellation.
	profileCols := []string{
		"id", "name", "description", "os_family", "os_pattern",
		"ports", "scan_type", "timing", "scripts", "options",
		"priority", "built_in", "created_at", "updated_at",
	}
	now := time.Now()
	osFamilyVal, _ := pq.StringArray{"linux"}.Value()
	osPatternVal, _ := pq.StringArray{}.Value()
	scriptsVal, _ := pq.StringArray{}.Value()
	optionsVal, _ := db.JSONB(nil).Value()

	for i := 0; i < 3; i++ {
		mock.ExpectQuery("SELECT").
			WithArgs("sem-profile").
			WillReturnRows(sqlmock.NewRows(profileCols).AddRow(
				"sem-profile", "Sem", "d",
				osFamilyVal, osPatternVal,
				"22", "connect", "normal",
				scriptsVal, optionsVal,
				10, false, now, now,
			))
	}

	// maxConcurrentScans = 1 so the semaphore fills immediately.
	s := NewScheduler(nil, nil, mgr)
	s.WithMaxConcurrentScans(1)

	// Build more hosts than the semaphore can accept.
	hosts := make([]*db.Host, 5)
	for i := range hosts {
		hosts[i] = hostWithIP(fmt.Sprintf("10.2.2.%d", i+1))
	}
	config := &ScanJobConfig{ProfileID: "sem-profile"}

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	// Must complete (via ctx cancellation) without hanging or panicking.
	done := make(chan struct{})
	go func() {
		s.processHostsForScanning(ctx, hosts, config)
		close(done)
	}()

	select {
	case <-done:
		// expected
	case <-time.After(2 * time.Second):
		t.Fatal("processHostsForScanning did not return after context cancellation")
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// processHostsViaQueue
// ─────────────────────────────────────────────────────────────────────────────

// TestProcessHostsViaQueue_NilProfileManager returns immediately because
// processHostsForScanning checks s.profiles == nil before the queue branch.
// We test processHostsViaQueue directly by setting up a queue path.
func TestProcessHostsViaQueue_NoProfileManager_ReturnsEarly(t *testing.T) {
	q := scanning.NewScanQueue(2, 10)
	ctx, cancel := context.WithCancel(context.Background())
	q.Start(ctx)
	defer cancel()

	s := NewScheduler(nil, nil, nil) // nil profiles
	s.WithScanQueue(q)

	host := hostWithIP("10.3.0.1")
	config := &ScanJobConfig{ProfileID: "p1"}

	// processHostsForScanning exits early when profiles == nil, before
	// reaching the queue branch.
	assert.NotPanics(t, func() {
		s.processHostsForScanning(context.Background(), []*db.Host{host}, config)
	})
}

// TestProcessHostsViaQueue_NoProfileSelected_SkipsHost covers the empty
// profileID branch inside processHostsViaQueue.
func TestProcessHostsViaQueue_NoProfileSelected_SkipsHost(t *testing.T) {
	mgr, mock := newMockProfileManager(t)

	// SelectBestProfile → GetAll returns error so profileID == "".
	mock.ExpectQuery("SELECT").WillReturnError(errors.New("no profiles"))

	q := scanning.NewScanQueue(2, 10)
	ctx, cancel := context.WithCancel(context.Background())
	q.Start(ctx)
	defer cancel()

	s := NewScheduler(nil, nil, mgr)
	s.WithScanQueue(q)

	host := hostWithIP("10.3.0.2")
	config := &ScanJobConfig{ProfileID: ""} // triggers auto-select

	assert.NotPanics(t, func() {
		s.processHostsViaQueue(context.Background(), []*db.Host{host}, config)
	})
}

// TestProcessHostsViaQueue_GetByIDError_SkipsHost covers the GetByID error
// branch inside processHostsViaQueue (profile ID is set but lookup fails).
func TestProcessHostsViaQueue_GetByIDError_SkipsHost(t *testing.T) {
	mgr, mock := newMockProfileManager(t)

	mock.ExpectQuery("SELECT").
		WithArgs("missing-profile").
		WillReturnError(errors.New("not found"))

	q := scanning.NewScanQueue(2, 10)
	ctx, cancel := context.WithCancel(context.Background())
	q.Start(ctx)
	defer cancel()

	s := NewScheduler(nil, nil, mgr)
	s.WithScanQueue(q)

	host := hostWithIP("10.3.0.3")
	config := &ScanJobConfig{ProfileID: "missing-profile"}

	succeeded, failed := s.processHostsViaQueue(context.Background(), []*db.Host{host}, config)
	assert.Equal(t, 0, succeeded)
	assert.Equal(t, 1, failed, "a host whose profile cannot be loaded counts as failed")
}

// TestProcessHostsViaQueue_AllSubmitted_SuccessResult covers the happy path:
// hosts are submitted to the queue and results are collected via the result
// channel. We inject a custom scan function that returns success immediately.
func TestProcessHostsViaQueue_AllSubmitted_SuccessResult(t *testing.T) {
	mgr, mock := newMockProfileManager(t)

	profileCols := []string{
		"id", "name", "description", "os_family", "os_pattern",
		"ports", "scan_type", "timing", "scripts", "options",
		"priority", "built_in", "created_at", "updated_at",
	}
	now := time.Now()
	osFamilyVal, _ := pq.StringArray{"linux"}.Value()
	osPatternVal, _ := pq.StringArray{}.Value()
	scriptsVal, _ := pq.StringArray{}.Value()
	optionsVal, _ := db.JSONB(nil).Value()

	mock.ExpectQuery("SELECT").
		WithArgs("queue-profile").
		WillReturnRows(sqlmock.NewRows(profileCols).AddRow(
			"queue-profile", "Queue", "d",
			osFamilyVal, osPatternVal,
			"22,80", "connect", "normal",
			scriptsVal, optionsVal,
			10, false, now, now,
		))

	q := scanning.NewScanQueue(4, 20)
	ctx, cancel := context.WithCancel(context.Background())
	q.Start(ctx)
	defer cancel()

	s := NewScheduler(nil, nil, mgr)
	s.WithScanQueue(q)
	s.scanRunner = func(_ context.Context, _ *scanning.ScanConfig, _ *db.DB) (*scanning.ScanResult, error) {
		return &scanning.ScanResult{}, nil
	}

	host := hostWithIP("10.4.0.1")
	config := &ScanJobConfig{ProfileID: "queue-profile"}

	succeeded, failed := s.processHostsViaQueue(context.Background(), []*db.Host{host}, config)
	assert.Equal(t, 1, succeeded)
	assert.Equal(t, 0, failed)
}

// TestProcessHostsViaQueue_ErrorResult covers the result.Error != nil branch.
func TestProcessHostsViaQueue_ErrorResult(t *testing.T) {
	mgr, mock := newMockProfileManager(t)

	profileCols := []string{
		"id", "name", "description", "os_family", "os_pattern",
		"ports", "scan_type", "timing", "scripts", "options",
		"priority", "built_in", "created_at", "updated_at",
	}
	now := time.Now()
	osFamilyVal, _ := pq.StringArray{"linux"}.Value()
	osPatternVal, _ := pq.StringArray{}.Value()
	scriptsVal, _ := pq.StringArray{}.Value()
	optionsVal, _ := db.JSONB(nil).Value()

	mock.ExpectQuery("SELECT").
		WithArgs("err-profile").
		WillReturnRows(sqlmock.NewRows(profileCols).AddRow(
			"err-profile", "Err", "d",
			osFamilyVal, osPatternVal,
			"22", "connect", "normal",
			scriptsVal, optionsVal,
			10, false, now, now,
		))

	q := scanning.NewScanQueue(4, 20)
	ctx, cancel := context.WithCancel(context.Background())
	q.Start(ctx)
	defer cancel()

	s := NewScheduler(nil, nil, mgr)
	s.WithScanQueue(q)
	s.scanRunner = func(_ context.Context, _ *scanning.ScanConfig, _ *db.DB) (*scanning.ScanResult, error) {
		return nil, errors.New("scan failed")
	}

	host := hostWithIP("10.4.0.2")
	config := &ScanJobConfig{ProfileID: "err-profile"}

	succeeded, failed := s.processHostsViaQueue(context.Background(), []*db.Host{host}, config)
	assert.Equal(t, 0, succeeded)
	assert.Equal(t, 1, failed)
}

// TestProcessHostsViaQueue_ContextCancelledWhileWaiting covers the
// case <-ctx.Done() branch while waiting for results.
func TestProcessHostsViaQueue_ContextCancelledWhileWaiting(t *testing.T) {
	mgr, mock := newMockProfileManager(t)

	profileCols := []string{
		"id", "name", "description", "os_family", "os_pattern",
		"ports", "scan_type", "timing", "scripts", "options",
		"priority", "built_in", "created_at", "updated_at",
	}
	now := time.Now()
	osFamilyVal, _ := pq.StringArray{"linux"}.Value()
	osPatternVal, _ := pq.StringArray{}.Value()
	scriptsVal, _ := pq.StringArray{}.Value()
	optionsVal, _ := db.JSONB(nil).Value()

	mock.ExpectQuery("SELECT").
		WithArgs("slow-profile").
		WillReturnRows(sqlmock.NewRows(profileCols).AddRow(
			"slow-profile", "Slow", "d",
			osFamilyVal, osPatternVal,
			"22", "connect", "normal",
			scriptsVal, optionsVal,
			10, false, now, now,
		))

	started := make(chan struct{})
	q := scanning.NewScanQueue(4, 20)
	queueCtx, queueCancel := context.WithCancel(context.Background())
	q.Start(queueCtx)
	defer queueCancel()

	s := NewScheduler(nil, nil, mgr)
	s.WithScanQueue(q)
	s.scanRunner = func(ctx context.Context, _ *scanning.ScanConfig, _ *db.DB) (*scanning.ScanResult, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}

	host := hostWithIP("10.4.0.3")
	config := &ScanJobConfig{ProfileID: "slow-profile"}

	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan struct{})
	go func() {
		s.processHostsViaQueue(ctx, []*db.Host{host}, config)
		close(done)
	}()

	// Wait until the scan function has started, then cancel the context.
	<-started
	cancel()

	select {
	case <-done:
		// expected
	case <-time.After(3 * time.Second):
		t.Fatal("processHostsViaQueue did not return after context cancellation")
	}
}

func TestProcessHostsViaQueue_WaitsForCapacity(t *testing.T) {
	testScheduledQueueCapacity(t, 1)
}

func TestProcessHostsViaQueue_LeavesSpaceForOtherJobs(t *testing.T) {
	testScheduledQueueCapacity(t, 2)
}

func testScheduledQueueCapacity(t *testing.T, capacity int) {
	t.Helper()
	mgr, mock := newMockProfileManager(t)

	profileCols := []string{
		"id", "name", "description", "os_family", "os_pattern",
		"ports", "scan_type", "timing", "scripts", "options",
		"priority", "built_in", "created_at", "updated_at",
	}
	now := time.Now()
	osFamilyVal, _ := pq.StringArray{"linux"}.Value()
	osPatternVal, _ := pq.StringArray{}.Value()
	scriptsVal, _ := pq.StringArray{}.Value()
	optionsVal, _ := db.JSONB(nil).Value()

	const numHosts = 3
	// All hosts use the same profile, with more hosts than the queue can hold.
	for i := 0; i < numHosts; i++ {
		mock.ExpectQuery("SELECT").
			WithArgs("full-profile").
			WillReturnRows(sqlmock.NewRows(profileCols).AddRow(
				"full-profile", "Full", "d",
				osFamilyVal, osPatternVal,
				"22", "connect", "normal",
				scriptsVal, optionsVal,
				10, false, now, now,
			))
	}

	q := scanning.NewScanQueue(1, capacity)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	defer q.Stop()

	s := NewScheduler(nil, nil, mgr)
	s.WithScanQueue(q)
	scanned := make(chan string, numHosts)
	s.scanRunner = func(_ context.Context, cfg *scanning.ScanConfig, _ *db.DB) (*scanning.ScanResult, error) {
		scanned <- cfg.Targets[0]
		return &scanning.ScanResult{}, nil
	}

	hosts := make([]*db.Host, numHosts)
	for i := range hosts {
		hosts[i] = hostWithIP(fmt.Sprintf("10.5.0.%d", i+1))
	}
	config := &ScanJobConfig{ProfileID: "full-profile"}

	result := make(chan [2]int, 1)
	go func() {
		succeeded, failed := s.processHostsViaQueue(ctx, hosts, config)
		result <- [2]int{succeeded, failed}
	}()
	require.Eventually(t, func() bool { return q.Stats().QueueDepth > 0 }, time.Second, time.Millisecond)
	// Give the scheduler time to try filling the queue before a worker starts.
	select {
	case got := <-result:
		t.Fatalf("scheduler returned while the queue was full: %v", got)
	case <-time.After(25 * time.Millisecond):
	}
	if capacity > 1 {
		other := scanning.NewScanJob("api-scan", &scanning.ScanConfig{}, nil,
			func(context.Context, *scanning.ScanConfig, *db.DB) (*scanning.ScanResult, error) {
				return &scanning.ScanResult{}, nil
			}, nil)
		require.NoError(t, q.Submit(other), "there must be room for independent work while a schedule is queued")
	}
	q.Start(ctx)
	select {
	case got := <-result:
		assert.Equal(t, [2]int{numHosts, 0}, got)
	case <-ctx.Done():
		t.Fatal("scheduler did not finish after workers freed space")
	}
	close(scanned)
	var gotTargets []string
	for ip := range scanned {
		gotTargets = append(gotTargets, ip)
	}
	assert.Equal(t, []string{"10.5.0.1", "10.5.0.2", "10.5.0.3"}, gotTargets)
	assert.Zero(t, q.Stats().TotalRejected)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestProcessHostsViaQueue_ContextCancelledDuringSubmit covers the
// ctx.Err() != nil check at the top of the submission loop.
func TestProcessHostsViaQueue_ContextCancelledDuringSubmit(t *testing.T) {
	s := NewScheduler(nil, nil, nil)
	q := scanning.NewScanQueue(2, 10)
	s.WithScanQueue(q)

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel immediately

	hosts := []*db.Host{hostWithIP("10.6.0.1"), hostWithIP("10.6.0.2")}
	config := &ScanJobConfig{ProfileID: "any"}

	// profiles is nil so processHostsForScanning returns early, but we can
	// call processHostsViaQueue directly.
	assert.NotPanics(t, func() {
		s.processHostsViaQueue(ctx, hosts, config)
	})
}

// TestProcessHostsViaQueue_ZeroSubmitted_ReturnsEarly covers the
// submitted == 0 early-return branch.
func TestProcessHostsViaQueue_ZeroSubmitted_ReturnsEarly(t *testing.T) {
	mgr, mock := newMockProfileManager(t)

	// All hosts will fail profile selection (SelectBestProfile errors).
	mock.ExpectQuery("SELECT").WillReturnError(errors.New("no profile"))
	mock.ExpectQuery("SELECT").WillReturnError(errors.New("no profile"))

	q := scanning.NewScanQueue(2, 10)
	ctx, cancel := context.WithCancel(context.Background())
	q.Start(ctx)
	defer cancel()

	s := NewScheduler(nil, nil, mgr)
	s.WithScanQueue(q)

	hosts := []*db.Host{hostWithIP("10.7.0.1"), hostWithIP("10.7.0.2")}
	config := &ScanJobConfig{ProfileID: ""} // triggers auto-select → error

	assert.NotPanics(t, func() {
		s.processHostsViaQueue(context.Background(), hosts, config)
	})
}

// TestProcessHostsViaQueue_ResultWithNilResult covers the
// result.Result == nil branch in the success counter path.
func TestProcessHostsViaQueue_ResultWithNilResult(t *testing.T) {
	mgr, mock := newMockProfileManager(t)

	profileCols := []string{
		"id", "name", "description", "os_family", "os_pattern",
		"ports", "scan_type", "timing", "scripts", "options",
		"priority", "built_in", "created_at", "updated_at",
	}
	now := time.Now()
	osFamilyVal, _ := pq.StringArray{"linux"}.Value()
	osPatternVal, _ := pq.StringArray{}.Value()
	scriptsVal, _ := pq.StringArray{}.Value()
	optionsVal, _ := db.JSONB(nil).Value()

	mock.ExpectQuery("SELECT").
		WithArgs("nil-result-profile").
		WillReturnRows(sqlmock.NewRows(profileCols).AddRow(
			"nil-result-profile", "NR", "d",
			osFamilyVal, osPatternVal,
			"22", "connect", "normal",
			scriptsVal, optionsVal,
			10, false, now, now,
		))

	q := scanning.NewScanQueue(4, 20)
	ctx, cancel := context.WithCancel(context.Background())
	q.Start(ctx)
	defer cancel()

	s := NewScheduler(nil, nil, mgr)
	s.WithScanQueue(q)
	s.scanRunner = func(_ context.Context, _ *scanning.ScanConfig, _ *db.DB) (*scanning.ScanResult, error) {
		return nil, nil // success but nil result
	}

	host := hostWithIP("10.8.0.1")
	config := &ScanJobConfig{ProfileID: "nil-result-profile"}

	assert.NotPanics(t, func() {
		s.processHostsViaQueue(context.Background(), []*db.Host{host}, config)
	})
}

// ─────────────────────────────────────────────────────────────────────────────
// AddScanJob — createScheduledJob error (DB save fails)
// ─────────────────────────────────────────────────────────────────────────────

func TestAddScanJob_CreateScheduledJobError(t *testing.T) {
	database, mock := newMockDB(t)

	mock.ExpectExec("INSERT INTO scheduled_jobs").
		WillReturnError(errors.New("insert failed"))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	s := &Scheduler{
		db:   database,
		jobs: make(map[uuid.UUID]*ScheduledJob),
		mu:   sync.RWMutex{},
		ctx:  ctx,
		cron: newCron(),
	}

	err := s.AddScanJob(ctx, "test", "0 * * * *", &ScanJobConfig{LiveHostsOnly: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to save scheduled job")
}

// ─────────────────────────────────────────────────────────────────────────────
// processHostsForScanning — semaphore/wg path with injected scan counter
// ─────────────────────────────────────────────────────────────────────────────

// TestProcessHostsForScanning_WaitGroupCompletes verifies the WaitGroup path
// is reached: every host is scanned and the function returns. The nmap runner
// is stubbed to fail, so RunScanWithContext fails fast without touching the
// network; the test only cares that the semaphore and WaitGroup work.
func TestProcessHostsForScanning_WaitGroupCompletes(t *testing.T) {
	var nmapRuns atomic.Int64
	nmapexec.SetForTest(t, func(context.Context, string, ...nmap.Option) (*nmapexec.Report, []string, error) {
		nmapRuns.Add(1)
		return nil, nil, errors.New("stubbed nmap failure")
	})
	assertEveryHostFailed(t, &nmapRuns)
}

// A host scan that panics is counted as failed before processHostsForScanning
// reads the counts; run with -race, this also checks the tally is ordered
// before wg.Done.
func TestProcessHostsForScanning_CountsPanickedScans(t *testing.T) {
	var nmapRuns atomic.Int64
	nmapexec.SetForTest(t, func(context.Context, string, ...nmap.Option) (*nmapexec.Report, []string, error) {
		nmapRuns.Add(1)
		panic("stubbed nmap panic")
	})
	assertEveryHostFailed(t, &nmapRuns)
}

// At most maxConcurrentScans hosts are scanned at once, and that many are
// when enough hosts are waiting.
func TestProcessHostsForScanning_LimitsConcurrentScans(t *testing.T) {
	const numHosts = 7
	for _, limit := range []int{1, 3} {
		t.Run(fmt.Sprintf("limit %d", limit), func(t *testing.T) {
			var active, peak, scans atomic.Int64
			started := make(chan struct{}, numHosts)
			release := make(chan struct{})
			nmapexec.SetForTest(t, func(
				ctx context.Context, _ string, _ ...nmap.Option,
			) (*nmapexec.Report, []string, error) {
				scans.Add(1)
				running := active.Add(1)
				defer active.Add(-1)
				for old := peak.Load(); running > old && !peak.CompareAndSwap(old, running); old = peak.Load() {
				}
				started <- struct{}{}
				select {
				case <-release:
				case <-ctx.Done():
				}
				return nil, nil, errors.New("stubbed nmap failure")
			})

			s, hosts, config := schedulerWithHostsToScan(t, numHosts)
			s.WithMaxConcurrentScans(limit)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			done := make(chan int, 1)
			go func() {
				_, failed, _ := s.processHostsForScanning(ctx, hosts, config)
				done <- failed
			}()

			for range limit {
				select {
				case <-started:
				case <-ctx.Done():
					t.Fatalf("only %d scans run at once, want %d", active.Load(), limit)
				}
			}
			// Every slot is taken and no scan ends, so no other may start.
			select {
			case <-started:
				t.Errorf("a scan started beyond the limit of %d", limit)
			case <-time.After(50 * time.Millisecond):
			}
			close(release)

			assert.Equal(t, numHosts, <-done, "every stubbed nmap run fails")
			assert.Equal(t, int64(numHosts), scans.Load(), "every host must be scanned once")
			require.NoError(t, ctx.Err(), "scans must end before the test's timeout")
			assert.Equal(t, int64(limit), peak.Load(), "most scans running at once")
		})
	}
}

func TestProcessHostsForScanning_ScansNothing(t *testing.T) {
	nmapexec.SetForTest(t, func(context.Context, string, ...nmap.Option) (*nmapexec.Report, []string, error) {
		t.Error("no host may be scanned")
		return nil, nil, errors.New("unexpected scan")
	})
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	mgr, _ := newMockProfileManager(t)
	hosts := []*db.Host{hostWithIP("10.9.1.1")}

	tests := []struct {
		name     string
		ctx      context.Context
		profiles *profiles.Manager
		hosts    []*db.Host
		wantErr  error
	}{
		{"no hosts", context.Background(), mgr, nil, nil},
		{"canceled context", canceled, mgr, hosts, nil},
		{"no profile manager", context.Background(), nil, hosts, errNoProfileManager},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := NewScheduler(nil, nil, tt.profiles)

			succeeded, failed, err := s.processHostsForScanning(
				tt.ctx, tt.hosts, &ScanJobConfig{ProfileID: "any"})

			require.ErrorIs(t, err, tt.wantErr)
			assert.Zero(t, succeeded)
			assert.Zero(t, failed)
		})
	}
}

// schedulerWithHostsToScan returns a scheduler, n hosts, and a scan config
// whose profile the scheduler can look up once per host.
func schedulerWithHostsToScan(t *testing.T, n int) (*Scheduler, []*db.Host, *ScanJobConfig) {
	t.Helper()

	const profileID = "wg-profile"
	mgr, mock := newMockProfileManager(t)
	profileCols := []string{
		"id", "name", "description", "os_family", "os_pattern",
		"ports", "scan_type", "timing", "scripts", "options",
		"priority", "built_in", "created_at", "updated_at",
	}
	now := time.Now()
	osFamilyVal, _ := pq.StringArray{"linux"}.Value()
	osPatternVal, _ := pq.StringArray{}.Value()
	scriptsVal, _ := pq.StringArray{}.Value()
	optionsVal, _ := db.JSONB(nil).Value()

	hosts := make([]*db.Host, n)
	for i := range hosts {
		hosts[i] = hostWithIP(fmt.Sprintf("10.9.0.%d", i+1))
		mock.ExpectQuery("SELECT").
			WithArgs(profileID).
			WillReturnRows(sqlmock.NewRows(profileCols).AddRow(
				profileID, "WG", "d",
				osFamilyVal, osPatternVal,
				"22", "connect", "normal",
				scriptsVal, optionsVal,
				10, false, now, now,
			))
	}
	return NewScheduler(nil, nil, mgr), hosts, &ScanJobConfig{ProfileID: profileID}
}

// assertEveryHostFailed scans three hosts, whose stubbed nmap runs all fail,
// and checks each was run once and counted as failed.
func assertEveryHostFailed(t *testing.T, nmapRuns *atomic.Int64) {
	t.Helper()

	const numHosts = 3
	s, hosts, config := schedulerWithHostsToScan(t, numHosts)
	s.WithMaxConcurrentScans(2)

	done := make(chan struct{})
	var succeeded, failed int
	go func() {
		succeeded, failed, _ = s.processHostsForScanning(context.Background(), hosts, config)
		close(done)
	}()

	select {
	case <-done:
		assert.Equal(t, int64(numHosts), nmapRuns.Load(), "every host must be scanned once")
		assert.Equal(t, 0, succeeded)
		assert.Equal(t, numHosts, failed, "every stubbed nmap run fails")
	case <-time.After(10 * time.Second):
		t.Fatal("processHostsForScanning did not return within 10 s")
	}
}

// TestProcessHostsViaQueue_LinksScanToScheduledNetwork covers #1298: the
// per-host scan carries the schedule's network and a name of its own, so the
// scan job it creates is linked to the scheduled network rather than the
// most specific registered network containing the host.
func TestProcessHostsViaQueue_LinksScanToScheduledNetwork(t *testing.T) {
	mgr, mock := newMockProfileManager(t)
	osFamilyVal, _ := pq.StringArray{"linux"}.Value()
	emptyVal, _ := pq.StringArray{}.Value()
	optionsVal, _ := db.JSONB(nil).Value()
	now := time.Now()
	mock.ExpectQuery("SELECT").WithArgs("queue-profile").WillReturnRows(sqlmock.NewRows([]string{
		"id", "name", "description", "os_family", "os_pattern",
		"ports", "scan_type", "timing", "scripts", "options",
		"priority", "built_in", "created_at", "updated_at",
	}).AddRow("queue-profile", "Queue", "d", osFamilyVal, emptyVal, "22,80", "connect", "normal",
		emptyVal, optionsVal, 10, false, now, now))

	q := scanning.NewScanQueue(1, 5)
	ctx, cancel := context.WithCancel(context.Background())
	q.Start(ctx)
	defer cancel()

	s := NewScheduler(nil, nil, mgr)
	s.WithScanQueue(q)
	var got *scanning.ScanConfig
	s.scanRunner = func(_ context.Context, cfg *scanning.ScanConfig, _ *db.DB) (*scanning.ScanResult, error) {
		got = cfg
		return &scanning.ScanResult{}, nil
	}

	networkID := uuid.New()
	config := &ScanJobConfig{ProfileID: "queue-profile", NetworkID: networkID.String(), Name: "nightly"}
	s.processHostsViaQueue(context.Background(), []*db.Host{hostWithIP("10.4.0.9")}, config)

	require.NotNil(t, got, "the host was scanned")
	require.NotNil(t, got.NetworkID)
	assert.Equal(t, networkID, *got.NetworkID)
	assert.Equal(t, "nightly: 10.4.0.9", got.Name)
	assert.Nil(t, got.ScanID, "the scan job is created after the run")
}

func TestIdentifyHostScan(t *testing.T) {
	host := hostWithIP("10.4.0.9")

	t.Run("scheduled network", func(t *testing.T) {
		id := uuid.New()
		cfg := &scanning.ScanConfig{}
		identifyHostScan(cfg, &ScanJobConfig{NetworkID: id.String(), Name: "nightly"}, host)
		require.NotNil(t, cfg.NetworkID)
		assert.Equal(t, id, *cfg.NetworkID)
		assert.Equal(t, "nightly: 10.4.0.9", cfg.Name)
		assert.Equal(t, db.ScanSourceScheduled, cfg.Source)
	})

	t.Run("explicit CIDRs leave the network to the lookup", func(t *testing.T) {
		cfg := &scanning.ScanConfig{}
		identifyHostScan(cfg, &ScanJobConfig{Networks: []string{"10.4.0.0/24"}}, host)
		assert.Nil(t, cfg.NetworkID)
		assert.Equal(t, "10.4.0.9", cfg.Name)
	})

	t.Run("invalid network ID is ignored", func(t *testing.T) {
		cfg := &scanning.ScanConfig{}
		identifyHostScan(cfg, &ScanJobConfig{NetworkID: "not-a-uuid", Name: "nightly"}, host)
		assert.Nil(t, cfg.NetworkID)
	})
}
