//go:build inventorybench

package inventory

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

func TestInventoryRequests(t *testing.T) {
	ctx := t.Context()
	size := settingInt(t, "SIZE", 5000)
	admin, server := benchServer(t, ctx)
	cfg := createDatabase(t, ctx, admin, server, fmt.Sprintf("inventory_requests_%d", time.Now().UnixNano()))
	database := connect(t, ctx, cfg)
	hosts := generate(size)
	store(t, ctx, database, hosts)
	if percent := settingInt(t, "JOINED", 0); percent > 0 {
		_, err := database.ExecContext(ctx, `WITH numbered AS (
 SELECT id,ip_address, (row_number() OVER (ORDER BY id)-1)/2 AS pair FROM hosts
 WHERE NOT ip_vacated AND NOT is_vip ORDER BY id LIMIT $1
)
INSERT INTO device_members(host_id,device_id)
SELECT id,md5(pair::text)::uuid FROM numbered`, size*percent/100)
		require.NoError(t, err)
	}
	_, err := database.ExecContext(ctx, `INSERT INTO networks(name,cidr)
 SELECT 'bench-'||i, set_masklen($1::inet + (i * 65536),16)::cidr FROM generate_series(0,76) i`, jobNetwork)
	require.NoError(t, err)
	// The fixture registers networks after inserting hosts, so backfill
	// their address counters just as NetworkRepository.InsertNetwork does.
	_, err = database.ExecContext(ctx, `UPDATE networks n SET (host_count,active_host_count)=(
 SELECT count(*),count(*) FILTER (WHERE status='up') FROM hosts
 WHERE NOT ip_vacated AND ip_address <<= n.cidr)`)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, "ANALYZE")
	require.NoError(t, err)
	t.Logf("size=%d composition=%v rows=%v", size, composition(hosts), tableRows(t, ctx, database))
	networks := func() time.Duration {
		start := time.Now()
		v, err := db.NewIdentityRepository(database).BeginInventory(ctx)
		require.NoError(t, err)
		defer v.Close()
		rows, err := db.NewNetworkRepository(database).ListNetworks(v.Context(ctx), db.NetworkFilters{})
		require.NoError(t, err)
		require.Len(t, rows, 78)
		return time.Since(start)
	}
	networks()
	samples := make([]time.Duration, 5)
	for i := range samples {
		samples[i] = networks()
	}
	slices.Sort(samples)
	t.Logf("networks median=%s samples=%v", samples[2], samples)
	status := func() time.Duration {
		start := time.Now()
		v, err := db.NewIdentityRepository(database).BeginInventory(ctx)
		require.NoError(t, err)
		defer v.Close()
		_, err = db.NewStatsRepository(database).HostsByStatus(v.Context(ctx))
		require.NoError(t, err)
		return time.Since(start)
	}
	status()
	times := make([]time.Duration, 5)
	for i := range times {
		times[i] = status()
	}
	slices.Sort(times)
	t.Logf("status median=%s", times[2])
	c := newClient(t, database)
	proxied, recorder := through(t, cfg)
	counting := newClient(t, connect(t, ctx, proxied))
	for _, path := range []string{
		"/hosts?page_size=50", "/hosts?os=Linux&page_size=50", "/hosts?sort_by=os_family&page_size=50",
		"/stats/summary", "/hosts/coverage", "/catalog/product-counts", "/smart-scan/suggestions",
	} {
		request := func(c *client) time.Duration {
			start := time.Now()
			w := c.do(http.MethodGet, path, "")
			took := time.Since(start)
			require.Equal(t, http.StatusOK, w.Code, "%s: %.250s", path, w.Body.String())
			require.NotEmpty(t, w.Body.Bytes())
			return took
		}
		request(counting)
		statements := recorder.record(func() { request(counting) })
		if path == "/hosts?page_size=50" {
			for _, st := range statements {
				if !strings.Contains(st.SQL, "FROM device_members") {
					continue
				}
				var plan []string
				require.NoError(t, database.SelectContext(ctx, &plan, "EXPLAIN (ANALYZE, BUFFERS) "+st.SQL, st.Args...))
				for _, line := range plan {
					if strings.Contains(line, "device_interface_reports") {
						t.Log(strings.TrimSpace(line))
					}
				}
			}
		}
		request(c)
		samples := make([]time.Duration, 0, 5)
		for range 5 {
			samples = append(samples, request(c).Round(time.Millisecond))
		}
		slices.Sort(samples)
		t.Logf("%s median=%s statements=%d samples=%v", path, samples[len(samples)/2], len(statements), samples)
	}
}
