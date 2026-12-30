//go:build unix

package probe

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIPPExchange(t *testing.T) {
	for _, tc := range []string{"reply", "redirect", "oversize", "wrong type", "timeout", "moved", "filtered"} {
		t.Run(tc, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				assert.Equal(t, "/ipp/print", r.URL.Path)
				assert.Equal(t, http.MethodPost, r.Method)
				assert.Equal(t, "application/ipp", r.Header.Get("Content-Type"))
				assert.Empty(t, r.Header.Get("Authorization"))
				body, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				assert.True(t, strings.HasPrefix(string(body), "\x01\x01\x00\x0b\x00\x00\x00\x01\x01"))
				assert.Contains(t, string(body), "ipp://"+r.Host+"/ipp/print")
				assert.Contains(t, string(body), "printer-make-and-model")
				assert.Contains(t, string(body), "printer-firmware-string-version")
				assert.NotContains(t, string(body), "requesting-user-name")
				w.Header().Set("Content-Type", "application/ipp")
				switch tc {
				case "redirect":
					http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
				case "oversize":
					_, _ = io.WriteString(w, strings.Repeat("x", maxIPPReply+1))
				case "timeout":
					time.Sleep(100 * time.Millisecond)
				case "wrong type":
					w.Header().Set("Content-Type", "text/html")
					_, _ = io.WriteString(w, "wrong")
				default:
					_, _ = io.WriteString(w, "reply")
				}
			}))
			defer server.Close()
			endpoint := netip.MustParseAddrPort(server.Listener.Addr().String())
			p := synthetic("printer", 0)
			p.IPPPort, p.Request = endpoint.Port(), nil
			h := testHost()
			h.PortState = func(ep Endpoint) State {
				assert.Equal(t, Endpoint{Protocol: "tcp", Port: endpoint.Port()}, ep)
				if tc == "filtered" {
					return OpenOrFiltered
				}
				return Open
			}
			if tc == "moved" {
				h.CanProbe = func(context.Context, uuid.UUID, string, string) (string, error) { return "", nil }
			}
			limits := testLimits()
			if tc == "timeout" {
				limits.ProbeTimeout = 50 * time.Millisecond
			}
			engine, err := New(limits, writeFunc(func(_ context.Context, o Observation) (bool, error) {
				assert.Equal(t, "tcp", o.Target.Protocol)
				assert.Equal(t, "reply", o.Facts[0].Value)
				return true, nil
			}), p)
			require.NoError(t, err)
			got := engine.Run(t.Context(), []Host{h}, nil)
			if tc == "reply" {
				assert.Equal(t, []uuid.UUID{h.ID}, got)
			} else {
				assert.Empty(t, got)
			}
			if tc == "moved" || tc == "filtered" {
				assert.Zero(t, requests.Load())
			} else {
				assert.EqualValues(t, 1, requests.Load())
			}
		})
	}
}

func TestIPPRejectsCustomPayload(t *testing.T) {
	p := synthetic("printer", 0)
	p.IPPPort = 631
	w := writeFunc(func(context.Context, Observation) (bool, error) { return true, nil })
	_, err := New(testLimits(), w, p)
	require.Error(t, err)
	p.Request = nil
	p.AllowOpenFiltered = true
	_, err = New(testLimits(), w, p)
	require.Error(t, err)
}

func TestRateWaitPreservesExchangeBudget(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(100 * time.Millisecond)
		w.Header().Set("Content-Type", "application/ipp")
		_, _ = io.WriteString(w, "reply")
	}))
	defer server.Close()
	p := synthetic("printer", 0)
	p.IPPPort, p.Request = netip.MustParseAddrPort(server.Listener.Addr().String()).Port(), nil
	hosts := make([]Host, 12)
	for i := range hosts {
		hosts[i] = testHost()
	}
	limits := testLimits()
	limits.Concurrency = len(hosts)
	limits.ProbeTimeout = 50 * time.Millisecond
	limits.IPPTimeout = 250 * time.Millisecond
	limits.HostTimeout = 350 * time.Millisecond
	engine, err := New(limits, writeFunc(func(context.Context, Observation) (bool, error) { return true, nil }), p)
	require.NoError(t, err)
	require.Len(t, engine.Run(t.Context(), hosts, nil), len(hosts))
}
