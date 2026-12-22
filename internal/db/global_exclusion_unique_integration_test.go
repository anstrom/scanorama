//go:build integration

package db

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

// TestMigration071_GlobalExclusionUnique disables the duplicate global
// exclusions already stored, keeping the oldest, and rejects new ones.
func TestMigration071_GlobalExclusionUnique(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}
	ctx := context.Background()
	database, cleanup, err := setupCleanMigrationDatabase(ctx, testDBConfig(), t)
	if err != nil {
		t.Skipf("cannot set up scratch database: %v", err)
	}
	t.Cleanup(cleanup)

	const migration071 = "071_global_exclusion_unique.sql"
	migrator := applyMigrationsBefore(ctx, t, database, migration071)
	_, err = database.ExecContext(ctx, `
		INSERT INTO network_exclusions (excluded_cidr, reason, created_at) VALUES
			('192.0.2.0/24', 'second', NOW()),
			('192.0.2.0/24', 'first', NOW() - INTERVAL '1 day'),
			('198.51.100.0/24', 'other', NOW())`)
	require.NoError(t, err)

	require.NoError(t, migrator.executeMigration(ctx, database.DB, migration071))

	repo := NewNetworkRepository(database)
	got, err := repo.ListExclusions(ctx, nil)
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.NotNil(t, got[0].Reason)
	assert.Equal(t, "first", *got[0].Reason)

	_, err = repo.InsertExclusion(ctx, nil, "192.0.2.0/24", "")
	assert.True(t, apierrors.IsConflict(err), "got %v", err)

	// Disabled duplicates don't block, and neither does a network's own range.
	_, err = database.ExecContext(ctx,
		`UPDATE network_exclusions SET enabled = false WHERE excluded_cidr = '192.0.2.0/24'`)
	require.NoError(t, err)
	_, err = repo.InsertExclusion(ctx, nil, "192.0.2.0/24", "")
	require.NoError(t, err)

	var networkID string
	require.NoError(t, database.QueryRowContext(ctx,
		`INSERT INTO networks (name, cidr) VALUES ('dup', '192.0.2.0/24') RETURNING id`).Scan(&networkID))
	_, err = database.ExecContext(ctx,
		`INSERT INTO network_exclusions (network_id, excluded_cidr) VALUES ($1, '192.0.2.0/24')`, networkID)
	require.NoError(t, err)
}

// A duplicate being inserted while the migration runs must not abort it: the
// migration waits for the insert, then disables the extra copy.
func TestMigration071_GlobalExclusionUnique_ConcurrentInsert(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	database, cleanup, err := setupCleanMigrationDatabase(ctx, testDBConfig(), t)
	if err != nil {
		t.Skipf("cannot set up scratch database: %v", err)
	}
	t.Cleanup(cleanup)

	const migration071 = "071_global_exclusion_unique.sql"
	migrator := applyMigrationsBefore(ctx, t, database, migration071)
	const insert = `INSERT INTO network_exclusions (excluded_cidr) VALUES ('192.0.2.0/24')`
	_, err = database.ExecContext(ctx, insert)
	require.NoError(t, err)

	database.SetMaxOpenConns(3) // the insert, the migration and the lock probe
	tx, err := database.BeginTxx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, insert)
	require.NoError(t, err)

	migrated := make(chan error, 1)
	go func() { migrated <- migrator.executeMigration(ctx, database.DB, migration071) }()

	require.Eventually(t, func() bool {
		var waiting bool
		err := database.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks
			WHERE relation = 'network_exclusions'::regclass AND NOT granted)`).Scan(&waiting)
		return err == nil && waiting
	}, 10*time.Second, 10*time.Millisecond, "the migration never waited for the insert")
	require.NoError(t, tx.Commit())
	require.NoError(t, <-migrated)

	got, err := NewNetworkRepository(database).ListExclusions(ctx, nil)
	require.NoError(t, err)
	assert.Len(t, got, 1)
}
