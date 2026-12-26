//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Sorting by display name selects the hosts with ListHostNames and loads a
// page of them with ListHostsByID; together they must match ListHosts.
func TestHostNamesAndPageMatchListHosts(t *testing.T) {
	ctx := context.Background()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	repo := NewHostRepository(database)
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := database.ExecContext(ctx, query, args...)
		require.NoError(t, err)
	}

	job, named, plain, down := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	exec(`INSERT INTO hosts (id, ip_address, status, hostname, custom_name, mdns_name) VALUES
		($1, '192.0.2.10', 'up', 'old.example.test', 'Front desk', 'desk.local'),
		($2, '192.0.2.11', 'up', NULL, NULL, NULL),
		($3, '192.0.2.12', 'down', NULL, NULL, NULL)`, named, plain, down)
	exec(`INSERT INTO host_dns_records (host_id, record_type, value) VALUES ($1, 'PTR', 'new.example.test')`, named)
	exec(`INSERT INTO scan_jobs (id, status, started_at, completed_at) VALUES ($1, 'completed', NOW(), NOW())`, job)
	exec(`INSERT INTO port_scans (job_id, host_id, port, protocol, state) VALUES
		($1, $2, 22, 'tcp', 'open'), ($1, $2, 80, 'tcp', 'open'), ($1, $3, 80, 'tcp', 'open')`, job, named, plain)
	exec(`INSERT INTO host_scan_timings (job_id, host_id, duration_ms, port_count) VALUES ($1, $2, 12000, 100)`,
		job, named)

	portExpr, err := ParseFilterExpr([]byte(`{"field":"open_port","cmp":"is","value":"80"}`))
	require.NoError(t, err)
	for name, tc := range map[string]struct {
		filters HostFilters
		want    []uuid.UUID
	}{
		"all":            {HostFilters{}, []uuid.UUID{named, plain, down}},
		"status":         {HostFilters{Status: "down"}, []uuid.UUID{down}},
		"search":         {HostFilters{Search: "new.example"}, []uuid.UUID{named}},
		"open port":      {HostFilters{Expr: portExpr}, []uuid.UUID{named, plain}},
		"slow":           {HostFilters{SlowTargets: []string{"192.0.2.0/24"}}, []uuid.UUID{named}},
		"no slow target": {HostFilters{SlowTargets: []string{"198.51.100.0/24"}}, []uuid.UUID{}},
	} {
		t.Run(name, func(t *testing.T) {
			listed, _, err := repo.ListHosts(ctx, &tc.filters, 0, 10)
			require.NoError(t, err)
			names, err := repo.ListHostNames(ctx, &tc.filters)
			require.NoError(t, err)
			assert.NotNil(t, names)
			ids := func(hosts []*Host) []uuid.UUID {
				out := make([]uuid.UUID, 0, len(hosts))
				for _, h := range hosts {
					out = append(out, h.ID)
				}
				return out
			}
			assert.ElementsMatch(t, tc.want, ids(names))
			assert.ElementsMatch(t, ids(listed), ids(names))
		})
	}

	names, err := repo.ListHostNames(ctx, &HostFilters{Search: "new.example"})
	require.NoError(t, err)
	require.Len(t, names, 1)
	assert.Equal(t, "old.example.test", *names[0].Hostname)
	assert.Equal(t, "Front desk", *names[0].CustomName)
	assert.Equal(t, "desk.local", *names[0].MDNSName)
	assert.Equal(t, []string{"new.example.test"}, names[0].PTRNames)

	listed, _, err := repo.ListHosts(ctx, &HostFilters{SortBy: "ip_address", SortOrder: "asc"}, 0, 10)
	require.NoError(t, err)
	page, err := repo.ListHostsByID(ctx, []uuid.UUID{down, uuid.New(), named, plain})
	require.NoError(t, err)
	require.Len(t, page, 3, "a deleted host is left out")
	assert.Equal(t, []*Host{listed[2], listed[0], listed[1]}, page, "same rows as the list, in the order asked for")

	page, err = repo.ListHostsByID(ctx, nil)
	require.NoError(t, err)
	assert.NotNil(t, page)
	assert.Empty(t, page)
}
