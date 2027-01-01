package probe

import (
	"context"
	"crypto/tls"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHTTPExchange(t *testing.T) {
	for _, tc := range []struct {
		name      string
		send      func(http.ResponseWriter, *http.Request)
		want      string
		forbidden bool
	}{
		{"answer", func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "/info?fields=model", r.URL.RequestURI())
			assert.Equal(t, http.MethodGet, r.Method)
			assert.Empty(t, r.Header.Get("Cookie"))
			_, _ = fmt.Fprint(w, "answer")
		}, "answer", false},
		{"redirect", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "/other")
			w.WriteHeader(http.StatusFound)
		}, "", false},
		{"headers", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X-Large", strings.Repeat("a", 100<<10))
		}, "", false},
		{"body", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprint(w, strings.Repeat("a", 100<<10))
		}, "", false},
		{"slow", func(_ http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
		}, "", false},
		{"forbidden", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Server", "AirTunes/1.2")
			w.WriteHeader(http.StatusForbidden)
		}, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(tc.send))
			defer server.Close()
			endpoint := netip.MustParseAddrPort(server.Listener.Addr().String())
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			body, err := exchangeHTTP(ctx, endpoint, HTTPRequest{TLS: true, Path: "/info?fields=model"})
			switch {
			case tc.forbidden:
				require.ErrorIs(t, err, errHTTPForbidden)
			case tc.want == "":
				require.Error(t, err)
			default:
				require.NoError(t, err)
				assert.Equal(t, tc.want, string(body))
			}
		})
	}
}

func TestHTTPExchangeRejectsWrongProtocol(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, _, err := http.NewResponseController(w).Hijack()
		if err == nil {
			_, _ = fmt.Fprint(conn, "not HTTP\r\n")
			_ = conn.Close()
		}
	}))
	defer server.Close()
	endpoint := netip.MustParseAddrPort(server.Listener.Addr().String())
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	for _, useTLS := range []bool{true, false} {
		_, err := exchangeHTTP(ctx, endpoint, HTTPRequest{TLS: useTLS, Path: "/info"})
		require.Error(t, err)
	}
	tlsServer := httptest.NewUnstartedServer(http.NotFoundHandler())
	tlsServer.TLS = &tls.Config{ClientAuth: tls.RequireAnyClientCert, MinVersion: tls.VersionTLS12}
	tlsServer.StartTLS()
	defer tlsServer.Close()
	_, err := exchangeHTTP(ctx, netip.MustParseAddrPort(tlsServer.Listener.Addr().String()),
		HTTPRequest{TLS: true, Path: "/info"})
	require.Error(t, err)
}
