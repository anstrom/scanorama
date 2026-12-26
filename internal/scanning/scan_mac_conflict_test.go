//go:build integration

package scanning

import (
	"context"
	"testing"

	"github.com/Ullaakut/nmap/v3"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestStoreHostResults_PendingMACConflict checks that a scan of an address with
// a pending MAC conflict changes the existing host only when the host's own MAC
// answered (#1753).
func TestStoreHostResults_PendingMACConflict(t *testing.T) {
	const (
		ownMAC      = "bc:24:11:00:30:0a"
		knownMAC    = "bc:24:11:00:30:0b"
		conflictMAC = "bc:24:11:00:30:0c"
		otherMAC    = "bc:24:11:00:30:0d"
	)
	cases := []struct {
		name     string
		ip       string
		status   string // what the scan found
		scanMAC  string // as nmap writes it: upper case
		conflict bool
		vip      bool
		changed  bool
	}{
		{"no conflict, no MAC", "10.48.3.1", db.HostStatusUp, "", false, false, true},
		{"no MAC", "10.48.3.2", db.HostStatusUp, "", true, false, false},
		{"the conflicting MAC", "10.48.3.3", db.HostStatusUp, "BC:24:11:00:30:0C", true, false, false},
		{"a third MAC", "10.48.3.4", db.HostStatusUp, otherMAC, true, false, false},
		{"the host's MAC", "10.48.3.5", db.HostStatusUp, "BC:24:11:00:30:0A", true, false, true},
		{"a known MAC", "10.48.3.6", db.HostStatusUp, knownMAC, true, false, true},
		{"floating address", "10.48.3.7", db.HostStatusUp, otherMAC, true, true, true},
		{"down, no conflict", "10.48.3.8", db.HostStatusDown, "", false, false, true},
		{"down", "10.48.3.9", db.HostStatusDown, "", true, false, false},
		{"down floating address", "10.48.3.10", db.HostStatusDown, "", true, true, true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			database := setupTestDB(t)
			if database == nil {
				return
			}
			ctx := context.Background()
			cleanupHost(t, database, c.ip)

			hostID := uuid.New()
			_, err := database.ExecContext(ctx, `
				INSERT INTO hosts (id, ip_address, status, hostname, mac_address, is_vip, last_seen)
				VALUES ($1, $2, 'up', 'old.test', $3, $4, NOW() - INTERVAL '1 day')`,
				hostID, c.ip, ownMAC, c.vip)
			require.NoError(t, err)
			_, err = database.ExecContext(ctx,
				`INSERT INTO host_known_macs (host_id, mac_address) VALUES ($1, $2)`, hostID, knownMAC)
			require.NoError(t, err)
			if c.conflict {
				_, err = database.ExecContext(ctx,
					`INSERT INTO host_mac_conflicts (host_id, reported_mac) VALUES ($1, $2)`, hostID, conflictMAC)
				require.NoError(t, err)
			}

			jobID := uuid.New()
			// The job outlives its network, and a held host gets no port scans
			// for cleanupHost to find it by.
			deleteNowAndAfter(t, database, jobID, `DELETE FROM scan_jobs WHERE id = $1`)
			createScanJobForTest(t, ctx, database, jobID, c.ip+"/32")

			scanned := Host{Address: c.ip, Status: c.status, MACAddress: c.scanMAC}
			if c.status == db.HostStatusUp {
				scanned.Hostname = "new.test"
				scanned.OSName, scanned.OSFamily = "Linux 6.1", "Linux"
				scanned.Ports = []Port{{Number: 22, Protocol: "tcp", State: portStateOpen}}
			}
			stored, observations, err := storeHostResults(ctx, database, jobID, []Host{scanned})
			require.NoError(t, err)

			var status, hostname, osName string
			var seenNow bool
			var ports int
			require.NoError(t, database.QueryRowContext(ctx, `
				SELECT status, hostname, COALESCE(os_name, ''), last_seen > NOW() - INTERVAL '1 hour',
				       (SELECT COUNT(*) FROM port_scans WHERE host_id = hosts.id)
				FROM hosts WHERE id = $1`, hostID).Scan(&status, &hostname, &osName, &seenNow, &ports))

			updated := c.changed && c.status == db.HostStatusUp
			wantStatus, wantHostname, wantOS, wantPorts := db.HostStatusUp, "old.test", "", 0
			if updated {
				wantHostname, wantOS, wantPorts = "new.test", "Linux 6.1", 1
			}
			if c.changed && c.status == db.HostStatusDown {
				wantStatus = db.HostStatusDown
			}
			assert.Equal(t, wantStatus, status, "status")
			assert.Equal(t, wantHostname, hostname, "hostname")
			assert.Equal(t, wantOS, osName, "OS")
			assert.Equal(t, updated, seenNow, "last seen")
			assert.Equal(t, wantPorts, ports, "port scans")
			// A held host is not handed on to enrichment.
			assert.Len(t, stored, wantPorts)
			assert.Len(t, observations, wantPorts)
		})
	}
}

func TestConvertNmapHost_MACAddress(t *testing.T) {
	ip := nmap.Address{Addr: "192.0.2.1", AddrType: "ipv4"}
	mac := nmap.Address{Addr: "BC:24:11:00:30:0A", AddrType: "mac"}

	assert.Equal(t, mac.Addr, convertNmapHost(&nmap.Host{Addresses: []nmap.Address{ip, mac}}).MACAddress)
	assert.Empty(t, convertNmapHost(&nmap.Host{Addresses: []nmap.Address{ip}}).MACAddress)
}
