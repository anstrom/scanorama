//go:build integration

package scanning

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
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
			cleanupHost(t, database, tt.ip)
			jobID := uuid.New()
			createScanJobForTest(t, ctx, database, jobID, tt.ip+"/32")

			_, _, err := storeHostResults(ctx, database, jobID, []Host{{
				Address: tt.ip, Status: db.HostStatusUp, PortCount: tt.ports,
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
