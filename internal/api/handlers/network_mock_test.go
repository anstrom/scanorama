package handlers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/api/handlers/mocks"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/services"
)

// ── NetworkHandler ────────────────────────────────────────────────────────────

func TestNetworkHandler_ListNetworks_Mock(t *testing.T) {
	t.Run("returns networks from service", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		network := makeNetwork(id, "Office Network", "10.0.0.0/24")

		svc.EXPECT().
			ListNetworks(gomock.Any(), db.NetworkFilters{}).
			Return([]*db.Network{network}, nil)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/networks", nil)
		w := httptest.NewRecorder()
		h.ListNetworks(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		data, ok := resp["data"].([]interface{})
		require.True(t, ok)
		assert.Len(t, data, 1)
	})

	t.Run("returns empty list when service returns nothing", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		svc.EXPECT().
			ListNetworks(gomock.Any(), db.NetworkFilters{}).
			Return([]*db.Network{}, nil)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/networks", nil)
		w := httptest.NewRecorder()
		h.ListNetworks(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
	})

	t.Run("returns 500 on service error", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		svc.EXPECT().
			ListNetworks(gomock.Any(), db.NetworkFilters{}).
			Return(nil, fmt.Errorf("db error"))

		req := httptest.NewRequest(http.MethodGet, "/api/v1/networks", nil)
		w := httptest.NewRecorder()
		h.ListNetworks(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

func TestNetworkHandler_ListNetworks_Sort(t *testing.T) {
	list := func(h *NetworkHandler, query string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ListNetworks(w, httptest.NewRequest(http.MethodGet, "/api/v1/networks"+query, nil))
		return w
	}

	t.Run("pages the networks in the order the service sorted them", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		svc.EXPECT().
			ListNetworks(gomock.Any(), db.NetworkFilters{SortBy: "host_count", SortOrder: "desc"}).
			Return([]*db.Network{
				makeNetwork(uuid.New(), "large", "192.0.2.0/24"),
				makeNetwork(uuid.New(), "medium", "198.51.100.0/24"),
				makeNetwork(uuid.New(), "small", "203.0.113.0/24"),
			}, nil)

		w := list(h, "?sort_by=host_count&sort_order=DESC&page=1&page_size=2")

		require.Equal(t, http.StatusOK, w.Code)
		var resp map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		data, ok := resp["data"].([]any)
		require.True(t, ok)
		require.Len(t, data, 2)
		assert.Equal(t, "large", data[0].(map[string]any)["name"])
		assert.Equal(t, "medium", data[1].(map[string]any)["name"])
	})

	for _, query := range []string{"?sort_by=password", "?sort_by=name&sort_order=sideways"} {
		t.Run("returns 400 for "+query, func(t *testing.T) {
			h, _, ctrl := newNetworkHandlerWithMock(t)
			defer ctrl.Finish()

			assert.Equal(t, http.StatusBadRequest, list(h, query).Code)
		})
	}
}

func TestNetworkHandler_CreateNetwork_Mock(t *testing.T) {
	t.Run("creates network and returns 201", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		network := makeNetwork(id, "New Network", "192.168.1.0/24")

		svc.EXPECT().
			CreateNetwork(gomock.Any(), "New Network", "192.168.1.0/24", "", "ping", true, true, "").
			Return(network, nil)

		body := `{"name":"New Network","cidr":"192.168.1.0/24","discovery_method":"ping"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/networks", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateNetwork(w, req)

		assert.Equal(t, http.StatusCreated, w.Code)
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, id.String(), resp["id"])
	})

	t.Run("returns 400 for invalid CIDR", func(t *testing.T) {
		h, _, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		body := `{"name":"Bad CIDR","cidr":"not-a-cidr","discovery_method":"ping"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/networks", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateNetwork(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	// #1281: the cidr column rejects host bits, which used to surface as a 500.
	t.Run("stores a cidr with host bits as its network address", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		svc.EXPECT().
			CreateNetwork(gomock.Any(), "Lab", "10.123.0.0/24", "", "ping", true, true, "").
			Return(makeNetwork(id, "Lab", "10.123.0.0/24"), nil)

		body := `{"name":"Lab","cidr":"10.123.0.5/24","discovery_method":"ping"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/networks", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateNetwork(w, req)

		assert.Equal(t, http.StatusCreated, w.Code)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		assert.Equal(t, "10.123.0.0/24", raw["cidr"])
	})

	t.Run("returns 400 for a single-host cidr", func(t *testing.T) {
		h, _, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		body := `{"name":"One host","cidr":"10.0.0.5/32","discovery_method":"ping"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/networks", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateNetwork(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		assert.Contains(t, raw["message"], "single host")
	})

	t.Run("returns 400 when the database rejects a value", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		svc.EXPECT().
			CreateNetwork(gomock.Any(), "Lab", "10.123.0.0/24", "", "ping", true, true, "").
			Return(nil, errors.NewDatabaseError(errors.CodeValidation, "Invalid value"))

		body := `{"name":"Lab","cidr":"10.123.0.0/24","discovery_method":"ping"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/networks", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateNetwork(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.NotContains(t, w.Body.String(), "pq:")
	})

	t.Run("returns a retryable conflict when host counts are busy", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()
		svc.EXPECT().
			CreateNetwork(gomock.Any(), "Lab", "192.0.2.0/24", "", "ping", true, true, "").
			Return(nil, db.ErrNetworkHostCountBusy)

		body := `{"name":"Lab","cidr":"192.0.2.0/24","discovery_method":"ping"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/networks", bytes.NewBufferString(body))
		w := httptest.NewRecorder()
		h.CreateNetwork(w, req)

		assert.Equal(t, http.StatusConflict, w.Code)
		assert.Contains(t, w.Body.String(), "Retry the network change")
	})

	t.Run("returns 409 on conflict", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		svc.EXPECT().
			CreateNetwork(gomock.Any(), "Dup Network", "10.0.0.0/8", "", "ping", true, true, "").
			Return(nil, errors.ErrConflictWithReason("network", "name or cidr already in use"))

		body := `{"name":"Dup Network","cidr":"10.0.0.0/8","discovery_method":"ping"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/networks", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateNetwork(w, req)

		assert.Equal(t, http.StatusConflict, w.Code)
		// The web UI shows this text as is, so it must read as a sentence.
		var raw map[string]any
		require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
		assert.Equal(t, "a network with that name or CIDR already exists", raw["message"])
	})

	t.Run("returns 400 for invalid JSON", func(t *testing.T) {
		h, _, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		req := httptest.NewRequest(http.MethodPost, "/api/v1/networks", bytes.NewBufferString("{bad json}"))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateNetwork(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 400 for missing name", func(t *testing.T) {
		h, _, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		body := `{"cidr":"10.0.0.0/8","discovery_method":"ping"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/networks", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateNetwork(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})
}

func TestNetworkHandler_GetNetwork_Mock(t *testing.T) {
	t.Run("returns network by ID", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		network := makeNetwork(id, "My Network", "172.16.0.0/16")
		nwe := &services.NetworkWithExclusions{
			Network:    network,
			Exclusions: []*db.NetworkExclusion{},
		}

		svc.EXPECT().
			GetNetworkByID(gomock.Any(), id).
			Return(nwe, nil)

		router, _ := routerWithID(http.MethodGet, "/api/v1/networks/{id}", h.GetNetwork)
		url := fmt.Sprintf("/api/v1/networks/%s", id)
		req := httptest.NewRequest(http.MethodGet, url, nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, id.String(), resp["id"])
	})

	t.Run("returns 404 when network not found", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		svc.EXPECT().
			GetNetworkByID(gomock.Any(), id).
			Return(nil, notFoundErr("network", id.String()))

		router, _ := routerWithID(http.MethodGet, "/api/v1/networks/{id}", h.GetNetwork)
		url := fmt.Sprintf("/api/v1/networks/%s", id)
		req := httptest.NewRequest(http.MethodGet, url, nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("returns 400 for invalid UUID", func(t *testing.T) {
		h, _, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		router, _ := routerWithID(http.MethodGet, "/api/v1/networks/{id}", h.GetNetwork)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/networks/not-a-uuid", nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})
}

func TestNetworkHandler_UpdateNetwork_Mock(t *testing.T) {
	t.Run("updates network and returns 200", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		existing := makeNetwork(id, "Old Name", "10.0.0.0/24")
		nwe := &services.NetworkWithExclusions{
			Network:    existing,
			Exclusions: []*db.NetworkExclusion{},
		}
		updated := makeNetwork(id, "New Name", "10.0.0.0/24")

		svc.EXPECT().
			GetNetworkByID(gomock.Any(), id).
			Return(nwe, nil)
		svc.EXPECT().
			UpdateNetwork(gomock.Any(), id, "New Name", "10.0.0.0/24", "", "ping", true, true, nil).
			Return(updated, nil)

		body := `{"name":"New Name"}`
		router, _ := routerWithID(http.MethodPut, "/api/v1/networks/{id}", h.UpdateNetwork)
		url := fmt.Sprintf("/api/v1/networks/%s", id)
		req := httptest.NewRequest(http.MethodPut, url, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, "New Name", resp["name"])
	})

	t.Run("applies a new cidr, normalised to its network address", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		nwe := &services.NetworkWithExclusions{
			Network:    makeNetwork(id, "Net", "10.0.0.0/24"),
			Exclusions: []*db.NetworkExclusion{},
		}
		updated := makeNetwork(id, "Net", "10.0.1.0/24")

		svc.EXPECT().
			GetNetworkByID(gomock.Any(), id).
			Return(nwe, nil)
		svc.EXPECT().
			UpdateNetwork(gomock.Any(), id, "Net", "10.0.1.0/24", "", "ping", true, true, nil).
			Return(updated, nil)

		body := `{"cidr":"10.0.1.7/24"}`
		router, _ := routerWithID(http.MethodPut, "/api/v1/networks/{id}", h.UpdateNetwork)
		url := fmt.Sprintf("/api/v1/networks/%s", id)
		req := httptest.NewRequest(http.MethodPut, url, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, "10.0.1.0/24", resp["cidr"])
	})

	t.Run("returns 400 naming exclusions a new cidr leaves outside", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		nwe := &services.NetworkWithExclusions{
			Network: makeNetwork(id, "Net", "10.0.0.0/16"),
			Exclusions: []*db.NetworkExclusion{
				{ExcludedCIDR: "10.0.1.5/32"},
				{ExcludedCIDR: "10.0.2.0/24"},
				{ExcludedCIDR: "10.0.3.0/24"},
			},
		}
		svc.EXPECT().GetNetworkByID(gomock.Any(), id).Return(nwe, nil)
		// No UpdateNetwork call: the change is refused before it is stored.

		body := `{"cidr":"10.0.1.0/24"}`
		router, _ := routerWithID(http.MethodPut, "/api/v1/networks/{id}", h.UpdateNetwork)
		req := httptest.NewRequest(http.MethodPut, "/api/v1/networks/"+id.String(), bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		require.Equal(t, http.StatusBadRequest, w.Code)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		assert.Equal(t, "cidr 10.0.1.0/24 does not contain the network's exclusions "+
			"10.0.2.0/24, 10.0.3.0/24; delete them first", raw["message"])
	})

	t.Run("allows a new cidr that keeps every exclusion inside", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		nwe := &services.NetworkWithExclusions{
			Network:    makeNetwork(id, "Net", "10.0.1.0/24"),
			Exclusions: []*db.NetworkExclusion{{ExcludedCIDR: "10.0.1.5/32"}},
		}
		svc.EXPECT().GetNetworkByID(gomock.Any(), id).Return(nwe, nil)
		svc.EXPECT().
			UpdateNetwork(gomock.Any(), id, "Net", "10.0.0.0/16", "", "ping", true, true, nil).
			Return(makeNetwork(id, "Net", "10.0.0.0/16"), nil)

		body := `{"cidr":"10.0.0.0/16"}`
		router, _ := routerWithID(http.MethodPut, "/api/v1/networks/{id}", h.UpdateNetwork)
		req := httptest.NewRequest(http.MethodPut, "/api/v1/networks/"+id.String(), bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
	})

	t.Run("leaves an unchanged cidr unchecked", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		// An exclusion stored outside the network before the create-time check
		// existed must not block a rename.
		nwe := &services.NetworkWithExclusions{
			Network:    makeNetwork(id, "Net", "10.0.1.0/24"),
			Exclusions: []*db.NetworkExclusion{{ExcludedCIDR: "192.168.0.0/24"}},
		}
		svc.EXPECT().GetNetworkByID(gomock.Any(), id).Return(nwe, nil)
		svc.EXPECT().
			UpdateNetwork(gomock.Any(), id, "Renamed", "10.0.1.0/24", "", "ping", true, true, nil).
			Return(makeNetwork(id, "Renamed", "10.0.1.0/24"), nil)

		body := `{"name":"Renamed","cidr":"10.0.1.0/24"}`
		router, _ := routerWithID(http.MethodPut, "/api/v1/networks/{id}", h.UpdateNetwork)
		req := httptest.NewRequest(http.MethodPut, "/api/v1/networks/"+id.String(), bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
	})

	t.Run("returns 409 when the new cidr is taken", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		nwe := &services.NetworkWithExclusions{
			Network:    makeNetwork(id, "Net", "10.0.0.0/24"),
			Exclusions: []*db.NetworkExclusion{},
		}
		svc.EXPECT().
			GetNetworkByID(gomock.Any(), id).
			Return(nwe, nil)
		svc.EXPECT().
			UpdateNetwork(gomock.Any(), id, "Net", "10.0.1.0/24", "", "ping", true, true, nil).
			Return(nil, conflictErr("network", "name or cidr already in use"))

		body := `{"cidr":"10.0.1.0/24"}`
		router, _ := routerWithID(http.MethodPut, "/api/v1/networks/{id}", h.UpdateNetwork)
		url := fmt.Sprintf("/api/v1/networks/%s", id)
		req := httptest.NewRequest(http.MethodPut, url, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusConflict, w.Code)
	})

	t.Run("applies scan_enabled from the request", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		nwe := &services.NetworkWithExclusions{Network: makeNetwork(id, "Net", "10.0.0.0/24")}
		updated := makeNetwork(id, "Net", "10.0.0.0/24")
		updated.ScanEnabled = false

		svc.EXPECT().GetNetworkByID(gomock.Any(), id).Return(nwe, nil)
		svc.EXPECT().
			UpdateNetwork(gomock.Any(), id, "Net", "10.0.0.0/24", "", "ping", true, false, nil).
			Return(updated, nil)

		router, _ := routerWithID(http.MethodPut, "/api/v1/networks/{id}", h.UpdateNetwork)
		url := fmt.Sprintf("/api/v1/networks/%s", id)
		req := httptest.NewRequest(http.MethodPut, url, bytes.NewBufferString(`{"scan_enabled":false}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		require.Equal(t, http.StatusOK, w.Code)
		var resp map[string]any
		require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
		assert.Equal(t, false, resp["scan_enabled"])
		assert.Equal(t, true, resp["is_active"])
	})

	// #1281: POST /networks rejects a single-host cidr, so PUT must too.
	t.Run("returns 400 for a single-host cidr", func(t *testing.T) {
		h, _, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		router, _ := routerWithID(http.MethodPut, "/api/v1/networks/{id}", h.UpdateNetwork)
		url := fmt.Sprintf("/api/v1/networks/%s", id)
		req := httptest.NewRequest(http.MethodPut, url, bytes.NewBufferString(`{"cidr":"10.0.0.5/32"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		var raw map[string]any
		require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
		assert.Contains(t, raw["message"], "single host")
	})

	t.Run("returns 404 when network not found on get", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		svc.EXPECT().
			GetNetworkByID(gomock.Any(), id).
			Return(nil, notFoundErr("network", id.String()))

		body := `{"name":"Updated"}`
		router, _ := routerWithID(http.MethodPut, "/api/v1/networks/{id}", h.UpdateNetwork)
		url := fmt.Sprintf("/api/v1/networks/%s", id)
		req := httptest.NewRequest(http.MethodPut, url, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("returns 400 for invalid JSON", func(t *testing.T) {
		h, _, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		router, _ := routerWithID(http.MethodPut, "/api/v1/networks/{id}", h.UpdateNetwork)
		url := fmt.Sprintf("/api/v1/networks/%s", id)
		req := httptest.NewRequest(http.MethodPut, url, bytes.NewBufferString("{bad}"))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})
}

func TestNetworkHandler_DeleteNetwork_Mock(t *testing.T) {
	t.Run("deletes network and returns 204", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		svc.EXPECT().DeleteNetwork(gomock.Any(), id).Return(nil)

		router, _ := routerWithID(http.MethodDelete, "/api/v1/networks/{id}", h.DeleteNetwork)
		url := fmt.Sprintf("/api/v1/networks/%s", id)
		req := httptest.NewRequest(http.MethodDelete, url, nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNoContent, w.Code)
	})

	t.Run("returns 404 when network not found", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		svc.EXPECT().
			DeleteNetwork(gomock.Any(), id).
			Return(notFoundErr("network", id.String()))

		router, _ := routerWithID(http.MethodDelete, "/api/v1/networks/{id}", h.DeleteNetwork)
		url := fmt.Sprintf("/api/v1/networks/%s", id)
		req := httptest.NewRequest(http.MethodDelete, url, nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})
}

func TestNetworkHandler_EnableDisableNetwork_Mock(t *testing.T) {
	t.Run("enable returns 200 with updated network", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		existing := makeNetwork(id, "Net", "10.0.0.0/24")
		existing.IsActive = false
		existing.ScanEnabled = false
		nwe := &services.NetworkWithExclusions{
			Network:    existing,
			Exclusions: []*db.NetworkExclusion{},
		}
		enabled := makeNetwork(id, "Net", "10.0.0.0/24")
		enabled.IsActive = true
		enabled.ScanEnabled = true

		svc.EXPECT().
			GetNetworkByID(gomock.Any(), id).
			Return(nwe, nil)
		svc.EXPECT().
			UpdateNetwork(gomock.Any(), id, "Net", "10.0.0.0/24", "", "ping", true, true, nil).
			Return(enabled, nil)

		router, _ := routerWithID(http.MethodPost, "/api/v1/networks/{id}/enable", h.EnableNetwork)
		url := fmt.Sprintf("/api/v1/networks/%s/enable", id)
		req := httptest.NewRequest(http.MethodPost, url, nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
	})

	t.Run("disable returns 200 with updated network", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		existing := makeNetwork(id, "Net", "10.0.0.0/24")
		nwe := &services.NetworkWithExclusions{
			Network:    existing,
			Exclusions: []*db.NetworkExclusion{},
		}
		disabled := makeNetwork(id, "Net", "10.0.0.0/24")
		disabled.IsActive = false
		disabled.ScanEnabled = false

		svc.EXPECT().
			GetNetworkByID(gomock.Any(), id).
			Return(nwe, nil)
		svc.EXPECT().
			UpdateNetwork(gomock.Any(), id, "Net", "10.0.0.0/24", "", "ping", false, false, nil).
			Return(disabled, nil)

		router, _ := routerWithID(http.MethodPost, "/api/v1/networks/{id}/disable", h.DisableNetwork)
		url := fmt.Sprintf("/api/v1/networks/%s/disable", id)
		req := httptest.NewRequest(http.MethodPost, url, nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
	})

	t.Run("enable returns 404 when network not found", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		svc.EXPECT().
			GetNetworkByID(gomock.Any(), id).
			Return(nil, notFoundErr("network", id.String()))

		router, _ := routerWithID(http.MethodPost, "/api/v1/networks/{id}/enable", h.EnableNetwork)
		url := fmt.Sprintf("/api/v1/networks/%s/enable", id)
		req := httptest.NewRequest(http.MethodPost, url, nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})
}

func TestNetworkHandler_GetNetworkStats_Mock(t *testing.T) {
	t.Run("returns stats", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		stats := &services.NetworkStatsSummary{
			Networks:   services.NetworkCounts{Total: 5, Active: 3, ScanEnabled: 2},
			Hosts:      services.NetworkHosts{Total: 40, Active: 12},
			Exclusions: services.ExclusionCounts{Total: 3, Global: 1, Network: 2},
		}
		svc.EXPECT().
			GetNetworkStats(gomock.Any()).
			Return(stats, nil)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/networks/stats", nil)
		w := httptest.NewRecorder()
		h.GetNetworkStats(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		assert.JSONEq(t, `{
			"networks":   {"total": 5, "active": 3, "scan_enabled": 2},
			"hosts":      {"total": 40, "active": 12},
			"exclusions": {"total": 3, "global": 1, "network": 2}
		}`, w.Body.String())
	})

	t.Run("returns 500 on service error", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		svc.EXPECT().
			GetNetworkStats(gomock.Any()).
			Return(nil, fmt.Errorf("db error"))

		req := httptest.NewRequest(http.MethodGet, "/api/v1/networks/stats", nil)
		w := httptest.NewRecorder()
		h.GetNetworkStats(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

func TestNetworkHandler_ListNetworkExclusions_Mock(t *testing.T) {
	t.Run("returns exclusions for network", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		networkID := uuid.New()
		exclID := uuid.New()
		excl := makeNetworkExclusion(exclID, &networkID, "10.0.0.1/32")

		svc.EXPECT().
			GetNetworkExclusions(gomock.Any(), networkID).
			Return([]*db.NetworkExclusion{excl}, nil)

		router := mux.NewRouter()
		router.HandleFunc(
			"/api/v1/networks/{id}/exclusions",
			h.ListNetworkExclusions,
		).Methods(http.MethodGet)
		url := fmt.Sprintf("/api/v1/networks/%s/exclusions", networkID)
		req := httptest.NewRequest(http.MethodGet, url, nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
	})

	t.Run("returns [] for a network without exclusions", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		networkID := uuid.New()
		svc.EXPECT().
			GetNetworkExclusions(gomock.Any(), networkID).
			Return(nil, nil)

		router := mux.NewRouter()
		router.HandleFunc("/api/v1/networks/{id}/exclusions", h.ListNetworkExclusions).Methods(http.MethodGet)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/networks/%s/exclusions", networkID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, "[]\n", w.Body.String())
	})

	t.Run("returns 404 for a network that does not exist", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		networkID := uuid.New()
		svc.EXPECT().
			GetNetworkExclusions(gomock.Any(), networkID).
			Return(nil, errors.ErrNotFoundWithID("network", networkID.String()))

		router := mux.NewRouter()
		router.HandleFunc("/api/v1/networks/{id}/exclusions", h.ListNetworkExclusions).Methods(http.MethodGet)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/networks/%s/exclusions", networkID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
		assert.Contains(t, w.Body.String(), "network not found")
	})
}

func TestNetworkHandler_CreateNetworkExclusion_Mock(t *testing.T) {
	t.Run("creates exclusion and returns 201", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		networkID := uuid.New()
		exclID := uuid.New()
		excl := makeNetworkExclusion(exclID, &networkID, "10.0.0.1/32")

		svc.EXPECT().
			GetNetworkByID(gomock.Any(), networkID).
			Return(&services.NetworkWithExclusions{Network: makeNetwork(networkID, "lab", "10.0.0.0/16")}, nil)
		svc.EXPECT().
			AddExclusion(gomock.Any(), &networkID, "10.0.0.1/32", "reserved host").
			Return(excl, nil)

		body := `{"excluded_cidr":"10.0.0.1/32","reason":"reserved host"}`
		router := mux.NewRouter()
		router.HandleFunc(
			"/api/v1/networks/{id}/exclusions",
			h.CreateNetworkExclusion,
		).Methods(http.MethodPost)
		url := fmt.Sprintf("/api/v1/networks/%s/exclusions", networkID)
		req := httptest.NewRequest(http.MethodPost, url, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusCreated, w.Code)
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, exclID.String(), resp["id"])
	})

	t.Run("returns 400 for invalid excluded_cidr", func(t *testing.T) {
		h, _, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		networkID := uuid.New()
		body := `{"excluded_cidr":"not-a-cidr"}`
		router := mux.NewRouter()
		router.HandleFunc(
			"/api/v1/networks/{id}/exclusions",
			h.CreateNetworkExclusion,
		).Methods(http.MethodPost)
		url := fmt.Sprintf("/api/v1/networks/%s/exclusions", networkID)
		req := httptest.NewRequest(http.MethodPost, url, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 400 for missing excluded_cidr", func(t *testing.T) {
		h, _, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		networkID := uuid.New()
		body := `{"reason":"no cidr"}`
		router := mux.NewRouter()
		router.HandleFunc(
			"/api/v1/networks/{id}/exclusions",
			h.CreateNetworkExclusion,
		).Methods(http.MethodPost)
		url := fmt.Sprintf("/api/v1/networks/%s/exclusions", networkID)
		req := httptest.NewRequest(http.MethodPost, url, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	// #1281: 10.0.0.5/24 could mean the host or the /24, so ask rather than guess.
	t.Run("returns 400 naming both forms for an excluded_cidr with host bits", func(t *testing.T) {
		h, _, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		networkID := uuid.New()
		body := `{"excluded_cidr":"10.0.0.5/24"}`
		router := mux.NewRouter()
		router.HandleFunc(
			"/api/v1/networks/{id}/exclusions",
			h.CreateNetworkExclusion,
		).Methods(http.MethodPost)
		url := fmt.Sprintf("/api/v1/networks/%s/exclusions", networkID)
		req := httptest.NewRequest(http.MethodPost, url, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		assert.Contains(t, raw["message"], `"10.0.0.0/24"`)
		assert.Contains(t, raw["message"], `"10.0.0.5/32"`)
	})

	// #1281: an IPv4-mapped range is stored as IPv4, so it matches IPv4 hosts.
	t.Run("stores an IPv4-mapped excluded_cidr as IPv4", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		networkID := uuid.New()
		svc.EXPECT().
			GetNetworkByID(gomock.Any(), networkID).
			Return(&services.NetworkWithExclusions{Network: makeNetwork(networkID, "lab", "10.0.0.0/16")}, nil)
		svc.EXPECT().
			AddExclusion(gomock.Any(), &networkID, "10.0.0.0/24", "").
			Return(makeNetworkExclusion(uuid.New(), &networkID, "10.0.0.0/24"), nil)

		router := mux.NewRouter()
		router.HandleFunc("/api/v1/networks/{id}/exclusions", h.CreateNetworkExclusion).Methods(http.MethodPost)
		url := fmt.Sprintf("/api/v1/networks/%s/exclusions", networkID)
		req := httptest.NewRequest(http.MethodPost, url,
			bytes.NewBufferString(`{"excluded_cidr":"::ffff:10.0.0.0/120"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusCreated, w.Code)
	})

	t.Run("suggests an IPv4 host form for an IPv4-mapped excluded_cidr with host bits", func(t *testing.T) {
		h, _, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		router := mux.NewRouter()
		router.HandleFunc("/api/v1/exclusions", h.CreateGlobalExclusion).Methods(http.MethodPost)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/exclusions",
			bytes.NewBufferString(`{"excluded_cidr":"::ffff:10.0.0.5/120"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		assert.Contains(t, raw["message"], `"10.0.0.0/24"`)
		assert.Contains(t, raw["message"], `"10.0.0.5/32"`)
	})
}

// apiSource is the scan_jobs.source a scan started through the API records.
var apiSource = db.ScanSourceAPI

func TestNetworkHandler_StartNetworkScan_Mock(t *testing.T) {
	makeNWE := func(id uuid.UUID, name, cidr string) *services.NetworkWithExclusions {
		return &services.NetworkWithExclusions{
			Network:    makeNetwork(id, name, cidr),
			Exclusions: []*db.NetworkExclusion{},
		}
	}

	t.Run("creates scan for active hosts", func(t *testing.T) {
		h, netSvc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()
		hostSvc := mocks.NewMockHostServicer(ctrl)
		scanSvc := mocks.NewMockScanServicer(ctrl)
		h.WithHostService(hostSvc).WithScanService(scanSvc)

		netID := uuid.New()
		scanID := uuid.New()
		nwe := makeNWE(netID, "Office", "10.0.0.0/24")
		host := makeHost(uuid.New(), "10.0.0.5")
		scan := makeScan(scanID, "Network scan: Office (10.0.0.0/24, 1 active host)", "pending", "connect")

		netSvc.EXPECT().GetNetworkByID(gomock.Any(), netID).Return(nwe, nil)
		hostSvc.EXPECT().ListHosts(gomock.Any(), gomock.Any(), 0, 500).Return([]*db.Host{host}, int64(1), nil)
		netSvc.EXPECT().ApplicableExclusions(gomock.Any(), []string{host.IPAddress.String()}).Return(nil, nil)
		scanSvc.EXPECT().CreateScan(gomock.Any(), db.CreateScanInput{
			Name:          "Network scan: Office (10.0.0.0/24, 1 active host)",
			Targets:       []string{"10.0.0.5"},
			TargetHostIDs: map[string]uuid.UUID{"10.0.0.5": host.ID},
			ScanType:      "connect",
			Ports:         "1-1024",
			OSDetection:   false,
			NetworkID:     &netID,
			Source:        &apiSource,
		}).Return(scan, nil)

		router, _ := routerWithID(http.MethodPost, "/api/v1/networks/{id}/scan", h.StartNetworkScan)
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/networks/%s/scan", netID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusCreated, w.Code)
		var resp map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, scanID.String(), resp["id"])
	})

	t.Run("returns 400 for invalid UUID", func(t *testing.T) {
		h, _, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()
		h.WithHostService(mocks.NewMockHostServicer(ctrl)).WithScanService(mocks.NewMockScanServicer(ctrl))

		router, _ := routerWithID(http.MethodPost, "/api/v1/networks/{id}/scan", h.StartNetworkScan)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/networks/not-a-uuid/scan", nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 404 when network not found", func(t *testing.T) {
		h, netSvc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()
		h.WithHostService(mocks.NewMockHostServicer(ctrl)).WithScanService(mocks.NewMockScanServicer(ctrl))

		netID := uuid.New()
		netSvc.EXPECT().GetNetworkByID(gomock.Any(), netID).Return(nil, notFoundErr("network", netID.String()))

		router, _ := routerWithID(http.MethodPost, "/api/v1/networks/{id}/scan", h.StartNetworkScan)
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/networks/%s/scan", netID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	for _, tc := range []struct {
		name           string
		active, scanOn bool
	}{
		{name: "returns 409 when the network is disabled", active: false, scanOn: false},
		{name: "returns 409 when only is_active is off", active: false, scanOn: true},
		{name: "returns 409 when scanning is disabled", active: true, scanOn: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, netSvc, ctrl := newNetworkHandlerWithMock(t)
			defer ctrl.Finish()
			// Host and scan services get no expectations: nothing may be listed or created.
			h.WithHostService(mocks.NewMockHostServicer(ctrl)).WithScanService(mocks.NewMockScanServicer(ctrl))

			netID := uuid.New()
			network := makeNetwork(netID, "Lab", "10.0.0.0/24")
			network.IsActive = tc.active
			network.ScanEnabled = tc.scanOn
			netSvc.EXPECT().GetNetworkByID(gomock.Any(), netID).
				Return(&services.NetworkWithExclusions{Network: network}, nil)

			router, _ := routerWithID(http.MethodPost, "/api/v1/networks/{id}/scan", h.StartNetworkScan)
			req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/networks/%s/scan", netID), nil)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			require.Equal(t, http.StatusConflict, w.Code)
			var resp map[string]any
			require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
			assert.Contains(t, resp["message"], "scanning disabled")
		})
	}

	t.Run("returns 400 when no active hosts", func(t *testing.T) {
		h, netSvc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()
		hostSvc := mocks.NewMockHostServicer(ctrl)
		h.WithHostService(hostSvc).WithScanService(mocks.NewMockScanServicer(ctrl))

		netID := uuid.New()
		nwe := makeNWE(netID, "Empty Net", "192.168.1.0/24")
		netSvc.EXPECT().GetNetworkByID(gomock.Any(), netID).Return(nwe, nil)
		hostSvc.EXPECT().ListHosts(gomock.Any(), gomock.Any(), 0, gomock.Any()).
			Return([]*db.Host{}, int64(0), nil).MinTimes(1)

		router, _ := routerWithID(http.MethodPost, "/api/v1/networks/{id}/scan", h.StartNetworkScan)
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/networks/%s/scan", netID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "no active hosts found in network 192.168.1.0/24")
	})

	t.Run("drops hosts an exclusion covers", func(t *testing.T) {
		h, netSvc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()
		hostSvc := mocks.NewMockHostServicer(ctrl)
		scanSvc := mocks.NewMockScanServicer(ctrl)
		h.WithHostService(hostSvc).WithScanService(scanSvc)

		netID := uuid.New()
		nwe := makeNWE(netID, "Office", "10.0.1.0/24")
		hosts := []*db.Host{
			makeHost(uuid.New(), "10.0.1.5"),
			makeHost(uuid.New(), "10.0.1.130"), // inside the excluded /28
			makeHost(uuid.New(), "10.0.1.250"), // excluded on its own
		}
		netSvc.EXPECT().GetNetworkByID(gomock.Any(), netID).Return(nwe, nil)
		hostSvc.EXPECT().ListHosts(gomock.Any(), gomock.Any(), 0, 500).Return(hosts, int64(3), nil)
		netSvc.EXPECT().ApplicableExclusions(gomock.Any(), []string{"10.0.1.5", "10.0.1.130", "10.0.1.250"}).
			Return(db.ParseExclusionList([]string{"10.0.1.128/28", "10.0.1.250/32"}), nil)
		scanSvc.EXPECT().CreateScan(gomock.Any(), db.CreateScanInput{
			Name:          "Network scan: Office (10.0.1.0/24, 1 active host)",
			Targets:       []string{"10.0.1.5"},
			TargetHostIDs: map[string]uuid.UUID{"10.0.1.5": hosts[0].ID},
			ScanType:      "connect",
			Ports:         "1-1024",
			NetworkID:     &netID,
			Source:        &apiSource,
		}).Return(&db.Scan{ID: uuid.New(), Name: "Network scan: Office (10.0.1.0/24, 1 active host)",
			Targets: []string{"10.0.1.5"}, Status: "pending"}, nil)

		router, _ := routerWithID(http.MethodPost, "/api/v1/networks/{id}/scan", h.StartNetworkScan)
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/networks/%s/scan", netID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		require.Equal(t, http.StatusCreated, w.Code)
		var resp map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, []any{"10.0.1.5"}, resp["targets"])
	})

	t.Run("returns 400 when every active host is excluded", func(t *testing.T) {
		h, netSvc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()
		hostSvc := mocks.NewMockHostServicer(ctrl)
		// The scan service gets no expectations: no scan may be created.
		h.WithHostService(hostSvc).WithScanService(mocks.NewMockScanServicer(ctrl))

		netID := uuid.New()
		netSvc.EXPECT().GetNetworkByID(gomock.Any(), netID).Return(makeNWE(netID, "Office", "10.0.1.0/24"), nil)
		hostSvc.EXPECT().ListHosts(gomock.Any(), gomock.Any(), 0, 500).
			Return([]*db.Host{makeHost(uuid.New(), "10.0.1.250")}, int64(1), nil)
		netSvc.EXPECT().ApplicableExclusions(gomock.Any(), gomock.Any()).
			Return(db.ParseExclusionList([]string{"10.0.1.250/32"}), nil)

		router, _ := routerWithID(http.MethodPost, "/api/v1/networks/{id}/scan", h.StartNetworkScan)
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/networks/%s/scan", netID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		require.Equal(t, http.StatusBadRequest, w.Code)
		var resp map[string]any
		require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
		assert.Contains(t, resp["message"], "excluded")
	})

	t.Run("returns 500 when the exclusions cannot be loaded", func(t *testing.T) {
		h, netSvc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()
		hostSvc := mocks.NewMockHostServicer(ctrl)
		h.WithHostService(hostSvc).WithScanService(mocks.NewMockScanServicer(ctrl))

		netID := uuid.New()
		netSvc.EXPECT().GetNetworkByID(gomock.Any(), netID).Return(makeNWE(netID, "Office", "10.0.1.0/24"), nil)
		hostSvc.EXPECT().ListHosts(gomock.Any(), gomock.Any(), 0, 500).
			Return([]*db.Host{makeHost(uuid.New(), "10.0.1.5")}, int64(1), nil)
		netSvc.EXPECT().ApplicableExclusions(gomock.Any(), gomock.Any()).Return(nil, fmt.Errorf("db error"))

		router, _ := routerWithID(http.MethodPost, "/api/v1/networks/{id}/scan", h.StartNetworkScan)
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/networks/%s/scan", netID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})

	t.Run("returns 400 for malformed JSON body", func(t *testing.T) {
		h, _, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()
		h.WithHostService(mocks.NewMockHostServicer(ctrl)).WithScanService(mocks.NewMockScanServicer(ctrl))

		netID := uuid.New()
		router, _ := routerWithID(http.MethodPost, "/api/v1/networks/{id}/scan", h.StartNetworkScan)
		body := bytes.NewBufferString("{bad json}")
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/networks/%s/scan", netID), body)
		req.Header.Set("Content-Type", "application/json")
		req.ContentLength = int64(body.Len())
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 500 when CreateScan fails", func(t *testing.T) {
		h, netSvc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()
		hostSvc := mocks.NewMockHostServicer(ctrl)
		scanSvc := mocks.NewMockScanServicer(ctrl)
		h.WithHostService(hostSvc).WithScanService(scanSvc)

		netID := uuid.New()
		nwe := makeNWE(netID, "Net", "10.2.0.0/24")
		host := makeHost(uuid.New(), "10.2.0.1")
		netSvc.EXPECT().GetNetworkByID(gomock.Any(), netID).Return(nwe, nil)
		hostSvc.EXPECT().ListHosts(gomock.Any(), gomock.Any(), 0, 500).Return([]*db.Host{host}, int64(1), nil)
		netSvc.EXPECT().ApplicableExclusions(gomock.Any(), []string{host.IPAddress.String()}).Return(nil, nil)
		scanSvc.EXPECT().CreateScan(gomock.Any(), gomock.Any()).Return(nil, fmt.Errorf("db error"))

		router, _ := routerWithID(http.MethodPost, "/api/v1/networks/{id}/scan", h.StartNetworkScan)
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/networks/%s/scan", netID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})

	t.Run("forwards networkID from path into CreateScanInput", func(t *testing.T) {
		h, netSvc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()
		hostSvc := mocks.NewMockHostServicer(ctrl)
		scanSvc := mocks.NewMockScanServicer(ctrl)
		h.WithHostService(hostSvc).WithScanService(scanSvc)

		netID := uuid.New()
		scanID := uuid.New()
		nwe := makeNWE(netID, "Production", "172.16.0.0/24")
		host := makeHost(uuid.New(), "172.16.0.10")
		scan := makeScan(scanID, "Network scan: Production (172.16.0.0/24, 1 active host)", "pending", "connect")

		netSvc.EXPECT().GetNetworkByID(gomock.Any(), netID).Return(nwe, nil)
		hostSvc.EXPECT().ListHosts(gomock.Any(), gomock.Any(), 0, 500).Return([]*db.Host{host}, int64(1), nil)
		netSvc.EXPECT().ApplicableExclusions(gomock.Any(), []string{host.IPAddress.String()}).Return(nil, nil)

		// The critical assertion: NetworkID must equal the UUID extracted from
		// the URL path — it must NOT be nil (the bug this change fixes).
		scanSvc.EXPECT().CreateScan(gomock.Any(), db.CreateScanInput{
			Name:          "Network scan: Production (172.16.0.0/24, 1 active host)",
			Targets:       []string{"172.16.0.10"},
			TargetHostIDs: map[string]uuid.UUID{"172.16.0.10": host.ID},
			ScanType:      "connect",
			Ports:         "1-1024",
			OSDetection:   false,
			NetworkID:     &netID,
			Source:        &apiSource,
		}).Return(scan, nil)

		router, _ := routerWithID(http.MethodPost, "/api/v1/networks/{id}/scan", h.StartNetworkScan)
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/networks/%s/scan", netID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		require.Equal(t, http.StatusCreated, w.Code)
		var resp map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, scanID.String(), resp["id"])
	})
}
