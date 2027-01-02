//go:build integration && unix

package scanning

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/enrichment/plugins/ubiquiti"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
	"github.com/anstrom/scanorama/internal/identity"
)

// Synthetic discovery v1 reply for 127.0.0.1 with a locally administered MAC.
const hallReply = "\x01\x00\x00\x6f" +
	"\x02\x00\x0a\x02\x00\x00\x00\x00\x01\x7f\x00\x00\x01" +
	"\x03\x00\x25UFP-UAP-B.MT7622_SOC.v1.1.0.4.example" +
	"\x0a\x00\x04\x00\x00\x00\x3c" +
	"\x0b\x00\x04Hall" +
	"\x0c\x00\x09UFP-UAP-B" +
	"\x10\x00\x02\xa6\x20" +
	"\x14\x00\x18Unifi-Protect-UAP-Bridge"

func loopbackUbiquiti(t *testing.T, repo *db.IdentityRepository, requests *atomic.Int32, reply string) *ScanConfig {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	go func() {
		var buf [5]byte
		for {
			n, peer, err := conn.ReadFromUDP(buf[:])
			if err != nil {
				return
			}
			requests.Add(1)
			if string(buf[:n]) == "\x01\x00\x00\x00" {
				_, _ = conn.WriteToUDP([]byte(reply), peer)
			}
		}
	}()
	plugin := ubiquiti.Plugin()
	plugin.UDPPort = conn.LocalAddr().(*net.UDPAddr).AddrPort().Port()
	engine, err := probe.New(probe.Limits{
		Concurrency: 1, AttemptsPerHost: 1, ProbeTimeout: time.Second, HostTimeout: 2 * time.Second,
	}, repo, plugin)
	require.NoError(t, err)
	return &ScanConfig{Targets: []string{"127.0.0.1"}, Ports: strconv.Itoa(int(plugin.UDPPort)),
		ScanType: scanTypeUDP, Source: db.ScanSourceAPI, Probes: engine}
}

