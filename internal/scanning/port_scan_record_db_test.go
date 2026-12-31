//go:build integration

package scanning

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/Ullaakut/nmap/v4"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/nmapexec"
)

// #1394: a scan records that it port-scanned a host even when it stores neither
// port rows nor a timing for it.
func TestStoreHostResults_RecordsPortScan(t *testing.T) {
	database := setupTestDB(t)
	if database == nil {
		return
	}
	ctx := context.Background()

	for _, tt := range []struct {
		name, ip string
		ports    int
		want     bool
	}{
		{"every port summarized", "10.48.72.1", 1000, true},
		{"nmap gave up before any port", "10.48.72.2", 0, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			jobID := uuid.New()
			createScanJobForTest(t, ctx, database, jobID, tt.ip+"/32")

			_, _, err := storeHostResults(ctx, database, jobID, []Host{{
				Address: tt.ip, Status: db.HostStatusUp, PortCount: tt.ports, answeredAt: time.Now(),
			}})
			require.NoError(t, err)

			var at *time.Time
			var ports *int
			require.NoError(t, database.QueryRowContext(ctx,
				`SELECT last_port_scan_at, last_port_scan_ports FROM hosts WHERE ip_address = $1::inet`, tt.ip,
			).Scan(&at, &ports))
			if !tt.want {
				assert.Nil(t, at)
				assert.Nil(t, ports)
				return
			}
			require.NotNil(t, at)
			assert.Equal(t, tt.ports, *ports)
		})
	}
}

func TestConnectScanCoverageExcludesUDPPorts(t *testing.T) {
	database := setupTestDB(t)
	const address = "192.0.2.233"
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(), "DELETE FROM hosts WHERE ip_address=$1", address)
	})
	nmapexec.SetForTest(t, func(_ context.Context, _ string, opts ...nmap.Option) (*nmapexec.Report, []string, error) {
		args := scanArgs(t, opts)
		i := slices.Index(args, "-p")
		require.GreaterOrEqual(t, i, 0)
		report := fmt.Sprintf(`<nmaprun scanner="nmap"><host><status state="up" reason="syn-ack"/>
			<address addr="%s" addrtype="ipv4"/><ports><extraports state="closed" count="%d"/></ports></host>
			<runstats><hosts up="1" down="0" total="1"/></runstats></nmaprun>`, address, countPorts(args[i+1]))
		run, err := nmapexec.Parse([]byte(report))
		return run, nil, err
	})

	cfg := &ScanConfig{Targets: []string{address}, Ports: "T:1-99,U:161-200", ScanType: scanTypeConnect}
	result, err := RunScanWithContext(t.Context(), cfg, database)
	require.NoError(t, err)
	require.Len(t, result.Hosts, 1)
	assert.Equal(t, 99, result.Hosts[0].PortCount)
	var recorded bool
	require.NoError(t, database.QueryRowContext(t.Context(), `SELECT (regular_port_scan).period IS NOT NULL
		FROM hosts WHERE ip_address=$1`, address).Scan(&recorded))
	assert.False(t, recorded)
}
