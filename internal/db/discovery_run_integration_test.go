//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func newDiscoveryRun(ctx context.Context, t *testing.T, database *DB) uuid.UUID {
	t.Helper()
	id := uuid.New()
	_, err := database.ExecContext(ctx,
		`INSERT INTO discovery_jobs (id, network, method) VALUES ($1, '192.0.2.0/24', 'ping')`, id)
	require.NoError(t, err)
	return id
}