func TestUbiquitiLocalDiscovery(t *testing.T) {
	database := setupTestDB(t)
	ctx := t.Context()
	repo := db.NewIdentityRepository(database)
	var requests atomic.Int32
	cfg := loopbackUbiquiti(t, repo, &requests, hallReply)
	port, err := strconv.Atoi(cfg.Ports)
	require.NoError(t, err)
	xml := strings.NewReplacer(
		"-sT", "-sU", "tcp", "udp", "user-set", "echo-reply", "syn-ack", "no-response",
		`state="open"`, `state="open|filtered"`, `<service name="http"/>`, "",
	).Replace(fmt.Sprintf(loopbackReportXML, port))
	imported, err := PrepareImport(ctx, database, cfg, []byte(xml), scanSnapshot(t, database))
	require.NoError(t, err)
	follow, err := imported.store(ctx)
	require.NoError(t, err)
	follow()
	require.Zero(t, requests.Load())

	var id uuid.UUID
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT id FROM hosts WHERE ip_address='127.0.0.1'`).Scan(&id))
	ids := []uuid.UUID{id}
	hosts := db.NewHostRepository(database)
	local := func(report string) {
		t.Helper()
		result, parseErr := ParseReport([]byte(report))
		require.NoError(t, parseErr)
		result.StartTime, result.ownershipSnapshot = time.Now(), scanSnapshot(t, database)
		_, storeErr := storeResults(ctx, database, cfg, result, nil)
		require.NoError(t, storeErr)
		// Run only the plugin and type refresh stages. A full local follow-up
		// would also discover the test machine's real DNS and mDNS identity.
		host, getErr := hosts.GetHost(ctx, id)
		require.NoError(t, getErr)
		enrichThenReEvaluate(database, ids, nil, func() []uuid.UUID {
			return runPluginEnrichment(ctx, database, cfg, []*db.Host{host}, result.Hosts)
		}, func() { refreshScanDeviceTypes(database, ids) })
	}
	local(xml)
	require.EqualValues(t, 1, requests.Load())
	current, err := repo.CurrentPluginObservations(ctx, ids)
	require.NoError(t, err)
	require.Len(t, current[id], 1)
	const source = "ubiquiti.discovery"
	assert.Equal(t, source, current[id][0].Source)
	assert.Equal(t, port, int(current[id][0].Target.Endpoint.Port()))
	require.Len(t, current[id][0].Facts, 8)
	h, err := hosts.GetHost(ctx, id)
	require.NoError(t, err)
	require.NotNil(t, h.DeviceType)
	const role = "access_point"
	assert.Equal(t, role, *h.DeviceType)
	assert.Contains(t, string(h.DeviceTypeEvidence), source)
	// The type, hardware product, and embedded OS applicability earn 55.
	// The open|filtered port contributes no service points.
	assert.Equal(t, 55, h.KnowledgeScore)
	assert.Nil(t, h.MACAddress)

	items, err := repo.HostPlatform(ctx, ids)
	require.NoError(t, err)
	replies := items[id].Structured
	require.Len(t, replies, 1)
	assert.Equal(t, "Hall", replies[0].Fields["name"])
	assert.Equal(t, "60", replies[0].Fields["uptime_seconds"])
	assert.Equal(t, "UFP-UAP-B.MT7622_SOC.v1.1.0.4.example", replies[0].Fields["component_firmware"])
	rules, err := identity.DefaultDeviceRecognition()
	require.NoError(t, err)
	match, from, ok := rules.StructuredModel(replies)
	require.True(t, ok)
	assert.Equal(t, source, from)
	assert.Equal(t, "ubiquiti-u6-lr", rules.HardwareID(match))
	decisions, err := db.NewDecisionRepository(database).Live(ctx, []uuid.UUID{id})
	require.NoError(t, err)
	require.Empty(t, decisions[id])

	local(strings.NewReplacer("open|filtered", "closed", "no-response", "port-unreach").Replace(xml))
	assert.EqualValues(t, 1, requests.Load())
	items, err = repo.HostPlatform(ctx, ids)
	require.NoError(t, err)
	assert.Empty(t, items[id].Structured)
	h, err = hosts.GetHost(ctx, id)
	require.NoError(t, err)
	require.NotNil(t, h.DeviceType)
	assert.NotEqual(t, role, *h.DeviceType)
}

func TestUbiquitiConsoleDiscovery(t *testing.T) {
	const reply = "\x01\x00\x00\x1b" +
		"\x02\x00\x0a\x02\x00\x00\x00\x00\x01\x7f\x00\x00\x01" +
		"\x15\x00\x04UDR7" +
		"\x2f\x00\x04\xcb\x00\x71\x05"
	database := setupTestDB(t)
	ctx := t.Context()
	repo := db.NewIdentityRepository(database)
	var requests atomic.Int32
	cfg := loopbackUbiquiti(t, repo, &requests, reply)
	h, err := db.NewHostRepository(database).CreateHost(ctx, db.CreateHostInput{IPAddress: "127.0.0.1", Status: "up"})
	require.NoError(t, err)
	role, confidence := "router", 95
	h.DeviceType, h.DeviceTypeConfidence = &role, &confidence
	port, err := strconv.ParseUint(cfg.Ports, 10, 16)
	require.NoError(t, err)
	local := Host{Address: "127.0.0.1", Status: "up", Ports: []Port{{
		Number: uint16(port), Protocol: "udp", State: portStateFiltered, openOrFiltered: true,
	}}}
	ids := runPluginEnrichment(ctx, database, cfg, []*db.Host{h}, []Host{local})
	require.EqualValues(t, 1, requests.Load())
	require.Equal(t, []uuid.UUID{h.ID}, ids)
	current, err := repo.CurrentPluginObservations(ctx, ids)
	require.NoError(t, err)
	require.Len(t, current[h.ID], 1)
	require.Len(t, current[h.ID][0].Facts, 3)

	devices, err := identity.DefaultDeviceRecognition()
	require.NoError(t, err)
	catalog, err := identity.DefaultCatalog()
	require.NoError(t, err)
	page, err := repo.ResolverInputs(ctx, ids, time.Now(), db.ResolverRules{Catalog: catalog, Devices: devices})
	require.NoError(t, err)
	got := page.Resolver(catalog.ProductInfo).Resolve(page.Hosts[h.ID], page.At).Identity.Hardware
	require.Equal(t, identity.AnswerAccepted, got.State)
	require.Equal(t, "Dream Router 7", *got.Label)
	require.Equal(t, "ubiquiti.discovery", got.Evidence.Source)
	assert.Empty(t, runPluginEnrichment(ctx, database, cfg, []*db.Host{h}, []Host{local}))
	assert.EqualValues(t, 1, requests.Load(), "a current exact model ends collection")
}
