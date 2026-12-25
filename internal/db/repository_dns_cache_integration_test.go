//go:build integration

package db

import (
	"context"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDNSCacheReplace_Integration runs a key through changing answers against
// Postgres: each one replaces the rows of the one before and no other key's.
func TestDNSCacheReplace_Integration(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewDNSCacheRepository(database)
	key := "dns-cache-it-" + uuid.NewString()[:8] + ".example"
	other := "other." + key
	t.Cleanup(func() {
		_ = repo.Delete(ctx, "forward", key)
		_ = repo.Delete(ctx, "forward", other)
	})

	replace := func(key string, lastErr *string, values ...string) {
		t.Helper()
		require.NoError(t, repo.Replace(ctx, &DNSCacheAnswer{
			Direction: "forward", LookupKey: key, Values: values, TTLSeconds: 60, LastError: lastErr,
		}))
	}
	cached := func(key string) []string {
		t.Helper()
		entries, err := repo.List(ctx, "forward", key)
		require.NoError(t, err)
		values := make([]string, 0, len(entries))
		for i := range entries {
			values = append(values, entries[i].ResolvedValue)
		}
		return values
	}

	replace(other, nil, "192.0.2.99")
	replace(key, nil, "192.0.2.10", "192.0.2.11", "192.0.2.10")
	assert.ElementsMatch(t, []string{"192.0.2.10", "192.0.2.11"}, cached(key), "a repeated value is stored once")

	replace(key, nil, "192.0.2.11", "192.0.2.20")
	assert.ElementsMatch(t, []string{"192.0.2.11", "192.0.2.20"}, cached(key))

	failure := "server misbehaving"
	replace(key, &failure)
	entries, err := repo.List(ctx, "forward", key)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Empty(t, entries[0].ResolvedValue)
	require.NotNil(t, entries[0].LastError)
	assert.Equal(t, failure, *entries[0].LastError)

	replace(key, nil, "192.0.2.20")
	assert.Equal(t, []string{"192.0.2.20"}, cached(key))
	assert.Equal(t, []string{"192.0.2.99"}, cached(other))
}

// TestDNSCacheReplaceConcurrent_Integration has two writers store different
// answers for one key at the same time: neither fails and one answer remains.
func TestDNSCacheReplaceConcurrent_Integration(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewDNSCacheRepository(database)
	key := "dns-concurrent-it-" + uuid.NewString()[:8] + ".example"
	t.Cleanup(func() { _ = repo.Delete(ctx, "forward", key) })

	// The answers overlap: writers that do not take turns mix or deadlock.
	answers := [][]string{
		{"192.0.2.10", "192.0.2.11", "192.0.2.12"},
		{"192.0.2.12", "192.0.2.20", "192.0.2.10"},
	}
	const rounds = 100
	for range rounds {
		errs := make([]error, len(answers))
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i, values := range answers {
			wg.Go(func() {
				<-start
				errs[i] = repo.Replace(ctx, &DNSCacheAnswer{
					Direction: "forward", LookupKey: key, Values: values, TTLSeconds: 60,
				})
			})
		}
		close(start)
		wg.Wait()
		for _, err := range errs {
			require.NoError(t, err)
		}

		entries, err := repo.List(ctx, "forward", key)
		require.NoError(t, err)
		require.Len(t, entries, 3, "rows of both answers were kept")
	}
}
