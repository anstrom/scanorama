//go:build integration

package db

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestListScans_Unresolved(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewScanRepository(database)
	name := "unresolved-" + uuid.NewString()[:8]

	// run records a scan that ended hoursAgo hours ago, after running a minute.
	run := func(status, message string, hoursAgo int, targets ...string) uuid.UUID {
		t.Helper()
		scan, err := repo.CreateScan(ctx, CreateScanInput{
			Name: name, Targets: targets, ScanType: "connect", Ports: "80",
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = repo.DeleteScan(context.Background(), scan.ID) })
		ended := time.Now().Add(-time.Duration(hoursAgo) * time.Hour)
		_, err = database.ExecContext(ctx,
			`UPDATE scan_jobs SET status = $2, error_message = NULLIF($3, ''), started_at = $4, completed_at = $5
			 WHERE id = $1`, scan.ID, status, message, ended.Add(-time.Minute), ended)
		require.NoError(t, err)
		return scan.ID
	}

	open := run("failed", "timed out", 3, "10.212.0.1")
	run("completed", "", 5, "10.212.0.1") // before the failure
	noReason := run("failed", "", 2, "10.212.0.2")
	run("completed", "", 1, "10.212.0.2", "10.212.0.3") // other targets
	run("failed", "timed out", 4, "10.212.0.4", "10.212.0.5")
	run("completed", "", 2, "10.212.0.5", "10.212.0.4") // the same, in another order
	run("failed", scanStoppedMessage, 1, "10.212.0.6")
	run("failed", scanCancelledMessage, 1, "10.212.0.7")
	run("failed", "timed out", 25, "10.212.0.8")

	got, total, err := repo.ListScans(ctx, ScanFilters{Unresolved: true, Search: name}, 0, 100)
	require.NoError(t, err)
	assert.EqualValues(t, 2, total)
	ids := make([]uuid.UUID, 0, len(got))
	for _, s := range got {
		ids = append(ids, s.ID)
	}
	assert.ElementsMatch(t, []uuid.UUID{open, noReason}, ids)
}

func TestListDiscoveryJobs_Unresolved(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewDiscoveryRepository(database)

	// run records a scheduled run, which has no start time.
	run := func(status, message string, hoursAgo int, cidr string) uuid.UUID {
		t.Helper()
		id := uuid.New()
		ended := time.Now().Add(-time.Duration(hoursAgo) * time.Hour)
		_, err := database.ExecContext(ctx,
			`INSERT INTO discovery_jobs (id, network, method, status, error_message, created_at, completed_at)
			 VALUES ($1, $2::cidr, 'tcp', $3, NULLIF($4, ''), $5, $6)`,
			id, cidr, status, message, ended.Add(-time.Minute), ended)
		require.NoError(t, err)
		t.Cleanup(func() {
			_, _ = database.ExecContext(context.Background(), `DELETE FROM discovery_jobs WHERE id = $1`, id)
		})
		return id
	}

	open := run("failed", "nmap failed", 3, "127.11.1.0/24")
	run("completed", "", 5, "127.11.1.0/24") // before the failure
	excluded := []uuid.UUID{
		run("failed", "nmap failed", 4, "127.11.2.0/24"),
		run("failed", DiscoveryStoppedByUser, 1, "127.11.3.0/24"),
		run("failed", "nmap failed", 25, "127.11.4.0/24"),
	}
	run("completed", "", 2, "127.11.2.0/24")

	// Created before the successful run but failed after it without ever
	// running, so it has no start time: that success does not resolve it.
	neverRan := run("failed", "job queue unavailable", 1, "127.11.5.0/24")
	_, err := database.ExecContext(ctx,
		`UPDATE discovery_jobs SET created_at = NOW() - INTERVAL '3 hours' WHERE id = $1`, neverRan)
	require.NoError(t, err)
	run("completed", "", 2, "127.11.5.0/24")

	got, total, err := repo.ListDiscoveryJobs(ctx, DiscoveryFilters{Unresolved: true}, 0, 100)
	require.NoError(t, err)
	assert.EqualValues(t, len(got), total)
	ids := make([]uuid.UUID, 0, len(got))
	for _, j := range got {
		ids = append(ids, j.ID)
	}
	assert.Contains(t, ids, open)
	assert.Contains(t, ids, neverRan)
	for _, id := range excluded {
		assert.NotContains(t, ids, id)
	}
}
