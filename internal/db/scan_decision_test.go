package db

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
)

func TestScanDecision(t *testing.T) {
	now := time.Date(2026, 12, 10, 13, 0, 0, 0, time.UTC)
	h := &Host{Status: HostStatusUp, LastSeen: now, CustomName: new("fixture")}
	k := ScanKnowledge{HasOpenPorts: true, HasServices: true}
	req := ScanRequest{Intent: IntentRefresh, Now: now}
	at := now.Add(-time.Hour)
	old := StageAttempt{Stage: StageIdentify, Variant: VariantFull, Ports: "T:80,U:161", At: at}
	check := func(history StageHistory, excluded bool, stage, variant, reason string) {
		t.Helper()
		d := DecideScan(req, h, k, history, excluded)
		assert.Equal(t, stage, d.Stage)
		assert.Equal(t, variant, d.Variant)
		assert.Contains(t, d.Reason, reason)
	}
	check(nil, true, StageSkip, "", ReasonExcluded)
	check(StageHistory{old}, false, StageIdentify, VariantFull, "")
	old.Active = true
	check(StageHistory{old}, false, StageSkip, "", ReasonInFlight)
	old.Active = false
	old.Ports = devicetype.IdentificationPortSpec() + ",65000"
	check(StageHistory{old}, false, StageSkip, "", "2026-12-10 12:00 UTC")
	h.DeviceType, h.DeviceTypeConfidence = new("router"), new(95)
	check(nil, false, StageIdentify, "ubiquiti.discovery", "")
	check(StageHistory{old}, false, StageIdentify, "ubiquiti.discovery", "")
	old.Ports = "T:10001,U:161"
	check(StageHistory{old}, false, StageIdentify, "ubiquiti.discovery", "")
	k.Evidence.ModelAnswered = true
	check(nil, false, StageSkip, "", ReasonComplete)
	h.DeviceTypeConfidence = new(30)
	check(nil, false, StageIdentify, VariantFull, "")
	req.Intent, req.Stage = IntentExplicit, StageOS
	check(StageHistory{{Stage: StageOS, At: at}}, false, StageOS, "", "")
	check(nil, true, StageSkip, "", ReasonExcluded)
}

// Any running stage can change what comes next, wherever it stands in the
// order. A stage asked for by name waits only for identification and itself.
func TestRunningScansHoldBackTheNextStage(t *testing.T) {
	h := &Host{Status: HostStatusUp, LastSeen: time.Now()}
	for running, want := range map[string]string{
		StagePorts: StageSkip, StageServices: StageSkip, StageIdentity: StageSkip, StageIdentify: StageSkip,
		StageOS: StageSkip, StageRefresh: StageSkip, StageFullTCP: StagePorts, StageSample: StagePorts,
	} {
		history := StageHistory{{Stage: running, Active: true}}
		req := ScanRequest{Intent: IntentAuto, Now: time.Now()}
		assert.Equal(t, want, DecideScan(req, h, ScanKnowledge{OSDue: true}, history, false).Stage, running)
		req.Stage = StageServices
		asked := StageServices
		if running == StageServices || running == StageIdentify {
			asked = StageSkip
		}
		assert.Equal(t, asked, DecideScan(req, h, ScanKnowledge{}, history, false).Stage, running)
	}
}

// A tried stage lets the next one through, also when the window of an
// automatic run is longer than the retry interval.
func TestTriedStagesLetTheNextOneThrough(t *testing.T) {
	now := time.Now()
	h := &Host{Status: HostStatusUp, LastSeen: now, CustomName: new("fixture"),
		DeviceType: new("server"), DeviceTypeConfidence: new(95)}
	k := ScanKnowledge{OSDue: true}
	next := func(window, age time.Duration) string {
		history := StageHistory{{Stage: StagePorts, At: now.Add(-age)}}
		return DecideScan(ScanRequest{Intent: IntentAuto, Now: now, Window: window}, h, k, history, false).Stage
	}
	day := 24 * time.Hour
	assert.Equal(t, StageOS, next(0, 6*day))
	assert.Equal(t, StagePorts, next(0, 8*day))
	assert.Equal(t, StageOS, next(day, 6*day))
	assert.Equal(t, StageOS, next(30*day, 8*day))
}

