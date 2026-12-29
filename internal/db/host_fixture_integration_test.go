//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// addFixtureHost inserts a host at a documentation address and removes it
// when the test ends.
func addFixtureHost(t *testing.T, database *DB, ip string) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	_, err := database.ExecContext(ctx, `DELETE FROM hosts WHERE ip_address = $1::inet`, ip)
	require.NoError(t, err)
	var id uuid.UUID
	require.NoError(t, database.QueryRowContext(ctx,
		`INSERT INTO hosts (ip_address, status) VALUES ($1::inet, 'up') RETURNING id`, ip).Scan(&id))
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(), `DELETE FROM hosts WHERE id = $1`, id)
	})
	return id
}
