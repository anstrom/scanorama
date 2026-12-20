//go:build integration

package db

import (
	"context"
	"encoding/json"
	"net"
	"testing"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHostRetirementMigration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}
	ctx := context.Background()
	database, cleanup, err := setupCleanMigrationDatabase(ctx, testDBConfig(), t)
	if err != nil {
		t.Skipf("cannot set up scratch database: %v", err)
	}
	t.Cleanup(cleanup)
	const migration = "065_host_retirement.sql"
	migrator := applyMigrationsBefore(ctx, t, database, migration)
	id, device := uuid.New(), uuid.New()
	const address = "192.0.2.65"
	_, err = database.ExecContext(ctx, "INSERT INTO devices (id, name) VALUES ($1, 'Printer')", device)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `INSERT INTO hosts (id, ip_address, device_id, custom_name, tags, status)
		VALUES ($1, $2, $3, 'Studio', '{office}', 'down')`, id, address, device)
	require.NoError(t, err)
	require.NoError(t, migrator.executeMigration(ctx, database.DB, migration))
	script, err := migrationFiles.ReadFile(migration)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, string(script))
	require.NoError(t, err, "the migration must be safe to apply twice")

	// Down hosts still own their addresses. Both existing conflict targets
	// must keep resolving to the same host while the old constraint remains.
	ip := IPAddr{IP: net.ParseIP(address)}
	repo := NewHostRepository(database)
	host, err := repo.GetByIP(ctx, ip)
	require.NoError(t, err)
	assert.Equal(t, id, host.ID)
	assert.Equal(t, HostStatusDown, host.Status)
	assert.Nil(t, host.RetiredAt)
	require.NoError(t, repo.CreateOrUpdate(ctx, &Host{IPAddress: ip, Status: HostStatusUp}))
	upserted, err := repo.UpsertForScan(ctx, ip, HostStatusUp, "")
	require.NoError(t, err)
	assert.Equal(t, id, upserted.ID)
	host, err = repo.GetByIP(ctx, ip)
	require.NoError(t, err)
	assert.Equal(t, &device, host.DeviceID)
	assert.Equal(t, strPtr("Studio"), host.CustomName)
	assert.Equal(t, []string{"office"}, []string(host.Tags))
	assert.Nil(t, host.RetiredAt)

	_, err = database.ExecContext(ctx, "UPDATE hosts SET retired_at=now() WHERE id=$1", id)
	require.NoError(t, err)
	require.NoError(t, database.GetContext(ctx, host, "SELECT * FROM hosts WHERE id=$1", id))
	require.NotNil(t, host.RetiredAt)
	raw, err := json.Marshal(host)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "retired_at")
	_, err = database.ExecContext(ctx, "INSERT INTO hosts (ip_address) VALUES ($1)", address)
	assertIPConstraint(t, err, "unique_ip_address")

	testCurrentAddressIndex(t, database, id, address)
}

// Simulate the eventual cutover only in the disposable database. A test
// with both indexes in place could pass even if the partial index were absent.
func testCurrentAddressIndex(t *testing.T, database *DB, retired uuid.UUID, address string) {
	t.Helper()
	ctx := t.Context()
	tx, err := database.BeginTx(ctx)
	require.NoError(t, err)
	defer rollbackTx(tx)
	_, err = tx.ExecContext(ctx, "ALTER TABLE hosts DROP CONSTRAINT unique_ip_address")
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, "INSERT INTO hosts (ip_address, retired_at) VALUES ($1, now())", address)
	require.NoError(t, err)
	const upsert = `INSERT INTO hosts (ip_address, hostname) VALUES ($1, $2)
		ON CONFLICT (ip_address) WHERE retired_at IS NULL DO UPDATE SET hostname=excluded.hostname
		RETURNING id`
	var current, repeated uuid.UUID
	require.NoError(t, tx.GetContext(ctx, &current, upsert, address, "first"))
	assert.NotEqual(t, retired, current)
	require.NoError(t, tx.GetContext(ctx, &repeated, upsert, address, "second"))
	assert.Equal(t, current, repeated)
	var count int
	require.NoError(t, tx.GetContext(ctx, &count, `SELECT count(*) FROM hosts
		WHERE ip_address=$1 AND retired_at IS NOT NULL AND hostname IS NULL`, address))
	assert.Equal(t, 2, count)
	_, err = tx.ExecContext(ctx, "INSERT INTO hosts (ip_address) VALUES ($1)", address)
	assertIPConstraint(t, err, "idx_hosts_current_ip_address")
}

func assertIPConstraint(t *testing.T, err error, constraint string) {
	t.Helper()
	pgErr := pq.As(err, pqerror.UniqueViolation)
	require.NotNil(t, pgErr, "expected a unique violation, got %v", err)
	assert.Equal(t, constraint, pgErr.Constraint)
}
