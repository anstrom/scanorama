package scanning

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
	"github.com/anstrom/scanorama/internal/nmapexec"
)

func TestSmartRunFollowUpEvaluatesAlerts(t *testing.T) {
	calls := 0
	SetAlertEvaluator(func() { calls++ })
	t.Cleanup(func() { SetAlertEvaluator(nil) })
	id := uuid.New()
	cfg := &ScanConfig{smartRunID: &id, smartRunStage: db.StagePorts}
	followResults(t.Context(), nil, cfg, nil, nil)
	assert.Equal(t, 1, calls)
}

func TestSmartRunCountsExplicitAndSummarizedPorts(t *testing.T) {
	tally := countRunPorts([]*db.Host{{}}, []Host{{
		Status: db.HostStatusUp,
		Ports: []Port{{Number: 22, Protocol: db.ProtocolTCP, State: db.PortStateOpen},
			{Number: 161, Protocol: db.ProtocolUDP, State: db.PortStateClosed}},
		folded: []foldedPorts{{Protocol: db.ProtocolUDP, ranges: [][2]int{{100, 102}}, openOrFiltered: true}},
	}})
	assert.Equal(t, RunPortTally{
		Ranges: []RunPortRange{
			{Protocol: db.ProtocolTCP, State: db.PortStateOpen, First: 22, Last: 22},
			{Protocol: db.ProtocolUDP, State: db.PortStateClosed, First: 161, Last: 161},
			{Protocol: db.ProtocolUDP, First: 100, Last: 102},
		},
		Answered: true, Saved: true, TCP: 1, UDP: 4, UDPClosed: 1, UDPNoReply: 3,
	}, tally)
}

func TestSmartRunTallyDistinguishesRepliesAndTimeouts(t *testing.T) {
	for _, tc := range []struct {
		name, ports     string
		reply, timedOut bool
	}{
		{"TCP open", `<port protocol="tcp" portid="22"><state state="open"/></port>`, true, false},
		{"UDP open", `<port protocol="udp" portid="53"><state state="open"/></port>`, true, false},
		{"TCP closed", `<extraports state="closed" count="100"/>`, true, false},
		{"UDP closed", `<port protocol="udp" portid="53"><state state="closed"/></port>`, true, false},
		{"filtered", `<port protocol="tcp" portid="22"><state state="filtered"/></port>`, false, false},
		{"target firewall reply",
			`<port protocol="tcp" portid="22"><state state="filtered" reason="admin-prohibited"/></port>`, true, false},
		{"open or filtered", `<port protocol="udp" portid="53"><state state="open|filtered"/></port>`, false, false},
		{"timed out", "", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run, err := nmapexec.Parse([]byte(`<nmaprun><host><status state="up" reason="user-set"/>
				<address addr="192.0.2.1" addrtype="ipv4"/><ports>` + tc.ports + `</ports></host></nmaprun>`))
			require.NoError(t, err)
			run.Hosts[0].TimedOut = tc.timedOut
			var result ScanResult
			convertNmapResults(run, &result)
			tally := countRunPorts(nil, result.Hosts)
			assert.Equal(t, tc.reply, tally.Answered)
			assert.Equal(t, tc.timedOut, tally.TimedOut)
		})
	}
}

func TestSmartRunDispatchesCollectorsByStage(t *testing.T) {
	banner, snmp, plugin := 0, 0, 0
	checks := runCollectors{
		banner: func() { banner++ }, dns: func() {}, mdns: func() {},
		snmp: func() { snmp++ }, plugin: func() { plugin++ },
	}
	runFollowChecks(&ScanConfig{smartRunStage: db.StageServices}, true, checks)
	runFollowChecks(&ScanConfig{smartRunStage: db.StageIdentity}, true, checks)
	runFollowChecks(&ScanConfig{smartRunStage: db.StageIdentify, smartRunPlugin: "test.plugin"}, true, checks)
	assert.Equal(t, [3]int{1, 1, 1}, [3]int{banner, snmp, plugin})
}

func TestSmartRunProbeIgnoresPreviousReplyWait(t *testing.T) {
	id := uuid.New()
	host := &probe.Host{}
	configureRunProbe(t.Context(), nil, &ScanConfig{ScanID: &id, smartRunPlugin: "test.plugin"}, host)
	assert.True(t, host.Evidence.IgnoreReplyWait)
	assert.Equal(t, "test.plugin", host.OnlyPlugin)
}

func TestSmartRunLabelsOnlyTheServiceForAnIgnoredNmapProduct(t *testing.T) {
	const product = "TomTom httpd"
	assert.Equal(t, "http", runServiceLabel(Port{Service: "http", ServiceInfo: product, Version: "1.2"}))
	assert.Equal(t, product+" extended 1.2",
		runServiceLabel(Port{Service: "http", ServiceInfo: product + " extended", Version: "1.2"}))
}
