package scheduler

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/logging"
	"github.com/anstrom/scanorama/internal/scanning"
	"github.com/anstrom/scanorama/internal/services"
)

// captureLogs configures logging as a server does, with a JSON log file at
// level, and returns a function that reads the messages written to it. The
// test fails if anything reaches stderr or the standard log package instead.
func captureLogs(t *testing.T, level logging.LogLevel) func() []map[string]any {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "server.log")
	stderr, err := os.Create(filepath.Join(dir, "stderr"))
	require.NoError(t, err)
	var plain bytes.Buffer

	logger, err := logging.New(logging.Config{Level: level, Format: logging.FormatJSON, Output: path})
	require.NoError(t, err)

	origLogger, origSlog, origStderr := logging.Default(), slog.Default(), os.Stderr
	origWriter, origFlags := log.Writer(), log.Flags()
	os.Stderr = stderr
	log.SetOutput(&plain)
	logging.SetServerDefault(logger)
	t.Cleanup(func() {
		logging.SetDefault(origLogger)
		slog.SetDefault(origSlog)
		log.SetOutput(origWriter)
		log.SetFlags(origFlags)
		os.Stderr = origStderr

		assert.Empty(t, plain.String(), "written with the standard log package")
		written, err := os.ReadFile(stderr.Name())
		assert.NoError(t, err)
		assert.Empty(t, string(written), "written to stderr")
		assert.NoError(t, stderr.Close())
	})

	return func() []map[string]any {
		t.Helper()
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		var entries []map[string]any
		lines := bufio.NewScanner(bytes.NewReader(data))
		for lines.Scan() {
			var entry map[string]any
			require.NoError(t, json.Unmarshal(lines.Bytes(), &entry), lines.Text())
			entries = append(entries, entry)
		}
		require.NoError(t, lines.Err())
		return entries
	}
}

// findLog returns the message msg, which must have been logged exactly once.
func findLog(t *testing.T, entries []map[string]any, msg string) map[string]any {
	t.Helper()
	var found []map[string]any
	for _, entry := range entries {
		if entry["msg"] == msg {
			found = append(found, entry)
		}
	}
	require.Len(t, found, 1, "%q in %v", msg, entries)
	return found[0]
}

func levelMessages(entries []map[string]any) []string {
	messages := make([]string, 0, len(entries))
	for _, entry := range entries {
		messages = append(messages, fmt.Sprintf("%s %s", entry["level"], entry["msg"]))
	}
	return messages
}

func batchResult(result *services.BatchResult, err error) *mockSmartScanBatcher {
	return &mockSmartScanBatcher{
		queueBatchFn: func(context.Context, services.BatchFilter) (*services.BatchResult, error) {
			return result, err
		},
	}
}

// Scheduler messages go to the configured output only, once each, and
// logging.level applies to them (#2011).
func TestSchedulerLogs_FollowConfiguredOutputAndLevel(t *testing.T) {
	const (
		debugMsg = "DEBUG Queued host scan completed"
		infoMsg  = "INFO Smart scan job finished"
		warnMsg  = "WARN Scheduled job is already running, skipping this run"
		errorMsg = "ERROR Smart scan job failed"
	)
	tests := []struct {
		level logging.LogLevel
		want  []string
	}{
		{logging.LevelDebug, []string{debugMsg, infoMsg, warnMsg, errorMsg}},
		{logging.LevelInfo, []string{infoMsg, warnMsg, errorMsg}},
		{logging.LevelWarn, []string{warnMsg, errorMsg}},
		{logging.LevelError, []string{errorMsg}},
	}
	for _, tt := range tests {
		t.Run(string(tt.level), func(t *testing.T) {
			logs := captureLogs(t, tt.level)
			s, jobID := schedulerWithJob(t, true)

			s.scanRunner = func(context.Context, *scanning.ScanConfig, *db.DB) (*scanning.ScanResult, error) {
				return &scanning.ScanResult{}, nil
			}
			job := s.newScheduledScanJob(sampleScanProfile("p"), hostWithIP("192.0.2.1"),
				&ScanJobConfig{Name: "nightly"}, make(chan error, 1))
			require.NoError(t, job.Execute(context.Background()))

			s.smartScan = batchResult(&services.BatchResult{Queued: 3, Skipped: 1}, nil)
			s.executeSmartScanJob(jobID, SmartScanJobConfig{})

			s.jobs[jobID].Running = true
			s.executeScanJob(jobID, &ScanJobConfig{})
			s.jobs[jobID].Running = false

			s.smartScan = batchResult(nil, errors.New("queue unavailable"))
			s.executeSmartScanJob(jobID, SmartScanJobConfig{})

			entries := logs()
			assert.Equal(t, tt.want, levelMessages(entries))

			failed := findLog(t, entries, "Smart scan job failed")
			assert.Equal(t, jobID.String(), failed["schedule_id"])
			assert.Equal(t, "queue unavailable", failed["error"])
			if tt.level == logging.LevelInfo {
				finished := findLog(t, entries, "Smart scan job finished")
				assert.EqualValues(t, 3, finished["queued"])
				assert.EqualValues(t, 1, finished["skipped"])
			}
		})
	}
}

