//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDiscoveryMethodNamesMigration pins migration 042 (#1282): networks may
// use dns, and rows stored with tcp_connect are rewritten to tcp. The
// migration has already run on the test database, so the test re-runs it in
// a transaction it rolls back, leaving other tests' rows alone.
func TestDiscoveryMethodNamesMigration(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()

	migration, err := migrationFiles.ReadFile("043_discovery_method_names.sql")
	require.NoError(t, err)

	tx, err := database.BeginTxx(ctx, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })

	var jobUpdatedAt string
	var jobID string
	require.NoError(t, tx.QueryRowContext(ctx, `
		INSERT INTO discovery_jobs (network, method, updated_at)
		VALUES ('198.18.43.0/24', 'tcp_connect', '2020-01-01T00:00:00Z')
		RETURNING id, updated_at::text`,
	).Scan(&jobID, &jobUpdatedAt))
	var hostID string
	require.NoError(t, tx.QueryRowContext(ctx, `
		INSERT INTO hosts (ip_address, discovery_method) VALUES ('198.18.43.7', 'tcp_connect')
		RETURNING id`,
	).Scan(&hostID))

	_, err = tx.ExecContext(ctx, string(migration))
	require.NoError(t, err)

	var method, updatedAt string
	require.NoError(t, tx.QueryRowContext(ctx,
		`SELECT method, updated_at::text FROM discovery_jobs WHERE id = $1`, jobID,
	).Scan(&method, &updatedAt))
	assert.Equal(t, "tcp", method)
	assert.Equal(t, jobUpdatedAt, updatedAt, "renaming the method must not touch updated_at")

	require.NoError(t, tx.QueryRowContext(ctx,
		`SELECT discovery_method FROM hosts WHERE id = $1`, hostID,
	).Scan(&method))
	assert.Equal(t, "tcp", method)

	_, err = tx.ExecContext(ctx, `
		INSERT INTO networks (name, cidr, discovery_method)
		VALUES ('test-042-dns', '198.18.43.0/24', 'dns')`)
	require.NoError(t, err, "networks accept dns")

	_, err = tx.ExecContext(ctx, `SAVEPOINT bad_method`)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, `
		INSERT INTO networks (name, cidr, discovery_method)
		VALUES ('test-042-alias', '198.18.44.0/24', 'tcp_connect')`)
	assert.Error(t, err, "networks store only canonical names")
}
