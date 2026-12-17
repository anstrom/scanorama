package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func mustTrust(t *testing.T, entries ...string) *TrustedProxies {
	t.Helper()
	tp, err := ParseTrustedProxies(entries)
	require.NoError(t, err)
	return tp
}

func TestParseTrustedProxies(t *testing.T) {
	tp, err := ParseTrustedProxies([]string{"10.0.0.0/8", "192.0.2.7", " 2001:db8::/32 ", "::1"})
	require.NoError(t, err)

	for ip, want := range map[string]bool{
		"10.1.2.3":    true,
		"192.0.2.7":   true,
		"192.0.2.8":   false,
		"2001:db8::5": true,
		"::1":         true,
		"203.0.113.1": false,
	} {
		assert.Equal(t, want, tp.contains(parseHostIP(ip)), ip)
	}

	empty, err := ParseTrustedProxies(nil)
	require.NoError(t, err)
	assert.False(t, empty.contains(parseHostIP("10.0.0.1")))

	for _, bad := range []string{"not-an-ip", "10.0.0.0/33", "", "10.0.0.1:80"} {
		_, err := ParseTrustedProxies([]string{bad})
		assert.Error(t, err, bad)
	}
}

func TestResolveClientIP(t *testing.T) {
	proxies := []string{"10.0.0.0/8", "192.0.2.10"}

	tests := []struct {
		name       string
		trusted    []string
		remoteAddr string
		xff        []string
		realIP     string
		want       string
	}{
		{
			name:       "no headers uses RemoteAddr",
			trusted:    proxies,
			remoteAddr: "198.51.100.1:54321",
			want:       "198.51.100.1",
		},
		{
			name:       "spoofed X-Forwarded-For from untrusted peer is ignored",
			trusted:    proxies,
			remoteAddr: "198.51.100.1:54321",
			xff:        []string{"203.0.113.9"},
			want:       "198.51.100.1",
		},
		{
			name:       "spoofed X-Real-IP from untrusted peer is ignored",
			trusted:    proxies,
			remoteAddr: "198.51.100.1:54321",
			realIP:     "203.0.113.9",
			want:       "198.51.100.1",
		},
		{
			name:       "empty trust list ignores both headers",
			trusted:    nil,
			remoteAddr: "10.0.0.5:443",
			xff:        []string{"203.0.113.9"},
			realIP:     "203.0.113.8",
			want:       "10.0.0.5",
		},
		{
			name:       "trusted proxy with a single X-Forwarded-For entry",
			trusted:    proxies,
			remoteAddr: "10.0.0.5:443",
			xff:        []string{"203.0.113.9"},
			want:       "203.0.113.9",
		},
		{
			name:       "trusted proxy chain takes the rightmost untrusted hop",
			trusted:    proxies,
			remoteAddr: "10.0.0.5:443",
			xff:        []string{"6.6.6.6, 203.0.113.9, 192.0.2.10, 10.1.1.1"},
			want:       "203.0.113.9",
		},
		{
			name:       "chain split across repeated headers",
			trusted:    proxies,
			remoteAddr: "10.0.0.5:443",
			xff:        []string{"6.6.6.6", "203.0.113.9, 10.1.1.1"},
			want:       "203.0.113.9",
		},
		{
			name:       "every hop trusted yields the leftmost",
			trusted:    proxies,
			remoteAddr: "10.0.0.5:443",
			xff:        []string{"10.2.2.2, 10.1.1.1"},
			want:       "10.2.2.2",
		},
		{
			name:       "malformed hop ends the walk",
			trusted:    proxies,
			remoteAddr: "10.0.0.5:443",
			xff:        []string{"203.0.113.9, garbage, 10.1.1.1"},
			want:       "10.1.1.1",
		},
		{
			name:       "X-Real-IP from trusted proxy",
			trusted:    proxies,
			remoteAddr: "10.0.0.5:443",
			realIP:     "203.0.113.9",
			want:       "203.0.113.9",
		},
		{
			name:       "invalid X-Real-IP from trusted proxy falls back to the peer",
			trusted:    proxies,
			remoteAddr: "10.0.0.5:443",
			realIP:     "garbage",
			want:       "10.0.0.5",
		},
		{
			name:       "X-Forwarded-For wins over X-Real-IP from trusted proxy",
			trusted:    proxies,
			remoteAddr: "10.0.0.5:443",
			xff:        []string{"203.0.113.9"},
			realIP:     "203.0.113.8",
			want:       "203.0.113.9",
		},
		{
			name:       "X-Forwarded-For entries with ports and IPv6",
			trusted:    proxies,
			remoteAddr: "10.0.0.5:443",
			xff:        []string{"203.0.113.9:4711, [2001:db8::9]:443"},
			want:       "2001:db8::9",
		},
		{
			name:       "bare IPv6 X-Forwarded-For entry with extra whitespace",
			trusted:    proxies,
			remoteAddr: "10.0.0.5:443",
			xff:        []string{"  2001:db8::7  ,10.1.1.1 "},
			want:       "2001:db8::7",
		},
		{
			name:       "empty hop ends the walk",
			trusted:    proxies,
			remoteAddr: "10.0.0.5:443",
			xff:        []string{"203.0.113.9, , 10.1.1.1"},
			want:       "10.1.1.1",
		},
		{
			name:       "IPv4-mapped IPv6 peer matches an IPv4 range",
			trusted:    proxies,
			remoteAddr: "[::ffff:10.0.0.5]:443",
			xff:        []string{"203.0.113.9"},
			want:       "203.0.113.9",
		},
		{
			name:       "IPv4-mapped IPv6 peer is keyed in dotted form",
			trusted:    nil,
			remoteAddr: "[::ffff:198.51.100.1]:443",
			want:       "198.51.100.1",
		},
		{
			name:       "zoned link-local IPv6 peer",
			trusted:    nil,
			remoteAddr: "[fe80::1%en0]:8080",
			want:       "fe80::1",
		},
		{
			name:       "IPv6 RemoteAddr",
			trusted:    nil,
			remoteAddr: "[2001:db8::1]:8080",
			want:       "2001:db8::1",
		},
		{
			name:       "invalid RemoteAddr",
			trusted:    proxies,
			remoteAddr: "invalid",
			xff:        []string{"203.0.113.9"},
			want:       unknownValue,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/test", http.NoBody)
			req.RemoteAddr = tt.remoteAddr
			for _, v := range tt.xff {
				req.Header.Add(headerForwardedFor, v)
			}
			if tt.realIP != "" {
				req.Header.Set(headerRealIP, tt.realIP)
			}
			assert.Equal(t, tt.want, resolveClientIP(req, mustTrust(t, tt.trusted...)))
		})
	}
}

