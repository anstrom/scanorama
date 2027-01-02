//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A run lists the hosts that went away in it (#2384). A comparison of two runs
// lists those that went away since the first one and are still gone in the second.
func TestDiscoveryListsHostsThatWentAwayInThatRun(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const network = "192.0.2.0/24"
	hosts, runs := NewHostRepository(f.db), NewDiscoveryRepository(f.db)
	const first, second, third = "192.0.2.1", "192.0.2.2", "192.0.2.3"
	ids := map[string]uuid.UUID{}
	for _, ip := range []string{first, second, third} {
		ids[ip] = f.host(ip)
	}
	// run sweeps the network and finds only the hosts in found.
	run := func(wantGone int, found ...string) uuid.UUID {
		t.Helper()
		id := newDiscoveryRun(f.ctx, t, f.db)
		f.exec(`UPDATE discovery_jobs SET status = 'running', started_at = clock_timestamp() WHERE id = $1`, id)
		for _, ip := range found {
			f.exec(`UPDATE hosts SET status = 'up', last_seen = clock_timestamp() WHERE id = $1`, ids[ip])
		}
		n, err := hosts.MarkGoneHosts(f.ctx, network, found, nil, id, 1)
		require.NoError(t, err)
		assert.Equal(t, wantGone, n)
		f.exec(`UPDATE discovery_jobs SET status = 'completed', completed_at = clock_timestamp() WHERE id = $1`, id)
		return id
	}
	addresses := func(diff []DiffHost) []string {
		out := make([]string, 0, len(diff))
		for i := range diff {
			out = append(out, diff[i].IPAddress)
		}
		return out
	}
	gone := func(id uuid.UUID) []string {
		t.Helper()
		diff, err := runs.GetDiscoveryDiff(f.ctx, id)
		require.NoError(t, err)
		return addresses(diff.GoneHosts)
	}
	compared := func(a, b uuid.UUID) []string {
		t.Helper()
		diff, err := runs.CompareDiscoveryRuns(f.ctx, a, b)
		require.NoError(t, err)
		return addresses(diff.GoneHosts)
	}

	all := run(0, first, second, third)
	firstLeft := run(1, second, third)
	secondLeft := run(1, third)
	nothingNew := run(0, third)
	firstBack := run(0, first, third)

	assert.Empty(t, gone(all))
	assert.Equal(t, []string{first}, gone(firstLeft))
	assert.Equal(t, []string{second}, gone(secondLeft), "a host that was already gone isn't listed again")
	assert.Empty(t, gone(nothingNew))

	assert.ElementsMatch(t, []string{first, second}, compared(all, nothingNew),
		"hosts that went away in a run between the two")
	assert.Equal(t, []string{second}, compared(firstLeft, nothingNew))
	assert.Empty(t, compared(secondLeft, nothingNew))
	assert.Equal(t, []string{second}, compared(all, firstBack), "a host that came back isn't gone")
	assert.Empty(t, compared(nothingNew, firstLeft), "the second run is the earlier one")

	events, err := NewActivityRepository(f.db).ListRecentActivity(f.ctx, 50)
	require.NoError(t, err)
	counts := map[string]int{}
	for i := range events {
		if events[i].Kind == ActivityKindDiscovery {
			counts[events[i].ID] = events[i].GoneHosts
		}
	}
	assert.Equal(t, 1, counts[secondLeft.String()])
	assert.Equal(t, 0, counts[nothingNew.String()])

	// Every miss still counts, and the status keeps the time it changed.
	var misses int
	var since time.Time
	require.NoError(t, f.db.QueryRowContext(f.ctx,
		`SELECT timeout_count, status_changed_at FROM hosts WHERE id = $1`, ids[second]).Scan(&misses, &since))
	assert.Equal(t, 3, misses)
	assert.Less(t, since, time.Now())
}
