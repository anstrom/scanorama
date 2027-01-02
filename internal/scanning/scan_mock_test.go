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
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Ullaakut/nmap/v4"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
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

// TestStoreScanResults_WithScanID_Mock_UpdateFails verifies that a failed
// stats update surfaces as a storage error.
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

	mock.ExpectExec(`UPDATE scan_jobs`).
		WillReturnError(errors.New("connection reset"))

	err := storeScanResults(ctx, database, config, result, &scanID)
	require.ErrorContains(t, err, "failed to update scan job stats")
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
	// completed_at, scan_stats, execution_details, source, started_by → 10 args.
	mock.ExpectQuery(`INSERT INTO scan_jobs`).
		WithArgs(
			sqlmock.AnyArg(), // id
			sqlmock.AnyArg(), // network_id
			db.ScanJobStatusRunning,
			sqlmock.AnyArg(), // started_at, for created_at
			sqlmock.AnyArg(), // started_at
			sqlmock.AnyArg(), // completed_at
			sqlmock.AnyArg(), // scan_stats
			sqlmock.AnyArg(), // execution_details
			sqlmock.AnyArg(), // source
			nil,              // started_by
		).
		WillReturnRows(sqlmock.NewRows([]string{"created_at"}).AddRow(now))
	mock.ExpectQuery(`SELECT count\(\*\) FROM completed`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))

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
			db.ScanJobStatusRunning,
			sqlmock.AnyArg(), // started_at, for created_at
			sqlmock.AnyArg(), // started_at
			sqlmock.AnyArg(), // completed_at
			sqlmock.AnyArg(), // scan_stats
			sqlmock.AnyArg(), // execution_details
			sqlmock.AnyArg(), // source
			nil,              // started_by
		).
		WillReturnRows(sqlmock.NewRows([]string{"created_at"}).AddRow(now))
	mock.ExpectQuery(`SELECT count\(\*\) FROM completed`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))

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
	"first_seen", "last_seen", "status", "hostname_source",
}

const markDownQuery = `^UPDATE hosts SET status = \$2 ` +
	`WHERE ip_address = \$1 AND NOT ip_vacated AND status IS DISTINCT FROM \$2 ` +
	`AND id = \(SELECT sighting.owner FROM scan_write_owner`

