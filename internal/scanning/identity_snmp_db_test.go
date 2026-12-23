package scanning

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

func TestStoreScanResults_IdentityScanProbesSNMPWithoutTCPResults(t *testing.T) {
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
	name := pq.QuoteIdentifier(cfg.Database)
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+name); err != nil {
		t.Skipf("Could not create a scratch database: %v", err)
	}
	t.Cleanup(func() {
		_, err := admin.ExecContext(ctx, "DROP DATABASE "+name)
		assert.NoError(t, err)
	})
	database, err := db.ConnectAndMigrate(ctx, &cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })

	ports, err := db.NewSettingsRepository(database).GetStringSetting(ctx, "smartscan.identity_enrichment.ports")
	require.NoError(t, err)
	require.Equal(t, "22,80,443", ports)
	const sysNameOID = ".1.3.6.1.2.1.1.5.0"
	const addr = "127.0.0.1"
	host, err := db.NewHostRepository(database).CreateHost(ctx, db.CreateHostInput{IPAddress: addr})
	require.NoError(t, err)

	scans := db.NewScanRepository(database)
	created, err := scans.CreateScan(ctx, db.CreateScanInput{
		Name: "identity test", Targets: []string{addr}, ScanType: "connect", Ports: "22,80,443",
		RunOptions: &db.ScanRunOptions{ProbeIdentitySNMP: true},
	})
	require.NoError(t, err)
	stored, err := scans.GetScan(ctx, created.ID)
	require.NoError(t, err)

	listener, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(addr)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	require.NoError(t, listener.SetDeadline(time.Now().Add(5*time.Second)))

	answered := make(chan error, 1)
	go func() {
		var buf [2048]byte
		n, peer, err := listener.ReadFromUDP(buf[:])
		if err != nil {
			answered <- err
			return
		}
		client := &gosnmp.GoSNMP{}
		request, err := client.SnmpDecodePacket(buf[:n])
		if err != nil {
			answered <- err
			return
		}
		if request.Community != "test-identity" || request.PDUType != gosnmp.GetRequest {
			answered <- fmt.Errorf("unexpected SNMP identity request")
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
		answered <- err
	}()

	config := ConfigFromScan(stored, "")
	config.SNMPCommunity = "test-identity"
	config.snmpPort = listener.LocalAddr().(*net.UDPAddr).AddrPort().Port()
	result := &ScanResult{StartTime: time.Now(), Stats: HostStats{Down: 1, Total: 1}}
	require.NoError(t, storeScanResults(ctx, database, config, result, &created.ID))
	require.NoError(t, <-answered)

	snmp := db.NewSNMPRepository(database)
	require.Eventually(t, func() bool {
		data, err := snmp.GetSNMPData(ctx, host.ID)
		return err == nil && data.SysName != nil && *data.SysName == "identity-switch"
	}, 5*time.Second, 25*time.Millisecond)
}
