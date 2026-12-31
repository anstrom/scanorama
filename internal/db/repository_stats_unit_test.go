package db

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var errStatsQuery = errors.New("query failed")

func TestStatsRepository_HostsByStatus(t *testing.T) {
	database, mock := newMockDB(t)
	mock.ExpectQuery("SELECT status, COUNT\\(\\*\\) FROM hosts h GROUP BY status").
		WillReturnRows(sqlmock.NewRows([]string{"status", "count"}).AddRow("up", 10).AddRow("down", 3))

	got, err := NewStatsRepository(database).HostsByStatus(context.Background())

	require.NoError(t, err)
	assert.Equal(t, map[string]int{"up": 10, "down": 3}, got)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestStatsRepository_HostsByStatus_Empty(t *testing.T) {
	database, mock := newMockDB(t)
	mock.ExpectQuery("SELECT status, COUNT").WillReturnRows(sqlmock.NewRows([]string{"status", "count"}))

	got, err := NewStatsRepository(database).HostsByStatus(context.Background())

	require.NoError(t, err)
	assert.NotNil(t, got)
	assert.Empty(t, got)
	require.NoError(t, mock.ExpectationsWereMet())
}

func expectNoOSObservations(mock sqlmock.Sqlmock) {
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT hosts.id FROM hosts WHERE .*os_source").
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectRollback()
}

func expectKnowledgeBegin(mock sqlmock.Sqlmock) {
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT transaction_timestamp").
		WillReturnRows(sqlmock.NewRows([]string{"time"}).AddRow(time.Now()))
}

func expectKnowledgeMembers(mock sqlmock.Sqlmock) {
	mock.ExpectQuery("WITH decisions AS MATERIALIZED").WillReturnRows(sqlmock.NewRows([]string{"host", "member"}))
}

func expectNoHostScore(mock sqlmock.Sqlmock) {
	mock.ExpectQuery("SELECT snapshot FROM identity_schedules").WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery("SELECT h.id, CASE WHEN h.ip_vacated").WillReturnRows(sqlmock.NewRows([]string{"id"}))
	expectEmptyScoreInputs(mock)
	mock.ExpectRollback()
}

func expectKnowledgeStats(mock sqlmock.Sqlmock) {
	expectKnowledgeBegin(mock)
	expectKnowledgeMembers(mock)
	mock.ExpectQuery("SELECT id FROM hosts").WillReturnRows(sqlmock.NewRows([]string{"id"}))
}

func expectEmptyInventory(mock sqlmock.Sqlmock) {
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT hosts.id FROM hosts WHERE TRUE").
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectRollback()
}

func TestStatsRepository_HostsByOSFamily(t *testing.T) {
	database, mock := newMockDB(t)
	expectEmptyInventory(mock)
	mock.ExpectQuery("AS family, COUNT.*FROM hosts h GROUP BY 1 HAVING .* IS NOT NULL ORDER BY cnt DESC, family").
		WillReturnRows(sqlmock.NewRows([]string{"family", "cnt"}).AddRow("Linux", 8).AddRow("Unknown", 5))

	got, err := NewStatsRepository(database).HostsByOSFamily(context.Background())

	require.NoError(t, err)
	assert.Equal(t, []OSFamilyCount{{Family: "Linux", Count: 8}, {Family: OSFamilyUnknown, Count: 5}}, got)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestStatsRepository_TopOpenPorts(t *testing.T) {
	database, mock := newMockDB(t)
	mock.ExpectQuery(exactSQL(`SELECT port, COUNT(DISTINCT host_id) AS cnt FROM ` + currentPortScans + ` cps
		WHERE state = 'open' GROUP BY port ORDER BY cnt DESC, port LIMIT 5`)).
		WillReturnRows(sqlmock.NewRows([]string{"port", "cnt"}).AddRow(80, 12).AddRow(443, 9))

	got, err := NewStatsRepository(database).TopOpenPorts(context.Background())

	require.NoError(t, err)
	assert.Equal(t, []PortCount{{Port: 80, Count: 12}, {Port: 443, Count: 9}}, got)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestStatsRepository_HostsByDeviceType(t *testing.T) {
	database, mock := newMockDB(t)
	mock.ExpectQuery("SELECT COALESCE\\(device_type, 'unknown'\\) AS device_type, " +
		"COUNT\\(\\*\\) AS cnt FROM hosts h\\s+GROUP BY 1 ORDER BY cnt DESC, device_type").
		WillReturnRows(sqlmock.NewRows([]string{"device_type", "cnt"}).AddRow("server", 6).AddRow("unknown", 4))

	got, err := NewStatsRepository(database).HostsByDeviceType(context.Background())

	require.NoError(t, err)
	assert.Equal(t, []DeviceTypeCount{{DeviceType: "server", Count: 6}, {DeviceType: "unknown", Count: 4}}, got)
	require.NoError(t, mock.ExpectationsWereMet())
}

// Slices that end up JSON-encoded must be empty, not nil, when no row matches.
func TestStatsRepository_EmptyListsAreNotNil(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewStatsRepository(database)
	ctx := context.Background()

	expectEmptyInventory(mock)
	mock.ExpectQuery("SELECT COALESCE.*AS family").WillReturnRows(sqlmock.NewRows([]string{"family", "cnt"}))
	families, err := repo.HostsByOSFamily(ctx)
	require.NoError(t, err)
	assert.Equal(t, []OSFamilyCount{}, families)

	mock.ExpectQuery("SELECT port").WillReturnRows(sqlmock.NewRows([]string{"port", "cnt"}))
	ports, err := repo.TopOpenPorts(ctx)
	require.NoError(t, err)
	assert.Equal(t, []PortCount{}, ports)

	mock.ExpectQuery("SELECT COALESCE").WillReturnRows(sqlmock.NewRows([]string{"device_type", "cnt"}))
	types, err := repo.HostsByDeviceType(ctx)
	require.NoError(t, err)
	assert.Equal(t, []DeviceTypeCount{}, types)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestStatsRepository_StaleHostCount(t *testing.T) {
	database, mock := newMockDB(t)
	mock.ExpectQuery("SELECT COUNT\\(\\*\\) FROM hosts.*INTERVAL '7 days' AND status != 'gone'").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))

	got, err := NewStatsRepository(database).StaleHostCount(context.Background())

	require.NoError(t, err)
	assert.Equal(t, 2, got)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestStatsRepository_AvgScanDurationSeconds(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewStatsRepository(database)

	mock.ExpectQuery("SELECT AVG\\(EXTRACT.*FROM scan_jobs.*INTERVAL '30 days'").
		WillReturnRows(sqlmock.NewRows([]string{"avg"}).AddRow(45.5))
	got, err := repo.AvgScanDurationSeconds(context.Background())
	require.NoError(t, err)
	assert.InDelta(t, 45.5, got, 0.001)

	// No completed scans: AVG is NULL and reads as 0.
	mock.ExpectQuery("SELECT AVG").WillReturnRows(sqlmock.NewRows([]string{"avg"}).AddRow(nil))
	got, err = repo.AvgScanDurationSeconds(context.Background())
	require.NoError(t, err)
	assert.Zero(t, got)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestStatsRepository_KnowledgeScoreStats(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewStatsRepository(database)
	cols := []string{"avg", "d0", "d25", "d50", "d75"}

	expectKnowledgeStats(mock)
	mock.ExpectQuery("AVG\\(knowledge_score\\),\\s+" +
		"COUNT\\(\\*\\) FILTER \\(WHERE knowledge_score < 25\\),\\s+" +
		"COUNT\\(\\*\\) FILTER \\(WHERE knowledge_score >= 25 AND knowledge_score < 50\\),\\s+" +
		"COUNT\\(\\*\\) FILTER \\(WHERE knowledge_score >= 50 AND knowledge_score < 75\\),\\s+" +
		"COUNT\\(\\*\\) FILTER \\(WHERE knowledge_score >= 75\\)\\s+FROM").
		WillReturnRows(sqlmock.NewRows(cols).AddRow(60.0, 2, 3, 5, 4))
	mock.ExpectRollback()
	got, err := repo.KnowledgeScoreStats(context.Background())
	require.NoError(t, err)
	assert.Equal(t, KnowledgeScoreStats{Average: 60, Band0to25: 2, Band25to50: 3, Band50to75: 5, Band75to100: 4}, got)

	// No hosts: AVG is NULL and reads as 0.
	expectKnowledgeStats(mock)
	mock.ExpectQuery("AVG\\(knowledge_score\\)").WillReturnRows(sqlmock.NewRows(cols).AddRow(nil, 0, 0, 0, 0))
	mock.ExpectRollback()
	got, err = repo.KnowledgeScoreStats(context.Background())
	require.NoError(t, err)
	assert.Equal(t, KnowledgeScoreStats{}, got)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestStatsRepository_QueryErrorsAreWrapped(t *testing.T) {
	ctx := context.Background()
	calls := map[string]func(*StatsRepository) error{
		"HostsByStatus":     func(r *StatsRepository) error { _, err := r.HostsByStatus(ctx); return err },
		"HostsByOSFamily":   func(r *StatsRepository) error { _, err := r.HostsByOSFamily(ctx); return err },
		"TopOpenPorts":      func(r *StatsRepository) error { _, err := r.TopOpenPorts(ctx); return err },
		"HostsByDeviceType": func(r *StatsRepository) error { _, err := r.HostsByDeviceType(ctx); return err },
		"MACConflictCounts": func(r *StatsRepository) error { _, _, err := r.MACConflictCounts(ctx); return err },
		"StaleHostCount":    func(r *StatsRepository) error { _, err := r.StaleHostCount(ctx); return err },
		"AvgScanDurationSeconds": func(r *StatsRepository) error {
			_, err := r.AvgScanDurationSeconds(ctx)
			return err
		},
		"KnowledgeScoreStats": func(r *StatsRepository) error { _, err := r.KnowledgeScoreStats(ctx); return err },
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			database, mock := newMockDB(t)
			if name == "HostsByOSFamily" {
				expectEmptyInventory(mock)
			}
			if name == "KnowledgeScoreStats" {
				expectKnowledgeStats(mock)
			}
			mock.ExpectQuery("SELECT").WillReturnError(errStatsQuery)
			if name == "KnowledgeScoreStats" {
				mock.ExpectRollback()
			}

			err := call(NewStatsRepository(database))

			require.ErrorIs(t, err, errStatsQuery)
			assert.NotEqual(t, errStatsQuery.Error(), err.Error(), "error should carry context")
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestStatsRepository_ScanErrorIsReturned(t *testing.T) {
	database, mock := newMockDB(t)
	mock.ExpectQuery("SELECT status, COUNT").
		WillReturnRows(sqlmock.NewRows([]string{"status", "count"}).AddRow("up", "not-a-number"))

	_, err := NewStatsRepository(database).HostsByStatus(context.Background())

	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}
