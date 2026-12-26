package scanning

import (
	"context"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/test/helpers"
)

const testSNMPCommunity = "test-identity"

func TestSNMPCommunityOnWire(t *testing.T) {
	database := setupIdentitySNMPTestDB(t)
	ctx := context.Background()
	t.Setenv("SCANORAMA_SECRET_KEY", strings.Repeat("a1", 32))
	_, err := db.NewSNMPCredentialsRepository(database).UpsertSNMPCredential(ctx, &db.SNMPCredential{
		Version: db.SNMPVersionV2c, Community: testSNMPCommunity,
	})
	require.NoError(t, err)

	const addr = "127.0.0.1"
	host, err := db.NewHostRepository(database).CreateHost(ctx, db.CreateHostInput{IPAddress: addr})
	require.NoError(t, err)
	scans := db.NewScanRepository(database)
	snmp := db.NewSNMPRepository(database)
	legacy, err := scans.CreateScan(ctx, db.CreateScanInput{
		Name: "historical SNMP result", Targets: []string{addr}, ScanType: "udp", Ports: "161",
	})
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `
		INSERT INTO port_scans (job_id, host_id, port, protocol, state)
		VALUES ($1, $2, 161, 'udp', 'open')`, legacy.ID, host.ID)
	require.NoError(t, err)

	cases := []struct {
		name, wantCommunity, portState, override string
		identity, explicit, known                bool
	}{
		{name: "automatic identity on unseen host with historical open row", identity: true, wantCommunity: "public"},
		{name: "explicit identity on unseen host", identity: true, explicit: true, wantCommunity: testSNMPCommunity},
		{name: "automatic identity with stored SNMP data", identity: true,
			known: true, wantCommunity: testSNMPCommunity},
		{name: "regular scan with unanswered UDP 161", portState: "open|filtered", wantCommunity: "public"},
		{name: "scheduled scan override with unanswered UDP 161", portState: "open|filtered",
			override: "scheduled-override", wantCommunity: "public"},
		{name: "regular scan with a fresh UDP 161 reply", portState: "open", wantCommunity: testSNMPCommunity},
		{name: "regular scan with stored SNMP data", portState: "open|filtered",
			known: true, wantCommunity: testSNMPCommunity},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := database.ExecContext(ctx, "DELETE FROM host_snmp_data WHERE host_id = $1", host.ID)
			require.NoError(t, err)
			if tc.known {
				saved, err := snmp.UpsertSNMPData(ctx, addr, &db.HostSNMPData{HostID: host.ID, CollectedAt: time.Now()})
				require.NoError(t, err)
				require.True(t, saved)
			}
			scanType, ports, source := "udp", "161", db.ScanSourceScheduled
			if tc.identity {
				scanType, ports, source = "connect", "22,80,443", db.ScanSourceAPI
			}
			created, err := scans.CreateScan(ctx, db.CreateScanInput{
				Name: "SNMP test", Targets: []string{addr}, ScanType: scanType, Ports: ports, Source: &source,
				RunOptions: &db.ScanRunOptions{ProbeIdentitySNMP: tc.identity, ExplicitIdentityRefresh: tc.explicit},
			})
			require.NoError(t, err)
			stored, err := scans.GetScan(ctx, created.ID)
			require.NoError(t, err)

			port, answered := serveTestSNMP(t, addr)
			config := ConfigFromScan(stored, "")
			config.snmpPort = port
			config.SNMPCommunity = tc.override
			if tc.identity {
				result := &ScanResult{StartTime: time.Now(), Stats: HostStats{Down: 1, Total: 1}}
				require.NoError(t, storeScanResults(ctx, database, config, result, &created.ID))
			} else {
				observation := convertNmapHost(parsePnHost(t, fmt.Sprintf(`<host>
					<status state="up" reason="syn-ack"/><address addr="%s" addrtype="ipv4"/>
					<ports><port protocol="udp" portid="161"><state state="%s"/></port></ports>
					</host>`, addr, tc.portState)))
				require.NotNil(t, observation)
				runSNMPEnrichment(database, []Host{*observation}, config)
			}
			capture := <-answered
			require.NoError(t, capture.err)
			assert.Equal(t, tc.wantCommunity, capture.community)
			require.Eventually(t, func() bool {
				data, err := snmp.GetSNMPData(ctx, host.ID)
				return err == nil && data.SysName != nil && *data.SysName == "identity-switch"
			}, 5*time.Second, 25*time.Millisecond)
		})
	}
}

