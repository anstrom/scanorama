package media

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/capability"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
)

func TestReceiverRepliesKeepOnlyFourFields(t *testing.T) {
	for _, tc := range []struct {
		fixture             string
		plugin              probe.Plugin
		model, manufacturer string
	}{
		{"cast.json", Cast(), "WiiM Pro Receiver", "Linkplay Technology Inc"},
		{"airplay.xml", AirPlay(), "WiiM Pro Plus Receiver", "Linkplay Technology Inc."},
		{"airplay.bplist", AirPlay(), "WiiM Pro Plus Receiver", "Linkplay Technology Inc."},
	} {
		t.Run(tc.fixture, func(t *testing.T) {
			data, err := os.ReadFile("testdata/" + tc.fixture)
			require.NoError(t, err)
			got, err := tc.plugin.Decode(t.Context(), probe.Target{}, data)
			require.NoError(t, err)
			assert.Equal(t, []probe.Value{
				{Capability: tc.plugin.ID + ".name", Text: "Example Listening Room"},
				{Capability: tc.plugin.ID + ".manufacturer", Text: tc.manufacturer},
				{Capability: tc.plugin.ID + ".model", Text: tc.model},
				{Capability: tc.plugin.ID + ".firmware", Text: "1.2.3456"},
			}, got)
			assert.Equal(t, tc.model+", firmware 1.2.3456", tc.plugin.ReplySummary(got))
			withoutFirmware := got[:len(got)-1]
			assert.Equal(t, tc.model, tc.plugin.ReplySummary(withoutFirmware))
		})
	}
}

func TestReceiverRejectsUnrelatedReply(t *testing.T) {
	for _, tc := range []struct {
		plugin probe.Plugin
		body   string
	}{
		{Cast(), `{"name":"Example App","version":1,"device_info":{"model_name":"Example"}}`},
		{AirPlay(), `<plist><dict><key>model</key><string>Example App</string></dict></plist>`},
		{AirPlay(), `<plist><array><dict><key>manufacturer</key><string>Example App</string></dict></array></plist>`},
		{AirPlay(), `<html>Example App</html>`},
	} {
		got, err := tc.plugin.Decode(t.Context(), probe.Target{}, []byte(tc.body))
		require.NoError(t, err)
		assert.Empty(t, got)
	}
}

func TestReceiverTriggers(t *testing.T) {
	cast := Cast()
	air := AirPlay()
	for _, port := range []uint16{airPlayPort, castSetupPort, castPort} {
		facts := probe.Evidence{Ports: []probe.Endpoint{tcp(port)}}
		assert.False(t, cast.Matches(facts), "TCP %d alone is not Cast evidence", port)
		assert.False(t, air.Matches(facts), "TCP %d alone is not AirPlay evidence", port)
	}
	facts := probe.Evidence{
		Ports:        []probe.Endpoint{tcp(airPlayPort), tcp(castSetupPort), tcp(castControlPort), tcp(castPort)},
		ServiceNames: map[probe.Endpoint][]string{tcp(airPlayPort): {"AirTunes/1.2"}},
	}
	assert.True(t, cast.Matches(facts))
	assert.True(t, air.Matches(facts))
	facts.ModelAnswered = true
	assert.True(t, air.Matches(facts), "a Cast model does not answer the AirPlay check")
	facts.ModelUserDecided = true
	assert.False(t, cast.Matches(facts))
	assert.False(t, air.Matches(facts))
	facts.ModelUserDecided = false
	facts.ReplyAge = map[string]time.Duration{capability.CastInfo: time.Hour}
	facts.DeclinedAge = map[string]time.Duration{capability.AirPlayInfo: time.Hour}
	assert.False(t, cast.Matches(facts))
	assert.False(t, air.Matches(facts))
	facts.IgnoreReplyWait = true
	assert.True(t, cast.Matches(facts))
	assert.False(t, air.Matches(facts))
	facts.IgnoreReplyWait = false
	facts.ReplyAge[capability.CastInfo] = refreshInterval
	facts.DeclinedAge[capability.AirPlayInfo] = refreshInterval
	assert.True(t, cast.Matches(facts))
	assert.True(t, air.Matches(facts))
}

func FuzzAirPlayPlist(f *testing.F) {
	for _, path := range []string{"testdata/airplay.xml", "testdata/airplay.bplist"} {
		data, err := os.ReadFile(path)
		require.NoError(f, err)
		f.Add(data)
	}
	f.Add([]byte("bplist00"))
	f.Fuzz(func(t *testing.T, data []byte) {
		_, err := AirPlay().Decode(t.Context(), probe.Target{}, data)
		require.NoError(t, err)
	})
}
