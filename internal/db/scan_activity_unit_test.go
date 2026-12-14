package db

import (
	"context"
	"errors"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScanRepository_GetScanActivity(t *testing.T) {
	since := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)

	t.Run("returns counts per day", func(t *testing.T) {
		database, mock := newMockDB(t)
		mock.ExpectQuery(`FROM scan_jobs\s+` +
			`WHERE started_at >= \$1 OR \(started_at IS NULL AND created_at >= \$1\)\s+GROUP BY day`).
			WithArgs(since).
			WillReturnRows(sqlmock.NewRows([]string{"day", "completed", "failed", "running"}).
				AddRow("2026-12-08", 4, 1, 0).
				AddRow("2026-12-10", 0, 3, 2))

		days, err := NewScanRepository(database).GetScanActivity(context.Background(), since)

		require.NoError(t, err)
		assert.Equal(t, []ScanActivityDay{
			{Date: "2026-12-08", Completed: 4, Failed: 1},
			{Date: "2026-12-10", Failed: 3, Running: 2},
		}, days)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("no rows returns empty slice", func(t *testing.T) {
		database, mock := newMockDB(t)
		mock.ExpectQuery(`FROM scan_jobs`).
			WillReturnRows(sqlmock.NewRows([]string{"day", "completed", "failed", "running"}))

		days, err := NewScanRepository(database).GetScanActivity(context.Background(), since)

		require.NoError(t, err)
		assert.NotNil(t, days)
		assert.Empty(t, days)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("query error", func(t *testing.T) {
		database, mock := newMockDB(t)
		mock.ExpectQuery(`FROM scan_jobs`).WillReturnError(errors.New("boom"))

		_, err := NewScanRepository(database).GetScanActivity(context.Background(), since)

		require.Error(t, err)
		assert.NoError(t, mock.ExpectationsWereMet())
	})
}
