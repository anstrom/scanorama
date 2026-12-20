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

const (
	inventoryCurrentIP = "192.0.2.10"
	inventoryRetiredIP = "192.0.2.20"
)

type inventorySummary struct {
	Active int `db:"active_hosts"`
	Total  int `db:"total_hosts"`
	Open   int `db:"open_ports"`
}

type inventoryCounts struct {
	Total  int `db:"host_count"`
	Active int `db:"active_host_count"`
}

func TestCurrentNetworkInventoryMigration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}
	ctx := context.Background()
	database, cleanup, err := setupCleanMigrationDatabase(ctx, testDBConfig(), t)
	if err != nil {
		t.Skipf("cannot set up scratch database: %v", err)
	}
	t.Cleanup(cleanup)
	const migration = "066_current_network_inventory.sql"
	migrator := applyMigrationsBefore(ctx, t, database, migration)

	// Before the migration the trigger counts retired hosts, so both
	// networks start with stale counts that the upgrade must correct.
	const network = "INSERT INTO networks (name, cidr) VALUES ($1, $2) RETURNING id"
	office := inventoryExec(t, database, network, "office", "192.0.2.0/24")
	empty := inventoryExec(t, database, network, "empty", "198.51.100.0/24")
	current := inventoryExec(t, database, "INSERT INTO hosts (ip_address) VALUES ($1) RETURNING id", inventoryCurrentIP)
	retired := inventoryExec(t, database,
		"INSERT INTO hosts (ip_address, retired_at) VALUES ($1, now()) RETURNING id", inventoryRetiredIP)
	inventoryExec(t, database, "INSERT INTO hosts (ip_address, retired_at) VALUES ('198.51.100.5', now()) RETURNING id")
	assert.Equal(t, inventoryCounts{2, 2}, inventoryNetworkCounts(t, database, office))
	assert.Equal(t, inventoryCounts{1, 1}, inventoryNetworkCounts(t, database, empty))
	job := inventoryJob(t, database, office)
	inventoryPort(t, database, job, current, 22)
	inventoryPort(t, database, job, retired, 22)

	require.NoError(t, migrator.executeMigration(ctx, database.DB, migration))
	script, err := migrationFiles.ReadFile(migration)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, string(script))
	require.NoError(t, err, "the migration must be safe to apply twice")

	assert.Equal(t, inventoryCounts{1, 1}, inventoryNetworkCounts(t, database, office))
	assert.Equal(t, inventoryCounts{0, 0}, inventoryNetworkCounts(t, database, empty))
	// A retired-only address conflicts exclusively with the global constraint.
	_, err = database.ExecContext(ctx, "INSERT INTO hosts (ip_address) VALUES ($1)", inventoryRetiredIP)
	assertIPConstraint(t, err, "unique_ip_address")

	// Views list current hosts only; retired port rows add nothing, and a
	// network whose hosts are all retired still appears with zeros.
	assert.Equal(t, []string{inventoryCurrentIP}, inventoryActiveHosts(t, database))
	assert.Equal(t, inventorySummary{1, 1, 1}, inventoryNetworkSummary(t, database, "office"))
	assert.Equal(t, inventorySummary{0, 0, 0}, inventoryNetworkSummary(t, database, "empty"))

	testInventoryLastSeen(t, database, office, current, retired)
	testInventoryAddressReuse(t, database, office, retired)

	// Retiring alone, with no status or address change, recounts the network.
	_, err = database.ExecContext(ctx, "UPDATE hosts SET retired_at=now() WHERE id=$1", current)
	require.NoError(t, err)
	assert.Equal(t, inventoryCounts{0, 0}, inventoryNetworkCounts(t, database, office))
	assert.Empty(t, inventoryActiveHosts(t, database))
	assert.Equal(t, inventorySummary{0, 0, 0}, inventoryNetworkSummary(t, database, "office"))
}

