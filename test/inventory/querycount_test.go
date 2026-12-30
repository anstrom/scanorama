//go:build integration

package inventory

import (
	"context"
	"fmt"
	"net/http"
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
	// the relevant OS or router model evidence once for the whole batch.
	const perRequest = 2 + 2 + classifierReads + osResolverReads
	assert.Equal(t, 2*perRequest, len(statements), "OS resolution and planning for %d hosts", size)
	c := newClient(t, database)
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