func TestClientIPMiddleware_StoresResolvedIP(t *testing.T) {
	var got string
	handler := ClientIP(mustTrust(t, "10.0.0.0/8"))(
		http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			got = getClientIP(r)
		}))

	req := httptest.NewRequest(http.MethodGet, "/test", http.NoBody)
	req.RemoteAddr = "10.0.0.5:443"
	req.Header.Set(headerForwardedFor, "203.0.113.9")
	handler.ServeHTTP(httptest.NewRecorder(), req)

	assert.Equal(t, "203.0.113.9", got)
}

func TestClientIPFromRequest_WithoutMiddlewareUsesPeer(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/test", http.NoBody)
	req.RemoteAddr = "198.51.100.1:54321"
	req.Header.Set(headerForwardedFor, "203.0.113.9")
	assert.Equal(t, "198.51.100.1", ClientIPFromRequest(req))
}

// TestRateLimit_SpoofedHeaderDoesNotBypass reproduces #1325: varying
// X-Forwarded-For from one untrusted peer must not buy a fresh budget.
func TestRateLimit_SpoofedHeaderDoesNotBypass(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	handler := ClientIP(mustTrust(t))(RateLimit(1, time.Minute, createTestLogger())(ok))

	serve := func(xff string) int {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/tags", http.NoBody)
		req.RemoteAddr = "198.51.100.1:54321"
		req.Header.Set(headerForwardedFor, xff)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w.Code
	}

	assert.Equal(t, http.StatusOK, serve("203.0.113.1"))
	assert.Equal(t, http.StatusTooManyRequests, serve("203.0.113.2"))
}

// TestRateLimit_TrustedProxyKeysByForwardedClient checks that two clients
// behind one trusted proxy get separate budgets.
func TestRateLimit_TrustedProxyKeysByForwardedClient(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	handler := ClientIP(mustTrust(t, "10.0.0.0/8"))(RateLimit(1, time.Minute, createTestLogger())(ok))

	serve := func(xff string) int {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/tags", http.NoBody)
		req.RemoteAddr = "10.0.0.5:443"
		req.Header.Set(headerForwardedFor, xff)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w.Code
	}

	assert.Equal(t, http.StatusOK, serve("203.0.113.1"))
	assert.Equal(t, http.StatusOK, serve("203.0.113.2"))
	assert.Equal(t, http.StatusTooManyRequests, serve("203.0.113.1"))
}
