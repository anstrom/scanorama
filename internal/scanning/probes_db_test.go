//go:build integration && unix

package scanning

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
	"github.com/anstrom/scanorama/internal/identity"
)

type probeRecorder struct {
	built      atomic.Int32
	requests   atomic.Int32
	beforeSend func()
	writes     atomic.Int32
	last       atomic.Pointer[probe.Observation]
	store      probe.Writer
}

func (r *probeRecorder) WriteObservation(ctx context.Context, o probe.Observation) (bool, error) {
	r.last.Store(&o)
	r.writes.Add(1)
	if r.store != nil {
		return r.store.WriteObservation(ctx, o)
	}
	return true, nil
}

func (r *probeRecorder) config(t *testing.T) *ScanConfig {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	port := conn.LocalAddr().(*net.UDPAddr).AddrPort().Port()
	go func() {
		var b [1]byte
		for {
			n, peer, err := conn.ReadFromUDP(b[:])
			if err != nil {
				return
			}
			r.requests.Add(1)
			if _, err = conn.WriteToUDP(b[:n], peer); err != nil {
				return
			}
		}
	}()
	plugin := probe.Plugin{
		ID: "lab.device", UDPPort: port, Capabilities: []string{"lab.device.board"},
		Trigger: func(probe.Evidence) bool { return true },
		Request: func(context.Context, probe.Target) ([]byte, error) {
			r.built.Add(1)
			if r.beforeSend != nil {
				r.beforeSend()
			}
			return []byte("x"), nil
		},
		Decode: func(_ context.Context, _ probe.Target, b []byte) ([]probe.Value, error) {
			return []probe.Value{{Capability: "lab.device.board", Text: string(b)}}, nil
		},
	}
	engine, err := probe.New(probe.Limits{
		Concurrency: 1, AttemptsPerHost: 1, ProbeTimeout: time.Second, HostTimeout: 2 * time.Second,
	}, r, plugin)
	require.NoError(t, err)
	return &ScanConfig{Targets: []string{"127.0.0.1"}, Ports: strconv.Itoa(int(port)), ScanType: scanTypeUDP,
		Source: db.ScanSourceAPI, Probes: engine}
}

func TestConfiguredProbeNetworks(t *testing.T) {
	database := setupTestDB(t)
	_, err := database.ExecContext(t.Context(), `INSERT INTO networks (name,cidr,discovery_method)
		VALUES ('East','192.0.2.0/24','tcp')`)
	require.NoError(t, err)
	hosts := []probe.Host{{Address: netip.MustParseAddr("192.0.2.1")}}
	prefixes, err := probePrefixes(t.Context(), db.NewNetworkRepository(database), []string{"198.51.100.0/24"}, hosts)
	require.NoError(t, err)
	assert.Contains(t, prefixes, netip.MustParsePrefix("198.51.100.0/24"))
	assert.Equal(t, []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}, hosts[0].ConfiguredNetworks)
}

