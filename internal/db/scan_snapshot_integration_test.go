//go:build integration

package db

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

// PostgreSQL takes the snapshots it gave, and tells one from its future.
func TestCheckScanSnapshot_AgainstPostgreSQL(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := t.Context()
	database, cleanup, err := setupCleanMigrationDatabase(ctx, testDBConfig(), t)
	require.NoError(t, err)
	t.Cleanup(cleanup)
	repo := NewHostRepository(database)

	snapshot, err := repo.ScanSnapshot(ctx)
	require.NoError(t, err)
	require.True(t, wellFormedSnapshot(snapshot), "PostgreSQL wrote %q", snapshot)
	require.NoError(t, repo.CheckScanSnapshot(ctx, snapshot))

	var xmax uint64
	require.NoError(t, database.GetContext(ctx, &xmax, `SELECT pg_snapshot_xmax(pg_current_snapshot())::text::bigint`))
	ahead := fmt.Sprintf("%d:%d:", xmax+1000, xmax+1000)
	err = repo.CheckScanSnapshot(ctx, ahead)
	require.Error(t, err)
	assert.True(t, errors.IsCode(err, errors.CodeValidation))

	// The oldest snapshot there can be, and one with transactions in progress.
	require.NoError(t, repo.CheckScanSnapshot(ctx, "1:1:"))
	require.NoError(t, repo.CheckScanSnapshot(ctx, "3:9:3,5,5,8"))
}
