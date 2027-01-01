package media

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/capability"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
)

type hueCapture struct{ observations []probe.Observation }

func (c *hueCapture) WriteObservation(_ context.Context, o probe.Observation) (bool, error) {
	c.observations = append(c.observations, o)
	return !o.Declined, nil
}

func TestHueHTTPConfig(t *testing.T) {
	config, err := os.ReadFile("testdata/hue.json")
	require.NoError(t, err)
	hueConfig := string(config)
	for _, tc := range []struct {
		name    string
		body    string
		status  int
		outcome string
	}{
		{"answer", hueConfig, http.StatusOK, "answered|BSB002, software version 1978827000"},
		{"redirect", "", http.StatusFound, "asked"},
		{"oversized", strings.Repeat("a", 64<<10), http.StatusOK, "asked"},
		{"slow", "", 0, "no_reply"},
		{"empty", "", http.StatusOK, "asked"},
		{"not JSON", "<html>example-private</html>", http.StatusOK, "asked"},
		{"missing model", `{"swversion":"1978827000","apiversion":"1.78.0"}`, http.StatusOK, "asked"},
		{"missing software version", `{"modelid":"BSB002","apiversion":"1.78.0"}`, http.StatusOK, "asked"},
		{"missing API version", `{"modelid":"BSB002","swversion":"1978827000"}`, http.StatusOK, "asked"},
		{"forbidden", hueConfig, http.StatusForbidden, "asked"},
		{"not found", hueConfig, http.StatusNotFound, "asked"},
		{"server error", hueConfig, http.StatusServiceUnavailable, "asked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				assert.Equal(t, http.MethodGet, r.Method)
				assert.Equal(t, "/api/config", r.URL.RequestURI())
				assert.Empty(t, r.Header.Get("Authorization"))
				assert.EqualValues(t, 0, r.ContentLength)
				if tc.status == 0 {
					<-r.Context().Done()
					return
				}
				w.Header().Set("Location", "/other")
				w.WriteHeader(tc.status)
				_, _ = fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			endpoint := netip.MustParseAddrPort(server.Listener.Addr().String())
			plugin := Hue()
			assert.Equal(t, probe.HTTPRequest{Port: 80, Path: "/api/config"}, plugin.HTTP)
			plugin.HTTP.Port = endpoint.Port()
			recorded := tc.status != 0 && tc.status < http.StatusInternalServerError
			assertHueExchange(t, t.Context(), plugin, endpoint.Addr(), tc.outcome, recorded)
			assert.EqualValues(t, 1, calls.Load())
		})
	}
}

func TestHueCanceledRequestIsNotRecorded(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		cancel()
		<-r.Context().Done()
	}))
	defer server.Close()
	endpoint := netip.MustParseAddrPort(server.Listener.Addr().String())
	plugin := Hue()
	plugin.HTTP.Port = endpoint.Port()
	assertHueExchange(t, ctx, plugin, endpoint.Addr(), "asked", false)
}

func assertHueExchange(t *testing.T, ctx context.Context, plugin probe.Plugin, address netip.Addr,
	outcome string, recorded bool,
) {
	t.Helper()
	writer := new(hueCapture)
	engine, err := probe.New(probe.Limits{Concurrency: 1, AttemptsPerHost: 2,
		ProbeTimeout: 250 * time.Millisecond, HostTimeout: 2 * time.Second}, writer, plugin)
	require.NoError(t, err)
	var report string
	host := probe.Host{
		ID: uuid.New(), Address: address,
		Evidence:  probe.Evidence{Services: []string{"_hue._tcp"}},
		PortState: func(probe.Endpoint) probe.State { return probe.Open },
		CanProbe:  func(context.Context, uuid.UUID, string, string) (string, error) { return "snapshot", nil },
		Report:    func(outcome string) { report = outcome },
	}
	changed := engine.Run(ctx, []probe.Host{host, host}, nil)
	assert.Equal(t, outcome, report)
	if !recorded {
		assert.Empty(t, changed)
		assert.Empty(t, writer.observations)
		return
	}
	require.Len(t, writer.observations, 1)
	got := writer.observations[0]
	if strings.HasPrefix(outcome, "answered|") {
		assert.Equal(t, []uuid.UUID{host.ID}, changed)
		assert.False(t, got.Declined)
		assert.Equal(t, []capability.StoredFact{
			{Source: hueModel, ParserRef: "hue.info.http.v1", Value: "BSB002"},
			{Source: hueFirmware, ParserRef: "hue.info.http.v1", Value: "1978827000"},
			{Source: hueAPIVersion, ParserRef: "hue.info.http.v1", Value: "1.78.0"},
		}, got.Facts)
	} else {
		assert.Empty(t, changed)
		assert.True(t, got.Declined)
		assert.Empty(t, got.Facts)
	}
}

func TestHueTrigger(t *testing.T) {
	p := Hue()
	facts := probe.Evidence{Vendor: "Signify", Ports: []probe.Endpoint{tcp(huePort), tcp(443)}}
	assert.False(t, p.Matches(facts))
	facts.HTTPTitles = map[probe.Endpoint][]string{tcp(443): {"hue personal wireless lighting"}}
	assert.False(t, p.Matches(facts))
	facts.HTTPTitles[tcp(huePort)] = []string{" Hue Personal Wireless Lighting "}
	assert.True(t, p.Matches(facts))
	facts.HTTPTitles = nil
	facts.Services = []string{"_hue._tcp"}
	assert.True(t, p.Matches(facts))
	facts.Ports = nil
	assert.False(t, p.Matches(facts))
	facts.State = probe.Open
	facts.ModelUserDecided = true
	assert.False(t, p.Matches(facts))
	facts.ModelUserDecided = false
	facts.ReplyAge = map[string]time.Duration{p.ID: time.Hour}
	assert.False(t, p.Matches(facts))
	facts.IgnoreReplyWait = true
	assert.True(t, p.Matches(facts))
	facts.DeclinedAge = map[string]time.Duration{p.ID: time.Hour}
	assert.False(t, p.Matches(facts))
	facts.DeclinedAge[p.ID] = refreshInterval
	assert.True(t, p.Matches(facts))
}
