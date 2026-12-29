//go:build integration

package api

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestMDNSListingRoundTrip(t *testing.T) {
	a := newIdentityAPI(t)
	const address = "192.0.2.27"
	id := a.addHost(t, address)
	snapshot := a.requestProductJSON(t, http.MethodGet, "/scans/import/snapshot", nil)
	listing := map[string]any{"address": address, "type": "_example._udp", "port": 0}
	report := map[string]any{
		"network": "192.0.2.0/24", "snapshot": snapshot["snapshot"], "observed_at": time.Now(),
		"services": []any{listing, map[string]any{"address": address, "type": "_octoprint._tcp", "port": 5000}},
	}
	const path = "/discovery/mdns"
	result := a.requestProductJSON(t, http.MethodPost, path, report)
	require.EqualValues(t, 1, result["saved"])
	host := a.requestProductJSON(t, http.MethodGet, "/hosts/"+id.String(), nil)
	require.Equal(t, []any{"_example._udp"}, host["unrecognized_mdns_types"])
	require.Equal(t, []any{map[string]any{"type": "_octoprint._tcp", "port": float64(5000)}}, host["mdns_services"])
	require.Equal(t, "unknown", host["device_type"])
	require.Empty(t, host["device_type_evidence"])
	for _, port := range []any{nil, -1, 65536, "0"} {
		listing["port"] = port
		require.Equal(t, http.StatusBadRequest, a.serve(http.MethodPost, path, identityTestKey, report).Code)
	}
	delete(listing, "port")
	require.Equal(t, http.StatusBadRequest, a.serve(http.MethodPost, path, identityTestKey, report).Code)
}

func TestMDNSCatalogMismatch(t *testing.T) {
	a := newIdentityAPI(t)
	const ip = "192.0.2.36"
	id := a.addHost(t, ip)
	snapshot := a.requestProductJSON(t, http.MethodGet, "/scans/import/snapshot", nil)
	unknown := map[string]any{"address": ip, "type": "_new._tcp", "port": 5001, "model": "Example"}
	report := map[string]any{
		"network": "192.0.2.0/24", "snapshot": snapshot["snapshot"], "observed_at": time.Now(),
		"services": []any{
			unknown,
			map[string]any{"address": ip, "type": "_ipp._tcp", "port": 631},
			map[string]any{"address": ip, "type": "_shelly._tcp", "port": 0},
			map[string]any{"address": "192.0.2.37", "type": "_hap._tcp", "port": 0},
		},
	}
	const path = "/discovery/mdns"
	result := a.requestProductJSON(t, http.MethodPost, path, report)
	require.EqualValues(t, 1, result["saved"])
	require.EqualValues(t, 1, result["skipped"])
	require.EqualValues(t, 1, result["unknown_endpoints"])
	require.EqualValues(t, 2, result["known_listings"])
	host := a.requestProductJSON(t, http.MethodGet, "/hosts/"+id.String(), nil)
	require.Equal(t, []any{map[string]any{"type": "_ipp._tcp", "port": float64(631)}}, host["mdns_services"])
	require.NotContains(t, host, "unrecognized_mdns_types")
	unknown["model"] = "bad\nmodel"
	require.Equal(t, http.StatusBadRequest, a.serve(http.MethodPost, path, identityTestKey, report).Code)
}
