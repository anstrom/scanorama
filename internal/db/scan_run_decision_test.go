package db

import (
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/enrichment/probe"
)

func TestFullRunIgnoresRetryAndKeepsOrder(t *testing.T) {
	now := time.Now()
	host := &Host{Status: HostStatusUp, Hostname: new("host.example"), IPAddress: IPAddr{IP: net.ParseIP("192.0.2.1")}}
	knowledge := ScanKnowledge{
		HasOpenPorts: true, HasServices: true, OSDue: true,
		Evidence: probe.Evidence{ReplyAge: map[string]time.Duration{"roon.discovery": time.Minute}},
	}
	request := ScanRequest{Intent: IntentRun, Now: now}
	want := []ScanDecision{
		{Stage: StagePorts}, {Stage: StageServices}, {Stage: StageIdentity},
		{Stage: StageIdentify, Variant: VariantFull}, {Stage: StageIdentify, Variant: "roon.discovery"},
		{Stage: StageOS},
	}
	history := make(StageHistory, 0, len(want))
	for _, d := range want {
		history = append(history, StageAttempt{Stage: d.Stage, Variant: d.Variant, At: now})
	}
	for _, expected := range want {
		got := DecideScan(request, host, knowledge, history, false)
		require.Equal(t, expected.Stage, got.Stage)
		require.Equal(t, expected.Variant, got.Variant)
		request.RunAttempts = append(request.RunAttempts, got.Skipped...)
		request.RunAttempts = append(request.RunAttempts, got)
	}
	final := DecideScan(request, host, knowledge, history, false)
	assert.Equal(t, StageSkip, final.Stage)
	assert.Equal(t, ReasonComplete, final.Reason)
}

func TestFullRunHonorsHostPolicy(t *testing.T) {
	for _, test := range []struct {
		name, reason string
		host         Host
		excluded     bool
	}{
		{name: "excluded", host: Host{Status: HostStatusUp}, excluded: true, reason: ReasonExcluded},
		{name: "vacated", host: Host{Status: HostStatusUp, IPVacated: true}, reason: ReasonVacated},
		{name: "ignored", host: Host{Status: HostStatusUp, IgnoreScanning: true}, reason: ReasonIgnored},
		{name: "gone", host: Host{Status: HostStatusGone}, reason: ReasonIgnored},
		{name: "down", host: Host{Status: HostStatusDown}, reason: ReasonDown},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := DecideScan(ScanRequest{Intent: IntentRun}, &test.host, ScanKnowledge{}, nil, test.excluded)
			assert.Equal(t, StageSkip, d.Stage)
			assert.Equal(t, test.reason, d.Reason)
		})
	}
}

func TestDecideScanEndsAfterConfirmedSilence(t *testing.T) {
	for _, intent := range []ScanIntent{IntentRun, IntentAuto} {
		request := ScanRequest{
			Intent:      intent,
			RunAttempts: []ScanDecision{{Stage: StagePorts}, {Stage: StageServices, Reason: ReasonNoReply}},
		}
		host := &Host{Status: HostStatusUp}
		decision := DecideScan(request, host, ScanKnowledge{HasOpenPorts: true, OSDue: true}, nil, false)
		assert.Equal(t, ScanDecision{Stage: StageSkip, Reason: ReasonNoReply}, decision)
	}
}

func TestFullRunSkipsDecidedChecksAndOS(t *testing.T) {
	host := &Host{Status: HostStatusUp, HostnameSource: new(HostnameSourceManual), DeviceTypeSource: new("manual")}
	request := ScanRequest{Intent: IntentRun, RunAttempts: []ScanDecision{{Stage: StagePorts}}}
	for _, blocked := range []string{ReasonFirmware, ReasonComplete, ReasonSharedAddress} {
		d := DecideScan(request, host, ScanKnowledge{OSDue: true, NoOSScan: blocked}, nil, false)
		require.Equal(t, StageSkip, d.Stage)
		assert.Equal(t, ReasonComplete, d.Reason)
		assert.GreaterOrEqual(t, len(d.Skipped), 4)
		for _, skipped := range d.Skipped {
			assert.NotEmpty(t, skipped.Reason)
			assert.NotContains(t, []string{StageFullTCP, StageSample, StageRefresh}, skipped.Stage)
		}
	}
	inFlight := StageHistory{{Stage: StageServices, Active: true}}
	d := DecideScan(request, host, ScanKnowledge{}, inFlight, false)
	assert.Equal(t, ReasonInFlight, d.Reason)
}

func TestFullRunAsksThreeMatchingChecksOnce(t *testing.T) {
	host := &Host{Status: HostStatusUp, HostnameSource: new(HostnameSourceManual), DeviceTypeSource: new("manual")}
	request := ScanRequest{Intent: IntentRun, RunAttempts: []ScanDecision{{Stage: StagePorts}, {Stage: StageServices}}}
	air := probe.Endpoint{Protocol: "tcp", Port: 7000}
	hue := probe.Endpoint{Protocol: "tcp", Port: 80}
	knowledge := ScanKnowledge{Evidence: probe.Evidence{
		Ports: []probe.Endpoint{air, hue, {Protocol: "tcp", Port: 8008},
			{Protocol: "tcp", Port: 8009}, {Protocol: "tcp", Port: 8443}},
		ServiceNames: map[probe.Endpoint][]string{air: {"AirTunes/1.2"}, hue: {"Philips Hue wireless lighting bridge"}},
	}}
	d := DecideScan(request, host, knowledge, nil, false)
	require.Equal(t, "cast.info", d.Variant)
	request.RunAttempts = append(request.RunAttempts, d)
	knowledge.Evidence.ModelAnswered = true
	d = DecideScan(request, host, knowledge, nil, false)
	require.Equal(t, "airplay.info", d.Variant)
	request.RunAttempts = append(request.RunAttempts, d)
	d = DecideScan(request, host, knowledge, nil, false)
	require.Equal(t, "hue.info", d.Variant)
	request.RunAttempts = append(request.RunAttempts, d)
	require.Equal(t, StageSkip, DecideScan(request, host, knowledge, nil, false).Stage)
}