func TestPluginImportAndLocalPolicy(t *testing.T) {
	database := setupTestDB(t)
	ctx := t.Context()
	var recorder probeRecorder
	cfg := recorder.config(t)
	port, err := strconv.Atoi(cfg.Ports)
	require.NoError(t, err)
	xml := strings.ReplaceAll(fmt.Sprintf(loopbackReportXML, port), `protocol="tcp"`, `protocol="udp"`)
	imported, err := PrepareImport(ctx, database, cfg, []byte(xml), scanSnapshot(t, database))
	require.NoError(t, err)
	follow, err := imported.store(ctx)
	require.NoError(t, err)
	follow()
	require.Zero(t, recorder.built.Load(), "an import must never invoke the request builder")

	// Replay the same fixture as a local result. A real response proves the
	// import check had a reachable endpoint and an eligible plugin.
	result, err := ParseReport([]byte(xml))
	require.NoError(t, err)
	networkID := uuid.New()
	_, err = database.ExecContext(ctx, `INSERT INTO networks (id,name,cidr,scan_ports,scan_type,discovery_method)
		VALUES ($1,'loopback','127.0.0.0/8','22','connect','tcp')`, networkID)
	require.NoError(t, err)
	recorder.store = db.NewIdentityRepository(database)
	result.StartTime = time.Now()
	follow, err = storeResults(ctx, database, cfg, result, nil)
	require.NoError(t, err)
	follow()
	require.EqualValues(t, 1, recorder.requests.Load())
	require.EqualValues(t, 1, recorder.writes.Load())
	saved := recorder.last.Load()
	require.NotNil(t, saved)
	assert.Equal(t, networkID, saved.NetworkID)
	require.NoError(t, db.NewHostRepository(database).CheckScanSnapshot(ctx, saved.Snapshot))

	var id uuid.UUID
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT id FROM hosts WHERE ip_address = '127.0.0.1'`).Scan(&id))
	current, err := db.NewIdentityRepository(database).CurrentPluginObservations(ctx, []uuid.UUID{id})
	require.NoError(t, err)
	// Loopback may also return the test machine's own mDNS model.
	var networks []uuid.UUID
	for _, obs := range current[id] {
		if obs.Source == "lab.device" {
			networks = append(networks, obs.NetworkID)
		}
	}
	require.Equal(t, []uuid.UUID{networkID}, networks)
	h, err := db.NewHostRepository(database).GetHost(ctx, id)
	require.NoError(t, err)
	require.Positive(t, h.KnowledgeScore)
	verifyStoredModel(t, database, id)
	require.EqualValues(t, 1, recorder.requests.Load(), "offline recognition must not probe again")
	stored := []*db.Host{h}
	run := func() { runPluginEnrichment(ctx, database, cfg, stored, result.Hosts) }
	cfg.Source = db.ScanSourceRemote
	run()
	cfg.Source = db.ScanSourceAPI
	cfg.Exclusions = []string{"127.0.0.1"}
	run()
	cfg.Exclusions = nil
	recorder.beforeSend = func() {
		_, insertErr := db.NewNetworkRepository(database).InsertExclusion(
			ctx, nil, "127.0.0.1/32", "added while queued")
		assert.NoError(t, insertErr)
	}
	run()
	assert.EqualValues(t, 2, recorder.built.Load(), "the second request was prepared before policy changed")
	assert.EqualValues(t, 1, recorder.requests.Load())
}

func TestPluginBroadcastAndMovedHost(t *testing.T) {
	database := setupTestDB(t)
	ctx := t.Context()
	var recorder probeRecorder
	cfg := recorder.config(t)
	const ip = "127.0.0.3"
	cfg.Targets = []string{ip}
	h, err := db.NewHostRepository(database).UpsertForScan(
		ctx, db.IPAddr{IP: net.ParseIP(ip)}, db.HostStatusUp, "", "", time.Now())
	require.NoError(t, err)
	port, err := strconv.ParseUint(cfg.Ports, 10, 16)
	require.NoError(t, err)
	obs := Host{Address: ip, Status: db.HostStatusUp, Ports: []Port{
		{Protocol: scanTypeUDP, Number: uint16(port), State: portStateOpen},
	}}
	run := func() { runPluginEnrichment(ctx, database, cfg, []*db.Host{h}, []Host{obs}) }
	_, err = database.ExecContext(ctx, `INSERT INTO networks (name,cidr,scan_ports,scan_type,discovery_method)
		VALUES ('lab','127.0.0.0/30','22','connect','tcp')`)
	require.NoError(t, err)
	run()
	assert.Zero(t, recorder.built.Load(), "registered broadcast")
	_, err = database.ExecContext(ctx, `DELETE FROM networks WHERE name='lab'`)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `UPDATE hosts SET ip_address='127.0.0.4' WHERE id=$1`, h.ID)
	require.NoError(t, err)
	run()
	assert.EqualValues(t, 1, recorder.built.Load(), "the moved host reached the live policy check")
	assert.Zero(t, recorder.requests.Load(), "moved host")
}

func TestPluginRefreshBeforeHook(t *testing.T) {
	database := setupTestDB(t)
	ctx := t.Context()
	h, err := db.NewHostRepository(database).CreateHost(ctx, db.CreateHostInput{IPAddress: "192.0.2.3"})
	require.NoError(t, err)
	ids := []uuid.UUID{h.ID}
	for _, pluginFirst := range []bool{true, false} {
		t.Run(fmt.Sprintf("pluginFirst=%t", pluginFirst), func(t *testing.T) {
			called := false
			SetPostScanHook(func(d *db.DB, got []uuid.UUID) {
				if d != database {
					return
				}
				called = true
				assert.Equal(t, ids, got)
				var score int
				var source string
				err := d.QueryRowContext(ctx,
					`SELECT knowledge_score, device_type_source FROM hosts WHERE id=$1`, h.ID).Scan(&score, &source)
				assert.NoError(t, err)
				assert.Positive(t, score)
				assert.Equal(t, "inferred", source)
			})
			t.Cleanup(func() { SetPostScanHook(nil) })
			done := make(chan struct{})
			// Model an initial refresh that publishes a stale snapshot.
			task := func() {
				if pluginFirst {
					<-done
				}
				_, err := database.ExecContext(ctx,
					`UPDATE hosts SET knowledge_score=0, device_type_source=NULL WHERE id=$1`, h.ID)
				assert.NoError(t, err)
				if !pluginFirst {
					close(done)
				}
			}
			identify := func() []uuid.UUID {
				if !pluginFirst {
					<-done
				}
				_, err := database.ExecContext(ctx, `UPDATE hosts SET os_family='Linux' WHERE id=$1`, h.ID)
				assert.NoError(t, err)
				if pluginFirst {
					close(done)
				}
				return ids
			}
			enrichThenReEvaluate(database, ids, identify, task)
			assert.True(t, called)
		})
	}
}

// Only the reviewed YAML supplies the link between the echoed board and
// an existing hardware target. Neither the collector nor the writer knows it.
func verifyStoredModel(t *testing.T, database *db.DB, id uuid.UUID) {
	t.Helper()
	page, err := db.NewIdentityRepository(database).HostPlatform(t.Context(), []uuid.UUID{id})
	require.NoError(t, err)
	replies := page[id].Structured
	require.NotEmpty(t, replies)
	rules, err := identity.LoadDeviceRecognition([]byte(`
version: 1
devices:
  - device_id: devialet
    brand: Devialet
    structured_hints:
      - id: echo-speaker
        product: devialet-dione
        match: {source: lab.device, fields: {board: x}}
`))
	require.NoError(t, err)
	model, source, consistent := rules.StructuredModel(replies)
	require.True(t, consistent)
	require.Equal(t, "lab.device", source)
	require.Equal(t, "devialet-dione", rules.HardwareID(model))
	decisions, err := db.NewDecisionRepository(database).Live(t.Context(), []uuid.UUID{id})
	require.NoError(t, err)
	require.Empty(t, decisions[id])
}
