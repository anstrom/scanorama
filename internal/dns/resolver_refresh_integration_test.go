//go:build integration

package dns

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/test/helpers"
)

func TestRefreshStaleNamelessKeys(t *testing.T) {
	ctx := t.Context()
	database, _, err := helpers.ConnectToTestDatabase(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })
	cache := db.NewDNSCacheRepository(database)
	const healthy, waking = "192.0.2.151", "192.0.2.152"
	addresses := []string{healthy, waking, "192.0.2.153", "192.0.2.154", "192.0.2.155"}
	for _, ip := range addresses {
		_, err := database.ExecContext(ctx, "INSERT INTO hosts (ip_address, status) VALUES ($1, 'up')", ip)
		require.NoError(t, err)
		t.Cleanup(func() {
			cleanup := context.Background()
			_ = cache.Delete(cleanup, "reverse", ip)
			_, _ = database.ExecContext(cleanup, "DELETE FROM hosts WHERE ip_address=$1", ip)
			_, _ = database.ExecContext(cleanup, "DELETE FROM reverse_name_observations WHERE ip_address=$1", ip)
		})
		answer := db.DNSCacheAnswer{Direction: "reverse", LookupKey: ip, TTLSeconds: 300,
			StartedAt: time.Now().Add(-time.Hour)}
		if ip == healthy {
			answer.Values = []string{"ready.example.test"}
		}
		require.NoError(t, cache.Replace(ctx, &answer))
	}

	var calls []string
	r := newTestResolver(database, nil, func(_ context.Context, ip string) ([]string, error) {
		calls = append(calls, ip)
		switch ip {
		case healthy:
			return []string{"ready.example.test"}, nil
		case waking:
			return []string{"awake.example.test"}, nil
		default:
			return nil, errors.New("test DNS failure")
		}
	})
	logs := captureLogs(r)
	for _, ttl := range []int{600, 1200} {
		calls = nil
		require.NoError(t, r.RefreshStale(ctx))
		answered := slices.Index(calls, healthy)
		require.NotEqual(t, -1, answered, "healthy key refreshed")
		for _, ip := range addresses[2:] {
			assert.Greater(t, slices.Index(calls, ip), answered, "answered keys go first")
			entries, err := cache.List(ctx, "reverse", ip)
			require.NoError(t, err)
			require.Len(t, entries, 1)
			assert.Equal(t, ttl, entries[0].TTLSeconds)
			assert.NotNil(t, entries[0].LastError)
		}
		// If the first group of failures stopped before waking, it is still
		// due and the failed addresses sit out this run.
		require.NoError(t, r.RefreshStale(ctx))
		_, err := database.ExecContext(ctx, `UPDATE dns_cache SET resolved_at=now()-interval '2 hours'
			WHERE direction='reverse' AND lookup_key IN ($1,$2,$3,$4,$5)`,
			addresses[0], addresses[1], addresses[2], addresses[3], addresses[4])
		require.NoError(t, err)
	}
	assert.NotContains(t, logs.String(), "no longer resolves")
	entries, err := cache.List(ctx, "reverse", waking)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "awake.example.test", entries[0].ResolvedValue)
	var observed string
	require.NoError(t, database.GetContext(ctx, &observed,
		"SELECT names[1] FROM reverse_name_observations WHERE ip_address=$1", waking))
	assert.Equal(t, entries[0].ResolvedValue, observed)
}
