//go:build integration

package inventory

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/test/helpers"
)

// A host page and coverage take the same number of statements for any number
// of hosts. Timing belongs to the opt-in benchmark, not here.
func TestHostQueriesDoNotGrowWithHosts(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	requests := []query{
		{}, {byName: true}, {byName: true, page: 2}, {missingName: true}, {missingName: true, byName: true},
		{coverage: true}, {coverage: true, missingName: true},
	}
	// Both sizes fill two pages of the list, and the larger one is over 1,000, a
	// common batch size.
	counts := make([][]int, 0, 2)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	admin, found, err := helpers.ConnectToTestDatabase(ctx)
	if err != nil {
		t.Skipf("test database unavailable: %v", err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	server := db.Config{
		Host: found.Host, Port: found.Port, Username: found.Username, Password: found.Password, SSLMode: found.SSLMode,
	}
	for _, size := range []int{150, 1200} {
		name := fmt.Sprintf("scanorama_inventory_%d", time.Now().UnixNano())
		cfg := createDatabase(t, ctx, admin, server, name)
		counts = append(counts, countStatements(t, ctx, cfg, size, requests))
	}
	for i, q := range requests {
		t.Logf("%s: %d statements at 150 hosts, %d at 1200", q.path(), counts[0][i], counts[1][i])
		assert.Positive(t, counts[0][i], q.path())
		assert.Equal(t, counts[0][i], counts[1][i], "statements of %s grow with the number of hosts", q.path())
	}
}

// countStatements returns how many statements each request takes on an
// inventory of size hosts.
func countStatements(t *testing.T, ctx context.Context, cfg *db.Config, size int, requests []query) []int {
	t.Helper()
	hosts := generate(size)
	store(t, ctx, connect(t, ctx, cfg), hosts)
	proxied, recorder := through(t, cfg)
	database := connect(t, ctx, proxied)
	ids, err := db.NewHostRepository(database).ListHostIDsAfter(ctx, uuid.Nil, size)
	require.NoError(t, err)
	require.Len(t, ids, size)
	smart := db.NewSmartScanRepository(database)
	statements := recorder.record(func() {
		facts, err := smart.Knowledge(ctx, ids)
		require.NoError(t, err)
		require.Len(t, facts, size)
		_, err = smart.SuggestionCounts(ctx, "")
		require.NoError(t, err)
	})
	// Knowledge and SuggestionCounts each open a snapshot (BEGIN and
	// ROLLBACK), read hosts and stage history in two queries, and resolve
	// the same inputs as requests, including schedule, decision ports
	// and the seven earlier evidence reads for operator selections.
	const perRequest = 2 + 2 + classifierReads + osResolverReads + 2
	// At 150 hosts only the explicit batch includes a selection. At
	// 1,200 hosts the suggestion candidates also include one.
	historyReads := 7
	if size == 1200 {
		historyReads *= 2
	}
	assert.Equal(t, 2*perRequest+historyReads, len(statements), "OS resolution and planning for %d hosts", size)
	c := newClient(t, database)
	// A nested acquisition would deadlock every request at pool capacity.
	database.SetMaxOpenConns(1)
	checkInventoryReads(t, c, recorder, hosts)
	checkPagedReads(t, ctx, database, c, recorder, ids)
	taken := make([]int, len(requests))
	for i, q := range requests {
		serve := func() {
			w := c.do(http.MethodGet, q.path(), "")
			require.Equal(t, http.StatusOK, w.Code, "%s: %s", q.path(), w.Body.String())
		}
		serve() // whatever is loaded once is loaded now
		taken[i] = len(recorder.record(serve))
	}
	// Without this the counts could not be trusted: a request that wrongly
	// matches nothing runs fewer statements.
	for _, q := range requests {
		if q.coverage {
			assert.Equal(t, coverageOf(filtered(hosts, q.keep())), c.coverage(t, q), q.path())
		} else {
			c.checkList(t, hosts, q, defaultRankOrder, false)
		}
	}
	checkRefresh(t, ctx, cfg, size)
	return taken
}

// Count the host-facts read of the resolver, independent of the extra
// history queries that operator selections may need.
func checkInventoryReads(t *testing.T, c *client, recorder *proxy, hosts []*Host) {
	t.Helper()
	gap := url.QueryEscape(`{"field":"smart_gap","cmp":"is","value":"no_ports"}`)
	for _, path := range []string{
		"/hosts", "/hosts/" + hosts[2].ID, "/hosts?os=Linux&filter=" + gap, "/hosts?os=Linux&sort_by=display_name",
		"/hosts?product=ubuntu&sort_by=os_family", "/hosts/coverage?os=Linux",
		"/hosts/export?format=json&sort_by=os_family", "/catalog/product-counts",
		"/stats/summary", "/smart-scan/suggestions", "/smart-scan/profile-recommendations",
		"/smart-scan/hosts/" + hosts[2].ID + "/stage",
	} {
		statements := recorder.record(func() {
			w := c.do(http.MethodGet, path, "")
			require.Equal(t, http.StatusOK, w.Code, "%s: %.250s", path, w.Body.String())
		})
		var begins, passes, resolved int
		for _, st := range statements {
			if strings.HasPrefix(strings.ToUpper(st.SQL), "BEGIN") {
				begins++
				assert.Contains(t, strings.ToUpper(st.SQL), "REPEATABLE READ", path)
				assert.Contains(t, strings.ToUpper(st.SQL), "READ ONLY", path)
			}
			if strings.Contains(st.SQL, "host(h.ip_address) END, COALESCE(held.period") {
				passes++
				resolved += st.Rows
			}
		}
		assert.Equal(t, 1, begins, path)
		if strings.Contains(path, gap) {
			// The gap can resolve a subset first. The OS filter reads only the remainder.
			assert.Equal(t, len(hosts), resolved, path)
		} else {
			assert.Equal(t, 1, passes, path)
		}
	}
}

func checkPagedReads(t *testing.T, ctx context.Context, database *db.DB, c *client, recorder *proxy, ids []uuid.UUID) {
	t.Helper()
	groups := db.NewGroupRepository(database)
	group, err := groups.CreateGroup(ctx, db.CreateGroupInput{Name: "Example group"})
	require.NoError(t, err)
	_, err = groups.AddHostsToGroup(ctx, group.ID, ids[:2])
	require.NoError(t, err)
	for path, table := range map[string]string{
		"/services/export?format=csv":                         "FROM flagged",
		"/scans/export?format=json":                           "FROM scan_jobs sj",
		"/services?page_size=1":                               "FROM flagged",
		"/groups/" + group.ID.String() + "/hosts?page_size=1": "JOIN host_group_members",
	} {
		statements := recorder.record(func() {
			w := c.do(http.MethodGet, path, "")
			require.Equal(t, http.StatusOK, w.Code, "%s: %.250s", path, w.Body.String())
		})
		var begins, queries int
		open := false
		for _, st := range statements {
			sql := strings.ToUpper(st.SQL)
			switch {
			case strings.HasPrefix(sql, "BEGIN"):
				begins++
				assert.Contains(t, sql, "REPEATABLE READ READ ONLY", path)
				open = true
			case strings.HasPrefix(sql, "ROLLBACK"):
				open = false
			case strings.Contains(st.SQL, table):
				assert.True(t, open, path)
				queries++
			}
		}
		assert.Equal(t, 1, begins, path)
		want := 2 // count and page
		if path == "/services/export?format=csv" {
			want = 1 // service exports skip the count
		}
		assert.Equal(t, want, queries, path)
		assert.False(t, open, path)
	}
}
