package db

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const wantAutoQueuedCountSQL = `
	SELECT COUNT(*) FROM scan_jobs sj WHERE sj.source = $1 AND sj.execution_details->'scan_targets' @>
	jsonb_build_array($2::text) AND sj.created_at >= $3`

func TestSmartScanRepository_SuggestionCounts(t *testing.T) {
	database, mock := newMockDB(t)
	mock.ExpectQuery("AS no_os_info.*AS no_ports.*AS no_services.*FROM hosts LEFT JOIN LATERAL").
		WillReturnRows(sqlmock.NewRows(
			[]string{"no_os_info", "no_ports", "no_services", "stale", "well_known", "total"},
		).AddRow(4, 3, 2, 1, 6, 20))

	got, err := NewSmartScanRepository(database).SuggestionCounts(context.Background(), "10.0.0.0/24")

	require.NoError(t, err)
	assert.Equal(t, SmartScanSuggestionCounts{
		NoOSInfo: 4, NoPorts: 3, NoServices: 2, Stale: 1, WellKnown: 6, Total: 20,
	}, got)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSmartScanRepository_SuggestionCounts_Error(t *testing.T) {
	database, mock := newMockDB(t)
	dbErr := errors.New("connection reset")
	mock.ExpectQuery("FROM hosts").WillReturnError(dbErr)

	_, err := NewSmartScanRepository(database).SuggestionCounts(context.Background(), "")

	require.ErrorIs(t, err, dbErr)
	assert.Contains(t, err.Error(), "failed to query suggestion counts")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSmartScanRepository_UpHostsByOSFamily(t *testing.T) {
	database, mock := newMockDB(t)
	expectNoOSObservations(mock)
	mock.ExpectQuery("FROM hosts LEFT JOIN LATERAL .* GROUP BY family ORDER BY host_count DESC").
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
		expectNoOSObservations(mock)
		mock.ExpectQuery("FROM hosts").WillReturnError(dbErr)

		_, err := NewSmartScanRepository(database).UpHostsByOSFamily(context.Background())

		require.ErrorIs(t, err, dbErr)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("unreadable row", func(t *testing.T) {
		database, mock := newMockDB(t)
		expectNoOSObservations(mock)
		mock.ExpectQuery("FROM hosts").
			WillReturnRows(sqlmock.NewRows([]string{"os_family", "host_count"}).AddRow("linux", "many"))

		got, err := NewSmartScanRepository(database).UpHostsByOSFamily(context.Background())

		require.Error(t, err)
		assert.Nil(t, got)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("iteration", func(t *testing.T) {
		database, mock := newMockDB(t)
		expectNoOSObservations(mock)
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
	AND (NOT $8 OR COALESCE(sj.error_message, '') NOT LIKE $7
	OR sj.created_at >= NOW() - INTERVAL '1 day'))))) )`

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

func TestSmartScanRepository_Knowledge(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewSmartScanRepository(database)
	for _, n := range []int{1, 5000} {
		ids := make([]uuid.UUID, n)
		for i := range ids {
			ids[i] = uuid.New()
		}
		expectNoOSObservations(mock)
		mock.ExpectQuery("FROM hosts LEFT JOIN LATERAL .* WHERE hosts.id = ANY").
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "family", "name", "accuracy", "due", "taken", "active", "ports", "services", "adapter_vendor",
			}).
				AddRow(ids[0], "Linux", nil, 90, false, false, false, true, false, "Example"))
		got, err := repo.Knowledge(t.Context(), ids)
		require.NoError(t, err)
		assert.True(t, got[ids[0]].HasOpenPorts)
		assert.False(t, got[ids[0]].HasServices)
		assert.Equal(t, "Example", got[ids[0]].AdapterVendor)
	}
	require.NoError(t, mock.ExpectationsWereMet())
}

// A single client statement can still scan the entire jobs table per host.
// Both flags must use the same independent set of eligible job names.
func TestScanKnowledgeReadsJobsOnce(t *testing.T) {
	for _, ids := range [][]uuid.UUID{nil, {uuid.New()}} {
		query := scanKnowledgeSQL(&sqlArgs{}, evidenceWindow{}, ids)
		jobs, hosts, ok := strings.Cut(query, "SELECT hosts.id,")
		require.True(t, ok)
		assert.Contains(t, jobs, "os_jobs AS MATERIALIZED")
		assert.Equal(t, 1, strings.Count(jobs, "FROM scan_jobs"))
		assert.NotContains(t, hosts, "scan_jobs")
		assert.Contains(t, hosts, "IN (SELECT name FROM os_jobs) AS os_taken")
		assert.Contains(t, hosts, "IN (SELECT name FROM os_jobs WHERE in_flight) AS os_in_flight")
	}
}
