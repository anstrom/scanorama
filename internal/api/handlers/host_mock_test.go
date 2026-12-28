package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
)

// ── HostHandler ───────────────────────────────────────────────────────────────

func TestHostHandler_ListHosts_Mock(t *testing.T) {
	// #1281: a bad ?network= used to fail in the database as a 500.
	t.Run("returns 400 for a network filter that is not an IP or CIDR", func(t *testing.T) {
		h, _, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts?network=not-a-cidr", nil)
		w := httptest.NewRecorder()
		h.ListHosts(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		assert.Contains(t, raw["message"], "not an IP address or CIDR range")
	})

	t.Run("trims whitespace around the network filter", func(t *testing.T) {
		h, store, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		store.EXPECT().
			ListHosts(gomock.Any(), gomock.Any(), 0, 50).
			DoAndReturn(func(_ context.Context, f *db.HostFilters, _, _ int) ([]*db.Host, int64, error) {
				assert.Equal(t, "10.0.0.0/24", f.Network)
				return []*db.Host{}, int64(0), nil
			})

		req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts?network=%2010.0.0.0/24%20", nil)
		w := httptest.NewRecorder()
		h.ListHosts(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
	})

	for _, network := range []string{"10.0.0.0/24", "10.0.0.5/24", "10.0.0.5", "2001:db8::/32"} {
		t.Run("passes the network filter "+network+" to the store", func(t *testing.T) {
			h, store, ctrl := newHostHandlerWithMock(t)
			defer ctrl.Finish()

			store.EXPECT().
				ListHosts(gomock.Any(), gomock.Any(), 0, 50).
				DoAndReturn(func(_ context.Context, f *db.HostFilters, _, _ int) ([]*db.Host, int64, error) {
					assert.Equal(t, network, f.Network)
					return []*db.Host{}, int64(0), nil
				})

			req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts?network="+network, nil)
			w := httptest.NewRecorder()
			h.ListHosts(w, req)

			assert.Equal(t, http.StatusOK, w.Code)
		})
	}

	t.Run("returns hosts from store", func(t *testing.T) {
		h, store, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		host := makeHost(id, "192.168.1.100")

		store.EXPECT().
			ListHosts(gomock.Any(), gomock.Any(), 0, 50).
			Return([]*db.Host{host}, int64(1), nil)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts", nil)
		w := httptest.NewRecorder()
		h.ListHosts(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		data, ok := resp["data"].([]interface{})
		require.True(t, ok)
		require.Len(t, data, 1)
		// A host without banners or certificates sends empty arrays, not null.
		row := data[0].(map[string]any)
		assert.Equal(t, []any{}, row["banners"])
		assert.Equal(t, []any{}, row["certificates"])
		assert.Equal(t, false, row["ignore_scanning"])
		assert.NotContains(t, row, "discovery_method")
		assert.Equal(t, map[string]any{
			"page": float64(1), "page_size": float64(50), "total_items": float64(1), "total_pages": float64(1),
		}, resp["pagination"])
	})

	t.Run("includes the attached device", func(t *testing.T) {
		h, store, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		host := makeHost(uuid.New(), "192.168.1.100")
		deviceID := uuid.New()
		deviceName := "Core switch"
		host.DeviceID = &deviceID
		host.DeviceName = &deviceName
		method := "arp"
		host.DiscoveryMethod = &method
		host.IgnoreScanning = true
		store.EXPECT().
			ListHosts(gomock.Any(), gomock.Any(), 0, 50).
			Return([]*db.Host{host}, int64(1), nil)

		w := httptest.NewRecorder()
		h.ListHosts(w, httptest.NewRequest(http.MethodGet, "/api/v1/hosts", nil))

		require.Equal(t, http.StatusOK, w.Code)
		var resp map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		row := resp["data"].([]any)[0].(map[string]any)
		assert.Equal(t, deviceID.String(), row["device_id"])
		assert.Equal(t, "Core switch", row["device_name"])
		assert.Equal(t, "arp", row["discovery_method"])
		assert.Equal(t, true, row["ignore_scanning"])
	})

	t.Run("returns 500 on store error", func(t *testing.T) {
		h, store, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		store.EXPECT().
			ListHosts(gomock.Any(), gomock.Any(), 0, 50).
			Return(nil, int64(0), fmt.Errorf("db error"))

		req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts", nil)
		w := httptest.NewRecorder()
		h.ListHosts(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

func TestHostHandler_GetHost_Mock(t *testing.T) {
	t.Run("returns host by ID", func(t *testing.T) {
		h, store, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		host := makeHost(id, "10.0.0.1")
		model, version := "MacBookPro18,3", "23"
		host.MDNSModel, host.MDNSOSXVersion = &model, &version
		store.EXPECT().GetHost(gomock.Any(), id).Return(host, nil)

		router, _ := routerWithID(http.MethodGet, "/api/v1/hosts/{id}", h.GetHost)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/hosts/%s", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, id.String(), resp["id"])
		assert.NotContains(t, resp, "mdns_model", "display cache alone is not live model evidence")
		assert.Equal(t, version, resp["mdns_osxvers"])
	})

	t.Run("returns 404 when not found", func(t *testing.T) {
		h, store, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		store.EXPECT().
			GetHost(gomock.Any(), id).
			Return(nil, notFoundErr("host", id.String()))

		router, _ := routerWithID(http.MethodGet, "/api/v1/hosts/{id}", h.GetHost)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/hosts/%s", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("returns 400 for invalid UUID", func(t *testing.T) {
		h, _, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		router, _ := routerWithID(http.MethodGet, "/api/v1/hosts/{id}", h.GetHost)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts/not-a-uuid", nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})
}

func TestHostHandler_DeleteHost_Mock(t *testing.T) {
	t.Run("deletes host and returns 204", func(t *testing.T) {
		h, store, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		store.EXPECT().DeleteHost(gomock.Any(), id).Return(nil)

		router, _ := routerWithID(http.MethodDelete, "/api/v1/hosts/{id}", h.DeleteHost)
		req := httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/v1/hosts/%s", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNoContent, w.Code)
	})

	t.Run("returns 404 when not found", func(t *testing.T) {
		h, store, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		store.EXPECT().
			DeleteHost(gomock.Any(), id).
			Return(notFoundErr("host", id.String()))

		router, _ := routerWithID(http.MethodDelete, "/api/v1/hosts/{id}", h.DeleteHost)
		req := httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/v1/hosts/%s", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})
}

func TestHostHandler_GetHostScans_Mock(t *testing.T) {
	t.Run("returns scans for host", func(t *testing.T) {
		h, store, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		hostID := uuid.New()
		scanID := uuid.New()
		scan := makeScan(scanID, "Host Scan", "completed", "connect")

		store.EXPECT().
			GetHost(gomock.Any(), hostID).
			Return(makeHost(hostID, "192.168.1.1"), nil)
		store.EXPECT().
			GetHostScans(gomock.Any(), hostID, 0, 50).
			Return([]*db.Scan{scan}, int64(1), nil)

		router, _ := routerWithID(http.MethodGet, "/api/v1/hosts/{id}/scans", h.GetHostScans)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/hosts/%s/scans", hostID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		data, ok := resp["data"].([]interface{})
		require.True(t, ok)
		assert.Len(t, data, 1)
	})

	t.Run("returns 404 when host not found", func(t *testing.T) {
		h, store, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		hostID := uuid.New()
		store.EXPECT().
			GetHost(gomock.Any(), hostID).
			Return(nil, errors.ErrNotFoundWithID("host", hostID.String()))

		router, _ := routerWithID(http.MethodGet, "/api/v1/hosts/{id}/scans", h.GetHostScans)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/hosts/%s/scans", hostID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("returns 500 on store error", func(t *testing.T) {
		h, store, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		hostID := uuid.New()
		store.EXPECT().
			GetHost(gomock.Any(), hostID).
			Return(makeHost(hostID, "10.0.0.1"), nil)
		store.EXPECT().
			GetHostScans(gomock.Any(), hostID, 0, 50).
			Return(nil, int64(0), fmt.Errorf("db error"))

		router, _ := routerWithID(http.MethodGet, "/api/v1/hosts/{id}/scans", h.GetHostScans)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/hosts/%s/scans", hostID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

func TestHostHandler_GetHostNetworks_Mock(t *testing.T) {
	t.Run("returns containing networks ordered by prefix length", func(t *testing.T) {
		h, store, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		hostID := uuid.New()
		netA := makeNetwork(uuid.New(), "dmz", "10.0.0.0/24")
		netB := makeNetwork(uuid.New(), "corp", "10.0.0.0/16")

		store.EXPECT().
			GetHost(gomock.Any(), hostID).
			Return(makeHost(hostID, "10.0.0.5"), nil)
		store.EXPECT().
			GetHostNetworks(gomock.Any(), hostID).
			Return([]*db.Network{netA, netB}, nil)

		router, _ := routerWithID(http.MethodGet, "/api/v1/hosts/{id}/networks", h.GetHostNetworks)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/hosts/%s/networks", hostID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var body []map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		require.Len(t, body, 2)
		assert.Equal(t, "dmz", body[0]["name"])
		assert.Equal(t, "10.0.0.0/24", body[0]["cidr"])
		assert.Equal(t, "corp", body[1]["name"])
		assert.Equal(t, "10.0.0.0/16", body[1]["cidr"])
	})

	t.Run("empty result encodes as empty JSON array", func(t *testing.T) {
		h, store, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		hostID := uuid.New()
		store.EXPECT().
			GetHost(gomock.Any(), hostID).
			Return(makeHost(hostID, "192.0.2.1"), nil)
		store.EXPECT().
			GetHostNetworks(gomock.Any(), hostID).
			Return([]*db.Network{}, nil)

		router, _ := routerWithID(http.MethodGet, "/api/v1/hosts/{id}/networks", h.GetHostNetworks)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/hosts/%s/networks", hostID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var decoded []any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &decoded))
		assert.Empty(t, decoded)
		assert.NotContains(t, w.Body.String(), "null",
			"empty networks must serialize as [] not null")
	})

	t.Run("returns 400 for invalid UUID", func(t *testing.T) {
		h, _, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		router, _ := routerWithID(http.MethodGet, "/api/v1/hosts/{id}/networks", h.GetHostNetworks)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts/not-a-uuid/networks", nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 404 when host not found", func(t *testing.T) {
		h, store, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		hostID := uuid.New()
		store.EXPECT().
			GetHost(gomock.Any(), hostID).
			Return(nil, errors.ErrNotFoundWithID("host", hostID.String()))

		router, _ := routerWithID(http.MethodGet, "/api/v1/hosts/{id}/networks", h.GetHostNetworks)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/hosts/%s/networks", hostID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("returns 500 on store error", func(t *testing.T) {
		h, store, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		hostID := uuid.New()
		store.EXPECT().
			GetHost(gomock.Any(), hostID).
			Return(makeHost(hostID, "10.0.0.1"), nil)
		store.EXPECT().
			GetHostNetworks(gomock.Any(), hostID).
			Return(nil, fmt.Errorf("db error"))

		router, _ := routerWithID(http.MethodGet, "/api/v1/hosts/{id}/networks", h.GetHostNetworks)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/hosts/%s/networks", hostID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}
