// Package scanning provides mock-based unit tests for storeScanResults that
// exercise paths requiring a database without needing a live PostgreSQL instance.
// sqlmock simulates the database driver, so these tests run in -short mode.
//
// Primary motivation: the nil-scanID else branch (line 535, scanJob struct
// literal) is unreachable in unit tests because all DB-backed tests call
// setupTestDB which skips under testing.Short().  These mock tests fill that gap.
package scanning

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Ullaakut/nmap/v3"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/metrics"
)

// ---------------------------------------------------------------------------
// Helper
// ---------------------------------------------------------------------------

// newMockScanDB creates a *db.DB backed by a sqlmock driver.
// Returns the wrapped DB, the mock controller, and a cleanup function.
func newMockScanDB(t *testing.T) (*db.DB, sqlmock.Sqlmock, func()) {
	t.Helper()
	sqlDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	wrappedDB := &db.DB{DB: sqlx.NewDb(sqlDB, "sqlmock")}
	cleanup := func() { _ = sqlDB.Close() }
	return wrappedDB, mock, cleanup
}

// ---------------------------------------------------------------------------
// storeScanResults — non-nil scanID path (UPDATE existing job)
// ---------------------------------------------------------------------------

// TestStoreScanResults_WithScanID_Mock_Success exercises the `if scanID != nil`
// branch: an ExecContext UPDATE is issued and storeScanResults returns nil.
func TestStoreScanResults_WithScanID_Mock_Success(t *testing.T) {
	database, mock, cleanup := newMockScanDB(t)
	defer cleanup()

	ctx := context.Background()
	scanID := uuid.New()

	config := &ScanConfig{
		Targets:  []string{"10.0.0.1"},
		Ports:    "80",
		ScanType: "connect",
		ScanID:   &scanID,
	}
	result := &ScanResult{
		StartTime: time.Now(),
		Duration:  1 * time.Second,
		Stats:     HostStats{Up: 0, Down: 0, Total: 0},
		Hosts:     []Host{},
	}

	// UPDATE scan_jobs SET scan_stats = $1 WHERE id = $2
	mock.ExpectExec(`UPDATE scan_jobs`).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))

	err := storeScanResults(ctx, database, config, result, &scanID)
	require.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestStoreScanResults_WithScanID_Mock_UpdateFails verifies that a failed UPDATE
