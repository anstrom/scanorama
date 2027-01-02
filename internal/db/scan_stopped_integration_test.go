//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The stopped filter must select exactly the scans that report Stopped.
func TestListScans_StoppedFilterAgreesWithScan(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewScanRepository(database)
	name := "stopped-" + uuid.NewString()[:8]

	create := func(status string) uuid.UUID {
		t.Helper()
		scan, err := repo.CreateScan(ctx, CreateScanInput{
			Name: name, Targets: []string{"192.0.2.1"}, ScanType: "connect", Ports: "80",
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = repo.DeleteScan(context.Background(), scan.ID) })
		_, err = database.ExecContext(ctx, `UPDATE scan_jobs SET status = $2::text, queued_at = NOW(),
			started_at = CASE WHEN $2::text = 'pending' THEN NULL ELSE NOW() END,
			completed_at = CASE WHEN $2::text = 'completed' THEN NOW() END WHERE id = $1`, scan.ID, status)
		require.NoError(t, err)
		return scan.ID
	}
	running, waiting, failed := create("running"), create("pending"), create("running")
	completed := create("completed")
	require.NoError(t, repo.StopScan(ctx, running))
	require.NoError(t, repo.StopScan(ctx, waiting))
	require.NoError(t, repo.StopScan(ctx, failed, "timed out"))

	list := func(filters ScanFilters, stopped bool) []uuid.UUID {
		t.Helper()
		filters.Search = name
		scans, total, err := repo.ListScans(ctx, filters, 0, 100)
		require.NoError(t, err)
		assert.EqualValues(t, len(scans), total)
		ids := make([]uuid.UUID, 0, len(scans))
		for _, scan := range scans {
			assert.Equal(t, stopped, scan.Stopped(), scan.ID)
			ids = append(ids, scan.ID)
		}
		return ids
	}
	yes, no := true, false
	assert.ElementsMatch(t, []uuid.UUID{running, waiting}, list(ScanFilters{Stopped: &yes}, true))
	assert.ElementsMatch(t, []uuid.UUID{failed, completed}, list(ScanFilters{Stopped: &no}, false))
	assert.ElementsMatch(t, []uuid.UUID{failed}, list(ScanFilters{Status: "failed", Stopped: &no}, false))
}
