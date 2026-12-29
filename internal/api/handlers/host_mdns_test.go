package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/products"
	"github.com/anstrom/scanorama/internal/services"
	"github.com/anstrom/scanorama/internal/structured"
)

func TestAdvertisedServices(t *testing.T) {
	a := structured.Reply{Source: "mdns.service", Fields: map[string]string{
		"type": "_ipp._tcp", "port": "631", "model": "Printer"}}
	b := structured.Reply{Source: "mdns.service", Fields: map[string]string{"type": "_ipps._tcp", "port": "631"}}
	item := db.HostProducts{Structured: []structured.Reply{b, a, a, {Source: "mdns.device"}, {Source: "mdns.service"}}}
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
	page := &hostProductPage{items: make(map[uuid.UUID]db.HostProducts)}
	stale := h.hostToResponse(page.currentHost(host))
	require.Nil(t, stale.MDNSModel)
	require.Equal(t, "unknown", stale.Hardware)
	require.Equal(t, old, *host.MDNSModel)
	host.MDNSModel = nil
	page.items[host.ID] = db.HostProducts{Structured: []structured.Reply{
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
	page := &hostProductPage{items: make(map[uuid.UUID]db.HostProducts)}
	h := new(HostHandler)
	require.Equal(t, "unknown", h.hostToResponse(page.currentHost(host)).Hardware)
	page.items[host.ID] = db.HostProducts{MDNSName: name}
	require.Equal(t, "physical", h.hostToResponse(page.currentHost(host)).Hardware)
	require.Equal(t, "unknown", h.hostToResponse((*hostProductPage)(nil).currentHost(host)).Hardware)
}

// So can the detected OS. The operator's OS counts without any evidence.
func TestHardwareUsesOnlyCurrentOS(t *testing.T) {
	vendor, family, source := "Proxmox Server Solutions GmbH", "Linux", "manual"
	host := &db.Host{ID: uuid.New(), Vendor: &vendor, OSFamily: &family}
	page := &hostProductPage{items: make(map[uuid.UUID]db.HostProducts)}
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
	page.items[host.ID] = db.HostProducts{OSFamily: "Linux"}
	require.Contains(t, evidence(), string(devicetype.EvidenceOSGuess)+" Linux")
	page.items[host.ID] = db.HostProducts{OSFamily: "Windows"}
	require.Len(t, evidence(), 1, "Windows is no guest system")
	host.OSSource = &source
	require.Contains(t, evidence(), string(devicetype.EvidenceOSManual)+" Linux")
	page = nil
	require.Contains(t, evidence(), string(devicetype.EvidenceOSManual)+" Linux")
}

func TestHardwareUsesNoHostnameOfAnAnswer(t *testing.T) {
	name := "Galaxy-Z-Flip3-5G"
	page := &hostProductPage{items: make(map[uuid.UUID]db.HostProducts)}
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
func TestProductsUseOnlyCurrentMDNSName(t *testing.T) {
	catalog, err := products.LoadEmbedded()
	require.NoError(t, err)
	name := "Phantom 108 dB.local"
	host := &db.Host{ID: uuid.New(), MDNSName: &name}
	page := &hostProductPage{items: make(map[uuid.UUID]db.HostProducts),
		catalog: func() *products.Catalog { return catalog }}
	summary := func() []HostProductSummary {
		current := page.currentHost(host)
		inputs := services.HostIdentityInputs(current)
		var resp HostResponse
		page.apply(&resp, current, &inputs)
		require.Equal(t, name, *inputs.MDNSName, "stays the name on display")
		return resp.Products
	}
	require.Empty(t, summary())
	page.items[host.ID] = db.HostProducts{MDNSName: name}
	require.Len(t, summary(), 1)
	require.Equal(t, "devialet", summary()[0].ProductID)
	page.items[host.ID] = db.HostProducts{MDNSName: "printer.local"}
	require.Empty(t, summary())
}