func TestFullTCPDecision(t *testing.T) {
	h := &Host{Status: HostStatusUp}
	req := ScanRequest{Stage: StageFullTCP, Intent: IntentScheduled, Now: time.Now(), FullTCPBlock: "missing sample"}
	plan := func(excluded bool) ScanDecision { return DecideScan(req, h, ScanKnowledge{}, nil, excluded) }
	assert.Equal(t, ReasonExcluded, plan(true).Reason)
	assert.Equal(t, req.FullTCPBlock, plan(false).Reason)
	req.Intent = IntentAuto
	req.FullTCPBlock = ReasonNoTimingSample
	assert.Equal(t, StageSample, plan(false).Stage)
	req.FullTCPBlock = ""
	assert.Equal(t, StageFullTCP, plan(false).Stage)
}

func TestPluginPriorityAndRetry(t *testing.T) {
	now := time.Now()
	req := ScanRequest{Stage: StageIdentify, Now: now}
	h := &Host{Status: HostStatusUp, DeviceType: new("printer"), DeviceTypeConfidence: new(95), Vendor: new("HP")}
	k := ScanKnowledge{Evidence: probe.Evidence{
		Ports:    []probe.Endpoint{{Protocol: "tcp", Port: 631}},
		ReplyAge: map[string]time.Duration{"ubiquiti.discovery": 40 * 24 * time.Hour},
	}}
	history := make(StageHistory, 0, 2)
	plan := func() ScanDecision { return DecideScan(req, h, k, history, false) }
	assert.Equal(t, "hp.printer", plan().Variant)
	history = append(history, StageAttempt{Stage: StageIdentify, Variant: "ubiquiti.discovery", Active: true})
	assert.Equal(t, ReasonInFlight, plan().Reason)
	history = history[:0]
	history = append(history, StageAttempt{Stage: StageIdentify, Variant: "hp.printer", Ports: "631", At: now})
	assert.Equal(t, "ubiquiti.discovery", plan().Variant)
	history = append(history, StageAttempt{Stage: StageIdentify, Variant: "ubiquiti.discovery", At: now})
	assert.Equal(t, StageSkip, plan().Stage)
	history[0].Active = true
	assert.Equal(t, ReasonInFlight, plan().Reason)
	history[0].Active = false
	req.Now = now.Add(IdentificationRetryInterval + time.Second)
	assert.Equal(t, "hp.printer", plan().Variant)
	h.DeviceType, h.DeviceTypeSource = new("router"), new("confirmed")
	k.Evidence.ModelAnswered = true
	assert.Equal(t, "ubiquiti.discovery", plan().Variant)
	k.Evidence.ReplyAge = nil
	assert.Equal(t, ReasonComplete, plan().Reason)
}

func TestRoonDiscoveryVariant(t *testing.T) {
	now := time.Now()
	h := &Host{Status: HostStatusUp, DeviceType: new("server"), DeviceTypeConfidence: new(95)}
	req := ScanRequest{Stage: StageIdentify, Now: now}
	k := ScanKnowledge{Evidence: probe.Evidence{Ports: []probe.Endpoint{{Protocol: ProtocolUDP, Port: 9003}}}}
	plan := func(history StageHistory) ScanDecision { return DecideScan(req, h, k, history, false) }

	assert.Equal(t, StageSkip, plan(nil).Stage)
	k.Evidence.Ports = []probe.Endpoint{{Protocol: ProtocolTCP, Port: 9330}}
	const variant = "roon.discovery"
	assert.Equal(t, variant, plan(nil).Variant)
	assert.Equal(t, StageSkip, plan(StageHistory{{Stage: StageIdentify, Variant: variant, At: now}}).Stage)
	k.Evidence.ReplyAge = map[string]time.Duration{variant: time.Hour}
	assert.Equal(t, StageSkip, plan(nil).Stage)
	k.Evidence.Ports = nil
	k.Evidence.ReplyAge[variant] = 7 * 24 * time.Hour
	assert.Equal(t, variant, plan(nil).Variant)
}
