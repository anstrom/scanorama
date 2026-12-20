//go:build integration

package db

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHostObservationMigration(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	tx, err := database.BeginTx(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { rollbackTx(tx) })

	host, device := uuid.New(), uuid.New()
	_, err = tx.ExecContext(ctx, `INSERT INTO devices (id, name) VALUES ($1, 'Office')`, device)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx,
		`INSERT INTO hosts (id, ip_address, device_id) VALUES ($1, '192.0.2.239', $2)`, host, device)
	require.NoError(t, err)

	migration, err := migrationFiles.ReadFile("059_host_observations.sql")
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, string(migration))
	require.NoError(t, err)
	count := func() int {
		var n int
		require.NoError(t, tx.GetContext(ctx, &n, `SELECT count(*) FROM host_observations WHERE host_id=$1`, host))
		return n
	}
	assert.Zero(t, count(), "no synthetic sightings")

	const insert = `INSERT INTO host_observations
        (host_id, observed_ip, device_id_at_observation, observation_kind, run_id,
         observer_kind, observer_id, observer_name, observed_at)
        VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`
	server, agent, run := uuid.New(), uuid.New(), uuid.New()
	now := time.Now().UTC().Truncate(time.Second)
	_, err = tx.ExecContext(ctx, insert, host, "192.0.2.239", device, "enrichment", run, "agent", agent, "Office", now)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, insert, host, "192.0.2.239", nil,
		"discovery", uuid.New(), "server", server, "HQ", now.Add(-time.Hour))
	require.NoError(t, err)
	assert.Equal(t, 2, count())

	_, err = tx.ExecContext(ctx, `DELETE FROM devices WHERE id = $1`, device)
	require.NoError(t, err)
	var observedDevice, observer uuid.UUID
	var name string
	require.NoError(t, tx.QueryRowContext(ctx, `
        SELECT device_id_at_observation, observer_id, observer_name FROM host_observations
        WHERE host_id=$1 ORDER BY observed_at DESC, run_id DESC, observation_kind LIMIT 1`, host).
		Scan(&observedDevice, &observer, &name))
	assert.Equal(t, device, observedDevice)
	assert.Equal(t, agent, observer)
	assert.Equal(t, "Office", name)

	for _, tc := range []struct {
		label, ip, kind, source, name string
		code                          pqerror.Code
	}{
		{"replay", "192.0.2.239", "enrichment", "agent", "Office", pqerror.UniqueViolation},
		{"network", "192.0.2.0/24", "scan", "agent", "Office", pqerror.CheckViolation},
		{"invalid kind", "192.0.2.239", "scheduled", "agent", "Office", pqerror.CheckViolation},
		{"trigger as observer", "192.0.2.239", "scan", "scheduled", "Office", pqerror.CheckViolation},
		{"blank name", "192.0.2.239", "scan", "agent", " \t", pqerror.CheckViolation},
	} {
		_, err = tx.ExecContext(ctx, "SAVEPOINT invalid")
		require.NoError(t, err)
		_, err = tx.ExecContext(ctx, insert, host, tc.ip, nil, tc.kind, run, tc.source, agent, tc.name, now)
		pgErr := pq.As(err)
		require.NotNil(t, pgErr, tc.label)
		assert.Equal(t, tc.code, pgErr.Code, tc.label)
		_, err = tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT invalid")
		require.NoError(t, err)
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM hosts WHERE id=$1`, host)
	require.NoError(t, err)
	assert.Zero(t, count())
}

func TestHostObservationIPv6(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	tx, err := database.BeginTx(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { rollbackTx(tx) })

	const address = "2001:db8::239"
	host := uuid.New()
	_, err = tx.ExecContext(ctx, `INSERT INTO hosts (id, ip_address) VALUES ($1, $2)`, host, address)
	require.NoError(t, err)
	const insert = `INSERT INTO host_observations
		(host_id, observed_ip, observation_kind, run_id, observer_kind, observer_id, observer_name, observed_at)
		VALUES ($1, $2, 'scan', $3, 'server', $4, 'HQ', NOW())`
	server := uuid.New()
	_, err = tx.ExecContext(ctx, insert, host, address, uuid.New(), server)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, insert, host, "2001:db8::/64", uuid.New(), server)
	pgErr := pq.As(err)
	require.NotNil(t, pgErr)
	assert.Equal(t, pqerror.CheckViolation, pgErr.Code)
	assert.Equal(t, "host_observations_single_address", pgErr.Constraint)
}
