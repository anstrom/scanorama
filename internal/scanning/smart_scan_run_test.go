package scanning

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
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
