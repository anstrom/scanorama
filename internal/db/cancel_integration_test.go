//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// IsCanceled tells the causes of SQLSTATE 57014 apart by the server's message,
// so check both against a real server.
func TestIsCanceled_ServerMessages(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()

	_, err := database.ExecContext(ctx, `SELECT pg_cancel_backend(pg_backend_pid()), pg_sleep(5)`)
	require.Error(t, err)
	assert.True(t, IsCanceled(err), "cancel on request: %v", err)

	tx, err := database.BeginTx(ctx)
	require.NoError(t, err)
	defer func() { assert.NoError(t, tx.Rollback()) }()
	_, err = tx.ExecContext(ctx, `SET LOCAL statement_timeout = 10`)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, `SELECT pg_sleep(5)`)
	require.Error(t, err)
	assert.False(t, IsCanceled(err), "statement timeout: %v", err)
}