// TestSNMPIdentityProbe_PendingMACConflict checks that an identity scan's
// direct probe leaves a host held by a MAC conflict alone (#1753). The target is
// probed even when the scan stored nothing for it.
func TestSNMPIdentityProbe_PendingMACConflict(t *testing.T) {
	database := setupIdentitySNMPTestDB(t)
	ctx := context.Background()

	const addr, ownMAC, otherMAC = "127.0.0.1", "bc:24:11:00:31:0a", "bc:24:11:00:31:0c"
	host, err := db.NewHostRepository(database).CreateHost(ctx, db.CreateHostInput{IPAddress: addr})
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `UPDATE hosts SET mac_address = $2 WHERE id = $1`, host.ID, ownMAC)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx,
		`INSERT INTO host_mac_conflicts (host_id, reported_mac) VALUES ($1, $2)`, host.ID, otherMAC)
	require.NoError(t, err)
	scans := db.NewScanRepository(database)
	snmp := db.NewSNMPRepository(database)

	cases := []struct {
		name, status, mac string
		vip, probed       bool
	}{
		{name: "down", status: db.HostStatusDown},
		{name: "another MAC answered", status: db.HostStatusUp, mac: otherMAC},
		{name: "the host's MAC answered", status: db.HostStatusUp, mac: ownMAC, probed: true},
		{name: "floating address", status: db.HostStatusDown, vip: true, probed: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := database.ExecContext(ctx, "DELETE FROM host_snmp_data WHERE host_id = $1", host.ID)
			require.NoError(t, err)
			_, err = database.ExecContext(ctx, "UPDATE hosts SET is_vip = $2 WHERE id = $1", host.ID, tc.vip)
			require.NoError(t, err)
			source := db.ScanSourceAPI
			created, err := scans.CreateScan(ctx, db.CreateScanInput{
				Name: "SNMP test", Targets: []string{addr}, ScanType: "connect", Ports: "22", Source: &source,
				RunOptions: &db.ScanRunOptions{ProbeIdentitySNMP: true, ExplicitIdentityRefresh: true},
			})
			require.NoError(t, err)
			stored, err := scans.GetScan(ctx, created.ID)
			require.NoError(t, err)
			port, answered := serveTestSNMP(t, addr)
			config := ConfigFromScan(stored, "")
			config.snmpPort = port

			_, observations, err := storeHostResults(ctx, database, created.ID,
				[]Host{{Address: addr, Status: tc.status, MACAddress: tc.mac}})
			require.NoError(t, err)
			runSNMPEnrichment(database, observations, config)

			data, err := snmp.GetSNMPData(ctx, host.ID)
			if tc.probed {
				require.NoError(t, err)
				require.NotNil(t, data.SysName)
				assert.Equal(t, "identity-switch", *data.SysName)
				return
			}
			assert.Error(t, err, "nothing is stored for a held host")
			// The community must not reach whatever holds the address.
			select {
			case capture := <-answered:
				assert.Fail(t, "an SNMP request was sent", "community %q", capture.community)
			case <-time.After(100 * time.Millisecond):
			}
		})
	}
}

func setupIdentitySNMPTestDB(t *testing.T) *db.DB {
	t.Helper()
	if testing.Short() {
		t.Skip("Skipping database integration test in short mode")
	}
	ctx := context.Background()
	cfg := getTestDatabaseConfig()
	admin, err := db.Connect(ctx, &cfg)
	if err != nil {
		t.Skipf("Could not connect to the test database: %v", err)
	}
	t.Cleanup(func() { _ = admin.Close() })

	// The end-to-end scan tests share the 127.0.0.1 host and clean up rows
	// by timestamp. Keep this fixture in a database they cannot touch.
	cfg.Database = fmt.Sprintf("scanorama_test_identity_%d", time.Now().UnixNano())
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+pq.QuoteIdentifier(cfg.Database)); err != nil {
		t.Skipf("Could not create a scratch database: %v", err)
	}
	t.Cleanup(func() { helpers.DropScratchDatabase(admin, cfg.Database, t.Logf) })
	database, err := db.ConnectAndMigrate(ctx, &cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })

	ports, err := db.NewSettingsRepository(database).GetStringSetting(ctx, "smartscan.identity_enrichment.ports")
	require.NoError(t, err)
	require.Equal(t, "22,80,443", ports)
	return database
}

type snmpCapture struct {
	community string
	err       error
}

func serveTestSNMP(t *testing.T, addr string) (port uint16, response <-chan snmpCapture) {
	t.Helper()
	const sysNameOID = ".1.3.6.1.2.1.1.5.0"
	listener, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(addr)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	require.NoError(t, listener.SetDeadline(time.Now().Add(5*time.Second)))

	answered := make(chan snmpCapture, 1)
	go func() {
		var buf [2048]byte
		n, peer, err := listener.ReadFromUDP(buf[:])
		if err != nil {
			answered <- snmpCapture{err: err}
			return
		}
		client := &gosnmp.GoSNMP{}
		request, err := client.SnmpDecodePacket(buf[:n])
		if err != nil {
			answered <- snmpCapture{err: err}
			return
		}
		if request.PDUType != gosnmp.GetRequest {
			answered <- snmpCapture{err: fmt.Errorf("unexpected SNMP identity request")}
			return
		}
		reply := gosnmp.SnmpPacket{
			Version: request.Version, Community: request.Community, RequestID: request.RequestID,
			PDUType:   gosnmp.GetResponse,
			Variables: []gosnmp.SnmpPDU{{Name: sysNameOID, Type: gosnmp.OctetString, Value: []byte("identity-switch")}},
		}
		raw, err := reply.MarshalMsg()
		if err == nil {
			_, err = listener.WriteToUDP(raw, peer)
		}
		answered <- snmpCapture{community: request.Community, err: err}
	}()

	return listener.LocalAddr().(*net.UDPAddr).AddrPort().Port(), answered
}
