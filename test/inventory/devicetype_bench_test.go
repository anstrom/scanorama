//go:build inventorybench

package inventory

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestDeviceTypeRefreshBenchmark measures one pass of the device type refresh, with
// no changes and with a different saved answer on 10% of hosts.
func TestDeviceTypeRefreshBenchmark(t *testing.T) {
	cfg := readSettings(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	admin, server := benchServer(t, ctx)
	dbConfig := createDatabase(t, ctx, admin, server,
		fmt.Sprintf("inventory_bench_types_%d_%d", cfg.size, time.Now().UnixNano()))
	database := connect(t, ctx, dbConfig)
	store(t, ctx, database, generate(cfg.size))

	require.NoError(t, refresher(database).RefreshAll(ctx))
	_, err := database.ExecContext(ctx, "VACUUM (ANALYZE)")
	require.NoError(t, err)
	proxied, recorder := through(t, dbConfig)
	recorded := refresher(connect(t, ctx, proxied))
	for _, changed := range []int{0, cfg.size / 10} {
		res, err := database.ExecContext(ctx, `UPDATE hosts SET device_type_confidence = NULL WHERE id IN (
			SELECT id FROM hosts WHERE device_type_source = 'inferred' ORDER BY md5(id::text) LIMIT $1)`, changed)
		require.NoError(t, err)
		n, err := res.RowsAffected()
		require.NoError(t, err)
		require.EqualValues(t, changed, n)

		start := time.Now()
		taken := recorder.record(func() { require.NoError(t, recorded.RefreshAll(ctx)) })
		elapsed := time.Since(start)
		var spent time.Duration
		for _, st := range taken {
			spent += st.Took
		}
		t.Logf("%d hosts, %d changed: elapsed %s, database %s, %d statements", cfg.size, changed,
			elapsed.Round(time.Millisecond), spent.Round(time.Millisecond), len(taken))
		var remaining int
		require.NoError(t, database.GetContext(ctx, &remaining, `SELECT count(*) FROM hosts
			WHERE device_type_source = 'inferred' AND device_type_confidence IS NULL`))
		require.Zero(t, remaining)
	}
}
