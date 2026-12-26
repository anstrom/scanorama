package cli

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

// A network that fails is reported on stderr; stdout carries only progress and
// results.
func TestDiscover_ReportsAFailedNetworkOnStderr(t *testing.T) {
	api := &fakeDiscoveryAPI{
		networks: []apiNetwork{
			testNetwork("net-1", "office", "192.0.2.0/25", true),
			testNetwork("net-2", "lab", "192.0.2.128/25", true),
		},
		bodies:      map[string]map[string]any{},
		fail:        map[string]int{"POST /networks/net-1/discover": http.StatusConflict},
		jobStatuses: []apiDiscoveryJob{{Status: "completed", HostsFound: 2}},
	}
	server := httptest.NewServer(http.StripPrefix(apiPathPrefix, api))
	t.Cleanup(server.Close)

	got := runCLI(t, t.TempDir(), server.URL, "discover", "--configured-networks")

	assert.Equal(t, 1, got.code)
	assert.Contains(t, got.stderr, "Error: discovery of 192.0.2.0/25 failed: ")
	assert.Contains(t, got.stderr, "discovery failed for 1 of 2 network(s)")
	assert.NotContains(t, got.stdout, "Error")
	assert.NotContains(t, got.stdout, "failed")
	assert.Contains(t, got.stdout, "Discovery of 192.0.2.128/25 completed: 2 host(s) found")
}