// The queue reports a failed host scan itself, so the scheduler does not
// report it again, and reports the failed run once.
func TestSchedulerLogs_FailedRunReportedOnce(t *testing.T) {
	logs := captureLogs(t, logging.LevelWarn)
	mgr, profileMock := newMockProfileManager(t)
	database, mock := newMockDB(t)
	host, now := hostWithIP("192.0.2.5"), time.Now()
	mock.ExpectQuery("SELECT (.+) FROM hosts").WillReturnRows(sqlmock.NewRows([]string{
		"id", "ip_address", "hostname", "mac_address", "vendor",
		"os_family", "os_name", "os_version", "os_confidence",
		"os_detected_at", "os_method", "os_details", "discovery_method",
		"response_time_ms", "discovery_count", "ignore_scanning",
		"first_seen", "last_seen", "status",
	}).AddRow(host.ID, "192.0.2.5", nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, 1, false,
		now, now, db.HostStatusUp))
	expectOSProjection(mock)
	mock.ExpectQuery(applicableExclusionsQuery).WillReturnRows(sqlmock.NewRows([]string{"excluded_cidr"}))
	expectHoldsAddress(mock, host, true)
	expectScanProfile(profileMock, "web")
	expectHoldsAddress(mock, host, true) // again when the scan starts
	expectRunRecorded(mock, db.ScheduledRunFailed).WillReturnResult(sqlmock.NewResult(0, 1))

	queue := scanning.NewScanQueue(1, 4)
	queue.Start(context.Background())
	t.Cleanup(queue.Stop)
	s, jobID := schedulerWithJob(t, true)
	s.db, s.profiles, s.scanQueue = database, mgr, queue
	s.scanRunner = func(context.Context, *scanning.ScanConfig, *db.DB) (*scanning.ScanResult, error) {
		return nil, errors.New("scan broke")
	}

	s.executeScanJob(jobID, &ScanJobConfig{ProfileID: "web"})
	queue.Stop() // waits until the queue has logged the scan's outcome
	require.NoError(t, mock.ExpectationsWereMet())

	entries := logs()
	assert.ElementsMatch(t, []string{"ERROR Job failed", "ERROR Scan job failed"}, levelMessages(entries))
	failed := findLog(t, entries, "Scan job failed")
	assert.Equal(t, "test-job", failed["schedule"])
	assert.EqualValues(t, 1, failed["failed"])
}

// The API server logs the start and stop itself.
func TestSchedulerLogs_StartAndStopLeftToServer(t *testing.T) {
	logs := captureLogs(t, logging.LevelDebug)
	database, mock := newMockDB(t)
	mock.ExpectQuery("SELECT").WillReturnRows(sqlmock.NewRows([]string{"id"}))

	s := NewScheduler(database, nil, nil)
	require.NoError(t, s.Start())
	s.Stop()

	entries := logs()
	assert.Equal(t, []string{"INFO Loaded scheduled jobs"}, levelMessages(entries))
	assert.EqualValues(t, 0, entries[0]["count"])
}

func TestSchedulerLogs_MissingProfileReportedOnce(t *testing.T) {
	logs := captureLogs(t, logging.LevelDebug)
	mgr, mock := newMockProfileManager(t)
	mock.ExpectQuery("SELECT").WillReturnError(errors.New("lookup broke"))

	profile, err := NewScheduler(nil, nil, mgr).hostProfile(context.Background(), hostWithIP("192.0.2.1"), "auto")
	require.NoError(t, err)
	assert.Nil(t, profile)

	entries := logs()
	assert.Equal(t, []string{"WARN No profile available for host, skipping"}, levelMessages(entries))
	assert.Equal(t, "192.0.2.1", entries[0]["host"])
}

func TestLogFailure_CanceledIsInfo(t *testing.T) {
	logs := captureLogs(t, logging.LevelInfo)

	logFailure(slog.LevelError, "stopped", fmt.Errorf("wait: %w", context.Canceled))
	logFailure(slog.LevelError, "timed out", context.DeadlineExceeded)

	assert.Equal(t, []string{"INFO stopped", "ERROR timed out"}, levelMessages(logs()))
}

func TestNetworkLookupLevel(t *testing.T) {
	assert.Equal(t, slog.LevelWarn, networkLookupLevel(fmt.Errorf("lookup: %w", sql.ErrNoRows)))
	assert.Equal(t, slog.LevelError, networkLookupLevel(errors.New("connection refused")))
}

// Errors are logged as their message: the driver's error kept in Cause, which
// the message leaves out, stays out of the structured fields too. A panic
// value is written as text, not as its fields in JSON.
func TestSchedulerLogs_KeepProtectedDetailsOut(t *testing.T) {
	logs := captureLogs(t, logging.LevelDebug)

	dbErr := apierrors.NewDatabaseError(apierrors.CodeDatabaseQuery, "Database operation failed")
	dbErr.Cause = errors.New("password=hunter2")
	logFailure(slog.LevelError, "failure", fmt.Errorf("get hosts: %w", dbErr))
	logFailure(slog.LevelError, "bare failure", dbErr)
	logPanicked("panicked", dbErr, logScheduleID, uuid.Nil)

	entries := logs()
	require.Len(t, entries, 3)
	for _, entry := range entries {
		assert.NotContains(t, fmt.Sprint(entry), "hunter2")
	}
	assert.Equal(t, dbErr.Error(), entries[1]["error"])
	assert.Equal(t, dbErr.Error(), entries[2]["panic"])
	assert.Equal(t, "ERROR", entries[2]["level"])
}
