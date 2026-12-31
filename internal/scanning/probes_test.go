package scanning

import (
	"context"
	"net"
	"net/netip"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
	"github.com/anstrom/scanorama/internal/nmapexec"
)

func TestProbeUDPState(t *testing.T) {
	const host = `<host><status state="up" reason="syn-ack"/><address addr="192.0.2.10" addrtype="ipv4"/>
<ports>
<port protocol="udp" portid="1"><state state="open"/></port>
<port protocol="udp" portid="2"><state state="open|filtered"/></port>
<port protocol="udp" portid="3"><state state="filtered"/></port>
<port protocol="tcp" portid="4"><state state="open"/></port>
<port protocol="udp" portid="6"><state state="closed"/></port>
<extraports state="open|filtered"><extrareasons proto="udp" ports="5-7"/></extraports>
<extraports state="filtered"><extrareasons proto="udp" ports="8"/></extraports>
<extraports state="closed"><extrareasons proto="udp" ports="9"/></extraports>
<extraports state="open"><extrareasons proto="udp" ports="10"/></extraports>
<extraports state="open"><extrareasons proto="tcp" ports="11"/></extraports>
</ports></host>`
	run, parseErr := nmapexec.Parse([]byte(pnRunXML(host)))
	require.NoError(t, parseErr)
	var result ScanResult
	convertNmapResults(run, &result)
	require.Len(t, result.Hosts, 1)
	for port, want := range map[uint16]probe.State{
		1: probe.Open, 2: probe.OpenOrFiltered, 3: probe.Ineligible, 4: probe.Ineligible,
		5: probe.OpenOrFiltered, 6: probe.Ineligible, 7: probe.OpenOrFiltered, 8: probe.Ineligible,
		9: probe.Ineligible, 10: probe.Open, 11: probe.Ineligible, 12: probe.Ineligible,
	} {
		ep := probe.Endpoint{Protocol: "udp", Port: port}
		assert.Equal(t, want, result.Hosts[0].probePortState(ep), "port %d", port)
	}
}

func TestPluginHosts(t *testing.T) {
	const ip = "192.0.2.7"
	cfg := &ScanConfig{Targets: []string{"192.0.2.0/24", "scan.example"}}
	stored := &db.Host{ID: uuid.New(), IPAddress: db.IPAddr{IP: net.ParseIP(ip)}, Status: db.HostStatusUp}
	stored.MACAddress = &db.MACAddr{}
	require.NoError(t, stored.MACAddress.Scan("02:00:00:00:00:ab"))
	obs := Host{Address: ip, Status: db.HostStatusUp, MACAddress: "02:00:00:00:00:AB"}
	get := func() []probe.Host { return pluginHosts(cfg, []*db.Host{stored}, []Host{obs}) }
	got := get()
	require.Len(t, got, 1)
	assert.Equal(t, stored.ID, got[0].ID)
	assert.Equal(t, uuid.Nil, got[0].NetworkID)
	networkID := uuid.New()
	cfg.NetworkID = &networkID
	assert.Equal(t, networkID, get()[0].NetworkID)
	assert.Equal(t, stored.MACAddress.String(), got[0].MAC)

	for _, status := range []string{db.HostStatusDown, db.HostStatusUnknown} {
		obs.Status = status
		assert.Empty(t, get())
	}
	obs.Status = db.HostStatusUp
	obs.remote = true
	assert.Empty(t, get())
	obs.remote = false
	stored.IgnoreScanning = true
	assert.Empty(t, get())
	stored.IgnoreScanning = false
	stored.IPVacated = true
	assert.Empty(t, get())
	stored.IPVacated = false
	obs.MACAddress = "02:00:00:00:00:cd"
	assert.Empty(t, get())
	obs.MACAddress = ""
	obs.Address = "192.0.2.8"
	assert.Empty(t, get())
	obs.Address = ip
	cfg.Exclusions = []string{"192.0.2.0/28"}
	assert.Empty(t, get())
	cfg.Exclusions = nil
	cfg.Targets = []string{"192.0.2.8", "scan.example"}
	assert.Empty(t, get())
	obs.Hostname = "scan.example"
	obs.hostnameFromPTR = true
	assert.Empty(t, get())
	obs.hostnameFromPTR = false
	assert.Empty(t, get(), "a name from enrichment cannot expand scope")
	obs.targetName = "Scan.Example."
	assert.Len(t, get(), 1)
	cfg.Targets = []string{"device.local"}
	obs = *convertNmapHost(parsePnHost(t, `<host><status state="up" reason="echo-reply"/>
<address addr="192.0.2.7" addrtype="ipv4"/><hostnames><hostname name="device.local" type="user"/></hostnames></host>`))
	assert.Equal(t, "device", obs.Hostname)
	assert.Len(t, get(), 1)
}

func TestValidateProbeNetworks(t *testing.T) {
	id := uuid.New()
	_, cidr, err := net.ParseCIDR("192.0.2.0/24")
	require.NoError(t, err)
	hosts := []probe.Host{
		{Address: netip.MustParseAddr("192.0.2.1"), NetworkID: id},
		{Address: netip.MustParseAddr("198.51.100.1"), NetworkID: id},
	}
	validateProbeNetworks(hosts, []*db.Network{{ID: id, CIDR: db.NetworkAddr{IPNet: *cidr}}})
	assert.Equal(t, id, hosts[0].NetworkID)
	assert.Equal(t, uuid.Nil, hosts[1].NetworkID)
}

func TestLocalPluginRunner(t *testing.T) {
	database := &db.DB{}
	engine := &probe.Engine{}
	var got *probe.Engine
	runner := WithProbes(engine, func(_ context.Context, cfg *ScanConfig, _ *db.DB) (*ScanResult, error) {
		got = cfg.Probes
		return nil, nil
	})
	cfg := &ScanConfig{}
	for _, source := range []string{db.ScanSourceScheduled, db.ScanSourceAPI, ""} {
		cfg.Source = source
		_, err := runner(t.Context(), cfg, database)
		require.NoError(t, err)
		require.Same(t, engine, got)
		require.Nil(t, cfg.Probes)
	}
	_, err := runner(t.Context(), cfg, nil)
	require.NoError(t, err)
	require.Nil(t, got)
	remote, network := db.ScanSourceRemote, uuid.New()
	cfg = ConfigFromScan(&db.Scan{Source: &remote, NetworkID: &network}, "")
	require.Equal(t, &network, cfg.NetworkID)
	cfg.Probes = engine
	_, err = runner(t.Context(), cfg, database)
	require.NoError(t, err)
	require.Nil(t, got)
}

func TestProbeCandidatesRequireLiveCoveredHost(t *testing.T) {
	hosts := []Host{{Status: db.HostStatusUp, Ports: []Port{{Protocol: "udp", Number: 5678, State: portStateOpen}}}}
	assert.False(t, hasProbeCandidates(hosts, []probe.Endpoint{{Protocol: "tcp", Port: 5678}}))
	assert.True(t, hasProbeCandidates(hosts, []probe.Endpoint{{Protocol: "udp", Port: 5678}}))
	hosts[0].Status = db.HostStatusDown
	assert.False(t, hasProbeCandidates(hosts, []probe.Endpoint{{Protocol: "udp", Port: 5678}}))
}
