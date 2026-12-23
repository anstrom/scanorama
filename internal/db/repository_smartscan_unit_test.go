package db

import (
	"context"
	"errors"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The statements the repository must send, pinned in full.
const wantSuggestionCountsSQL = `
	SELECT COUNT(*) FILTER (WHERE status = 'up' AND COALESCE(NULLIF(os_family, ''), os_name, '') = '') AS
	no_os_info, COUNT(*) FILTER (WHERE COALESCE(NULLIF(os_family, ''), os_name, '') != '' AND NOT ` +
	hostHasOpenPortSQL + `) AS no_ports, COUNT(*) FILTER
	(WHERE ` + hostHasOpenPortSQL + ` AND NOT
	EXISTS ( SELECT 1 FROM port_banners pb WHERE pb.host_id = h.id AND pb.service IS NOT NULL AND
	pb.service != '' AND NOT pb.service_guessed)) AS no_services, COUNT(*) FILTER (WHERE last_seen < $1
	AND status <> 'gone') AS stale, COUNT(*) FILTER (WHERE knowledge_score >= 80) AS well_known,
	COUNT(*) AS total FROM hosts h WHERE NULLIF($2::text, '') IS NULL OR h.ip_address <<=
	NULLIF($2::text, '')::inet`

const wantUpHostsByOSFamilySQL = `
	SELECT os_family, COUNT(*) AS host_count FROM hosts WHERE os_family IS NOT NULL AND os_family != ''
	AND status = 'up' GROUP BY os_family ORDER BY host_count DESC`

const wantAutoQueuedCountSQL = `
	SELECT COUNT(*) FROM scan_jobs sj WHERE sj.source = $1 AND sj.execution_details->'scan_targets' @>
	jsonb_build_array($2::text) AND sj.created_at >= $3`

func TestSmartScanRepository_SuggestionCounts(t *testing.T) {
	database, mock := newMockDB(t)
	staleBefore := time.Now().Add(-30 * 24 * time.Hour)
	mock.ExpectQuery(exactSQL(wantSuggestionCountsSQL)).
		WithArgs(staleBefore, "10.0.0.0/24").
		WillReturnRows(sqlmock.NewRows(
			[]string{"no_os_info", "no_ports", "no_services", "stale", "well_known", "total"},
		).AddRow(4, 3, 2, 1, 6, 20))

	got, err := NewSmartScanRepository(database).SuggestionCounts(context.Background(), staleBefore, "10.0.0.0/24")

	require.NoError(t, err)
	assert.Equal(t, SmartScanSuggestionCounts{
		NoOSInfo: 4, NoPorts: 3, NoServices: 2, Stale: 1, WellKnown: 6, Total: 20,
	}, got)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSmartScanRepository_SuggestionCounts_Error(t *testing.T) {
	database, mock := newMockDB(t)
	dbErr := errors.New("connection reset")
	mock.ExpectQuery("FROM hosts h").WillReturnError(dbErr)

	_, err := NewSmartScanRepository(database).SuggestionCounts(context.Background(), time.Now(), "")

	require.ErrorIs(t, err, dbErr)
	assert.Contains(t, err.Error(), "failed to query suggestion counts")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSmartScanRepository_UpHostsByOSFamily(t *testing.T) {
	database, mock := newMockDB(t)
	mock.ExpectQuery(exactSQL(wantUpHostsByOSFamilySQL)).
		WillReturnRows(sqlmock.NewRows([]string{"os_family", "host_count"}).AddRow("linux", 9).AddRow("windows", 2))

	got, err := NewSmartScanRepository(database).UpHostsByOSFamily(context.Background())

	require.NoError(t, err)
	assert.Equal(t, []OSFamilyCount{{Family: "linux", Count: 9}, {Family: "windows", Count: 2}}, got)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSmartScanRepository_UpHostsByOSFamily_Errors(t *testing.T) {
	dbErr := errors.New("connection reset")

	t.Run("query", func(t *testing.T) {
		database, mock := newMockDB(t)
		mock.ExpectQuery("FROM hosts").WillReturnError(dbErr)

		_, err := NewSmartScanRepository(database).UpHostsByOSFamily(context.Background())

		require.ErrorIs(t, err, dbErr)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("unreadable row", func(t *testing.T) {
		database, mock := newMockDB(t)
		mock.ExpectQuery("FROM hosts").
			WillReturnRows(sqlmock.NewRows([]string{"os_family", "host_count"}).AddRow("linux", "many"))

		got, err := NewSmartScanRepository(database).UpHostsByOSFamily(context.Background())

		require.Error(t, err)
		assert.Nil(t, got)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("iteration", func(t *testing.T) {
		database, mock := newMockDB(t)
		mock.ExpectQuery("FROM hosts").
			WillReturnRows(sqlmock.NewRows([]string{"os_family", "host_count"}).AddRow("linux", 9).RowError(0, dbErr))

		_, err := NewSmartScanRepository(database).UpHostsByOSFamily(context.Background())

		require.ErrorIs(t, err, dbErr)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestSmartScanRepository_AutoQueuedScanCount(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewSmartScanRepository(database)
	since := time.Now().Add(-24 * time.Hour)
	dbErr := errors.New("connection reset")

	mock.ExpectQuery(exactSQL(wantAutoQueuedCountSQL)).
		WithArgs(ScanSourceAuto, "10.0.0.5", since).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(3))
	got, err := repo.AutoQueuedScanCount(context.Background(), "10.0.0.5", since)
	require.NoError(t, err)
	assert.Equal(t, 3, got)

	mock.ExpectQuery("FROM scan_jobs sj").WillReturnError(dbErr)
	_, err = repo.AutoQueuedScanCount(context.Background(), "10.0.0.5", since)
	require.ErrorIs(t, err, dbErr)

	require.NoError(t, mock.ExpectationsWereMet())
}

const wantStageTakenSQL = `
	SELECT EXISTS( SELECT 1 FROM scan_jobs sj WHERE sj.execution_details->>'name' = $1
	AND (sj.status = 'running' OR (sj.status = 'pending' AND sj.queued_at IS NOT NULL)
	OR (sj.created_at >= $2 AND (sj.status = 'completed'
	OR (sj.status = 'failed' AND COALESCE(sj.error_message, '') NOT IN ($3, $4, $5, $6)
	AND (NOT $8 OR COALESCE(sj.error_message, '') NOT LIKE $7))))) )`

func TestSmartScanRepository_SmartScanStageTaken(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewSmartScanRepository(database)
	since := time.Now().Add(-24 * time.Hour)
	name := "Smart Scan: 10.0.0.5 [os_detection]"
	dbErr := errors.New("connection reset")

	for _, want := range []bool{true, false} {
		mock.ExpectQuery(exactSQL(wantStageTakenSQL)).
			WithArgs(name, since, staleJobMessage, ScanShutdownMessage, UnqueuedSmartScanMessage,
				UnqueuedScanMessage, "[TIMEOUT] %", false).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(want))
		got, err := repo.SmartScanStageTaken(context.Background(), name, since)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}

	mock.ExpectQuery("FROM scan_jobs sj").WillReturnError(dbErr)
	_, err := repo.SmartScanStageTaken(context.Background(), name, since)
	require.ErrorIs(t, err, dbErr)

	require.NoError(t, mock.ExpectationsWereMet())
}

const wantInFlightSQL = `
	SELECT EXISTS( SELECT 1 FROM scan_jobs sj WHERE sj.execution_details->>'name' = $1
	AND (sj.status = 'running' OR (sj.status = 'pending' AND sj.queued_at IS NOT NULL)) )`

func TestSmartScanRepository_SmartScanInFlight(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewSmartScanRepository(database)
	name := "Smart Scan: 10.0.0.5 [os_detection]"
	dbErr := errors.New("connection reset")

	for _, want := range []bool{true, false} {
		mock.ExpectQuery(exactSQL(wantInFlightSQL)).
			WithArgs(name).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(want))
		got, err := repo.SmartScanInFlight(context.Background(), name)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}

	mock.ExpectQuery("FROM scan_jobs sj").WillReturnError(dbErr)
	_, err := repo.SmartScanInFlight(context.Background(), name)
	require.ErrorIs(t, err, dbErr)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSmartScanRepository_FailUnqueuedScan(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewSmartScanRepository(database)
	id := uuid.New()
	dbErr := errors.New("connection reset")

	mock.ExpectExec(`UPDATE scan_jobs\s+SET status = 'failed'.*`+
		`WHERE id = \$1 AND status = 'pending' AND queued_at IS NULL`).
		WithArgs(id, UnqueuedSmartScanMessage).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, repo.FailUnqueuedScan(context.Background(), id))

	mock.ExpectExec("UPDATE scan_jobs").WillReturnError(dbErr)
	require.ErrorIs(t, repo.FailUnqueuedScan(context.Background(), id), dbErr)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSmartScanRepository_HostChecks(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewSmartScanRepository(database)
	hostID := uuid.New()
	dbErr := errors.New("connection reset")

	mock.ExpectQuery("SELECT 1 FROM \\(\\s+SELECT DISTINCT ON \\(host_id, port.*FROM port_scans.*\\) cps\\s+" +
		"WHERE host_id = \\$1 AND state = 'open'").
		WithArgs(hostID).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	open, err := repo.HostHasOpenPorts(context.Background(), hostID)
	require.NoError(t, err)
	assert.True(t, open)

	mock.ExpectQuery("SELECT 1 FROM port_banners\\s+WHERE host_id = \\$1 " +
		"AND service IS NOT NULL AND service != ''\\s+AND NOT service_guessed").
		WithArgs(hostID).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	identified, err := repo.HostHasIdentifiedServices(context.Background(), hostID)
	require.NoError(t, err)
	assert.False(t, identified)

	mock.ExpectQuery("FROM port_scans").WillReturnError(dbErr)
	_, err = repo.HostHasOpenPorts(context.Background(), hostID)
	require.ErrorIs(t, err, dbErr)

	mock.ExpectQuery("FROM port_banners").WillReturnError(dbErr)
	_, err = repo.HostHasIdentifiedServices(context.Background(), hostID)
	require.ErrorIs(t, err, dbErr)

	require.NoError(t, mock.ExpectationsWereMet())
}
