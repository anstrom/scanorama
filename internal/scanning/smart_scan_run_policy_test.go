//go:build integration

package scanning

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

func TestQueuedSmartRunRejectsChangedScanPolicy(t *testing.T) {
	database := setupTestDB(t)
	ctx := t.Context()
	const address = "192.0.2.147"
	host := uuid.New()
	_, err := database.ExecContext(ctx, "INSERT INTO hosts (id,ip_address,status) VALUES ($1,$2,'up')", host, address)
	require.NoError(t, err)
	run := db.SmartRun{ID: uuid.New(), HostID: host, Address: address, Report: []byte("{}")}
	require.NoError(t, db.NewSmartRunRepository(database).Start(ctx, &run))
	cfg := &ScanConfig{smartRunID: &run.ID}
	require.NoError(t, checkSmartRun(ctx, database, cfg))
	const syncPeriod = "UPDATE smart_scan_runs SET address_period=address_period(address) WHERE id=$1"
	for _, tc := range []struct{ name, apply, reset string }{
		{"ignored", "UPDATE hosts SET ignore_scanning=true WHERE id=$1",
			"UPDATE hosts SET ignore_scanning=false WHERE id=$1"},
		{"vacated", "UPDATE hosts SET ip_vacated=true WHERE id=$1", "UPDATE hosts SET ip_vacated=false WHERE id=$1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := database.ExecContext(ctx, tc.apply, host)
			require.NoError(t, err)
			// Keep the period check satisfied so this test isolates the policy guard.
			_, err = database.ExecContext(ctx, syncPeriod, run.ID)
			require.NoError(t, err)
			require.ErrorContains(t, checkSmartRun(ctx, database, cfg), "no longer eligible")
		})
		_, err = database.ExecContext(ctx, tc.reset, host)
		require.NoError(t, err)
		_, err = database.ExecContext(ctx, syncPeriod, run.ID)
		require.NoError(t, err)
		require.NoError(t, checkSmartRun(ctx, database, cfg))
	}
	exclusion := uuid.New()
	_, err = database.ExecContext(ctx, "INSERT INTO network_exclusions (id,excluded_cidr) VALUES ($1,$2)",
		exclusion, address)
	require.NoError(t, err)
	defer func() { _, _ = database.ExecContext(ctx, "DELETE FROM network_exclusions WHERE id=$1", exclusion) }()
	require.ErrorContains(t, checkSmartRun(ctx, database, cfg), "no longer eligible")
}
