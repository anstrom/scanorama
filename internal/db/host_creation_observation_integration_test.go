//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHostObservationCreationMigration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}
	ctx := context.Background()
	database, cleanup, err := setupCleanMigrationDatabase(ctx, testDBConfig(), t)
	if err != nil {
		t.Skipf("cannot set up scratch database: %v", err)
	}
	t.Cleanup(cleanup)
	const migration = "060_host_creation_observation.sql"
	migrator := applyMigrationsBefore(ctx, t, database, migration)
	host, observer := uuid.New(), uuid.New()
	_, err = database.ExecContext(ctx, `INSERT INTO hosts (id, ip_address) VALUES ($1, '192.0.2.240')`, host)
	require.NoError(t, err)
	const legacy = `INSERT INTO host_observations
		(host_id, observed_ip, observation_kind, run_id, observer_kind, observer_id, observer_name, observed_at)
		VALUES ($1, '192.0.2.240', 'discovery', $2, 'server', $3, 'HQ', NOW())`
	_, err = database.ExecContext(ctx, legacy, host, uuid.New(), observer)
	require.NoError(t, err)
	require.NoError(t, migrator.executeMigration(ctx, database.DB, migration))
	// Reapplying the SQL and continuing to use the old writer must both be safe.
	sql, err := migrationFiles.ReadFile(migration)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, string(sql))
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, legacy, host, uuid.New(), observer)
	require.NoError(t, err)
	var claims int
	require.NoError(t, database.GetContext(ctx, &claims, "SELECT count(*) FROM host_observations WHERE created_host"))
	assert.Zero(t, claims)

	claim := func(kind string) error {
		_, err := database.ExecContext(ctx, `INSERT INTO host_observations
			(host_id, observed_ip, observation_kind, run_id, observer_kind, observer_id, observer_name,
			 observed_at, created_host)
			VALUES ($1, '192.0.2.240', $2, $3, 'server', $4, 'HQ', NOW(), true)`, host, kind, uuid.New(), observer)
		return err
	}
	pgErr := pq.As(claim("enrichment"))
	require.NotNil(t, pgErr)
	assert.Equal(t, pqerror.CheckViolation, pgErr.Code)
	require.NoError(t, claim("discovery"))
	pgErr = pq.As(claim("scan"))
	require.NotNil(t, pgErr)
	assert.Equal(t, pqerror.UniqueViolation, pgErr.Code)
	assert.Equal(t, "idx_host_observations_creation", pgErr.Constraint)
}
