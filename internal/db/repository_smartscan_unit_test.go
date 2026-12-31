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

const wantAutoQueuedCountSQL = `
	SELECT COUNT(*) FROM scan_jobs sj WHERE sj.source = $1 AND sj.smart_stage IS NOT NULL
	AND sj.stage_address = $2::inet AND
	sj.address_period = address_period($2::inet) AND sj.created_at >= $3`

func TestSmartScanRepository_SuggestionCounts(t *testing.T) {
	database, mock := newMockDB(t)
	mock.ExpectBegin()
	mock.ExpectQuery("WHERE hosts.ip_address <<=").WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectRollback()
	got, err := NewSmartScanRepository(database).SuggestionCounts(t.Context(), "192.0.2.0/24")
	require.NoError(t, err)
	assert.Zero(t, got)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSmartScanRepository_SuggestionCounts_Error(t *testing.T) {
	database, mock := newMockDB(t)
	dbErr := errors.New("connection reset")
	mock.ExpectBegin()
	mock.ExpectQuery("FROM hosts").WillReturnError(dbErr)
	mock.ExpectRollback()

	_, err := NewSmartScanRepository(database).SuggestionCounts(context.Background(), "")

	require.Error(t, err)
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

func TestSmartScanStageChecks(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewSmartScanRepository(database)
	key := StageKey{Address: "192.0.2.5", Stage: StageOS}
	dbErr := errors.New("connection reset")
	mock.ExpectQuery("FROM scan_jobs sj").WillReturnError(dbErr)
	_, err := repo.SmartScanStageTaken(t.Context(), key, time.Now())
	require.ErrorIs(t, err, dbErr)
	mock.ExpectQuery("FROM scan_jobs sj").WillReturnError(dbErr)
	_, err = repo.SmartScanInFlight(t.Context(), key)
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

func expectEmptyScoreInputs(mock sqlmock.Sqlmock) {
	cols := []string{"id", "device_type", "regular_scan", "no_open_found", "open_ports", "identified_ports"}
	mock.ExpectQuery("AS regular_scan").WillReturnRows(sqlmock.NewRows(cols))
}

func TestSmartScanRepository_Knowledge(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewSmartScanRepository(database)
	for _, n := range []int{1, 5000} {
		ids := make([]uuid.UUID, n)
		for i := range ids {
			ids[i] = uuid.New()
		}
		mock.ExpectBegin()
		mock.ExpectQuery("WHERE hosts.id = ANY").WillReturnRows(sqlmock.NewRows(make([]string, 27)).
			AddRow(ids[0], "up", false, false, time.Now(), false,
				nil, nil, nil, nil, nil, nil, nil, nil,
				0, false, false, "Example", false, false, "Linux", nil, false, true, true, "{443}", false))
		expectEmptyScoreInputs(mock)
		mock.ExpectQuery("FROM scan_jobs sj").WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectRollback()
		got, err := repo.Knowledge(t.Context(), ids)
		require.NoError(t, err)
		assert.True(t, got[ids[0]].HasOpenPorts)
		assert.True(t, got[ids[0]].NeedsRegularPortScan)
		assert.Equal(t, []int64{443}, got[ids[0]].OpenTCPPorts)
		assert.False(t, got[ids[0]].HasServices)
		assert.Equal(t, "Example", got[ids[0]].Evidence.Vendor)
	}
	require.NoError(t, mock.ExpectationsWereMet())
}
