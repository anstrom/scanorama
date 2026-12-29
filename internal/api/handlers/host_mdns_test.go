package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/structured"
)

func TestAdvertisedServices(t *testing.T) {
	a := structured.Reply{Source: "mdns.service", Fields: map[string]string{
		"type": "_ipp._tcp", "port": "631", "model": "Printer"}}
	b := structured.Reply{Source: "mdns.service", Fields: map[string]string{"type": "_ipps._tcp", "port": "631"}}
	item := db.HostPlatform{Structured: []structured.Reply{b, a, a, {Source: "mdns.device"}, {Source: "mdns.service"}}}
	require.Equal(t, []HostMDNSService{{"_ipp._tcp", 631, "Printer"}, {"_ipps._tcp", 631, ""}},
		advertisedServices(item))
}

func TestMDNSImportRequest(t *testing.T) {
	for body, status := range map[string]int{
		`{"unexpected":true}`: http.StatusBadRequest, `{}`: http.StatusServiceUnavailable,
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/discovery/mdns", strings.NewReader(body))
		new(DiscoveryHandler).ImportMDNS(w, r)
		require.Equal(t, status, w.Code)
	}
}

func TestHardwareUsesOnlyCurrentMDNS(t *testing.T) {
	h := new(HostHandler)
	old := "AppleTV6,2"
	host := &db.Host{ID: uuid.New(), MDNSModel: &old}
	page := &hostPlatformPage{items: make(map[uuid.UUID]db.HostPlatform)}
	stale := h.hostToResponse(page.currentHost(host))
	require.Nil(t, stale.MDNSModel)
	require.Equal(t, "unknown", stale.Hardware)
	require.Equal(t, old, *host.MDNSModel)
	host.MDNSModel = nil
	page.items[host.ID] = db.HostPlatform{Structured: []structured.Reply{
		{Source: "mdns.device", Fields: map[string]string{"model": "AppleTV18,1"}},
	}}
	fresh := h.hostToResponse(page.currentHost(host))
	require.Equal(t, "physical", fresh.Hardware)
	require.Equal(t, "AppleTV18,1", *fresh.MDNSModel)
}

// The name on display can be older than the evidence that counts.
func TestHardwareUsesOnlyCurrentMDNSName(t *testing.T) {
	name := "Galaxy-Z-Flip3-5G.local"
	host := &db.Host{ID: uuid.New(), MDNSName: &name}
	page := &hostPlatformPage{items: make(map[uuid.UUID]db.HostPlatform)}
	h := new(HostHandler)
	require.Equal(t, "unknown", h.hostToResponse(page.currentHost(host)).Hardware)
	page.items[host.ID] = db.HostPlatform{MDNSName: name}
	require.Equal(t, "physical", h.hostToResponse(page.currentHost(host)).Hardware)
	require.Equal(t, "unknown", h.hostToResponse((*hostPlatformPage)(nil).currentHost(host)).Hardware)
}

// So can the detected OS. The operator's OS counts without any evidence.
func TestHardwareUsesOnlyCurrentOS(t *testing.T) {
	vendor, family, source := "Proxmox Server Solutions GmbH", "Linux", "manual"
	host := &db.Host{ID: uuid.New(), Vendor: &vendor, OSFamily: &family}
	page := &hostPlatformPage{items: make(map[uuid.UUID]db.HostPlatform)}
	h := new(HostHandler)
	evidence := func() (sources []string) {
		response := h.hostToResponse(page.currentHost(host))
		require.Equal(t, family, response.OSFamily, "stays on display")
		for _, e := range response.HardwareEvidence {
			sources = append(sources, e.Source+" "+e.Detail)
		}
		return sources
	}
	require.Len(t, evidence(), 1, "only the vendor")
	page.items[host.ID] = db.HostPlatform{OSFamily: "Linux"}
	require.Contains(t, evidence(), string(devicetype.EvidenceOSGuess)+" Linux")
	page.items[host.ID] = db.HostPlatform{OSFamily: "Windows"}
	require.Len(t, evidence(), 1, "Windows is no guest system")
	host.OSSource = &source
	require.Contains(t, evidence(), string(devicetype.EvidenceOSManual)+" Linux")
	page = nil
	require.Contains(t, evidence(), string(devicetype.EvidenceOSManual)+" Linux")
}

func TestHardwareUsesNoHostnameOfAnAnswer(t *testing.T) {
	name := "Galaxy-Z-Flip3-5G"
	page := &hostPlatformPage{items: make(map[uuid.UUID]db.HostPlatform)}
	for source, hardware := range map[string]string{
		"mdns": "unknown", "snmp": "unknown", "ptr": "physical", "manual": "physical",
	} {
		host := &db.Host{ID: uuid.New(), Hostname: &name, HostnameSource: &source}
		response := new(HostHandler).hostToResponse(page.currentHost(host))
		require.Equal(t, hardware, response.Hardware, source)
		require.Equal(t, name, response.Hostname, "stays on display")
	}
}

// The name on display can also identify a product, but only while it counts.

func TestHostListedTypes(t *testing.T) {
	host := db.Host{ID: uuid.New()}
	page := hostPlatformPage{items: map[uuid.UUID]db.HostPlatform{
		host.ID: {UnrecognizedMDNSTypes: []string{"_sample._tcp"}},
	}}
	var resp HostResponse
	page.apply(&resp, &host)
	data, err := json.Marshal(resp)
	require.NoError(t, err)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(data, &raw))
	require.Equal(t, []any{"_sample._tcp"}, raw["unrecognized_mdns_types"])
	require.NotContains(t, raw, "mdns_services")
}
