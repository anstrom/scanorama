package api

import (
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/config"
)

// TestListenHost covers the host the server listens on for each api.host, after
// the validation every server start runs. An empty host in a listen address
// means every interface, so no bracketed value may turn into one.
func TestListenHost(t *testing.T) {
	const brackets = "brackets are only accepted around an IPv6 address"
	cases := []struct {
		host      string
		wantHost  string
		wantError string
	}{
		{host: "127.0.0.1", wantHost: "127.0.0.1"},
		{host: "localhost", wantHost: "localhost"},
		{host: "0.0.0.0", wantHost: "0.0.0.0"},
		{host: "::1", wantHost: "::1"},
		{host: "[::1]", wantHost: "::1"},
		{host: "[::]", wantHost: "::"},
		{host: "[fe80::1%eth0]", wantHost: "fe80::1%eth0"},
		{host: "", wantError: "API host address is required"},
		{host: "[]", wantError: brackets},
		{host: "[", wantError: brackets},
		{host: "]", wantError: brackets},
		{host: "[::1", wantError: brackets},
		{host: "[[::1]]", wantError: brackets},
		{host: "[127.0.0.1]", wantError: brackets},
		{host: "[localhost]", wantError: brackets},
	}
	for _, tc := range cases {
		t.Run(tc.host, func(t *testing.T) {
			cfg := config.Default()
			cfg.API.Host, cfg.API.Port = tc.host, 8080

			err := config.ValidateAPIConfig(&cfg.API).AsError()
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
				return
			}
			require.NoError(t, err)
			server, err := New(cfg, nil)
			require.NoError(t, err)
			host, port, err := net.SplitHostPort(server.GetAddress())
			require.NoError(t, err)
			assert.Equal(t, tc.wantHost, host)
			assert.Equal(t, "8080", port)
		})
	}
}