// A port row that arrives after retirement must not move the retired host's
// last_seen, while the current host's last_seen still advances.
func testInventoryLastSeen(t *testing.T, database *DB, network, current, retired uuid.UUID) {
	t.Helper()
	past := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	_, err := database.ExecContext(t.Context(), "UPDATE hosts SET last_seen=$1 WHERE id IN ($2, $3)",
		past, current, retired)
	require.NoError(t, err)
	job := inventoryJob(t, database, network)
	inventoryPort(t, database, job, current, 443)
	inventoryPort(t, database, job, retired, 443)
	assert.True(t, inventoryLastSeen(t, database, current).After(past))
	assert.True(t, inventoryLastSeen(t, database, retired).Equal(past))
	assert.Equal(t, inventorySummary{1, 1, 2}, inventoryNetworkSummary(t, database, "office"))
}

// Simulate the later cutover in the scratch database only: with the global
// constraint gone, a new occupant of a retired address counts once and does
// not inherit the old occupant's ports.
func testInventoryAddressReuse(t *testing.T, database *DB, network, retired uuid.UUID) {
	t.Helper()
	ctx := t.Context()
	tx, err := database.BeginTx(ctx)
	require.NoError(t, err)
	defer rollbackTx(tx)
	_, err = tx.ExecContext(ctx, "ALTER TABLE hosts DROP CONSTRAINT unique_ip_address")
	require.NoError(t, err)
	var reused uuid.UUID
	require.NoError(t, tx.GetContext(ctx, &reused,
		"INSERT INTO hosts (ip_address) VALUES ($1) RETURNING id", inventoryRetiredIP))
	assert.NotEqual(t, retired, reused)
	var counts inventoryCounts
	require.NoError(t, tx.GetContext(ctx, &counts,
		"SELECT host_count, active_host_count FROM networks WHERE id=$1", network))
	assert.Equal(t, inventoryCounts{2, 2}, counts)
	var summary inventorySummary
	require.NoError(t, tx.GetContext(ctx, &summary, inventorySummaryQuery, "office"))
	assert.Equal(t, inventorySummary{2, 2, 2}, summary)
	var listed []string
	require.NoError(t, tx.SelectContext(ctx, &listed, inventoryActiveHostsQuery))
	assert.Equal(t, []string{inventoryCurrentIP, inventoryRetiredIP}, listed)
}

const (
	inventorySummaryQuery = `SELECT active_hosts, total_hosts, open_ports
		FROM network_summary WHERE target_name=$1`
	inventoryActiveHostsQuery = "SELECT host(ip_address) FROM active_hosts ORDER BY ip_address"
)

func inventoryExec(t *testing.T, database *DB, query string, args ...any) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	require.NoError(t, database.GetContext(t.Context(), &id, query, args...))
	return id
}

func inventoryJob(t *testing.T, database *DB, network uuid.UUID) uuid.UUID {
	t.Helper()
	return inventoryExec(t, database, `INSERT INTO scan_jobs (network_id, status, started_at, completed_at)
		VALUES ($1, 'completed', now(), now()) RETURNING id`, network)
}

func inventoryPort(t *testing.T, database *DB, job, host uuid.UUID, port int) {
	t.Helper()
	_, err := database.ExecContext(t.Context(),
		"INSERT INTO port_scans (job_id, host_id, port, state) VALUES ($1, $2, $3, 'open')", job, host, port)
	require.NoError(t, err)
}

func inventoryNetworkCounts(t *testing.T, database *DB, network uuid.UUID) inventoryCounts {
	t.Helper()
	var counts inventoryCounts
	require.NoError(t, database.GetContext(t.Context(), &counts,
		"SELECT host_count, active_host_count FROM networks WHERE id=$1", network))
	return counts
}

func inventoryNetworkSummary(t *testing.T, database *DB, name string) inventorySummary {
	t.Helper()
	var summary inventorySummary
	require.NoError(t, database.GetContext(t.Context(), &summary, inventorySummaryQuery, name))
	return summary
}

func inventoryActiveHosts(t *testing.T, database *DB) []string {
	t.Helper()
	listed := make([]string, 0)
	require.NoError(t, database.SelectContext(t.Context(), &listed, inventoryActiveHostsQuery))
	return listed
}

func inventoryLastSeen(t *testing.T, database *DB, host uuid.UUID) time.Time {
	t.Helper()
	var seen time.Time
	require.NoError(t, database.GetContext(t.Context(), &seen, "SELECT last_seen FROM hosts WHERE id=$1", host))
	return seen
}
