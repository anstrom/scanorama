//go:build integration

package services

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/config"
)

// The exclusions of the config file reach the lookup every discovery and scan
// uses, and applying the section again adds nothing.
func TestApplyDiscoveryConfig_Integration(t *testing.T) {
	database, closeDB := setupTestDB(t)
	t.Cleanup(closeDB) // registered first, so it runs after the rows are deleted
	ctx := context.Background()
	svc := NewNetworkService(database)

	cfg := &config.DiscoveryConfig{
		AutoSeed:         true,
		GlobalExclusions: []string{"203.0.113.241"},
		Networks: []config.NetworkConfig{{
			Name: "discovery-config-test", CIDR: "203.0.113.240/28", Method: "ping",
			Exclusions: []string{"203.0.113.242"},
		}},
	}
	t.Cleanup(func() {
		_, err := database.ExecContext(ctx, `DELETE FROM networks WHERE name = 'discovery-config-test'`)
		assert.NoError(t, err)
		_, err = database.ExecContext(ctx,
			`DELETE FROM network_exclusions WHERE network_id IS NULL AND excluded_cidr <<= '203.0.113.224/27'`)
		assert.NoError(t, err)
	})

	countRows := func() (networks, exclusions int) {
		require.NoError(t, database.QueryRowContext(ctx,
			`SELECT (SELECT COUNT(*) FROM networks WHERE cidr = '203.0.113.240/28'),
			        (SELECT COUNT(*) FROM network_exclusions WHERE excluded_cidr <<= '203.0.113.240/28')`,
		).Scan(&networks, &exclusions))
		return networks, exclusions
	}

	// The second network fails, so nothing of the section is stored.
	broken := *cfg
	broken.Networks = append(broken.Networks[:1:1], config.NetworkConfig{Name: "broken", CIDR: "nonsense"})
	require.ErrorContains(t, svc.ApplyDiscoveryConfig(ctx, &broken), "broken")
	networks, exclusions := countRows()
	assert.Zero(t, networks)
	assert.Zero(t, exclusions)

	for range 2 {
		require.NoError(t, svc.ApplyDiscoveryConfig(ctx, cfg))
		networks, exclusions := countRows()
		assert.Equal(t, 1, networks)
		assert.Equal(t, 2, exclusions)
	}

	excluded, err := svc.ApplicableExclusions(ctx, []string{"203.0.113.240/29"})
	require.NoError(t, err)
	assert.True(t, excluded.CoversTarget("203.0.113.241"))
	assert.True(t, excluded.CoversTarget("203.0.113.242"))
	assert.False(t, excluded.CoversTarget("203.0.113.243"))

	// The registered network keeps its CIDR when the file moves it. A scan of the
	// range in the file still skips what the file excludes, also when the global
	// exclusion was stored before and disabled.
	cfg.Networks[0].CIDR, cfg.Networks[0].Exclusions = "203.0.113.224/28", []string{"203.0.113.226"}
	for range 2 {
		require.NoError(t, svc.ApplyDiscoveryConfig(ctx, cfg))
		excluded, err = svc.ApplicableExclusions(ctx, []string{"203.0.113.224/28"})
		require.NoError(t, err)
		assert.True(t, excluded.CoversTarget("203.0.113.226"))
		_, err = database.ExecContext(ctx,
			`UPDATE network_exclusions SET enabled = false WHERE excluded_cidr = '203.0.113.226'`)
		require.NoError(t, err)
	}
}

func TestApplyDiscoveryConfig_ExistingNetworkDoesNotWaitForHostInventory(t *testing.T) {
	database, closeDB := setupTestDB(t)
	t.Cleanup(closeDB)
	ctx := t.Context()
	svc := NewNetworkService(database)
	cfg := &config.DiscoveryConfig{
		AutoSeed: true,
		Networks: []config.NetworkConfig{{Name: "seed-lock-test", CIDR: "203.0.113.192/28", Method: "ping"}},
	}
	require.NoError(t, svc.ApplyDiscoveryConfig(ctx, cfg))
	t.Cleanup(func() {
		_, err := database.ExecContext(context.Background(), `DELETE FROM networks WHERE name = 'seed-lock-test'`)
		assert.NoError(t, err)
	})

	tx, err := database.BeginTx(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, `LOCK TABLE hosts IN ROW SHARE MODE`)
	require.NoError(t, err)

	applyCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	require.NoError(t, svc.ApplyDiscoveryConfig(applyCtx, cfg))
}