// TestStoreHostResults_Mock_DownNewHost verifies that an address nmap reports
// as down, with no host row yet, gets no row: only the status UPDATE runs and
// it matches nothing. sqlmock fails on any INSERT it was not told to expect.
func TestStoreHostResults_Mock_DownNewHost(t *testing.T) {
	database, mock, cleanup := newMockScanDB(t)
	defer cleanup()

	mock.ExpectExec(markDownQuery).
		WithArgs("10.0.0.9", db.HostStatusDown, "", uuid.Nil, false, nil).
		WillReturnResult(sqlmock.NewResult(0, 0))

	stored, _, err := storeHostResults(context.Background(), database, uuid.New(),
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
		WithArgs("10.0.0.10", db.HostStatusDown, "", uuid.Nil, false, nil).
		WillReturnResult(sqlmock.NewResult(0, 1))

	stored, _, err := storeHostResults(context.Background(), database, uuid.New(), []Host{{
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
// calls processHostForScan directly to verify its nil return values.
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
// update for one down host is surfaced and does not stop the other hosts.
func TestStoreHostResults_Mock_DownHostUpdateFails(t *testing.T) {
	database, mock, cleanup := newMockScanDB(t)
	defer cleanup()

	now := time.Now()
	hostID := uuid.New()
	mock.ExpectExec(markDownQuery).
		WillReturnError(errors.New("connection reset"))
	mock.ExpectQuery(`INSERT INTO hosts`).
		WithArgs("10.0.0.12", "up", "", nil, "", nil, "", uuid.Nil, false, nil, nil, db.MACSourceARP).
		WillReturnRows(sqlmock.NewRows(upsertForScanColumns).AddRow(
			hostID, "10.0.0.12", nil, nil, nil,
			nil, nil, nil, nil,
			nil, nil, nil,
			nil, nil, false,
			now, now, "up", nil,
		))
	expectOwner(mock, hostID)
	mock.ExpectCommit()

	stored, _, err := storeHostResults(context.Background(), database, uuid.New(), []Host{
		{Address: "10.0.0.11", Status: "down"},
		{Address: "10.0.0.12", Status: "up"},
	})

	require.ErrorContains(t, err, "failed to mark host 10.0.0.11 down")
	require.Len(t, stored, 1)
	assert.Equal(t, hostID, stored[0].ID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestStoreHostResults_SummarizesFailedHosts(t *testing.T) {
	database, mock, cleanup := newMockScanDB(t)
	defer cleanup()

	const firstIP = "10.0.0.21"
	hosts := []Host{
		{Address: firstIP, Status: db.HostStatusDown},
		{Address: "10.0.0.22", Status: db.HostStatusDown},
		{Address: "10.0.0.23", Status: db.HostStatusDown},
	}
	writeErr := errors.New("connection reset")
	for _, host := range hosts {
		mock.ExpectExec(markDownQuery).WithArgs(host.Address, db.HostStatusDown, "", uuid.Nil, false, nil).
			WillReturnError(writeErr)
	}

	_, _, err := storeHostResults(t.Context(), database, uuid.New(), hosts)

	require.ErrorIs(t, err, writeErr)
	assert.ErrorContains(t, err, "3 hosts had result storage failures")
	assert.ErrorContains(t, err, firstIP)
	assert.NotContains(t, err.Error(), hosts[1].Address)
	assert.NotContains(t, err.Error(), hosts[2].Address)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestStoreHostResults_StopsOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	matcher := sqlmock.QueryMatcherFunc(func(expected, actual string) error {
		if err := sqlmock.QueryMatcherRegexp.Match(expected, actual); err != nil {
			return err
		}
		cancel() // Storage is cancelled during the first host's write.
		return nil
	})
	sqlDB, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(matcher))
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	database := &db.DB{DB: sqlx.NewDb(sqlDB, "sqlmock")}

	const firstIP, nextIP = "10.0.0.24", "10.0.0.25"
	mock.ExpectExec(markDownQuery).WithArgs(firstIP, db.HostStatusDown, "", uuid.Nil, false, nil).
		WillReturnResult(sqlmock.NewResult(0, 1))

	_, _, err = storeHostResults(ctx, database, uuid.New(), []Host{
		{Address: firstIP, Status: db.HostStatusDown},
		{Address: nextIP, Status: db.HostStatusDown},
	})

	require.ErrorIs(t, err, context.Canceled)
	assert.ErrorContains(t, err, "host result storage interrupted")
	assert.NotContains(t, err.Error(), nextIP)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestStoreHostResults_Mock_HeldHost verifies that an up host held by a MAC
// conflict is dropped without an error: no port rows and nothing to enrich.
func TestStoreHostResults_Mock_HeldHost(t *testing.T) {
	database, mock, cleanup := newMockScanDB(t)
	defer cleanup()

	mock.ExpectQuery(`INSERT INTO hosts`).
		WithArgs("10.0.0.14", "up", "", nil, "", nil, "", uuid.Nil, false, nil, nil, db.MACSourceARP).
		WillReturnRows(sqlmock.NewRows(upsertForScanColumns))

	stored, observations, err := storeHostResults(context.Background(), database, uuid.New(), []Host{{
		Address: "10.0.0.14",
		Status:  "up",
		Ports:   []Port{{Number: 22, Protocol: "tcp", State: "open"}},
	}})

	require.NoError(t, err)
	assert.Empty(t, stored)
	assert.Empty(t, observations)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// expectOwner expects the check that the results are the host's, in the transaction
// that stores its ports.
func expectOwner(mock sqlmock.Sqlmock, hostID uuid.UUID) {
	mock.ExpectBegin()
	mock.ExpectQuery(`FROM evidence_owner`).
		WillReturnRows(sqlmock.NewRows([]string{"owner", "origin"}).AddRow(hostID, nil))
}

// TestStoreHostResults_Mock_UpHost verifies that an up host is still upserted
// and its ports stored as port_scans rows.
func TestStoreHostResults_Mock_UpHost(t *testing.T) {
	database, mock, cleanup := newMockScanDB(t)
	defer cleanup()

	now := time.Now()
	hostID := uuid.New()
	mock.ExpectQuery(`INSERT INTO hosts`).
		WithArgs("10.0.0.13", "up", "web", nil, "ptr", nil, "", uuid.Nil, false, nil, nil, db.MACSourceARP).
		WillReturnRows(sqlmock.NewRows(upsertForScanColumns).AddRow(
			hostID, "10.0.0.13", "web", nil, nil,
			nil, nil, nil, nil,
			nil, nil, nil,
			nil, nil, false,
			now, now, "up", nil,
		))
	expectOwner(mock, hostID)
	mock.ExpectPrepare(`INSERT INTO port_scans`).ExpectExec().
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	stored, _, err := storeHostResults(context.Background(), database, uuid.New(), []Host{{
		Address:  "10.0.0.13",
		Status:   "up",
		Hostname: "web", hostnameFromPTR: true,
		Ports: []Port{{Number: 22, Protocol: "tcp", State: "open", Service: "ssh"}},
	}})

	require.NoError(t, err)
	require.Len(t, stored, 1)
	assert.Equal(t, hostID, stored[0].ID)
	assert.NoError(t, mock.ExpectationsWereMet())
}
func TestStoreHostResults_SummarizedPortsKeepTiming(t *testing.T) {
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
			expectOwner(mock, hostID)
			mock.ExpectCommit()
			write := mock.ExpectExec(`INSERT INTO host_scan_timings`).WithArgs(jobID, hostID, 12000, 51)
			if failTiming {
				write.WillReturnError(errors.New("timing unavailable"))
			} else {
				write.WillReturnResult(sqlmock.NewResult(0, 1))
			}
			stored, _, err := storeHostResults(context.Background(), database, jobID, []Host{*host})
			require.NoError(t, err)
			require.Len(t, stored, 1)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
