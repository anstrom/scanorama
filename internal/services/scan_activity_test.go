package services

import (
	"context"
	stderrors "errors"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
)

func TestFillScanActivityDays(t *testing.T) {
	since := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	rows := []db.ScanActivityDay{
		{Date: "2026-12-08", Completed: 4, Failed: 1},
		{Date: "2026-12-10", Failed: 3, Running: 2},
	}

	got := fillScanActivityDays(rows, since, 4)

	assert.Equal(t, []db.ScanActivityDay{
		{Date: "2026-12-08", Completed: 4, Failed: 1},
		{Date: "2026-12-09"},
		{Date: "2026-12-10", Failed: 3, Running: 2},
		{Date: "2026-12-11"},
	}, got)
}

func TestScanService_GetScanActivity(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	t.Run("queries from the start of the window and fills every day", func(t *testing.T) {
		var gotSince time.Time
		repo := &mockScanRepo{
			getScanActivity: func(_ context.Context, since time.Time) ([]db.ScanActivityDay, error) {
				gotSince = since
				return []db.ScanActivityDay{{Date: since.Format(time.DateOnly), Completed: 2}}, nil
			},
		}

		before := time.Now().UTC().Format(time.DateOnly)
		days, err := NewScanService(repo, logger).GetScanActivity(context.Background(), 7)
		after := time.Now().UTC().Format(time.DateOnly)

		require.NoError(t, err)
		require.Len(t, days, 7)
		assert.Contains(t, []string{before, after}, days[6].Date, "window ends today")
		assert.Equal(t, gotSince.Format(time.DateOnly), days[0].Date)
		assert.Equal(t, 2, days[0].Completed)
		assert.Equal(t, time.UTC, gotSince.Location())
		assert.Zero(t, gotSince.Hour(), "window starts at UTC midnight")
	})

	t.Run("rejects out-of-range days", func(t *testing.T) {
		svc := NewScanService(&mockScanRepo{}, logger)
		for _, d := range []int{0, -1, MaxScanActivityDays + 1} {
			_, err := svc.GetScanActivity(context.Background(), d)
			require.Error(t, err)
			assert.True(t, errors.IsCode(err, errors.CodeValidation), "days=%d", d)
		}
	})

	t.Run("wraps repository errors", func(t *testing.T) {
		repo := &mockScanRepo{
			getScanActivity: func(context.Context, time.Time) ([]db.ScanActivityDay, error) {
				return nil, stderrors.New("db down")
			},
		}

		_, err := NewScanService(repo, logger).GetScanActivity(context.Background(), 7)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "db down")
	})
}
