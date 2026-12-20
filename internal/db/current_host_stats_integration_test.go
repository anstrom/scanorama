//go:build integration

package db

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An old occupant has a shared port and a port of its own. Neither should
// affect current counts or rankings, even when the address is reused.
func TestCurrentHostStats(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}
	ctx := context.Background()
	database, cleanup, err := setupCleanMigrationDatabase(ctx, testDBConfig(), t)
	if err != nil {
		t.Skipf("cannot set up scratch database: %v", err)
	}
	t.Cleanup(cleanup)
	require.NoError(t, NewMigrator(database.DB).Up(ctx))
	_, err = database.ExecContext(ctx, "ALTER TABLE hosts DROP CONSTRAINT IF EXISTS unique_ip_address")
	require.NoError(t, err)

	network := inventoryExec(t, database, "INSERT INTO networks (name, cidr) VALUES ('office', $1) RETURNING id",
		currentAddrNetwork)
	job := inventoryJob(t, database, network)
	old := inventoryExec(t, database, `INSERT INTO hosts
		(ip_address, status, os_family, device_type, knowledge_score, last_seen, retired_at)
		VALUES ($1, 'up', 'Windows', 'server', 80, now() - interval '10 days', now()) RETURNING id`, currentAddrIP)
	inventoryPort(t, database, job, old, 22)
	inventoryPort(t, database, job, old, 443)

	stats := NewStatsRepository(database)
	ports := NewPortRepository(database)
	empty, err := stats.KnowledgeScoreStats(ctx)
	require.NoError(t, err)
	assert.Equal(t, KnowledgeScoreStats{}, empty)
	counts, err := ports.ListPortHostCounts(ctx)
	require.NoError(t, err)
	assert.Empty(t, counts)
	smart := NewSmartScanRepository(database)
	assertSmartScanScopes(t, smart, SmartScanSuggestionCounts{})
	upFamilies, err := smart.UpHostsByOSFamily(ctx)
	require.NoError(t, err)
	assert.Equal(t, []OSFamilyCount{}, upFamilies)

	current := inventoryExec(t, database, `INSERT INTO hosts
		(ip_address, status, os_family, device_type, knowledge_score)
		VALUES ($1, 'down', 'Linux', 'printer', 40) RETURNING id`, currentAddrIP)
	inventoryPort(t, database, inventoryJob(t, database, network), current, 443)
	statuses, err := stats.HostsByStatus(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"down": 1}, statuses)
	families, err := stats.TopOSFamilies(ctx)
	require.NoError(t, err)
	assert.Equal(t, []OSFamilyCount{{Family: "Linux", Count: 1}}, families)
	types, err := stats.HostsByDeviceType(ctx)
	require.NoError(t, err)
	assert.Equal(t, []DeviceTypeCount{{DeviceType: "printer", Count: 1}}, types)
	stale, err := stats.StaleHostCount(ctx)
	require.NoError(t, err)
	assert.Zero(t, stale)
	scores, err := stats.KnowledgeScoreStats(ctx)
	require.NoError(t, err)
	assert.Equal(t, KnowledgeScoreStats{Average: 40, Band25to50: 1}, scores)
	top, err := stats.TopOpenPorts(ctx)
	require.NoError(t, err)
	assert.Equal(t, []PortCount{{Port: 443, Count: 1}}, top)
	counts, err = ports.ListPortHostCounts(ctx)
	require.NoError(t, err)
	assert.Equal(t, []PortHostCount{{Port: 443, Protocol: "tcp", Count: 1}}, counts)
	fleet, err := ports.FleetTopOpenPorts(ctx, 5)
	require.NoError(t, err)
	assert.Equal(t, []int{443}, fleet)
	// The current host has an open port without a confirmed service. The
	// retired one, though up, stale and well known, adds nothing.
	assertSmartScanScopes(t, smart, SmartScanSuggestionCounts{NoServices: 1, Total: 1})
	upFamilies, err = smart.UpHostsByOSFamily(ctx)
	require.NoError(t, err)
	assert.Equal(t, []OSFamilyCount{}, upFamilies)

	_, err = database.ExecContext(ctx, "UPDATE hosts SET status = 'up' WHERE id = $1", current)
	require.NoError(t, err)
	upFamilies, err = smart.UpHostsByOSFamily(ctx)
	require.NoError(t, err)
	assert.Equal(t, []OSFamilyCount{{Family: "Linux", Count: 1}}, upFamilies)

	_, err = database.ExecContext(ctx, "UPDATE hosts SET last_seen = now() - interval '8 days' WHERE id = $1", current)
	require.NoError(t, err)
	stale, err = stats.StaleHostCount(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, stale)
	assertSmartScanScopes(t, smart, SmartScanSuggestionCounts{NoServices: 1, Stale: 1, Total: 1})
}

// assertSmartScanScopes checks SuggestionCounts unscoped, by CIDR and by bare
// IP of the reused address, and that an unrelated network counts nothing.
func assertSmartScanScopes(t *testing.T, smart *SmartScanRepository, want SmartScanSuggestionCounts) {
	t.Helper()
	const staleAge = 7 * 24 * time.Hour
	staleBefore := time.Now().Add(-staleAge)
	for _, scope := range []string{"", currentAddrNetwork, currentAddrIP} {
		got, err := smart.SuggestionCounts(t.Context(), staleBefore, scope)
		require.NoError(t, err)
		assert.Equal(t, want, got, "scope %q", scope)
	}
	got, err := smart.SuggestionCounts(t.Context(), staleBefore, "198.51.100.0/24")
	require.NoError(t, err)
	assert.Equal(t, SmartScanSuggestionCounts{}, got, "unrelated scope")
}
