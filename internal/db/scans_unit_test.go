package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

// ── updateScanJob (direct) ────────────────────────────────────────────────────

func TestUpdateScanJob_Unit(t *testing.T) {
	ctx := context.Background()
	id := uuid.New()

	t.Run("no fields — no-op returns nil", func(t *testing.T) {
		db, mock := newMockDB(t)
		// No SQL should fire.
		err := updateScanJob(ctx, db.DB, id, UpdateScanInput{})
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("status only", func(t *testing.T) {
		db, mock := newMockDB(t)
		status := "completed"
		mock.ExpectExec(`UPDATE scan_jobs`).
			WillReturnResult(sqlmock.NewResult(0, 1))

		err := updateScanJob(ctx, db.DB, id, UpdateScanInput{Status: &status})
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("profile_id only", func(t *testing.T) {
		db, mock := newMockDB(t)
		profile := "linux-server"
		mock.ExpectExec(`UPDATE scan_jobs`).
			WillReturnResult(sqlmock.NewResult(0, 1))

		err := updateScanJob(ctx, db.DB, id, UpdateScanInput{ProfileID: &profile})
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("status and profile_id together", func(t *testing.T) {
		db, mock := newMockDB(t)
		status := "failed"
		profile := "windows-server"
		mock.ExpectExec(`UPDATE scan_jobs`).
			WillReturnResult(sqlmock.NewResult(0, 1))

		err := updateScanJob(ctx, db.DB, id, UpdateScanInput{
			Status: &status, ProfileID: &profile,
		})
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("db error is wrapped", func(t *testing.T) {
		db, mock := newMockDB(t)
		status := "completed"
		mock.ExpectExec(`UPDATE scan_jobs`).
			WillReturnError(fmt.Errorf("connection lost"))

		err := updateScanJob(ctx, db.DB, id, UpdateScanInput{Status: &status})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "update scan job")
	})
}

// ── GetScanResults ────────────────────────────────────────────────────────────

var scanResultColumns = []string{
	"id", "job_id", "host_id", "host_ip",
	"port", "protocol", "state", "service_name",
	"scanned_at", "os_name", "os_family", "os_version", "os_confidence",
	"scan_duration_ms",
}

func TestGetScanResults_Unit(t *testing.T) {
	ctx := context.Background()
	scanID := uuid.New()
	now := time.Now().UTC()

	t.Run("count query error propagates", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT COUNT`).
			WillReturnError(fmt.Errorf("count failed"))

		_, _, err := NewScanRepository(db).GetScanResults(ctx, scanID, 0, 10, "")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "get scan results count")
	})

	t.Run("list query error propagates", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT COUNT`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
		mock.ExpectQuery(`SELECT`).
			WillReturnError(fmt.Errorf("query failed"))

		_, _, err := NewScanRepository(db).GetScanResults(ctx, scanID, 0, 10, "")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "query scan results")
	})

	t.Run("empty result returns zero total and nil slice", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT COUNT`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectQuery(`SELECT`).
			WillReturnRows(sqlmock.NewRows(scanResultColumns))

		results, total, err := NewScanRepository(db).GetScanResults(ctx, scanID, 0, 10, "")
		require.NoError(t, err)
		assert.Equal(t, int64(0), total)
		assert.Empty(t, results)
	})

	t.Run("returns rows correctly — service_name nil becomes empty string", func(t *testing.T) {
		db, mock := newMockDB(t)
		resultID := uuid.New()
		hostID := uuid.New()

		mock.ExpectQuery(`SELECT COUNT`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
		mock.ExpectQuery(`SELECT`).WillReturnRows(
			sqlmock.NewRows(scanResultColumns).AddRow(
				resultID, scanID, hostID, "10.0.0.1",
				80, "tcp", "open", nil,
				now, "Linux", "linux", "5.15", 90, nil,
			))
		expectNoOSObservations(mock)

		results, total, err := NewScanRepository(db).GetScanResults(ctx, scanID, 0, 10, "")
		require.NoError(t, err)
		assert.Equal(t, int64(1), total)
		require.Len(t, results, 1)
		assert.Equal(t, resultID, results[0].ID)
		assert.Equal(t, scanID, results[0].ScanID)
		assert.Equal(t, "10.0.0.1", results[0].HostIP)
		assert.Equal(t, 80, results[0].Port)
		assert.Equal(t, "tcp", results[0].Protocol)
		assert.Equal(t, "open", results[0].State)
		assert.Equal(t, "", results[0].Service) // nil → ""
		assert.Equal(t, "Linux", results[0].OSName)
		assert.Equal(t, 90, *results[0].OSConfidence)
	})

	t.Run("returns rows correctly — service_name populated", func(t *testing.T) {
		db, mock := newMockDB(t)
		svc := "http"
		mock.ExpectQuery(`SELECT COUNT`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
		mock.ExpectQuery(`SELECT`).WillReturnRows(
			sqlmock.NewRows(scanResultColumns).AddRow(
				uuid.New(), scanID, uuid.New(), "192.168.1.1",
				443, "tcp", "open", &svc,
				now, "", "", "", nil, nil,
			))
		expectNoOSObservations(mock)

		results, _, err := NewScanRepository(db).GetScanResults(ctx, scanID, 0, 10, "")
		require.NoError(t, err)
		require.Len(t, results, 1)
		assert.Equal(t, "http", results[0].Service)
		assert.Nil(t, results[0].OSConfidence)
	})

	t.Run("orders by unique tiebreakers so pages do not overlap", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT COUNT`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectQuery(regexp.QuoteMeta(
			"ORDER BY ps.scanned_at DESC, ps.port ASC, h.ip_address ASC, ps.protocol ASC, ps.id ASC",
		)).WithArgs(scanID, "", 10, 20).WillReturnRows(sqlmock.NewRows(scanResultColumns))

		_, _, err := NewScanRepository(db).GetScanResults(ctx, scanID, 20, 10, "")
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

// ── GetScanSummary ────────────────────────────────────────────────────────────

func TestGetScanSummary_Unit(t *testing.T) {
	ctx := context.Background()
	scanID := uuid.New()

	t.Run("unknown scan returns zero-value summary without error", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT`).
			WillReturnError(sql.ErrNoRows)

		summary, err := NewScanRepository(db).GetScanSummary(ctx, scanID)
		require.NoError(t, err)
		require.NotNil(t, summary)
		assert.Equal(t, scanID, summary.ScanID)
		assert.Equal(t, 0, summary.TotalHosts)
		assert.Equal(t, 0, summary.OpenPorts)
		assert.Equal(t, int64(0), summary.Duration)
	})

	t.Run("db error propagates", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT`).
			WillReturnError(fmt.Errorf("connection reset"))

		_, err := NewScanRepository(db).GetScanSummary(ctx, scanID)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "get scan summary")
	})

	t.Run("returns aggregated stats — unfinished scan has zero duration", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT`).WillReturnRows(
			sqlmock.NewRows([]string{
				"total_hosts", "total_ports", "open_ports", "closed_ports", "filtered_ports", "duration_ms",
			}).AddRow(3, 15, 5, 7, 3, nil))

		summary, err := NewScanRepository(db).GetScanSummary(ctx, scanID)
		require.NoError(t, err)
		assert.Equal(t, 3, summary.TotalHosts)
		assert.Equal(t, 15, summary.TotalPorts)
		assert.Equal(t, 5, summary.OpenPorts)
		assert.Equal(t, 7, summary.ClosedPorts)
		assert.Equal(t, 3, summary.FilteredPorts)
		assert.Equal(t, int64(0), summary.Duration)
	})

	t.Run("returns aggregated stats — duration in milliseconds", func(t *testing.T) {
		db, mock := newMockDB(t)
		dur := int64(57)
		mock.ExpectQuery(`(?s)ROUND\(EXTRACT\(EPOCH FROM \(sj.completed_at - sj.started_at\)\) \* 1000\).*` +
			`FROM scan_jobs sj\s+LEFT JOIN port_scans ps ON ps.job_id = sj.id\s+WHERE sj.id = \$1`).
			WithArgs(scanID).
			WillReturnRows(
				sqlmock.NewRows([]string{
					"total_hosts", "total_ports", "open_ports", "closed_ports", "filtered_ports", "duration_ms",
				}).AddRow(1, 4, 2, 2, 0, &dur))

		summary, err := NewScanRepository(db).GetScanSummary(ctx, scanID)
		require.NoError(t, err)
		assert.Equal(t, int64(57), summary.Duration)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

// ── helpers ───────────────────────────────────────────────────────────────────

// scanColumns are the columns returned by the ListScans / processScanRow query.
var scanColumns = []string{
	"id", "name", "description", "network_cidr", "scan_type", "ports",
	"profile_id", "status", "created_at", "started_at", "completed_at",
	"error_message", "execution_details", "source", "network_id", "hosts_up", "open_ports",
	"nmap_version", "skipped_targets", "skipped_target_count",
}

// getScanColumns are the columns returned by GetScan: scanColumns, then
// OS detection and the stored stage key.
var getScanColumns = append(slices.Clone(scanColumns),
	"os_detection", "smart_stage", "stage_address", "address_period", "stage_variant")

// driverValues converts []interface{} to []driver.Value so it can be spread
// into sqlmock's AddRow(...driver.Value) variadic parameter.
func driverValues(vals []interface{}) []driver.Value {
	out := make([]driver.Value, len(vals))
	for i, v := range vals {
		out[i] = v
	}
	return out
}

func scanRow(id uuid.UUID, name, cidr, scanType, ports, status string, now time.Time) []driver.Value {
	return driverValues([]interface{}{
		id,
		name,
		sql.NullString{Valid: false},
		cidr,
		scanType,
		ports,
		nil, // profile_id
		status,
		now,
		nil, // started_at
		nil, // completed_at
		nil, // error_message
		nil, // execution_details
		nil, // source
		nil, // network_id
		nil, // hosts_up
		0,   // open_ports
		nil, // nmap_version
		nil, // skipped_targets
		nil, // skipped_target_count
	})
}

// ── buildScanResponse ─────────────────────────────────────────────────────────

func TestBuildScanResponse(t *testing.T) {
	now := time.Now().UTC()
	id := uuid.New()
	profile := "linux-server"

	t.Run("all fields set", func(t *testing.T) {
		scan := buildScanResponse(id, "My Scan", "a description",
			[]string{"10.0.0.0/8"}, "connect", "22,80", &profile, now)

		assert.Equal(t, id, scan.ID)
		assert.Equal(t, "My Scan", scan.Name)
		assert.Equal(t, "a description", scan.Description)
		assert.Equal(t, []string{"10.0.0.0/8"}, scan.Targets)
		assert.Equal(t, "connect", scan.ScanType)
		assert.Equal(t, "22,80", scan.Ports)
		assert.Equal(t, "pending", scan.Status)
		assert.Equal(t, now, scan.CreatedAt)
		assert.Equal(t, now, scan.UpdatedAt)
		require.NotNil(t, scan.ProfileID)
		assert.Equal(t, "linux-server", *scan.ProfileID)
	})

	t.Run("nil profile leaves ProfileID nil", func(t *testing.T) {
		scan := buildScanResponse(id, "No Profile", "", []string{"192.168.1.0/24"},
			"syn", "", nil, now)
		assert.Nil(t, scan.ProfileID)
	})

	t.Run("empty ports leaves PortsScanned nil", func(t *testing.T) {
		scan := buildScanResponse(id, "Scan", "", []string{"1.2.3.4/32"},
			"connect", "", nil, now)
		// buildScanResponse does not set PortsScanned; that is done by GetScan.
		assert.Nil(t, scan.PortsScanned)
	})
}

// ── getScanCount ──────────────────────────────────────────────────────────────

func TestGetScanCount(t *testing.T) {
	t.Run("returns count on success", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT COUNT`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(42))

		count, err := NewScanRepository(db).getScanCount(context.Background(), "", nil)
		require.NoError(t, err)
		assert.Equal(t, int64(42), count)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("propagates db error", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT COUNT`).WillReturnError(fmt.Errorf("db unavailable"))

		_, err := NewScanRepository(db).getScanCount(context.Background(), "", nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "get scan count")
	})

	t.Run("where clause is appended", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT COUNT.*WHERE sj\.status`).
			WithArgs("running").
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(3))

		count, err := NewScanRepository(db).getScanCount(
			context.Background(), "WHERE sj.status = $1", []interface{}{"running"})
		require.NoError(t, err)
		assert.Equal(t, int64(3), count)
	})
}

// ── processScanRow ────────────────────────────────────────────────────────────

func TestProcessScanRow(t *testing.T) {
	now := time.Now().UTC()
	id := uuid.New()

	t.Run("minimal row — no timestamps, no description", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery("SELECT").WillReturnRows(
			sqlmock.NewRows(scanColumns).AddRow(scanRow(id, "Scan", "10.0.0.0/8", "connect", "", "pending", now)...))

		rows, err := db.QueryContext(context.Background(), "SELECT 1")
		require.NoError(t, err)
		defer rows.Close()

		require.True(t, rows.Next())
		scan, err := processScanRow(rows)
		require.NoError(t, err)
		require.NoError(t, rows.Err())

		assert.Equal(t, id, scan.ID)
		assert.Equal(t, "Scan", scan.Name)
		assert.Empty(t, scan.Description)
		assert.Equal(t, []string{"10.0.0.0/8"}, scan.Targets)
		assert.Equal(t, "connect", scan.ScanType)
		assert.Nil(t, scan.DurationStr)
		assert.Nil(t, scan.PortsScanned)
		assert.Equal(t, now, scan.UpdatedAt) // falls back to CreatedAt
	})

	t.Run("with description", func(t *testing.T) {
		db, mock := newMockDB(t)
		row := driverValues([]interface{}{
			id, "Scan", sql.NullString{String: "my desc", Valid: true},
			"192.168.1.0/24", "syn", "22", nil, "pending",
			now, nil, nil, nil,
			nil,                   // execution_details
			nil, nil, nil, 0, nil, // source, network_id, hosts_up, open_ports, nmap_version
			nil, nil, // skipped_targets, skipped_target_count
		})
		mock.ExpectQuery("SELECT").WillReturnRows(sqlmock.NewRows(scanColumns).AddRow(row...))

		rows, err := db.QueryContext(context.Background(), "SELECT 1")
		require.NoError(t, err)
		defer rows.Close()
		require.True(t, rows.Next())

		scan, err := processScanRow(rows)
		require.NoError(t, err)
		require.NoError(t, rows.Err())
		assert.Equal(t, "my desc", scan.Description)
	})

	t.Run("with non-empty ports sets PortsScanned", func(t *testing.T) {
		db, mock := newMockDB(t)
		row := driverValues([]interface{}{
			id, "Scan", sql.NullString{Valid: false},
			"10.0.0.0/8", "connect", "22,80,443", nil, "pending",
			now, nil, nil, nil,
			nil,                   // execution_details
			nil, nil, nil, 0, nil, // source, network_id, hosts_up, open_ports, nmap_version
			nil, nil, // skipped_targets, skipped_target_count
		})
		mock.ExpectQuery("SELECT").WillReturnRows(sqlmock.NewRows(scanColumns).AddRow(row...))

		rows, err := db.QueryContext(context.Background(), "SELECT 1")
		require.NoError(t, err)
		defer rows.Close()
		require.True(t, rows.Next())

		scan, err := processScanRow(rows)
		require.NoError(t, err)
		require.NoError(t, rows.Err())
		require.NotNil(t, scan.PortsScanned)
		assert.Equal(t, "22,80,443", *scan.PortsScanned)
	})

	t.Run("with both timestamps computes DurationStr and sets UpdatedAt", func(t *testing.T) {
		db, mock := newMockDB(t)
		started := now.Add(-90 * time.Second)
		completed := now
		row := driverValues([]interface{}{
			id, "Scan", sql.NullString{Valid: false},
			"10.0.0.0/8", "connect", "", nil, "completed",
			now, started, completed, nil,
			nil,                   // execution_details
			nil, nil, nil, 0, nil, // source, network_id, hosts_up, open_ports, nmap_version
			nil, nil, // skipped_targets, skipped_target_count
		})
		mock.ExpectQuery("SELECT").WillReturnRows(sqlmock.NewRows(scanColumns).AddRow(row...))

		rows, err := db.QueryContext(context.Background(), "SELECT 1")
		require.NoError(t, err)
		defer rows.Close()
		require.True(t, rows.Next())

		scan, err := processScanRow(rows)
		require.NoError(t, err)
		require.NoError(t, rows.Err())
		require.NotNil(t, scan.DurationStr)
		assert.Contains(t, *scan.DurationStr, "1m30s")
		require.NotNil(t, scan.DurationMs)
		assert.Equal(t, int64(90000), *scan.DurationMs)
		assert.Equal(t, completed, scan.UpdatedAt)
	})

	t.Run("only started_at set — UpdatedAt uses started_at", func(t *testing.T) {
		db, mock := newMockDB(t)
		started := now.Add(-10 * time.Second)
		row := driverValues([]interface{}{
			id, "Scan", sql.NullString{Valid: false},
			"10.0.0.0/8", "connect", "", nil, "running",
			now, started, nil, nil,
			nil,                   // execution_details
			nil, nil, nil, 0, nil, // source, network_id, hosts_up, open_ports, nmap_version
			nil, nil, // skipped_targets, skipped_target_count
		})
		mock.ExpectQuery("SELECT").WillReturnRows(sqlmock.NewRows(scanColumns).AddRow(row...))

		rows, err := db.QueryContext(context.Background(), "SELECT 1")
		require.NoError(t, err)
		defer rows.Close()
		require.True(t, rows.Next())

		scan, err := processScanRow(rows)
		require.NoError(t, err)
		require.NoError(t, rows.Err())
		assert.Nil(t, scan.DurationStr)
		assert.Equal(t, started, scan.UpdatedAt)
	})

	t.Run("with profile_id", func(t *testing.T) {
		db, mock := newMockDB(t)
		profile := "windows-server"
		row := driverValues([]interface{}{
			id, "Scan", sql.NullString{Valid: false},
			"10.0.0.0/8", "connect", "", &profile, "pending",
			now, nil, nil, nil,
			nil,                   // execution_details
			nil, nil, nil, 0, nil, // source, network_id, hosts_up, open_ports, nmap_version
			nil, nil, // skipped_targets, skipped_target_count
		})
		mock.ExpectQuery("SELECT").WillReturnRows(sqlmock.NewRows(scanColumns).AddRow(row...))

		rows, err := db.QueryContext(context.Background(), "SELECT 1")
		require.NoError(t, err)
		defer rows.Close()
		require.True(t, rows.Next())

		scan, err := processScanRow(rows)
		require.NoError(t, err)
		require.NoError(t, rows.Err())
		require.NotNil(t, scan.ProfileID)
		assert.Equal(t, "windows-server", *scan.ProfileID)
	})
}