// is non-fatal: storeScanResults logs a warning and still returns nil.
func TestStoreScanResults_WithScanID_Mock_UpdateFails(t *testing.T) {
	database, mock, cleanup := newMockScanDB(t)
	defer cleanup()

	ctx := context.Background()
	scanID := uuid.New()

	config := &ScanConfig{
		Targets:  []string{"10.0.0.1"},
		Ports:    "80",
		ScanType: "connect",
		ScanID:   &scanID,
	}
	result := &ScanResult{
		StartTime: time.Now(),
		Duration:  1 * time.Second,
		Stats:     HostStats{Up: 0, Down: 0, Total: 0},
		Hosts:     []Host{},
	}

	// UPDATE fails — must be non-fatal.
	mock.ExpectExec(`UPDATE scan_jobs`).
		WillReturnError(errors.New("connection reset"))

	err := storeScanResults(ctx, database, config, result, &scanID)
	require.NoError(t, err, "UPDATE failure is non-fatal; storeScanResults must still return nil")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// ---------------------------------------------------------------------------
// storeScanResults — nil scanID path (CREATE new job — covers line 535)
// ---------------------------------------------------------------------------

// TestStoreScanResults_NilScanID_Mock_Success is the primary test covering
// the db.ScanJob struct literal in the else branch.
// With scanID == nil, storeScanResults must:
//  1. Call findContainingNetwork — mock SELECT returns an existing network row.
//  2. Build the db.ScanJob struct literal with network_id set.
//  3. Call jobRepo.Create via NamedQueryContext (converts named params →
//     positional, then calls QueryxContext; no Prepare step).
//  4. Return nil when Hosts is empty.
func TestStoreScanResults_NilScanID_Mock_Success(t *testing.T) {
	database, mock, cleanup := newMockScanDB(t)
	defer cleanup()

	ctx := context.Background()
	networkID := uuid.New()
	now := time.Now()

	config := &ScanConfig{
		Targets:  []string{"10.0.0.1"},
		Ports:    "80",
		ScanType: "connect",
	}
	result := &ScanResult{
		StartTime: now,
		Duration:  1 * time.Second,
		Stats:     HostStats{Up: 0, Down: 0, Total: 0},
		Hosts:     []Host{}, // empty — avoids host-processing DB calls
	}

	// findContainingNetwork: SELECT id FROM networks WHERE $1::inet <<= cidr ...
	// Returns an existing row — network_id will be set on the scan_job.
	mock.ExpectQuery(`SELECT id FROM networks`).
		WithArgs(sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(networkID.String()))

	// jobRepo.Create: NamedQueryContext resolves named params in order:
	// id, network_id, status, started_at (for created_at), started_at,
	// completed_at, scan_stats, execution_details, source → 9 args.
	mock.ExpectQuery(`INSERT INTO scan_jobs`).
		WithArgs(
			sqlmock.AnyArg(), // id
			sqlmock.AnyArg(), // network_id
			sqlmock.AnyArg(), // status
			sqlmock.AnyArg(), // started_at, for created_at
			sqlmock.AnyArg(), // started_at
			sqlmock.AnyArg(), // completed_at
			sqlmock.AnyArg(), // scan_stats
			sqlmock.AnyArg(), // execution_details
			sqlmock.AnyArg(), // source
		).
		WillReturnRows(sqlmock.NewRows([]string{"created_at"}).AddRow(now))

	err := storeScanResults(ctx, database, config, result, nil)
	require.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestStoreScanResults_NilScanID_Mock_NetworkNotFound exercises the path where
// the target is not contained in any registered network.  findContainingNetwork
// returns uuid.Nil (no error), and the scan_job is created with network_id = NULL.
func TestStoreScanResults_NilScanID_Mock_NetworkNotFound(t *testing.T) {
	database, mock, cleanup := newMockScanDB(t)
	defer cleanup()

	ctx := context.Background()
	now := time.Now()

	config := &ScanConfig{
		Targets:  []string{"10.0.0.2"},
		Ports:    "443",
		ScanType: "connect",
	}
	result := &ScanResult{
		StartTime: now,
		Duration:  1 * time.Second,
		Stats:     HostStats{Up: 0, Down: 0, Total: 0},
		Hosts:     []Host{},
	}

	// findContainingNetwork: SELECT returns no rows → uuid.Nil, no error.
	mock.ExpectQuery(`SELECT id FROM networks`).
		WithArgs(sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id"})) // no rows

	// jobRepo.Create: INSERT INTO scan_jobs — network_id arg is NULL.
	mock.ExpectQuery(`INSERT INTO scan_jobs`).
		WithArgs(
			sqlmock.AnyArg(), // id
			sqlmock.AnyArg(), // network_id (nil/NULL)
			sqlmock.AnyArg(), // status
			sqlmock.AnyArg(), // started_at, for created_at
			sqlmock.AnyArg(), // started_at
			sqlmock.AnyArg(), // completed_at
			sqlmock.AnyArg(), // scan_stats
			sqlmock.AnyArg(), // execution_details
			sqlmock.AnyArg(), // source
		).
		WillReturnRows(sqlmock.NewRows([]string{"created_at"}).AddRow(now))

	err := storeScanResults(ctx, database, config, result, nil)
	require.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestStoreScanResults_NilScanID_Mock_NetworkQueryFails exercises the early-exit
// when findContainingNetwork encounters a fatal (non-ErrNoRows) SELECT error.
func TestStoreScanResults_NilScanID_Mock_NetworkQueryFails(t *testing.T) {
	database, mock, cleanup := newMockScanDB(t)
	defer cleanup()

	ctx := context.Background()

	config := &ScanConfig{
		Targets:  []string{"10.0.0.1"},
		Ports:    "80",
		ScanType: "connect",
	}
	result := &ScanResult{
		StartTime: time.Now(),
		Duration:  1 * time.Second,
		Hosts:     []Host{},
	}

	// SELECT returns a connection-level error (not sql.ErrNoRows).
	mock.ExpectQuery(`SELECT id FROM networks`).
		WithArgs(sqlmock.AnyArg()).
		WillReturnError(errors.New("connection refused"))

	err := storeScanResults(ctx, database, config, result, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to look up containing network")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestStoreScanResults_NilScanID_Mock_CreateJobFails covers the error branch
// immediately after the scanJob struct is built at line 535: jobRepo.Create
// returns an error and storeScanResults must propagate it.
func TestStoreScanResults_NilScanID_Mock_CreateJobFails(t *testing.T) {
	database, mock, cleanup := newMockScanDB(t)
	defer cleanup()

	ctx := context.Background()
	networkID := uuid.New()

	config := &ScanConfig{
		Targets:  []string{"10.0.0.1"},
		Ports:    "80",
		ScanType: "connect",
	}
	result := &ScanResult{
		StartTime: time.Now(),
		Duration:  1 * time.Second,
		Stats:     HostStats{Up: 0, Down: 0, Total: 0},
		Hosts:     []Host{},
	}

	// findContainingNetwork succeeds — SELECT returns an existing network row.
	mock.ExpectQuery(`SELECT id FROM networks`).
		WithArgs(sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(networkID.String()))

	// jobRepo.Create fails — e.g. unique constraint on id.
	mock.ExpectQuery(`INSERT INTO scan_jobs`).
		WillReturnError(errors.New("unique constraint violation"))

	err := storeScanResults(ctx, database, config, result, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create scan job")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestStoreScanResults_NilScanID_Mock_NoTargets verifies that storeScanResults
// returns an error when ScanConfig.Targets is empty — no DB calls are made.
func TestStoreScanResults_NilScanID_Mock_NoTargets(t *testing.T) {
	database, _, cleanup := newMockScanDB(t)
	defer cleanup()

	ctx := context.Background()

	config := &ScanConfig{
		Targets:  []string{},
		Ports:    "80",
		ScanType: "connect",
	}
	result := &ScanResult{
		StartTime: time.Now(),
		Hosts:     []Host{},
	}

	err := storeScanResults(ctx, database, config, result, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no targets specified")
}

// ---------------------------------------------------------------------------
// storeHostResults — down hosts (#1262)
// ---------------------------------------------------------------------------

// upsertForScanColumns mirrors the RETURNING clause of HostRepository.UpsertForScan.
var upsertForScanColumns = []string{
	"id", "ip_address", "hostname", "mac_address", "vendor",
	"os_family", "os_name", "os_version", "os_confidence",
	"os_detected_at", "os_method", "os_details",
	"discovery_method", "response_time_ms", "ignore_scanning",
	"first_seen", "last_seen", "status", "device_id",
}

const markDownQuery = `^UPDATE hosts SET status = \$2 WHERE ip_address = \$1 AND status IS DISTINCT FROM \$2 ` +
	`AND retired_at IS NULL$`

// TestStoreHostResults_Mock_DownNewHost verifies that an address nmap reports
// as down, with no host row yet, gets no row: only the status UPDATE runs and
// it matches nothing. sqlmock fails on any INSERT it was not told to expect.
func TestStoreHostResults_Mock_DownNewHost(t *testing.T) {
	database, mock, cleanup := newMockScanDB(t)
	defer cleanup()

	mock.ExpectExec(markDownQuery).
		WithArgs("10.0.0.9", db.HostStatusDown).
		WillReturnResult(sqlmock.NewResult(0, 0))

	stored, err := storeHostResults(context.Background(), database, uuid.New(), time.Now(),
		[]Host{{Address: "10.0.0.9", Status: "down"}})

	require.NoError(t, err)
	assert.Empty(t, stored, "a down host must not be handed to enrichment")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestStoreHostResults_Mock_DownExistingHost verifies that a known host nmap
// reports as down only gets its status updated: no upsert (which would bump
// last_seen) and no port_scans rows, even if nmap listed ports for it.
func TestStoreHostResults_Mock_DownExistingHost(t *testing.T) {
	database, mock, cleanup := newMockScanDB(t)
	defer cleanup()

	mock.ExpectExec(markDownQuery).
		WithArgs("10.0.0.10", db.HostStatusDown).
		WillReturnResult(sqlmock.NewResult(0, 1))

	stored, err := storeHostResults(context.Background(), database, uuid.New(), time.Now(), []Host{{
		Address: "10.0.0.10",
		Status:  "down",
		Ports:   []Port{{Number: 22, Protocol: "tcp", State: "filtered"}},
	}})

	require.NoError(t, err)
	assert.Empty(t, stored)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestProcessHostForScan_Mock_InconclusiveState verifies that hosts nmap
// reports as "unknown" or "skipped" are neither inserted nor marked down. It
// calls processHostForScan directly because storeHostResults only logs a
// per-host error, which would hide an unexpected SQL call; here any SQL makes
// sqlmock return an error.
func TestProcessHostForScan_Mock_InconclusiveState(t *testing.T) {
	for _, state := range []string{"unknown", "skipped"} {
		t.Run(state, func(t *testing.T) {
			database, mock, cleanup := newMockScanDB(t)
			defer cleanup()

			dbHost, portScans, err := processHostForScan(context.Background(), database,
				db.NewHostRepository(database), &Host{
					Address: "10.0.0.14",
					Status:  state,
					Ports:   []Port{{Number: 22, Protocol: "tcp", State: "open"}},
				}, uuid.New())

			require.NoError(t, err)
			assert.Nil(t, dbHost)
			assert.Empty(t, portScans)
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

// TestStoreHostResults_Mock_DownHostUpdateFails verifies that a failed status
// update for one down host is logged and does not stop the other hosts.
func TestStoreHostResults_Mock_DownHostUpdateFails(t *testing.T) {
	database, mock, cleanup := newMockScanDB(t)
	defer cleanup()

	now := time.Now()
	hostID := uuid.New()
	mock.ExpectExec(markDownQuery).
		WillReturnError(errors.New("connection reset"))
	mock.ExpectQuery(`INSERT INTO hosts`).
		WithArgs("10.0.0.12", "up", "").
		WillReturnRows(sqlmock.NewRows(upsertForScanColumns).AddRow(
			hostID, "10.0.0.12", nil, nil, nil,
			nil, nil, nil, nil,
			nil, nil, nil,
			nil, nil, false,
			now, now, "up", nil,
		))
	mock.ExpectExec(`INSERT INTO host_observations`).
		WillReturnResult(sqlmock.NewResult(0, 1))

	stored, err := storeHostResults(context.Background(), database, uuid.New(), time.Now(), []Host{
		{Address: "10.0.0.11", Status: "down"},
		{Address: "10.0.0.12", Status: "up"},
	})

	require.NoError(t, err)
	require.Len(t, stored, 1)
	assert.Equal(t, hostID, stored[0].ID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestStoreHostResults_Mock_UpHost verifies that an up host is still upserted
// and its ports stored as port_scans rows.
func TestStoreHostResults_Mock_UpHost(t *testing.T) {
	database, mock, cleanup := newMockScanDB(t)
	defer cleanup()

	now := time.Now()
	hostID := uuid.New()
	mock.ExpectQuery(`INSERT INTO hosts`).
		WithArgs("10.0.0.13", "up", "web").
		WillReturnRows(sqlmock.NewRows(upsertForScanColumns).AddRow(
			hostID, "10.0.0.13", "web", nil, nil,
			nil, nil, nil, nil,
			nil, nil, nil,
			nil, nil, false,
			now, now, "up", nil,
		))
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM hosts WHERE id = \$1\)`).
		WithArgs(hostID).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectExec(`INSERT INTO port_scans`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	mock.ExpectExec(`INSERT INTO host_observations`).
		WillReturnResult(sqlmock.NewResult(0, 1))

	stored, err := storeHostResults(context.Background(), database, uuid.New(), time.Now(), []Host{{
		Address:  "10.0.0.13",
		Status:   "up",
		Hostname: "web",
		Ports:    []Port{{Number: 22, Protocol: "tcp", State: "open", Service: "ssh"}},
	}})

	require.NoError(t, err)
	require.Len(t, stored, 1)
	assert.Equal(t, hostID, stored[0].ID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// A successful upsert is the authority for the host and device IDs. An
// unanswered target and a failed upsert have no observation in the batch.
func TestStoreHostResults_ObservationSnapshot(t *testing.T) {
	database, mock, cleanup := newMockScanDB(t)
	defer cleanup()

	jobID, hostID, deviceID := uuid.New(), uuid.New(), uuid.New()
	const ip = "192.0.2.10"
	observedAt := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	report := makeNmapHost(ip, nil, nil)
	report.EndTime = nmap.Timestamp(observedAt)
	host := convertNmapHost(&report)
	require.NotNil(t, host)

	now := time.Now()
	mock.ExpectQuery(`INSERT INTO hosts`).WithArgs(ip, db.HostStatusUp, "").
		WillReturnRows(sqlmock.NewRows(upsertForScanColumns).AddRow(
			hostID, ip, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, false,
			now, now, db.HostStatusUp, deviceID,
		))
	mock.ExpectQuery(`INSERT INTO hosts`).WillReturnError(errors.New("upsert failed"))
	expected, err := json.Marshal([]db.ServerScanSighting{{
		HostID: hostID, ObservedIP: ip, DeviceID: &deviceID, ObservedAt: observedAt,
	}})
	require.NoError(t, err)
	mock.ExpectExec(`INSERT INTO host_observations`).WithArgs(jobID, expected).
		WillReturnResult(sqlmock.NewResult(0, 1))

	stored, err := storeHostResults(context.Background(), database, jobID, time.Now(), []Host{
		{Address: "192.0.2.11", Status: db.HostStatusUnknown},
		*host,
		{Address: "192.0.2.12", Status: db.HostStatusUp},
	})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	assert.Equal(t, hostID, stored[0].ID)
	require.NoError(t, mock.ExpectationsWereMet())
}

func observationWriteErrors(t *testing.T) float64 {
	t.Helper()
	families, err := metrics.GetGlobalMetrics().GetRegistry().Gather()
	require.NoError(t, err)
	for _, family := range families {
		if family.GetName() != "scanorama_database_errors_total" {
			continue
		}
		for _, metric := range family.GetMetric() {
			for _, label := range metric.GetLabel() {
				if label.GetName() == "operation" && label.GetValue() == "record_host_observations" {
					return metric.GetCounter().GetValue()
				}
			}
		}
	}
	return 0
}

func TestStoreHostResults_ObservationFailurePreservesStoredHosts(t *testing.T) {
	before := observationWriteErrors(t)
	database, mock, cleanup := newMockScanDB(t)
	defer cleanup()

	hostID, jobID := uuid.New(), uuid.New()
	const ip = "192.0.2.13"
	now := time.Now()
	receivedAt := now.Add(-time.Minute)
	mock.ExpectQuery(`INSERT INTO hosts`).
		WillReturnRows(sqlmock.NewRows(upsertForScanColumns).AddRow(
			hostID, ip, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, false,
			now, now, db.HostStatusUp, nil,
		))
	// No host timestamp was supplied, so use receipt time even if the write was delayed.
	expected, err := json.Marshal([]db.ServerScanSighting{{HostID: hostID, ObservedIP: ip, ObservedAt: receivedAt}})
	require.NoError(t, err)
	mock.ExpectExec(`INSERT INTO host_observations`).WithArgs(jobID, expected).
		WillReturnError(errors.New("history unavailable"))

	stored, err := storeHostResults(context.Background(), database, jobID, receivedAt, []Host{{
		Address: ip, Status: db.HostStatusUp,
	}})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	assert.Equal(t, hostID, stored[0].ID)
	assert.InDelta(t, before+1, observationWriteErrors(t), 0)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestStoreHostResults_SummarizedPortsKeepTimingAndObservation(t *testing.T) {
	for name, failTiming := range map[string]bool{"success": false, "timing unavailable": true} {
		t.Run(name, func(t *testing.T) {
			database, mock, cleanup := newMockScanDB(t)
			defer cleanup()

			hostID, jobID := uuid.New(), uuid.New()
			report := parsePnHost(t, pnXMLClosedExtraports)
			end := time.Now().UTC()
			report.StartTime = nmap.Timestamp(end.Add(-12 * time.Second))
			report.EndTime = nmap.Timestamp(end)
			host := convertNmapHost(report)
			require.NotNil(t, host)
			require.Empty(t, host.Ports)
			mock.ExpectQuery(`INSERT INTO hosts`).
				WillReturnRows(sqlmock.NewRows(upsertForScanColumns).AddRow(
					hostID, host.Address, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, false,
					end, end, db.HostStatusUp, nil,
				))
			write := mock.ExpectExec(`INSERT INTO host_scan_timings`).WithArgs(jobID, hostID, 12000, 51)
			if failTiming {
				write.WillReturnError(errors.New("timing unavailable"))
			} else {
				write.WillReturnResult(sqlmock.NewResult(0, 1))
			}
			expected, err := json.Marshal([]db.ServerScanSighting{{
				HostID: hostID, ObservedIP: host.Address, ObservedAt: end,
			}})
			require.NoError(t, err)
			mock.ExpectExec(`INSERT INTO host_observations`).WithArgs(jobID, expected).
				WillReturnResult(sqlmock.NewResult(0, 1))
			stored, err := storeHostResults(context.Background(), database, jobID, end.Add(time.Minute), []Host{*host})
			require.NoError(t, err)
			require.Len(t, stored, 1)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
