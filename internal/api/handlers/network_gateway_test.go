package handlers

import (
	"bytes"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/services"
)

func withGateway(n *db.Network, gateway string) *db.Network {
	n.GatewayIP = &db.IPAddr{IP: net.ParseIP(gateway)}
	return n
}

func postNetwork(h *NetworkHandler, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/networks", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.CreateNetwork(w, req)
	return w
}

func putNetwork(h *NetworkHandler, id uuid.UUID, body string) *httptest.ResponseRecorder {
	router, _ := routerWithID(http.MethodPut, "/api/v1/networks/{id}", h.UpdateNetwork)
	req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/v1/networks/%s", id), bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

func TestNetworkHandler_CreateNetwork_GatewayIP(t *testing.T) {
	t.Run("stores a gateway and returns it", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()
		id := uuid.New()

		svc.EXPECT().CreateNetwork(gomock.Any(), "Lab", "192.168.0.0/24", "", "ping", true, true, "10.0.0.1").
			Return(withGateway(makeNetwork(id, "Lab", "192.168.0.0/24"), "10.0.0.1"), nil)

		w := postNetwork(h,
			`{"name":"Lab","cidr":"192.168.0.0/24","discovery_method":"ping","gateway_ip":" 10.0.0.1 "}`)

		require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
		assert.Equal(t, "10.0.0.1", decodeRaw(t, w)["gateway_ip"])
	})

	t.Run("no gateway leaves the key out", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()
		id := uuid.New()

		svc.EXPECT().CreateNetwork(gomock.Any(), "Lab", "192.168.0.0/24", "", "ping", true, true, "").
			Return(makeNetwork(id, "Lab", "192.168.0.0/24"), nil)

		w := postNetwork(h, `{"name":"Lab","cidr":"192.168.0.0/24","discovery_method":"ping","gateway_ip":""}`)

		require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
		assert.NotContains(t, decodeRaw(t, w), "gateway_ip")
	})

	t.Run("rejects a gateway that is not an IP address", func(t *testing.T) {
		h, _, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		w := postNetwork(h,
			`{"name":"Lab","cidr":"192.168.0.0/24","discovery_method":"ping","gateway_ip":"router.local"}`)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "gateway_ip")
	})

	t.Run("store failure is a 500", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		svc.EXPECT().CreateNetwork(gomock.Any(), "Lab", "192.168.0.0/24", "", "ping", true, true, "10.0.0.1").
			Return(nil, fmt.Errorf("connection reset"))

		w := postNetwork(h,
			`{"name":"Lab","cidr":"192.168.0.0/24","discovery_method":"ping","gateway_ip":"10.0.0.1"}`)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

func TestNetworkHandler_UpdateNetwork_GatewayIP(t *testing.T) {
	existing := func(id uuid.UUID) *services.NetworkWithExclusions {
		return &services.NetworkWithExclusions{
			Network:    withGateway(makeNetwork(id, "Lab", "192.168.0.0/24"), "10.0.0.1"),
			Exclusions: []*db.NetworkExclusion{},
		}
	}

	t.Run("sets a new gateway", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()
		id := uuid.New()

		svc.EXPECT().GetNetworkByID(gomock.Any(), id).Return(existing(id), nil)
		// An IPv4-mapped address is stored as IPv4.
		svc.EXPECT().UpdateNetwork(gomock.Any(), id, "Lab", "192.168.0.0/24", "", "ping", true, true,
			strPtr("192.168.0.254")).
			Return(withGateway(makeNetwork(id, "Lab", "192.168.0.0/24"), "192.168.0.254"), nil)

		w := putNetwork(h, id, `{"gateway_ip":"::ffff:192.168.0.254"}`)

		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.Equal(t, "192.168.0.254", decodeRaw(t, w)["gateway_ip"])
	})

	t.Run("an empty gateway clears it", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()
		id := uuid.New()

		svc.EXPECT().GetNetworkByID(gomock.Any(), id).Return(existing(id), nil)
		svc.EXPECT().UpdateNetwork(gomock.Any(), id, "Lab", "192.168.0.0/24", "", "ping", true, true, strPtr("")).
			Return(makeNetwork(id, "Lab", "192.168.0.0/24"), nil)

		w := putNetwork(h, id, `{"gateway_ip":""}`)

		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.NotContains(t, decodeRaw(t, w), "gateway_ip")
	})

	t.Run("omitting the gateway keeps it", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()
		id := uuid.New()

		svc.EXPECT().GetNetworkByID(gomock.Any(), id).Return(existing(id), nil)
		svc.EXPECT().UpdateNetwork(gomock.Any(), id, "Renamed", "192.168.0.0/24", "", "ping", true, true, nil).
			Return(withGateway(makeNetwork(id, "Renamed", "192.168.0.0/24"), "10.0.0.1"), nil)

		w := putNetwork(h, id, `{"name":"Renamed"}`)

		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.Equal(t, "10.0.0.1", decodeRaw(t, w)["gateway_ip"])
	})

	t.Run("rejects a gateway that is not an IP address", func(t *testing.T) {
		h, _, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		w := putNetwork(h, uuid.New(), `{"gateway_ip":"10.0.0.0/24"}`)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "gateway_ip")
	})

	t.Run("network deleted meanwhile is a 404", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()
		id := uuid.New()

		svc.EXPECT().GetNetworkByID(gomock.Any(), id).Return(existing(id), nil)
		svc.EXPECT().UpdateNetwork(gomock.Any(), id, "Lab", "192.168.0.0/24", "", "ping", true, true,
			strPtr("10.0.0.2")).
			Return(nil, errors.ErrNotFoundWithID("network", id.String()))

		w := putNetwork(h, id, `{"gateway_ip":"10.0.0.2"}`)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})
}

func TestHostHandler_GetHost_MACSource(t *testing.T) {
	get := func(t *testing.T, host *db.Host) map[string]any {
		t.Helper()
		h, store, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()
		store.EXPECT().GetHost(gomock.Any(), host.ID).Return(host, nil)

		router, _ := routerWithID(http.MethodGet, "/api/v1/hosts/{id}", h.GetHost)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/hosts/%s", host.ID), nil))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		return decodeRaw(t, w)
	}

	t.Run("router ARP MAC", func(t *testing.T) {
		host := makeHost(uuid.New(), "192.168.0.10")
		mac, err := net.ParseMAC("bc:24:11:00:00:01")
		require.NoError(t, err)
		host.MACAddress = &db.MACAddr{HardwareAddr: mac}
		host.MACSource = strPtr(db.MACSourceRouterARP)

		raw := get(t, host)

		assert.Equal(t, "bc:24:11:00:00:01", raw["mac_address"])
		assert.Equal(t, "arp_router", raw["mac_source"])
	})

	t.Run("unrecorded source is omitted", func(t *testing.T) {
		host := makeHost(uuid.New(), "10.0.1.10")
		mac, err := net.ParseMAC("00:11:22:33:44:55")
		require.NoError(t, err)
		host.MACAddress = &db.MACAddr{HardwareAddr: mac}

		raw := get(t, host)

		assert.Equal(t, "00:11:22:33:44:55", raw["mac_address"])
		assert.NotContains(t, raw, "mac_source")
	})
}
