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

// TestAlertEvaluationMigration pins migration 079 (#1767): the status changes
// recorded before the upgrade are not alerted on, those after it are. The test
// recreates the state before the migration in a database of its own.
func TestAlertEvaluationMigration(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	database, cleanup, err := setupCleanMigrationDatabase(ctx, testDBConfig(), t)
	if err != nil {
		t.Skipf("cannot set up a clean migration database: %v", err)
	}
	t.Cleanup(cleanup)
	require.NoError(t, (&Migrator{db: database.DB}).Up(ctx))
	_, err = database.ExecContext(ctx, `ALTER TABLE host_status_events DROP COLUMN alert_evaluated_at`)
	require.NoError(t, err)

	hostID := uuid.New()
	_, err = database.ExecContext(ctx,
		`INSERT INTO hosts (id, ip_address, status) VALUES ($1, '192.0.2.10', 'up')`, hostID)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `UPDATE hosts SET status = 'gone' WHERE id = $1`, hostID)
	require.NoError(t, err)

	migration, err := migrationFiles.ReadFile("079_status_event_alert_evaluation.sql")
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, string(migration))
	require.NoError(t, err)

	repo := NewAlertRepository(database)
	transitions, _, err := repo.ClaimStatusTransitions(ctx)
	require.NoError(t, err)
	assert.Empty(t, transitions, "an event from before the upgrade must not be alerted on")

	_, err = database.ExecContext(ctx, `UPDATE hosts SET status = 'up' WHERE id = $1`, hostID)
	require.NoError(t, err)
	transitions, _, err = repo.ClaimStatusTransitions(ctx)
	require.NoError(t, err)
	require.Len(t, transitions, 1)
	assert.Equal(t, hostID, transitions[0].HostID)
	assert.Equal(t, HostStatusUp, transitions[0].ToStatus)
}
