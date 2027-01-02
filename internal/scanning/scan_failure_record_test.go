//go:build integration

package scanning

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Ullaakut/nmap/v4"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/logging"
	"github.com/anstrom/scanorama/internal/nmapexec"
)

const failureRecordIP = "203.0.113.201"

// scheduledTestConfig is a scan config as the scheduler builds one: it has no
// ScanID, and a name and source of its own. The name is unique.
func scheduledTestConfig(t *testing.T) *ScanConfig {
	t.Helper()
	config := &ScanConfig{
		Name:     "failure-record-" + uuid.NewString() + ": " + failureRecordIP,
		Targets:  []string{failureRecordIP},
		Ports:    "22,80",
		ScanType: scanTypeConnect,
		Source:   db.ScanSourceScheduled,
	}
	return config
}

// addScheduledNetwork registers a network containing failureRecordIP until the
// test ends.
func addScheduledNetwork(t *testing.T, database *db.DB) uuid.UUID {
	t.Helper()
	const cidr = "203.0.113.200/29"
	id := uuid.New()
	_, err := database.ExecContext(t.Context(), `
		INSERT INTO networks (id, name, cidr, discovery_method, is_active, scan_enabled)
		VALUES ($1, $2, $3, 'tcp', false, false)`, id, "failure-record-"+id.String(), cidr)
	require.NoError(t, err)
	return id
}

// networkLock holds the row lock of a network: the insert of any scan job linked
// to that network waits until the lock is released.
type networkLock struct{ tx *sqlx.Tx }

// lockNetwork locks the row of networkID until release or the end of the test.
func lockNetwork(t *testing.T, database *db.DB, networkID uuid.UUID) *networkLock {
	t.Helper()
	tx, err := database.BeginTxx(context.Background(), nil)
	require.NoError(t, err)
	lock := &networkLock{tx: tx}
	t.Cleanup(lock.release)
	_, err = tx.ExecContext(context.Background(), `SELECT 1 FROM networks WHERE id = $1 FOR UPDATE`, networkID)
	require.NoError(t, err)
	return lock
}

func (l *networkLock) release() { _ = l.tx.Rollback() }

// hasWaiter reports whether a write of a scan job waits for the locked row.
// Other statements can wait for it too, such as the fixture cleanup of another
// test run against the same database, and a write that arrives after one of
// them waits behind it instead of directly for this transaction. The query runs
// in the transaction that holds the lock because the lock and the insert use up
// the test's connections.
func (l *networkLock) hasWaiter() (waiting bool, err error) {
	// A transaction keeps its first view of pg_stat_activity until told to drop it.
	if _, err = l.tx.ExecContext(context.Background(), `SELECT pg_stat_clear_snapshot()`); err != nil {
		return false, err
	}
	err = l.tx.GetContext(context.Background(), &waiting, `
		SELECT EXISTS (
			SELECT 1 FROM pg_stat_activity AS w, unnest(pg_blocking_pids(w.pid)) AS blocker(pid)
			WHERE w.query LIKE '%INSERT INTO scan_jobs%'
				AND (blocker.pid = pg_backend_pid() OR pg_backend_pid() = ANY(pg_blocking_pids(blocker.pid))))`)
	return waiting, err
}

