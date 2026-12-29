package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/identity"
)

func TestHostHardware(t *testing.T) {
	h := &HostHandler{}
	vendor, kind, source := "VMware", "firewall", "confirmed"
	host := &db.Host{Vendor: &vendor, DeviceType: &kind, DeviceTypeSource: &source, OpenPortKeys: []string{"22/tcp"}}
	list := h.hostToResponse(host)
	assert.Equal(t, "virtual", list.Hardware)
	assert.Equal(t, "inferred", list.HardwareSource)
	assert.Equal(t, "firewall", list.DeviceType)
	// Shared MAC hints are detail-only and cannot establish a floating IP.
	host.VIPHint = "MAC shared with another active IP with a different hostname"
	host.Ports = []db.PortInfo{{Port: 22, Protocol: "tcp", State: "open"}}
	detail := h.hostToResponse(host)
	assert.Equal(t, list.Hardware, detail.Hardware)
	assert.Equal(t, list.HardwareEvidence, detail.HardwareEvidence)
	host.OpenPortKeys = nil // The port history alone is no evidence.
	unconfirmed := h.hostToResponse(host)
	assert.Equal(t, "unknown", unconfirmed.Hardware)
	require.NotNil(t, unconfirmed.HardwareConfidence)
	assert.Zero(t, *unconfirmed.HardwareConfidence)
	for _, value := range []string{"physical", "virtual", "unknown", "automatic"} {
		req := &HostUpdateRequest{Hardware: &value}
		require.NoError(t, validateHostUpdateRequest(req))
		input := h.requestToUpdateHost(req)
		require.False(t, hostUpdateIsEmpty(&input))
		require.NotNil(t, input.HardwareOverride)
		if value == "automatic" {
			assert.Empty(t, *input.HardwareOverride)
			continue
		}
		host.HardwareOverride = input.HardwareOverride
		got := h.hostToResponse(host)
		assert.Equal(t, value, got.Hardware)
		assert.Equal(t, "manual", got.HardwareSource)
		assert.Nil(t, got.HardwareConfidence)
		assert.Empty(t, got.HardwareEvidence)
		assert.Equal(t, source, got.DeviceTypeSource)
	}
	for _, bad := range []string{"", "server", "container"} {
		require.Error(t, validateHostUpdateRequest(&HostUpdateRequest{Hardware: &bad}))
	}
}

func TestHostHardwareRoundTrip(t *testing.T) {
	h, database, cleanup := setupHostHandlerTest(t)
	defer cleanup()
	name := generateUniqueHostname()
	host, err := db.NewHostRepository(database).CreateHost(t.Context(), db.CreateHostInput{
		IPAddress: "192.0.2.176", Hostname: name, Status: "up",
	})
	require.NoError(t, err)
	hostRepo := db.NewHostRepository(database)
	snapshot, err := hostRepo.MDNSSnapshot(t.Context())
	require.NoError(t, err)
	saved, err := hostRepo.UpdateMDNSInfo(t.Context(), host.ID, host.IPAddress,
		db.MDNSInfo{Name: "iPhone 15 Pro.local.", Snapshot: snapshot, ObservedAt: time.Now()})
	require.NoError(t, err)
	require.True(t, saved)
	h.WithHostPlatform(db.NewIdentityRepository(database))

	const hosts = "/api/v1/hosts"
	detail := hosts + "/" + host.ID.String()
	router := mux.NewRouter()
	router.HandleFunc(hosts, h.ListHosts).Methods(http.MethodGet)
	router.HandleFunc(hosts+"/{id}", h.GetHost).Methods(http.MethodGet)
	router.HandleFunc(hosts+"/{id}", h.UpdateHost).Methods(http.MethodPut)
	request := func(method, path, body string, status int, dst any) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		require.Equal(t, status, w.Code, w.Body.String())
		if dst != nil {
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), dst))
		}
	}

	request(http.MethodPut, detail, `{"hardware":"server"}`, http.StatusBadRequest, nil)
	for _, value := range []string{"physical", "virtual", "unknown", "automatic"} {
		var updated, fetched HostResponse
		var list struct {
			Data []HostResponse `json:"data"`
		}
		request(http.MethodPut, detail, `{"hardware":"`+value+`"}`, http.StatusOK, &updated)
		request(http.MethodGet, detail, "", http.StatusOK, &fetched)
		request(http.MethodGet, hosts+"?search="+name, "", http.StatusOK, &list)
		require.Len(t, list.Data, 1)
		for _, got := range []HostResponse{updated, fetched, list.Data[0]} {
			require.Equal(t, host.ID.String(), got.ID)
			if value == "automatic" {
				assert.Equal(t, "physical", got.Hardware)
				assert.Equal(t, "inferred", got.HardwareSource)
				require.NotNil(t, got.HardwareConfidence)
				assert.Positive(t, *got.HardwareConfidence)
				assert.NotEmpty(t, got.HardwareEvidence)
			} else {
				assert.Equal(t, value, got.Hardware)
				assert.Equal(t, "manual", got.HardwareSource)
				assert.Nil(t, got.HardwareConfidence)
				assert.Empty(t, got.HardwareEvidence)
			}
		}
	}
}

func TestLinuxGuestHardware(t *testing.T) {
	h := &HostHandler{}
	vendor, family := "Proxmox Server Solutions GmbH", "Linux"
	host := &db.Host{Vendor: &vendor, OSFamily: &family, CurrentOSFamily: family}
	assert.Equal(t, "virtual", h.hostToResponse(host).Hardware)
	source := osSourceConfirmed
	host.OSSource = &source
	result := h.hostToResponse(host)
	require.Len(t, result.HardwareEvidence, 2)
	assert.Equal(t, "os_manual", result.HardwareEvidence[1].Source)
	host.SharedMAC = true
	assert.Equal(t, "unknown", h.hostToResponse(host).Hardware)
}

func TestRejectedFamilyCannotSupportHardware(t *testing.T) {
	h := new(HostHandler)
	host := &db.Host{Vendor: new("Proxmox Server Solutions GmbH"), OSMethod: new("nmap"), CurrentOSFamily: "Linux"}
	view := identity.HostIdentity{OS: identity.OSAnswer{Answer: identity.Answer{State: identity.AnswerUnidentified}}}
	assert.Equal(t, "unknown", h.identifiedHost(host, view).Hardware)
	host.OpenPortKeys = []string{"10250/tcp", "50000/tcp"}
	assert.NotContains(t, fmt.Sprint(h.identifiedHost(host, view).PlatformHints), "Talos Linux")
	view.OS.State, view.OS.Family = identity.AnswerAccepted, new("Linux")
	assert.Contains(t, fmt.Sprint(h.identifiedHost(host, view).PlatformHints), "Talos Linux")
}
