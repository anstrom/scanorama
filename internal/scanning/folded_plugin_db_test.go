//go:build integration

package scanning

import (
	"context"
	"fmt"
	"net/netip"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/capability"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
	"github.com/anstrom/scanorama/internal/nmapexec"
)

func TestStoreFoldedPluginClosure(t *testing.T) {
	database := setupTestDB(t)
	ctx := t.Context()
	const address = "192.0.2.17"
	plugin := probe.Plugin{
		Name:        "Test plugin",
		Description: "Sends a test request and checks the reply.",
		ID:          "synthetic", UDPPort: 57002, Capabilities: []string{"http.title"},
		Trigger: func(probe.Evidence) bool { return true },
		Request: func(context.Context, probe.Target) ([]byte, error) { panic("unexpected request") },
		Decode:  func(context.Context, probe.Target, []byte) ([]probe.Value, error) { panic("unexpected reply") },
	}
	repo := db.NewIdentityRepository(database)
	engine, err := probe.New(probe.Limits{
		Concurrency: 1, AttemptsPerHost: 1, ProbeTimeout: time.Second, HostTimeout: time.Second,
	}, repo, plugin)
	require.NoError(t, err)
	cfg := &ScanConfig{Targets: []string{address}, ScanType: scanTypeUDP, Ports: "1-65535", Probes: engine}
	store := func(ports string) {
		t.Helper()
		doc := pnRunXML(fmt.Sprintf(`<host><status state="up" reason="echo-reply"/>
			<address addr="%s" addrtype="ipv4"/><ports>%s</ports></host>`, address, ports))
		run, parseErr := nmapexec.Parse([]byte(doc))
		require.NoError(t, parseErr)
		result := NewScanResult()
		convertNmapResults(run, result)
		result.ownershipSnapshot = scanSnapshot(t, database)
		_, err := storeResults(ctx, database, cfg, result, nil)
		require.NoError(t, err)
	}
	// A plugin answered on 57001 after an unanswered nmap probe. It is
	// no longer registered. A first reply on 57002 could be in flight.
	store(`<port protocol="udp" portid="57001"><state state="open|filtered"/></port>`)
	var id uuid.UUID
	require.NoError(t, database.QueryRowContext(ctx, "SELECT id FROM hosts WHERE ip_address=$1", address).Scan(&id))
	snapshot, err := db.NewHostRepository(database).ScanSnapshot(ctx)
	require.NoError(t, err)
	output, ok := capability.Lookup("http.title")
	require.True(t, ok)
	reply := probe.Observation{
		HostID: id, Source: "prior", ObservedAt: time.Now().Add(-time.Minute), Snapshot: snapshot,
		Target: probe.Target{Protocol: "udp", Endpoint: netip.MustParseAddrPort(address + ":57001"),
			State: probe.OpenOrFiltered},
		Facts: []capability.StoredFact{{Source: "http.title", ParserRef: output.ParserRef, Value: "Lab"}},
	}
	changed, err := repo.WriteObservation(ctx, reply)
	require.NoError(t, err)
	require.True(t, changed)
	const closed = `<extraports state="closed"><extrareasons proto="udp" ports="1-65535"/></extraports>`
	store(`<extraports state="filtered"><extrareasons proto="udp" ports="1-65535"/></extraports>`)
	store(`<port protocol="udp" portid="57001"><state state="open|filtered"/></port>
		<port protocol="udp" portid="57002"><state state="open|filtered"/></port>` + closed)
	closures := func() []int {
		t.Helper()
		var ports []int
		require.NoError(t, database.SelectContext(ctx, &ports, `SELECT port FROM address_ports
 WHERE ip_address=$1 AND closed_at IS NOT NULL AND transport='udp' ORDER BY port`, address))
		return ports
	}
	require.Empty(t, closures(), "filtered and explicitly listed ports must not be closed")
	store(closed)
	require.Equal(t, []int{57001, 57002}, closures())
	reply.Source = plugin.ID
	reply.Target.Endpoint = netip.MustParseAddrPort(address + ":57002")
	changed, err = repo.WriteObservation(ctx, reply)
	require.NoError(t, err)
	require.False(t, changed)
	current, err := repo.CurrentPluginObservations(ctx, []uuid.UUID{id})
	require.NoError(t, err)
	require.Empty(t, current[id])
}