// awaitWaiter polls until hasWaiter returns want, for at most 30 seconds.
func (l *networkLock) awaitWaiter(want bool) error {
	deadline := time.Now().Add(30 * time.Second)
	for {
		waiting, err := l.hasWaiter()
		switch {
		case err != nil || waiting == want:
			return err
		case time.Now().After(deadline):
			return fmt.Errorf("scan job write waiting for the locked network is still %t, not %t", waiting, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// onceBlocked calls then as soon as a scan job write waits for the locked row,
// or after 30 seconds without one. The returned channel then receives nil if
// one waited, or else an error.
func (l *networkLock) onceBlocked(then func()) <-chan error {
	result := make(chan error, 1)
	go func() {
		err := l.awaitWaiter(true)
		then()
		result <- err
	}()
	return result
}

// scanJobsNamed returns the scan jobs stored under name.
func scanJobsNamed(t *testing.T, database *db.DB, name string) []db.ScanJob {
	t.Helper()
	var jobs []db.ScanJob
	require.NoError(t, database.SelectContext(context.Background(), &jobs,
		`SELECT * FROM scan_jobs WHERE execution_details->>'name' = $1`, name))
	return jobs
}

// requireOneFailedJob checks that exactly one scan job is stored under name,
// failed with message, and returns it.
func requireOneFailedJob(t *testing.T, database *db.DB, name, message string) db.ScanJob {
	t.Helper()
	jobs := scanJobsNamed(t, database, name)
	require.Len(t, jobs, 1)
	assert.Equal(t, db.ScanJobStatusFailed, jobs[0].Status)
	require.NotNil(t, jobs[0].ErrorMessage)
	assert.Equal(t, message, *jobs[0].ErrorMessage)
	assert.NotNil(t, jobs[0].StartedAt)
	assert.NotNil(t, jobs[0].CompletedAt)
	return jobs[0]
}

// TestRunScanWithContext_FailedScheduledScanIsRecorded covers #1899: a scan
// without a ScanID whose nmap fails leaves a failed scan job described like
// that of a completed one.
func TestRunScanWithContext_FailedScheduledScanIsRecorded(t *testing.T) {
	database := setupTestDB(t)
	ctx := t.Context()
	config := scheduledTestConfig(t)
	networkID := addScheduledNetwork(t, database)
	config.NetworkID = &networkID
	nmapErr := stderrors.New("nmap exited with status 2")
	installFakeRun(t, nil, nmapErr, nil)

	startedAfter := time.Now().Add(-time.Second)
	result, scanErr := RunScanWithContext(ctx, config, database)

	assert.Nil(t, result)
	require.ErrorIs(t, scanErr, nmapErr, "the caller still gets the scan's error")
	job := requireOneFailedJob(t, database, config.Name,
		"[SCAN_FAILED] scanner execution failed: nmap exited with status 2")
	assert.WithinRange(t, *job.StartedAt, startedAfter, time.Now())
	assert.Equal(t, &networkID, job.NetworkID)
	require.NotNil(t, job.Source)
	assert.Equal(t, db.ScanSourceScheduled, *job.Source)

	scan, err := db.NewScanRepository(database).GetScan(ctx, job.ID)
	require.NoError(t, err)
	assert.Empty(t, job.ScanStats, "a scan without a result has no stats")
	assert.Equal(t, config.Name, scan.Name)
	assert.Equal(t, []string{failureRecordIP}, scan.Targets)
	assert.Equal(t, "22,80", scan.Ports)
	assert.Equal(t, scanTypeConnect, scan.ScanType)
}

// TestRunScanWithContext_InvalidScheduledScanIsRecorded covers a scan that
// fails before nmap starts.
func TestRunScanWithContext_InvalidScheduledScanIsRecorded(t *testing.T) {
	database := setupTestDB(t)
	config := scheduledTestConfig(t)
	config.Ports = "70000"

	_, scanErr := RunScanWithContext(t.Context(), config, database)

	require.ErrorContains(t, scanErr, "invalid configuration")
	job := requireOneFailedJob(t, database, config.Name, scanErr.Error()+": "+stderrors.Unwrap(scanErr).Error())
	assert.Contains(t, *job.ErrorMessage, "70000", "the record says what is invalid")
}

func TestRunScanWithContext_RejectedScheduledScanIsRecorded(t *testing.T) {
	database := setupTestDB(t)
	config := scheduledTestConfig(t)
	config.Targets = []string{"2001:db8::/64"}
	ranMarker := guardNmap(t)
	_, scanErr := RunScanWithContext(t.Context(), config, database)
	require.ErrorContains(t, scanErr, "too large")
	job := requireOneFailedJob(t, database, config.Name, scanErr.Error())
	assert.Contains(t, *job.ErrorMessage, "2001:db8::/64")
	assert.NoFileExists(t, ranMarker)
}

// TestRunScanWithContext_StoppedScheduledScanIsRecorded checks that a run a
// shutdown ended is recorded as an API scan is: failed, with the shutdown as
// the reason instead of the error the run ended with.
func TestRunScanWithContext_StoppedScheduledScanIsRecorded(t *testing.T) {
	database := setupTestDB(t)
	cases := []struct {
		name    string
		run     *nmapexec.Report
		nmapErr error
		cancel  bool
	}{
		{"cancelled while nmap runs", nil, nmap.ErrScanInterrupt, true},
		{"cancelled as nmap finishes", &nmapexec.Report{}, nil, true},
		{"nmap halted", nil, nmapexec.ErrHalted, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			config := scheduledTestConfig(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			stop := cancel
			if !tc.cancel {
				stop = nil
			}
			installFakeRun(t, tc.run, tc.nmapErr, stop)

			_, scanErr := RunScanWithContext(ctx, config, database)

			require.Error(t, scanErr)
			requireOneFailedJob(t, database, config.Name, db.ScanShutdownMessage)
		})
	}
}

// TestRunScanWithContext_ScanCancelledWhileStoringIsRecorded covers a shutdown
// that lands while the scan job for the results is being created.
func TestRunScanWithContext_ScanCancelledWhileStoringIsRecorded(t *testing.T) {
	database := setupTestDB(t)
	config := scheduledTestConfig(t)
	networkID := addScheduledNetwork(t, database)
	config.NetworkID = &networkID
	installFakeRun(t, oneDownHost(), nil, nil)
	lock := lockNetwork(t, database, networkID)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	blocked := lock.onceBlocked(func() {
		cancel()
		lock.release()
	})

	_, scanErr := RunScanWithContext(ctx, config, database)

	require.NoError(t, <-blocked, "the scan was cancelled during the insert")
	require.Error(t, scanErr)
	requireOneFailedJob(t, database, config.Name, db.ScanShutdownMessage)
}

// TestRunScanWithContext_StorageFailureBeforeJobIsRecorded covers a scan whose
// nmap succeeded but whose first storage query, the lookup of the network
// containing the target, fails.
func TestRunScanWithContext_StorageFailureBeforeJobIsRecorded(t *testing.T) {
	database := setupTestDB(t)
	config := scheduledTestConfig(t)
	config.Targets = []string{"not/a-network"}
	installFakeRun(t, oneDownHost(), nil, nil)

	_, scanErr := RunScanWithContext(t.Context(), config, database)

	require.ErrorContains(t, scanErr, "failed to look up containing network")
	requireOneFailedJob(t, database, config.Name, scanErr.Error())
}

// jobIDs is a sqlmock argument that collects the scan job IDs written.
type jobIDs struct{ seen []driver.Value }

func (a *jobIDs) Match(v driver.Value) bool {
	a.seen = append(a.seen, v)
	return true
}

// TestRunScanWithContext_FailureRecordReusesJobID covers a scan job insert that
// fails for the client but may have been committed: the failure is recorded
// under the same ID, so there can be no second row.
func TestRunScanWithContext_FailureRecordReusesJobID(t *testing.T) {
	database, mock, cleanup := newMockScanDB(t)
	defer cleanup()
	mock.ExpectQuery(applicableExclusionsQuery).WillReturnRows(sqlmock.NewRows([]string{"excluded_cidr"}))
	mock.ExpectQuery("SELECT pg_current_snapshot").WillReturnRows(sqlmock.NewRows([]string{"snapshot"}).AddRow("1:1:"))
	ids := &jobIDs{}
	other := sqlmock.AnyArg()
	args := func(status string) []driver.Value {
		return []driver.Value{ids, other, status, other, other, other, other, other, other, other}
	}
	mock.ExpectQuery("INSERT INTO scan_jobs").WithArgs(args(db.ScanJobStatusRunning)...).
		WillReturnError(stderrors.New("connection reset"))
	mock.ExpectExec("INSERT INTO scan_jobs .* ON CONFLICT").WithArgs(args(db.ScanJobStatusFailed)...).
		WillReturnResult(sqlmock.NewResult(0, 1))
	installFakeRun(t, oneDownHost(), nil, nil)
	networkID := uuid.New()
	config := fakeScanConfig(scanTypeConnect, 0)
	config.NetworkID = &networkID

	_, err := RunScanWithContext(t.Context(), config, database)

	require.ErrorContains(t, err, "failed to create scan job")
	require.NoError(t, mock.ExpectationsWereMet())
	require.Len(t, ids.seen, 2)
	assert.Equal(t, ids.seen[0], ids.seen[1])
}

// TestRunScanWithContext_ScheduledScanWithoutTargetsIsRecorded covers a scan
// that fails validation because it has no target.
func TestRunScanWithContext_ScheduledScanWithoutTargetsIsRecorded(t *testing.T) {
	database := setupTestDB(t)
	config := scheduledTestConfig(t)
	config.Targets = nil

	_, scanErr := RunScanWithContext(t.Context(), config, database)

	require.Error(t, scanErr)
	jobs := scanJobsNamed(t, database, config.Name)
	require.Len(t, jobs, 1)
	require.NotNil(t, jobs[0].ErrorMessage)
	assert.Contains(t, *jobs[0].ErrorMessage, "no targets specified")
	var details map[string]any
	require.NoError(t, json.Unmarshal(jobs[0].ExecutionDetails, &details))
	assert.Equal(t, []any{}, details["scan_targets"], "readers expect an array")
}

// TestRunScanWithContext_ExcludedScheduledScanIsNotRecorded covers a scan that
// did not run because every target is excluded.
func TestRunScanWithContext_ExcludedScheduledScanIsNotRecorded(t *testing.T) {
	database := setupTestDB(t)
	config := scheduledTestConfig(t)
	config.Exclusions = []string{failureRecordIP}
	ranMarker := guardNmap(t)

	_, err := RunScanWithContext(t.Context(), config, database)

	require.NoError(t, err)
	assert.NoFileExists(t, ranMarker)
	assert.Empty(t, scanJobsNamed(t, database, config.Name))
}

// TestRunScanWithContext_FailedAPIScanGetsNoSecondRecord covers a scan whose
// row exists before it runs: the caller marks that row failed, so the run
// neither changes it nor adds another.
func TestRunScanWithContext_FailedAPIScanGetsNoSecondRecord(t *testing.T) {
	database := setupTestDB(t)
	ctx := t.Context()
	config := scheduledTestConfig(t)
	startedAt := time.Now()
	job := &db.ScanJob{ID: uuid.New(), Status: db.ScanJobStatusRunning, StartedAt: &startedAt}
	require.NoError(t, db.NewScanJobRepository(database).Create(ctx, job))
	config.ScanID = &job.ID
	installFakeRun(t, nil, stderrors.New("nmap exited with status 2"), nil)

	_, err := RunScanWithContext(ctx, config, database)

	require.Error(t, err)
	assert.Empty(t, scanJobsNamed(t, database, config.Name))
	stored, err := db.NewScanJobRepository(database).GetByID(ctx, job.ID)
	require.NoError(t, err)
	assert.Equal(t, db.ScanJobStatusRunning, stored.Status)
	assert.Nil(t, stored.ErrorMessage)
}

// captureErrorLog sends the default logger's errors to a file until the test
// ends and returns a reader of the last one logged.
func captureErrorLog(t *testing.T) func() map[string]any {
	t.Helper()
	path := filepath.Join(t.TempDir(), "scan.log")
	logger, err := logging.New(logging.Config{Level: logging.LevelError, Format: logging.FormatJSON, Output: path})
	require.NoError(t, err)
	previous := logging.Default()
	logging.SetDefault(logger)
	t.Cleanup(func() { logging.SetDefault(previous) })

	return func() map[string]any {
		logged, err := os.ReadFile(path)
		require.NoError(t, err)
		lines := strings.Split(strings.TrimSpace(string(logged)), "\n")
		var entry map[string]any
		require.NoError(t, json.Unmarshal([]byte(lines[len(lines)-1]), &entry))
		return entry
	}
}

// TestRunScanWithContext_FailureRecordNotWritten checks that the record is one
// statement, so a write that fails leaves no running scan job behind, and that
// the failure is logged and leaves the scan's own error in place.
func TestRunScanWithContext_FailureRecordNotWritten(t *testing.T) {
	database, mock, cleanup := newMockScanDB(t)
	defer cleanup()
	mock.ExpectQuery(applicableExclusionsQuery).WillReturnError(stderrors.New("connection reset"))
	mock.ExpectExec("INSERT INTO scan_jobs").WillReturnError(stderrors.New("write refused"))
	networkID := uuid.New()
	config := fakeScanConfig(scanTypeConnect, 0)
	config.NetworkID = &networkID
	lastError := captureErrorLog(t)

	_, scanErr := RunScanWithContext(t.Context(), config, database)

	require.ErrorContains(t, scanErr, "failed to load network exclusions")
	require.NoError(t, mock.ExpectationsWereMet())
	entry := lastError()
	assert.Equal(t, "Failed to record failed scan", entry["msg"])
	assert.Contains(t, entry["error"], "record failed scan job")
	assert.Contains(t, entry["scan_error"], "failed to load network exclusions: ")
}

// TestRunScanWithContext_FailureRecordTimesOut covers a write that waits on a
// database lock: the scan ends without its record instead of holding its
// queue worker, and with it a shutdown.
func TestRunScanWithContext_FailureRecordTimesOut(t *testing.T) {
	database := setupTestDB(t)
	config := scheduledTestConfig(t)
	networkID := addScheduledNetwork(t, database)
	config.NetworkID = &networkID
	installFakeRun(t, nil, stderrors.New("nmap exited with status 2"), nil)
	lock := lockNetwork(t, database, networkID)
	lastError := captureErrorLog(t)
	blocked := lock.onceBlocked(func() {})
	// Ends the test if the write has no timeout.
	giveUp := time.AfterFunc(time.Minute, lock.release)

	_, scanErr := RunScanWithContext(t.Context(), config, database)

	require.True(t, giveUp.Stop(), "the write gives up while the network is still locked")
	require.NoError(t, <-blocked, "the write waited for the lock")
	// The database gets the cancellation over a connection of its own. The lock is
	// still held, so only that can end the write.
	require.NoError(t, lock.awaitWaiter(false), "the write is no longer pending in the database")
	require.ErrorContains(t, scanErr, "scanner execution failed")
	assert.Equal(t, "Failed to record failed scan", lastError()["msg"])
	lock.release()
	assert.Empty(t, scanJobsNamed(t, database, config.Name), "no running row is left behind")
}

func TestRunScanWithContext_PartialScheduledScanIsRecorded(t *testing.T) {
	database := setupTestDB(t)
	config := scheduledTestConfig(t)
	config.Targets = []string{"192.0.2.1", "2001:db8::1"}
	installFakeNmap(t, `
case " $* " in
  *" -6 "*) `+fakeReport(0)+`;;
  *) `+fakeReport(1)+`;;
esac
`)
	result, scanErr := RunScanWithContext(t.Context(), config, database)

	require.ErrorContains(t, scanErr, "IPv4 finished: 1 hosts. IPv6 failed: nmap scanned no targets")
	require.NotNil(t, result)
	assert.Equal(t, 1, result.Stats.Total)
	job := requireOneFailedJob(t, database, config.Name, scanErr.Error())
	assert.NotEmpty(t, job.ScanStats)
}

func TestImportedPartialScanStoresStatsAndFailure(t *testing.T) {
	database := setupTestDB(t)
	cfg := scheduledTestConfig(t)
	cfg.Targets = []string{"192.0.2.1", "2001:db8::1"}
	installFakeNmap(t, `
case " $* " in
  *" -6 "*) `+fakeReport(0)+`;;
  *) `+fakeReport(1)+`;;
esac
`)
	report, scanErr := RunReport(t.Context(), cfg)
	require.ErrorContains(t, scanErr, "IPv6 failed")
	snapshot, err := db.NewHostRepository(database).ScanSnapshot(t.Context())
	require.NoError(t, err)
	imported, err := PrepareImport(t.Context(), database, cfg, report, snapshot)
	require.NoError(t, err)
	require.ErrorContains(t, imported.Store(t.Context()), "IPv6 failed")
	job := requireOneFailedJob(t, database, cfg.Name, scanErr.Error())
	assert.NotEmpty(t, job.ScanStats)
}
