//go:build inventorybench

package inventory

import (
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestInventoryRequests(t *testing.T) {
	ctx := t.Context()
	size := settingInt(t, "SIZE", 5000)
	admin, server := benchServer(t, ctx)
	cfg := createDatabase(t, ctx, admin, server, fmt.Sprintf("inventory_requests_%d", time.Now().UnixNano()))
	database := connect(t, ctx, cfg)
	hosts := generate(size)
	store(t, ctx, database, hosts)
	t.Logf("size=%d composition=%v rows=%v", size, composition(hosts), tableRows(t, ctx, database))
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
		request(c)
		samples := make([]time.Duration, 0, 5)
		for range 5 {
			samples = append(samples, request(c).Round(time.Millisecond))
		}
		slices.Sort(samples)
		t.Logf("%s median=%s statements=%d samples=%v", path, samples[len(samples)/2], len(statements), samples)
	}
}
