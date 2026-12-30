package db

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/anstrom/scanorama/internal/devicetype"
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
	check(nil, false, StageIdentify, VariantUniFi, "")
	check(StageHistory{old}, false, StageSkip, "", "recently")
	old.Ports = "T:10001,U:161"
	check(StageHistory{old}, false, StageIdentify, VariantUniFi, "")
	k.ModelKnown = true
	check(nil, false, StageSkip, "", ReasonComplete)
	h.DeviceTypeConfidence = new(30)
	check(nil, false, StageIdentify, VariantFull, "")
	req.Intent, req.Stage = IntentExplicit, StageOS
	check(StageHistory{{Stage: StageOS, At: at}}, false, StageOS, "", "")
	check(nil, true, StageSkip, "", ReasonExcluded)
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