// ── ListScans ─────────────────────────────────────────────────────────────────

func TestListScans_Unit(t *testing.T) {
	now := time.Now().UTC()
	id := uuid.New()

	t.Run("count query error is propagated", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT COUNT`).WillReturnError(fmt.Errorf("count failed"))

		_, _, err := NewScanRepository(db).ListScans(context.Background(), ScanFilters{}, 0, 10)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "get scan count")
	})

	t.Run("list query error is propagated", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT COUNT`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
		mock.ExpectQuery(`SELECT`).WillReturnError(fmt.Errorf("query failed"))

		_, _, err := NewScanRepository(db).ListScans(context.Background(), ScanFilters{}, 0, 10)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "list scans")
	})

	t.Run("empty result set", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT COUNT`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectQuery(`SELECT`).
			WillReturnRows(sqlmock.NewRows(scanColumns))

		scans, total, err := NewScanRepository(db).ListScans(context.Background(), ScanFilters{}, 0, 10)
		require.NoError(t, err)
		assert.Equal(t, int64(0), total)
		assert.Empty(t, scans)
	})

	t.Run("returns rows correctly", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT COUNT`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
		mock.ExpectQuery(`SELECT`).WillReturnRows(
			sqlmock.NewRows(scanColumns).AddRow(
				scanRow(id, "My Scan", "10.0.0.0/8", "connect", "22", "pending", now)...))

		scans, total, err := NewScanRepository(db).ListScans(context.Background(), ScanFilters{}, 0, 10)
		require.NoError(t, err)
		assert.Equal(t, int64(1), total)
		require.Len(t, scans, 1)
		assert.Equal(t, id, scans[0].ID)
		assert.Equal(t, "My Scan", scans[0].Name)
	})

	t.Run("filters are applied to both queries", func(t *testing.T) {
		db, mock := newMockDB(t)
		profileID := "linux-server"

		mock.ExpectQuery(`SELECT COUNT.*sj\.status`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectQuery(`SELECT.*sj\.status`).
			WillReturnRows(sqlmock.NewRows(scanColumns))

		_, _, err := NewScanRepository(db).ListScans(context.Background(), ScanFilters{
			Status:    "completed",
			ProfileID: &profileID,
		}, 0, 10)
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

// ── GetScan ───────────────────────────────────────────────────────────────────

func TestGetScan_Unit(t *testing.T) {
	now := time.Now().UTC()
	id := uuid.New()

	t.Run("not found returns CodeNotFound", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT`).WillReturnError(sql.ErrNoRows)

		_, err := NewScanRepository(db).GetScan(context.Background(), id)
		require.Error(t, err)
		assert.True(t, errors.IsCode(err, errors.CodeNotFound))
	})

	t.Run("db error is wrapped", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT`).WillReturnError(fmt.Errorf("connection reset"))

		_, err := NewScanRepository(db).GetScan(context.Background(), id)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "get scan")
	})

	t.Run("success with minimal fields", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT`).WillReturnRows(
			sqlmock.NewRows(getScanColumns).AddRow(
				id, "Scan", sql.NullString{Valid: false}, "10.0.0.0/8",
				"connect", "", nil, "pending",
				now, nil, nil, nil, sql.NullString{Valid: false},
				nil, nil, nil, 0, // source, network_id, hosts_up, open_ports
				nil, nil, nil, false, // nmap_version, skipped_targets, skipped_target_count, os_detection
				"", "", 0, "", // smart stage, address, address period and variant
			))

		scan, err := NewScanRepository(db).GetScan(context.Background(), id)
		require.NoError(t, err)
		assert.Equal(t, id, scan.ID)
		assert.Equal(t, "Scan", scan.Name)
		assert.Empty(t, scan.Description)
		assert.Nil(t, scan.ProfileID)
		assert.Nil(t, scan.PortsScanned)
		assert.Nil(t, scan.DurationStr)
		assert.Nil(t, scan.NmapVersion, "a scan without a recorded nmap version reports none")
		assert.Equal(t, now, scan.UpdatedAt)
		assert.Equal(t, map[string]interface{}{"os_detection": false}, scan.Options)
	})

	t.Run("success with description and profile", func(t *testing.T) {
		db, mock := newMockDB(t)
		profile := "windows-server"
		mock.ExpectQuery(`SELECT`).WillReturnRows(
			sqlmock.NewRows(getScanColumns).AddRow(
				id, "Full Scan", sql.NullString{String: "full desc", Valid: true},
				"192.168.1.0/24", "version", "80,443",
				&profile, "completed",
				now, nil, nil, nil, sql.NullString{Valid: false},
				nil, nil, nil, 0, // source, network_id, hosts_up, open_ports
				nil, nil, nil, true, // nmap_version, skipped_targets, skipped_target_count, os_detection
				"", "", 0, "", // smart stage, address, address period and variant
			))

		scan, err := NewScanRepository(db).GetScan(context.Background(), id)
		require.NoError(t, err)
		assert.Equal(t, "full desc", scan.Description)
		require.NotNil(t, scan.ProfileID)
		assert.Equal(t, "windows-server", *scan.ProfileID)
		require.NotNil(t, scan.PortsScanned)
		assert.Equal(t, "80,443", *scan.PortsScanned)
		assert.Equal(t, map[string]interface{}{"os_detection": true}, scan.Options)
	})

	t.Run("both timestamps set — computes DurationStr", func(t *testing.T) {
		db, mock := newMockDB(t)
		started := now.Add(-2 * time.Minute)
		completed := now
		mock.ExpectQuery(`SELECT`).WillReturnRows(
			sqlmock.NewRows(getScanColumns).AddRow(
				id, "Scan", sql.NullString{Valid: false}, "10.0.0.0/8",
				"connect", "", nil, "completed",
				now, started, completed, nil, sql.NullString{Valid: false},
				nil, nil, nil, 0, // source, network_id, hosts_up, open_ports
				nil, nil, nil, false, // nmap_version, skipped_targets, skipped_target_count, os_detection
				"", "", 0, "", // smart stage, address, address period and variant
			))

		scan, err := NewScanRepository(db).GetScan(context.Background(), id)
		require.NoError(t, err)
		require.NotNil(t, scan.DurationStr)
		assert.Contains(t, *scan.DurationStr, "2m0s")
		assert.Equal(t, completed, scan.UpdatedAt)
	})

	t.Run("only started_at — UpdatedAt is started_at", func(t *testing.T) {
		db, mock := newMockDB(t)
		started := now.Add(-30 * time.Second)
		mock.ExpectQuery(`SELECT`).WillReturnRows(
			sqlmock.NewRows(getScanColumns).AddRow(
				id, "Scan", sql.NullString{Valid: false}, "10.0.0.0/8",
				"connect", "", nil, "running",
				now, started, nil, nil, sql.NullString{Valid: false},
				nil, nil, nil, 0, // source, network_id, hosts_up, open_ports
				nil, nil, nil, false, // nmap_version, skipped_targets, skipped_target_count, os_detection
				"", "", 0, "", // smart stage, address, address period and variant
			))

		scan, err := NewScanRepository(db).GetScan(context.Background(), id)
		require.NoError(t, err)
		assert.Nil(t, scan.DurationStr)
		assert.Equal(t, started, scan.UpdatedAt)
	})

	t.Run("stored scan_targets override network CIDR", func(t *testing.T) {
		db, mock := newMockDB(t)
		execDetails := `{"os_detection": false, "scan_targets": ["10.0.0.1", "10.0.0.2"]}`
		mock.ExpectQuery(`SELECT`).WillReturnRows(
			sqlmock.NewRows(getScanColumns).AddRow(
				id, "Multi-target", sql.NullString{Valid: false}, "10.0.0.1/32",
				"connect", "80,443", nil, "pending",
				now, nil, nil, nil, sql.NullString{String: execDetails, Valid: true},
				nil, nil, nil, 0, // source, network_id, hosts_up, open_ports
				nil, nil, nil, false, // nmap_version, skipped_targets, skipped_target_count, os_detection
				"", "", 0, "", // smart stage, address, address period and variant
			))

		scan, err := NewScanRepository(db).GetScan(context.Background(), id)
		require.NoError(t, err)
		assert.Equal(t, []string{"10.0.0.1", "10.0.0.2"}, scan.Targets)
	})

	t.Run("nmap version from scan stats", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`nmap_version`).WillReturnRows(
			sqlmock.NewRows(getScanColumns).AddRow(
				id, "Scan", sql.NullString{Valid: false}, "10.0.0.0/8",
				"connect", "", nil, "completed",
				now, nil, nil, nil, sql.NullString{Valid: false},
				nil, nil, nil, 0, // source, network_id, hosts_up, open_ports
				"7.94SVN", nil, nil, false, // nmap_version, skipped_targets, skipped_target_count, os_detection
				"", "", 0, "", // smart stage, address, address period and variant
			))

		scan, err := NewScanRepository(db).GetScan(context.Background(), id)
		require.NoError(t, err)
		require.NotNil(t, scan.NmapVersion)
		assert.Equal(t, "7.94SVN", *scan.NmapVersion)
	})

	t.Run("invalid scan_targets JSON falls back to network CIDR", func(t *testing.T) {
		db, mock := newMockDB(t)
		execDetails := `{"os_detection": false, "scan_targets": "not-an-array"}`
		mock.ExpectQuery(`SELECT`).WillReturnRows(
			sqlmock.NewRows(getScanColumns).AddRow(
				id, "Fallback", sql.NullString{Valid: false}, "10.0.0.1/32",
				"connect", "", nil, "pending",
				now, nil, nil, nil, sql.NullString{String: execDetails, Valid: true},
				nil, nil, nil, 0, // source, network_id, hosts_up, open_ports
				nil, nil, nil, false, // nmap_version, skipped_targets, skipped_target_count, os_detection
				"", "", 0, "", // smart stage, address, address period and variant
			))

		scan, err := NewScanRepository(db).GetScan(context.Background(), id)
		require.NoError(t, err)
		assert.Equal(t, []string{"10.0.0.1/32"}, scan.Targets)
	})

	t.Run("origin and result summary", func(t *testing.T) {
		db, mock := newMockDB(t)
		networkID := uuid.New()
		mock.ExpectQuery(`sj\.source,\s+sj\.network_id,.*hosts_up.*open_ports`).WillReturnRows(
			sqlmock.NewRows(getScanColumns).AddRow(
				id, "Scan", sql.NullString{Valid: false}, "10.0.0.0/8",
				"connect", "", nil, "completed",
				now, nil, nil, nil,
				sql.NullString{Valid: false},
				"scheduled", networkID.String(), 3, 7,
				nil, nil, nil, false, // nmap_version, skipped_targets, skipped_target_count, os_detection
				StageFullTCP, "192.0.2.8", 4, "",
			))

		scan, err := NewScanRepository(db).GetScan(context.Background(), id)
		require.NoError(t, err)
		require.NotNil(t, scan.Source)
		assert.Equal(t, "scheduled", *scan.Source)
		require.NotNil(t, scan.NetworkID)
		assert.Equal(t, networkID, *scan.NetworkID)
		require.NotNil(t, scan.HostsUp)
		assert.Equal(t, 3, *scan.HostsUp)
		require.NotNil(t, scan.OpenPorts)
		assert.Equal(t, 7, *scan.OpenPorts)
		assert.Equal(t, StageKey{Stage: StageFullTCP, Address: "192.0.2.8", Period: 4}, scan.Smart)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

// ── CreateScan ────────────────────────────────────────────────────────────────

// scanTargetsArg matches an execution_details JSON argument whose
// scan_targets equal want.
type scanTargetsArg struct{ want []string }

func (a scanTargetsArg) Match(v driver.Value) bool {
	str, ok := v.(string)
	if !ok {
		return false
	}
	var details struct {
		ScanTargets []string `json:"scan_targets"`
	}
	if err := json.Unmarshal([]byte(str), &details); err != nil {
		return false
	}
	return slices.Equal(details.ScanTargets, a.want)
}

func TestCreateScan_Unit(t *testing.T) {
	t.Run("empty name returns validation error", func(t *testing.T) {
		db, _ := newMockDB(t)
		_, err := NewScanRepository(db).CreateScan(context.Background(), CreateScanInput{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "name is required")
	})

	t.Run("begin transaction error is wrapped", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectBegin().WillReturnError(fmt.Errorf("tx unavailable"))

		_, err := NewScanRepository(db).CreateScan(context.Background(), CreateScanInput{
			Name: "Scan", Targets: []string{"10.0.0.0/8"}, ScanType: "connect",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to begin transaction")
	})

	t.Run("network scan of one host stores its target list", func(t *testing.T) {
		db, mock := newMockDB(t)
		networkID := uuid.New()

		// StartNetworkScan links the network but targets only its up hosts;
		// the stored list is what host scan history matches against.
		mock.ExpectBegin()
		mock.ExpectExec(`INSERT INTO scan_jobs`).
			WithArgs(sqlmock.AnyArg(), networkID, nil, sqlmock.AnyArg(),
				scanTargetsArg{want: []string{"192.0.2.5"}}, nil, "", "", "", 0, nil, nil).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		_, err := NewScanRepository(db).CreateScan(context.Background(), CreateScanInput{
			Name:      "Network scan",
			Targets:   []string{"192.0.2.5"},
			ScanType:  "connect",
			NetworkID: &networkID,
		})
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("range target creates no network and is not linked", func(t *testing.T) {
		db, mock := newMockDB(t)

		// No lookup and no INSERT INTO networks: the job is stored unlinked
		// (network_id NULL) with its own name in execution_details.
		mock.ExpectBegin()
		mock.ExpectExec(`INSERT INTO scan_jobs`).
			WithArgs(sqlmock.AnyArg(), nil, sqlmock.AnyArg(), sqlmock.AnyArg(),
				execDetailsName{name: "Range Scan"}, sqlmock.AnyArg(), "", "", "", 0, nil, nil).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		scan, err := NewScanRepository(db).CreateScan(context.Background(), CreateScanInput{
			Name: "Range Scan", Targets: []string{"10.0.1.248/29"}, ScanType: "connect",
		})
		require.NoError(t, err)
		assert.Equal(t, "Range Scan", scan.Name)
		assert.Equal(t, "connect", scan.ScanType)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("bare-IP targets create one job with no network row", func(t *testing.T) {
		db, mock := newMockDB(t)

		mock.ExpectBegin()
		// Bare IPs are host targets — no network lookup or INSERT into networks.
		mock.ExpectExec(`INSERT INTO scan_jobs`).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		scan, err := NewScanRepository(db).CreateScan(context.Background(), CreateScanInput{
			Name:     "Host-target Scan",
			Targets:  []string{"10.0.0.1", "10.0.0.2"},
			ScanType: "connect",
			Ports:    "80,443",
		})
		require.NoError(t, err)
		// The response must carry the full original target list.
		assert.Equal(t, []string{"10.0.0.1", "10.0.0.2"}, scan.Targets)
		assert.Equal(t, "pending", scan.Status)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("/32 CIDR target creates one job with no network row", func(t *testing.T) {
		db, mock := newMockDB(t)

		mock.ExpectBegin()
		// A /32 CIDR denotes a single host — no network row should be created.
		mock.ExpectExec(`INSERT INTO scan_jobs`).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		scan, err := NewScanRepository(db).CreateScan(context.Background(), CreateScanInput{
			Name:     "Single-host CIDR Scan",
			Targets:  []string{"192.168.1.100/32"},
			ScanType: "connect",
		})
		require.NoError(t, err)
		assert.Equal(t, []string{"192.168.1.100/32"}, scan.Targets)
		assert.Equal(t, "pending", scan.Status)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("range target stores its targets", func(t *testing.T) {
		db, mock := newMockDB(t)

		mock.ExpectBegin()
		// The targets are stored in execution_details; network_id is NULL.
		mock.ExpectExec(`INSERT INTO scan_jobs`).
			WithArgs(sqlmock.AnyArg(), nil, nil, sqlmock.AnyArg(),
				scanTargetsArg{want: []string{"192.0.2.0/24"}}, nil, "", "", "", 0, nil, nil).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		scan, err := NewScanRepository(db).CreateScan(context.Background(), CreateScanInput{
			Name:        "New Scan",
			Description: "my desc",
			Targets:     []string{"192.0.2.0/24"},
			ScanType:    "syn",
			Ports:       "22,443",
		})
		require.NoError(t, err)
		assert.Equal(t, "New Scan", scan.Name)
		assert.Equal(t, "my desc", scan.Description)
		assert.Equal(t, "syn", scan.ScanType)
		assert.Equal(t, "22,443", scan.Ports)
		assert.Equal(t, []string{"192.0.2.0/24"}, scan.Targets)
		assert.Equal(t, "pending", scan.Status)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("scan job insert error is propagated", func(t *testing.T) {
		db, mock := newMockDB(t)

		mock.ExpectBegin()
		mock.ExpectExec(`INSERT INTO scan_jobs`).WillReturnError(fmt.Errorf("job insert failed"))
		mock.ExpectRollback()

		_, err := NewScanRepository(db).CreateScan(context.Background(), CreateScanInput{
			Name: "Scan", Targets: []string{"10.0.0.0/8"}, ScanType: "connect",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "create scan job")
	})

	t.Run("multiple range targets create exactly one unlinked job", func(t *testing.T) {
		db, mock := newMockDB(t)

		mock.ExpectBegin()
		// Only ONE scan_jobs INSERT regardless of target count.
		mock.ExpectExec(`INSERT INTO scan_jobs`).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		scan, err := NewScanRepository(db).CreateScan(context.Background(), CreateScanInput{
			Name:     "Multi Scan",
			Targets:  []string{"10.0.0.0/8", "192.168.0.0/16"},
			ScanType: "connect",
		})
		require.NoError(t, err)
		assert.NotEqual(t, uuid.Nil, scan.ID)
		// The full target list must be preserved in the response.
		assert.Equal(t, []string{"10.0.0.0/8", "192.168.0.0/16"}, scan.Targets)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("with profile_id", func(t *testing.T) {
		db, mock := newMockDB(t)
		profile := "linux-server"

		mock.ExpectBegin()
		mock.ExpectExec(`INSERT INTO scan_jobs`).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		scan, err := NewScanRepository(db).CreateScan(context.Background(), CreateScanInput{
			Name:      "Profile Scan",
			Targets:   []string{"10.0.0.0/8"},
			ScanType:  "connect",
			ProfileID: &profile,
		})
		require.NoError(t, err)
		require.NotNil(t, scan.ProfileID)
		assert.Equal(t, "linux-server", *scan.ProfileID)
	})

	t.Run("pre-supplied NetworkID skips network lookup and insert", func(t *testing.T) {
		db, mock := newMockDB(t)
		netID := uuid.New()

		mock.ExpectBegin()
		// No SELECT or INSERT into networks — networkID is provided by the caller.
		mock.ExpectExec(`INSERT INTO scan_jobs`).
			WithArgs(sqlmock.AnyArg(), netID, sqlmock.AnyArg(), sqlmock.AnyArg(),
				execDetailsName{name: "Network Scan", description: "ten hosts"},
				sqlmock.AnyArg(), "", "", "", 0, nil, nil).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		scan, err := NewScanRepository(db).CreateScan(context.Background(), CreateScanInput{
			Name:        "Network Scan",
			Description: "ten hosts",
			Targets:     []string{"10.0.0.1", "10.0.0.2"},
			ScanType:    "connect",
			Ports:       "1-1024",
			NetworkID:   &netID,
		})
		require.NoError(t, err)
		assert.Equal(t, "Network Scan", scan.Name)
		assert.Equal(t, []string{"10.0.0.1", "10.0.0.2"}, scan.Targets)
		assert.Equal(t, "pending", scan.Status)
		// All mock expectations must be satisfied — in particular, no network
		// SELECT or INSERT should have been issued.
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

// execDetailsName matches an execution_details JSON argument whose name and
// description keys hold the expected values.
type execDetailsName struct {
	name        string
	description string
}

func (m execDetailsName) Match(v driver.Value) bool {
	raw, ok := v.(string)
	if !ok {
		return false
	}
	var details map[string]any
	if err := json.Unmarshal([]byte(raw), &details); err != nil {
		return false
	}
	return details["name"] == m.name && details["description"] == m.description
}

// ── DeleteScan ────────────────────────────────────────────────────────────────

func TestDeleteScan_Unit(t *testing.T) {
	id := uuid.New()

	t.Run("success", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT EXISTS`).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		mock.ExpectQuery(`SELECT status`).
			WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow("pending"))
		mock.ExpectQuery(`DELETE FROM scan_jobs`).
			WillReturnRows(sqlmock.NewRows([]string{"smart_scan_id"}).AddRow(nil))
		mock.ExpectCommit()

		require.NoError(t, NewScanRepository(db).DeleteScan(context.Background(), id))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("not found returns CodeNotFound", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT EXISTS`).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
		mock.ExpectRollback()

		err := NewScanRepository(db).DeleteScan(context.Background(), id)
		require.Error(t, err)
		assert.True(t, errors.IsCode(err, errors.CodeNotFound))
	})

	t.Run("running scan returns CodeConflict", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT EXISTS`).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		mock.ExpectQuery(`SELECT status`).
			WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow("running"))
		mock.ExpectRollback()

		err := NewScanRepository(db).DeleteScan(context.Background(), id)
		require.Error(t, err)
		assert.True(t, errors.IsCode(err, errors.CodeConflict))
	})

	t.Run("begin error is wrapped", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectBegin().WillReturnError(fmt.Errorf("tx error"))

		err := NewScanRepository(db).DeleteScan(context.Background(), id)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to begin transaction")
	})

	t.Run("existence check error is wrapped", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT EXISTS`).WillReturnError(fmt.Errorf("db error"))
		mock.ExpectRollback()

		err := NewScanRepository(db).DeleteScan(context.Background(), id)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "check scan existence")
	})
}

// ── StartScan ─────────────────────────────────────────────────────────────────

func TestStartScan_Unit(t *testing.T) {
	id := uuid.New()

	t.Run("success", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(`UPDATE scan_jobs`).
			WillReturnResult(sqlmock.NewResult(0, 1))

		require.NoError(t, NewScanRepository(db).StartScan(context.Background(), id))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("zero rows + scan exists in wrong state returns CodeConflict", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(`UPDATE scan_jobs`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`SELECT status FROM scan_jobs WHERE id`).
			WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow("running"))

		err := NewScanRepository(db).StartScan(context.Background(), id)
		require.Error(t, err)
		assert.True(t, errors.IsConflict(err), "expected conflict, got: %v", err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("zero rows + scan not found returns CodeNotFound", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(`UPDATE scan_jobs`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`SELECT status FROM scan_jobs WHERE id`).
			WillReturnError(sql.ErrNoRows)

		err := NewScanRepository(db).StartScan(context.Background(), id)
		require.Error(t, err)
		assert.True(t, errors.IsNotFound(err), "expected not-found, got: %v", err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("zero rows + secondary SELECT fails with generic error", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(`UPDATE scan_jobs`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`SELECT status FROM scan_jobs WHERE id`).
			WillReturnError(fmt.Errorf("connection reset"))

		err := NewScanRepository(db).StartScan(context.Background(), id)
		require.Error(t, err)
		assert.False(t, errors.IsConflict(err), "generic SELECT error should not be conflict")
		assert.False(t, errors.IsNotFound(err), "generic SELECT error should not be not-found")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("rows affected error is wrapped", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(`UPDATE scan_jobs`).
			WillReturnResult(sqlmock.NewErrorResult(fmt.Errorf("rows affected failed")))

		err := NewScanRepository(db).StartScan(context.Background(), id)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "rows affected")
	})

	t.Run("db error is wrapped", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(`UPDATE scan_jobs`).WillReturnError(fmt.Errorf("db error"))

		err := NewScanRepository(db).StartScan(context.Background(), id)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "start scan")
	})
}

// ── CompleteScan ──────────────────────────────────────────────────────────────

func TestCompleteScan_Unit(t *testing.T) {
	id := uuid.New()

	t.Run("success", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`UPDATE scan_jobs`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))

		require.NoError(t, NewScanRepository(db).CompleteScan(context.Background(), id))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("zero rows affected — scan not found returns CodeNotFound", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`UPDATE scan_jobs`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectQuery(`SELECT status FROM scan_jobs`).
			WillReturnError(sql.ErrNoRows)

		err := NewScanRepository(db).CompleteScan(context.Background(), id)
		require.Error(t, err)
		assert.True(t, errors.IsCode(err, errors.CodeNotFound))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("zero rows affected — wrong state returns CodeConflict", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`UPDATE scan_jobs`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectQuery(`SELECT status FROM scan_jobs`).
			WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow("pending"))

		err := NewScanRepository(db).CompleteScan(context.Background(), id)
		require.Error(t, err)
		assert.True(t, errors.IsCode(err, errors.CodeConflict))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("db error is wrapped", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`UPDATE scan_jobs`).WillReturnError(fmt.Errorf("db error"))

		err := NewScanRepository(db).CompleteScan(context.Background(), id)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "complete scan")
	})
}

// ── StopScan ──────────────────────────────────────────────────────────────────

func TestStopScan_Unit(t *testing.T) {
	id := uuid.New()

	t.Run("success without error message", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(`(?s)UPDATE scan_jobs.*CASE WHEN status = 'pending' THEN \$3::text ELSE \$4::text END`).
			WithArgs(id, nil, scanCancelledMessage, scanStoppedMessage).
			WillReturnResult(sqlmock.NewResult(0, 1))

		require.NoError(t, NewScanRepository(db).StopScan(context.Background(), id))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("success with error message", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(`UPDATE scan_jobs`).
			WithArgs(id, "nmap timed out", scanCancelledMessage, scanStoppedMessage).
			WillReturnResult(sqlmock.NewResult(0, 1))

		require.NoError(t, NewScanRepository(db).StopScan(context.Background(), id, "nmap timed out"))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("empty string error message is treated as nil", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(`UPDATE scan_jobs`).
			WillReturnResult(sqlmock.NewResult(0, 1))

		require.NoError(t, NewScanRepository(db).StopScan(context.Background(), id, ""))
	})

	t.Run("zero rows affected — scan not found returns CodeNotFound", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(`UPDATE scan_jobs`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`SELECT status FROM scan_jobs`).
			WillReturnError(sql.ErrNoRows)

		err := NewScanRepository(db).StopScan(context.Background(), id)
		require.Error(t, err)
		assert.True(t, errors.IsCode(err, errors.CodeNotFound))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("zero rows affected — wrong state returns CodeConflict", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(`UPDATE scan_jobs`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`SELECT status FROM scan_jobs`).
			WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow("completed"))

		err := NewScanRepository(db).StopScan(context.Background(), id)
		require.Error(t, err)
		assert.True(t, errors.IsCode(err, errors.CodeConflict))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("db error is wrapped", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(`UPDATE scan_jobs`).WillReturnError(fmt.Errorf("db error"))

		err := NewScanRepository(db).StopScan(context.Background(), id)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "stop scan")
	})

	t.Run("cancels a queued pending scan and stamps started_at", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(`(?s)UPDATE scan_jobs.*started_at\s+= COALESCE\(started_at, NOW\(\)\).*`+
			`status = 'pending' AND queued_at IS NOT NULL`).
			WithArgs(id, nil, scanCancelledMessage, scanStoppedMessage).
			WillReturnResult(sqlmock.NewResult(0, 1))

		require.NoError(t, NewScanRepository(db).StopScan(context.Background(), id))
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

// ── QueueScan ─────────────────────────────────────────────────────────────────

func TestQueueScan_Unit(t *testing.T) {
	id := uuid.New()
	const queueUpdate = `UPDATE scan_jobs\s+SET queued_at = NOW\(\)\s+` +
		`WHERE id = \$1 AND status = 'pending' AND queued_at IS NULL`
	const stateQuery = `SELECT status, queued_at IS NOT NULL FROM scan_jobs WHERE id`

	t.Run("success", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(queueUpdate).WithArgs(id).WillReturnResult(sqlmock.NewResult(0, 1))

		require.NoError(t, NewScanRepository(db).QueueScan(context.Background(), id))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("already queued returns CodeConflict", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(queueUpdate).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(stateQuery).
			WillReturnRows(sqlmock.NewRows([]string{"status", "queued"}).AddRow("pending", true))

		err := NewScanRepository(db).QueueScan(context.Background(), id)
		require.Error(t, err)
		assert.True(t, errors.IsConflict(err))
		assert.Contains(t, err.Error(), "already queued")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("running scan returns CodeConflict", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(queueUpdate).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(stateQuery).
			WillReturnRows(sqlmock.NewRows([]string{"status", "queued"}).AddRow("running", true))

		err := NewScanRepository(db).QueueScan(context.Background(), id)
		require.Error(t, err)
		assert.True(t, errors.IsConflict(err))
		assert.Contains(t, err.Error(), `"running"`)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("missing scan returns CodeNotFound", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(queueUpdate).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(stateQuery).WillReturnError(sql.ErrNoRows)

		err := NewScanRepository(db).QueueScan(context.Background(), id)
		require.Error(t, err)
		assert.True(t, errors.IsNotFound(err))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("db error is wrapped", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(queueUpdate).WillReturnError(fmt.Errorf("db error"))

		err := NewScanRepository(db).QueueScan(context.Background(), id)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "queue scan")
	})
}

// ── ListQueuedScanIDs ─────────────────────────────────────────────────────────

func TestListQueuedScanIDs_Unit(t *testing.T) {
	const listQuery = `(?s)SELECT id\s+FROM scan_jobs\s+` +
		`WHERE status = 'pending' AND queued_at IS NOT NULL\s+ORDER BY queued_at, id\s+LIMIT \$1`

	t.Run("returns ids oldest first", func(t *testing.T) {
		db, mock := newMockDB(t)
		a, b := uuid.New(), uuid.New()
		mock.ExpectQuery(listQuery).WithArgs(2).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(a).AddRow(b))

		ids, err := NewScanRepository(db).ListQueuedScanIDs(context.Background(), 2)
		require.NoError(t, err)
		assert.Equal(t, []uuid.UUID{a, b}, ids)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("empty result is an empty slice", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(listQuery).WithArgs(5).WillReturnRows(sqlmock.NewRows([]string{"id"}))

		ids, err := NewScanRepository(db).ListQueuedScanIDs(context.Background(), 5)
		require.NoError(t, err)
		assert.NotNil(t, ids)
		assert.Empty(t, ids)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("non-positive limit skips the query", func(t *testing.T) {
		db, mock := newMockDB(t)

		ids, err := NewScanRepository(db).ListQueuedScanIDs(context.Background(), 0)
		require.NoError(t, err)
		assert.Empty(t, ids)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("db error is wrapped", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(listQuery).WillReturnError(fmt.Errorf("db error"))

		_, err := NewScanRepository(db).ListQueuedScanIDs(context.Background(), 1)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "list queued scans")
	})
}

// ── CountQueuedScans ──────────────────────────────────────────────────────────

func TestCountQueuedScans_Unit(t *testing.T) {
	const countQuery = `(?s)SELECT COUNT\(\*\)\s+FROM scan_jobs\s+` +
		`WHERE status = 'pending' AND queued_at IS NOT NULL`

	t.Run("returns the count", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(countQuery).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(58))

		n, err := NewScanRepository(db).CountQueuedScans(context.Background())
		require.NoError(t, err)
		assert.Equal(t, 58, n)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("db error is wrapped", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(countQuery).WillReturnError(fmt.Errorf("db error"))

		_, err := NewScanRepository(db).CountQueuedScans(context.Background())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "count queued scans")
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

// ── UpdateScan ────────────────────────────────────────────────────────────────

func TestUpdateScan_Unit(t *testing.T) {
	now := time.Now().UTC()
	id := uuid.New()

	t.Run("begin tx error is wrapped", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectBegin().WillReturnError(fmt.Errorf("tx error"))

		name := "x"
		_, err := NewScanRepository(db).UpdateScan(context.Background(), id, UpdateScanInput{Name: &name})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to begin transaction")
	})

	t.Run("not found returns CodeNotFound", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT status, queued_at IS NOT NULL .* FOR UPDATE`).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectRollback()

		name := "x"
		_, err := NewScanRepository(db).UpdateScan(context.Background(), id, UpdateScanInput{Name: &name})
		require.Error(t, err)
		assert.True(t, errors.IsCode(err, errors.CodeNotFound))
	})

	t.Run("state check error is wrapped", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT status`).WillReturnError(fmt.Errorf("connection reset"))
		mock.ExpectRollback()

		name := "x"
		_, err := NewScanRepository(db).UpdateScan(context.Background(), id, UpdateScanInput{Name: &name})
		require.Error(t, err)
		assert.False(t, errors.IsNotFound(err))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("success — name and scan_type updated, linked network untouched", func(t *testing.T) {
		db, mock := newMockDB(t)

		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT status, queued_at IS NOT NULL .* FOR UPDATE`).
			WillReturnRows(sqlmock.NewRows([]string{"status", "queued"}).AddRow("pending", false))
		// No UPDATE networks: renaming a scan must not rename (or change the
		// settings of) the network it is linked to (#1271). sqlmock fails on
		// any statement that isn't expected here.
		// The scan's own name is patched into execution_details.
		mock.ExpectExec(`(?s)UPDATE scan_jobs.*'name'`).
			WithArgs("Renamed", nil, nil, "syn", id).
			WillReturnResult(sqlmock.NewResult(0, 1))
		// updateScanJob is a no-op when Status and ProfileID are both nil.
		mock.ExpectCommit()
		// GetScan called after commit.
		mock.ExpectQuery(`SELECT`).WillReturnRows(
			sqlmock.NewRows(getScanColumns).AddRow(
				id, "Renamed", sql.NullString{Valid: false}, "10.0.0.0/8",
				"syn", "", nil, "pending", now, nil, nil, nil,
				sql.NullString{Valid: false},
				nil, nil, nil, 0, // source, network_id, hosts_up, open_ports
				nil, nil, nil, false, // nmap_version, skipped_targets, skipped_target_count, os_detection
				"", "", 0, "", // smart stage, address, address period and variant
			))

		renamed := "Renamed"
		synType := "syn"
		scan, err := NewScanRepository(db).UpdateScan(context.Background(), id, UpdateScanInput{
			Name: &renamed, ScanType: &synType,
		})
		require.NoError(t, err)
		assert.Equal(t, "Renamed", scan.Name)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("empty input skips SQL and still calls GetScan", func(t *testing.T) {
		db, mock := newMockDB(t)

		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT status, queued_at IS NOT NULL .* FOR UPDATE`).
			WillReturnRows(sqlmock.NewRows([]string{"status", "queued"}).AddRow("pending", false))
		// updateScanJobDetails and updateScanJob are no-ops when every
		// field is nil.
		mock.ExpectCommit()
		mock.ExpectQuery(`SELECT`).WillReturnRows(
			sqlmock.NewRows(getScanColumns).AddRow(
				id, "Unchanged", sql.NullString{Valid: false}, "10.0.0.0/8",
				"connect", "", nil, "pending", now, nil, nil, nil,
				sql.NullString{Valid: false},
				nil, nil, nil, 0, // source, network_id, hosts_up, open_ports
				nil, nil, nil, false, // nmap_version, skipped_targets, skipped_target_count, os_detection
				"", "", 0, "", // smart stage, address, address period and variant
			))

		scan, err := NewScanRepository(db).UpdateScan(context.Background(), id, UpdateScanInput{})
		require.NoError(t, err)
		assert.Equal(t, "Unchanged", scan.Name)
	})
}

// ── getHostScansCount ─────────────────────────────────────────────────────────

func TestGetHostScansCount_Unit(t *testing.T) {
	hostID := uuid.New()

	t.Run("returns count", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT COUNT`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(7))

		count, err := NewHostRepository(db).getHostScansCount(context.Background(), hostID)
		require.NoError(t, err)
		assert.Equal(t, int64(7), count)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("db error is wrapped", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT COUNT`).WillReturnError(fmt.Errorf("db error"))

		_, err := NewHostRepository(db).getHostScansCount(context.Background(), hostID)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "get host scans count")
	})
}

// ── GetHostScans ──────────────────────────────────────────────────────────────

func TestListScans_Sorting(t *testing.T) {
	now := time.Now().UTC()
	id := uuid.New()

	t.Run("sorts by status asc when sort_by=status sort_order=asc", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT COUNT`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
		// The query should contain ORDER BY sj.status ASC
		mock.ExpectQuery(`ORDER BY sj\.status ASC`).
			WillReturnRows(sqlmock.NewRows(scanColumns).AddRow(
				scanRow(id, "Scan", "10.0.0.0/8", "connect", "22", "pending", now)...))

		_, _, err := NewScanRepository(db).ListScans(context.Background(), ScanFilters{
			SortBy:    "status",
			SortOrder: "asc",
		}, 0, 10)
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("sorts by created_at desc by default", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT COUNT`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectQuery(`ORDER BY sj\.created_at DESC`).
			WillReturnRows(sqlmock.NewRows(scanColumns))

		_, _, err := NewScanRepository(db).ListScans(context.Background(), ScanFilters{}, 0, 10)
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("ignores invalid sort column, uses default", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT COUNT`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectQuery(`ORDER BY sj\.created_at DESC`).
			WillReturnRows(sqlmock.NewRows(scanColumns))

		_, _, err := NewScanRepository(db).ListScans(context.Background(), ScanFilters{
			SortBy: "drop table--",
		}, 0, 10)
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("sort_order desc sets DESC", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT COUNT`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectQuery(`ORDER BY sj\.status DESC`).
			WillReturnRows(sqlmock.NewRows(scanColumns))

		_, _, err := NewScanRepository(db).ListScans(context.Background(), ScanFilters{
			SortBy:    "status",
			SortOrder: "desc",
		}, 0, 10)
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("sorts by started_at asc", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT COUNT`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectQuery(`ORDER BY sj\.started_at ASC`).
			WillReturnRows(sqlmock.NewRows(scanColumns))

		_, _, err := NewScanRepository(db).ListScans(context.Background(), ScanFilters{
			SortBy:    "started_at",
			SortOrder: "asc",
		}, 0, 10)
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

// hostScansCountQuery and hostScansListQuery tell GetHostScans' two queries
// apart.
const (
	hostScansCountQuery = `^\s*SELECT COUNT\(\*\)\s+FROM scan_jobs sj`
	hostScansListQuery  = `^\s*SELECT\s+sj\.id,(?s:.*)ORDER BY sj\.created_at DESC, sj\.id`
)

func TestGetHostScans_Unit(t *testing.T) {
	now := time.Now().UTC()
	hostID := uuid.New()
	scanID := uuid.New()

	t.Run("count error is propagated", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(hostScansCountQuery).WillReturnError(fmt.Errorf("count error"))

		_, _, err := NewHostRepository(db).GetHostScans(context.Background(), hostID, 0, 10)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "get host scans count")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("list query error is propagated", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(hostScansCountQuery).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
		mock.ExpectQuery(hostScansListQuery).WillReturnError(fmt.Errorf("list error"))

		_, _, err := NewHostRepository(db).GetHostScans(context.Background(), hostID, 0, 10)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "get host scans")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("empty result", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(hostScansCountQuery).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectQuery(hostScansListQuery).
			WillReturnRows(sqlmock.NewRows(scanColumns))

		scans, total, err := NewHostRepository(db).GetHostScans(context.Background(), hostID, 0, 10)
		require.NoError(t, err)
		assert.Equal(t, int64(0), total)
		assert.Empty(t, scans)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("returns rows correctly", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(hostScansCountQuery).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
		mock.ExpectQuery(hostScansListQuery).WillReturnRows(
			sqlmock.NewRows(append(scanColumns, "host_duration_ms", "host_port_count")).AddRow(
				append(scanRow(scanID, "HostScan", "192.168.1.0/24", "syn", "22", "completed", now), 21000, 1)...))

		scans, total, err := NewHostRepository(db).GetHostScans(context.Background(), hostID, 0, 10)
		require.NoError(t, err)
		assert.Equal(t, int64(1), total)
		require.Len(t, scans, 1)
		assert.Equal(t, scanID, scans[0].ID)
		assert.Equal(t, "HostScan", scans[0].Name)
		assert.Equal(t, 21000, *scans[0].HostDurationMs)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a multi-target failed scan maps exactly as ListScans maps it", func(t *testing.T) {
		errMsg := "nmap exited 1"
		started := now.Add(-time.Minute)
		details := `{"scan_targets":["10.0.0.1","10.0.0.2","10.0.0.3"],"name":"multi"}`
		row := func() []driver.Value {
			return driverValues([]interface{}{
				scanID, "multi", sql.NullString{Valid: false}, nil, "syn", "22,80",
				"linux-server", "failed", now, started, now, errMsg, details, nil, nil, nil, int64(0), "7.94SVN",
				nil, nil,
			})
		}

		listDB, listMock := newMockDB(t)
		listMock.ExpectQuery(`SELECT COUNT`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
		listMock.ExpectQuery(`ORDER BY`).WillReturnRows(sqlmock.NewRows(scanColumns).AddRow(row()...))
		listed, _, err := NewScanRepository(listDB).ListScans(context.Background(), ScanFilters{}, 0, 10)
		require.NoError(t, err)
		require.Len(t, listed, 1)

		hostDB, hostMock := newMockDB(t)
		hostMock.ExpectQuery(hostScansCountQuery).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
		hostMock.ExpectQuery(hostScansListQuery).WillReturnRows(
			sqlmock.NewRows(append(scanColumns, "host_duration_ms", "host_port_count")).
				AddRow(append(row(), nil, nil)...))
		hosted, _, err := NewHostRepository(hostDB).GetHostScans(context.Background(), hostID, 0, 10)
		require.NoError(t, err)
		require.Len(t, hosted, 1)

		assert.Equal(t, listed[0], hosted[0])
		assert.Equal(t, []string{"10.0.0.1", "10.0.0.2", "10.0.0.3"}, hosted[0].Targets)
		require.NotNil(t, hosted[0].NmapVersion)
		assert.Equal(t, "7.94SVN", *hosted[0].NmapVersion)
		require.NotNil(t, hosted[0].ErrorMessage)
		assert.Equal(t, errMsg, *hosted[0].ErrorMessage)
		require.NotNil(t, hosted[0].PortsScanned)
		assert.Equal(t, "22,80", *hosted[0].PortsScanned)
	})
}

func TestRunOptionsFromExecDetails(t *testing.T) {
	assert.Nil(t, runOptionsFromExecDetails(""))
	assert.Nil(t, runOptionsFromExecDetails(`{"ports":"80"}`))
	assert.Nil(t, runOptionsFromExecDetails(`not json`))
	assert.Nil(t, runOptionsFromExecDetails(`{"run_options":"oops"}`))

	got := runOptionsFromExecDetails(`{"run_options":{"timing":"aggressive","scripts":["banner"],"max_rate_pps":50}}`)
	require.NotNil(t, got)
	assert.Equal(t, "aggressive", got.Timing)
	assert.Equal(t, []string{"banner"}, got.Scripts)
	assert.Equal(t, 50, got.MaxRatePPS)
}

func TestSkippedTargetsFromStats(t *testing.T) {
	for _, raw := range []string{"", "null", "[]", `"oops"`, "not json", `[{"target":1}]`} {
		assert.Equal(t, []SkippedTarget{}, skippedTargetsFromStats([]byte(raw)), "for %q", raw)
	}
	assert.Equal(t, []SkippedTarget{{Target: "2001:db8::1", Reason: "r"}},
		skippedTargetsFromStats([]byte(`[{"target":"2001:db8::1","reason":"r"}]`)))
}

func TestScanRunOptions_IsZero(t *testing.T) {
	assert.True(t, (&ScanRunOptions{}).IsZero())
	zero := 0
	assert.False(t, (&ScanRunOptions{MaxRetries: &zero}).IsZero(), "an explicit zero retry count is a setting")
	assert.False(t, (&ScanRunOptions{Timing: "normal"}).IsZero())
}

// ── FailUnqueuedScans ─────────────────────────────────────────────────────────

func TestFailUnqueuedScans_Unit(t *testing.T) {
	const sweep = `UPDATE scan_jobs\s+SET status = 'failed', started_at = NOW\(\), completed_at = NOW\(\),\s+` +
		`error_message = \$2\s+WHERE status = 'pending' AND queued_at IS NULL AND created_at < \$1`
	cutoff := time.Now().Add(-24 * time.Hour)

	t.Run("fails orphaned scans", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(sweep).WithArgs(cutoff, UnqueuedScanMessage).WillReturnResult(sqlmock.NewResult(0, 2))

		n, err := NewScanRepository(db).FailUnqueuedScans(context.Background(), cutoff)
		require.NoError(t, err)
		assert.Equal(t, int64(2), n)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("database error", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(sweep).WillReturnError(fmt.Errorf("connection reset"))

		_, err := NewScanRepository(db).FailUnqueuedScans(context.Background(), cutoff)
		require.Error(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestDurationMs(t *testing.T) {
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) *time.Time { t := start.Add(d); return &t }

	for name, tc := range map[string]struct {
		start, end *time.Time
		want       *int64
	}{
		"sub-second": {&start, at(46932 * time.Microsecond), ptrInt64(46)},
		"seconds":    {&start, at(24199 * time.Millisecond), ptrInt64(24199)},
		"minutes":    {&start, at(185 * time.Second), ptrInt64(185000)},
		"unfinished": {&start, nil, nil},
		"unstarted":  {nil, at(time.Second), nil},
		"negative":   {at(time.Second), &start, nil},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, DurationMs(tc.start, tc.end))
		})
	}
}

func ptrInt64(v int64) *int64 { return &v }

func TestListScans_SortByDuration(t *testing.T) {
	db, mock := newMockDB(t)
	mock.ExpectQuery(`SELECT COUNT`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery(`ORDER BY \(sj\.completed_at - sj\.started_at\) DESC NULLS LAST`).
		WillReturnRows(sqlmock.NewRows(scanColumns))

	_, _, err := NewScanRepository(db).ListScans(context.Background(),
		ScanFilters{SortBy: "duration", SortOrder: "desc"}, 0, 10)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestListScans_OriginAndResultColumns(t *testing.T) {
	now := time.Now().UTC()
	id := uuid.New()
	networkID := uuid.New()

	db, mock := newMockDB(t)
	mock.ExpectQuery(`SELECT COUNT`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery(`SELECT.*sj\.source.*scan_stats.*FROM port_scans`).WillReturnRows(
		sqlmock.NewRows(scanColumns).AddRow(driverValues([]interface{}{
			id, "Network scan: lab", sql.NullString{}, "10.0.0.0/24", "connect", "22", nil, "completed",
			now, nil, nil, nil, nil, "api", networkID.String(), int64(12), int64(7), "7.993",
			[]byte(`[{"target":"nosuch.example","reason":"host name does not resolve"}]`), int64(1),
		})...).AddRow(driverValues([]interface{}{
			uuid.New(), "Smart Scan", sql.NullString{}, "10.0.0.5/32", "connect", "22", nil, "pending",
			now, nil, nil, nil, nil, "auto", nil, nil, int64(0), nil, nil, nil,
		})...))

	scans, _, err := NewScanRepository(db).ListScans(context.Background(), ScanFilters{}, 0, 10)
	require.NoError(t, err)
	require.Len(t, scans, 2)

	require.NotNil(t, scans[0].Source)
	assert.Equal(t, ScanSourceAPI, *scans[0].Source)
	require.NotNil(t, scans[0].NetworkID)
	assert.Equal(t, networkID, *scans[0].NetworkID)
	require.NotNil(t, scans[0].HostsUp)
	assert.Equal(t, 12, *scans[0].HostsUp)
	require.NotNil(t, scans[0].OpenPorts)
	assert.Equal(t, 7, *scans[0].OpenPorts)
	require.NotNil(t, scans[0].NmapVersion)
	assert.Equal(t, "7.993", *scans[0].NmapVersion)
	assert.Equal(t, []SkippedTarget{{Target: "nosuch.example", Reason: "host name does not resolve"}},
		scans[0].SkippedTargets)
	assert.Equal(t, 1, scans[0].SkippedTargetCount)

	assert.Equal(t, ScanSourceAuto, *scans[1].Source)
	assert.Nil(t, scans[1].NmapVersion, "no nmap version recorded yet")
	assert.Nil(t, scans[1].NetworkID)
	assert.Nil(t, scans[1].HostsUp, "no scan_stats yet")
	assert.Equal(t, []SkippedTarget{}, scans[1].SkippedTargets)
	assert.Zero(t, scans[1].SkippedTargetCount)
	assert.Equal(t, 0, *scans[1].OpenPorts)
}

func TestBuildScanFilters_SourceAndSearch(t *testing.T) {
	t.Run("source is bound as a parameter", func(t *testing.T) {
		where, args := buildScanFilters(ScanFilters{Status: "completed", Source: ScanSourceAuto})
		assert.Equal(t, "WHERE sj.status = $1 AND sj.source = $2", where)
		assert.Equal(t, []interface{}{"completed", ScanSourceAuto}, args)
	})

	t.Run("hide automatic keeps api, remote and unrecorded sources", func(t *testing.T) {
		where, args := buildScanFilters(ScanFilters{HideAutomatic: true})
		assert.Equal(t, "WHERE (sj.source IS NULL OR sj.source IN ('api', 'remote'))", where)
		assert.Empty(t, args)
	})

	t.Run("search escapes wildcards and matches name and targets", func(t *testing.T) {
		where, args := buildScanFilters(ScanFilters{Status: "failed", Search: "10.0_%"})
		assert.Contains(t, where, "sj.status = $1 AND ((COALESCE(sj.execution_details->>'name'")
		assert.Contains(t, where, "ILIKE $2")
		assert.NotContains(t, where, "$3")
		assert.Equal(t, []interface{}{"failed", `%10.0\_\%%`}, args)
	})

	t.Run("no filters leaves the query unrestricted", func(t *testing.T) {
		where, args := buildScanFilters(ScanFilters{})
		assert.Empty(t, where)
		assert.Empty(t, args)
	})
}

func TestListScans_AppliesSourceAndSearchToBothQueries(t *testing.T) {
	db, mock := newMockDB(t)
	mock.ExpectQuery(`SELECT COUNT.*sj\.source = \$1.*ILIKE \$2`).
		WithArgs(ScanSourceScheduled, "%lab%").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery(`SELECT.*sj\.source = \$1.*ILIKE \$2.*LIMIT \$3 OFFSET \$4`).
		WithArgs(ScanSourceScheduled, "%lab%", 10, 0).
		WillReturnRows(sqlmock.NewRows(scanColumns))

	_, _, err := NewScanRepository(db).ListScans(context.Background(),
		ScanFilters{Source: ScanSourceScheduled, Search: "lab"}, 0, 10)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRecordHostTiming(t *testing.T) {
	database, mock := newMockDB(t)
	job, host := uuid.New(), uuid.New()
	repo := NewScanJobRepository(database)
	mock.ExpectExec("INSERT INTO host_scan_timings").WithArgs(job, host, 10000, 100).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, repo.RecordHostTiming(context.Background(), job, host, 10000, 100))
	mock.ExpectExec("INSERT INTO host_scan_timings").WillReturnError(fmt.Errorf("connection reset"))
	require.ErrorContains(t, repo.RecordHostTiming(context.Background(), job, host, 10000, 0), "record host timing")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestLoadScanTargets(t *testing.T) {
	var scan Scan
	const cidr = "192.0.2.0/24"
	require.NoError(t, scan.loadTargets("{}", cidr))
	require.Equal(t, []string{cidr}, scan.Targets)
	require.Nil(t, scan.TargetHostIDs)
	require.Error(t, scan.loadTargets(`{"scan_targets":["192.0.2.1"],"target_host_ids":{"192.0.2.1":"invalid"}}`, cidr))
	require.Error(t, scan.loadTargets(fmt.Sprintf(`{"target_host_ids":{"192.0.2.1":%q}}`, uuid.New()), cidr))
}
