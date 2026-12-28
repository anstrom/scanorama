package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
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
