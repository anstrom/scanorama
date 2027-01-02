package handlers

import (
	"bytes"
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
	"github.com/anstrom/scanorama/internal/services"
)

// discoveryMethodCases lists the methods shared by networks, discovery jobs and schedules.
var discoveryMethodCases = []struct {
	sent, stored string
}{
	{"ping", "ping"},
	{"tcp", "tcp"},
	{"arp", "arp"},
	{"icmp", "icmp"},
	{"dns", "dns"},
}

func TestDiscoveryMethods_CreateDiscoveryJob(t *testing.T) {
	for _, tc := range discoveryMethodCases {
		t.Run(tc.sent, func(t *testing.T) {
			h, store, ctrl := newDiscoveryHandlerWithMock(t)
			defer ctrl.Finish()

			store.EXPECT().
				CreateDiscoveryJob(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, in db.CreateDiscoveryJobInput) (*db.DiscoveryJob, error) {
					assert.Equal(t, tc.stored, in.Method)
					return makeDiscoveryJob(uuid.New(), in.Method, "pending"), nil
				})

			body := fmt.Sprintf(`{"method":%q,"networks":["10.0.0.0/24"]}`, tc.sent)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/discovery", bytes.NewBufferString(body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			h.CreateDiscoveryJob(w, req)

			require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
			var raw map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
			assert.Equal(t, tc.stored, raw["method"])
		})
	}

	t.Run("rejects an unknown method naming the valid ones", func(t *testing.T) {
		h, _, ctrl := newDiscoveryHandlerWithMock(t)
		defer ctrl.Finish()

		body := `{"method":"tcp_connect","networks":["10.0.0.0/24"]}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/discovery", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateDiscoveryJob(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		assert.Contains(t, raw["message"], "must be one of ping, tcp, arp, icmp, dns")
	})
}

func TestDiscoveryMethods_ListDiscoveryJobsFilter(t *testing.T) {
	for _, tc := range discoveryMethodCases {
		t.Run(tc.sent, func(t *testing.T) {
			h, store, ctrl := newDiscoveryHandlerWithMock(t)
			defer ctrl.Finish()

			store.EXPECT().
				ListDiscoveryJobs(gomock.Any(), db.DiscoveryFilters{Method: tc.stored}, 0, 50).
				Return([]*db.DiscoveryJob{}, int64(0), nil)

			req := httptest.NewRequest(http.MethodGet, "/api/v1/discovery?method="+tc.sent, nil)
			w := httptest.NewRecorder()
			h.ListDiscoveryJobs(w, req)

			assert.Equal(t, http.StatusOK, w.Code)
		})
	}

	t.Run("rejects a retired method", func(t *testing.T) {
		h, _, ctrl := newDiscoveryHandlerWithMock(t)
		defer ctrl.Finish()
		w := httptest.NewRecorder()
		h.ListDiscoveryJobs(w, httptest.NewRequest(http.MethodGet, "/api/v1/discovery?method=tcp_connect", http.NoBody))
		require.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, decodeErrorBody(t, w), "invalid method")
	})
}

func TestListDiscoveryJobs_Unresolved(t *testing.T) {
	list := func(h *DiscoveryHandler, value string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ListDiscoveryJobs(w, httptest.NewRequest(http.MethodGet, "/api/v1/discovery?unresolved="+value, nil))
		return w
	}

	t.Run("filters the list", func(t *testing.T) {
		h, store, ctrl := newDiscoveryHandlerWithMock(t)
		defer ctrl.Finish()
		store.EXPECT().
			ListDiscoveryJobs(gomock.Any(), db.DiscoveryFilters{Unresolved: true}, 0, 50).
			Return([]*db.DiscoveryJob{}, int64(0), nil)
		assert.Equal(t, http.StatusOK, list(h, "true").Code)
	})

	t.Run("rejects a value that is not a boolean", func(t *testing.T) {
		h, _, ctrl := newDiscoveryHandlerWithMock(t)
		defer ctrl.Finish()
		w := list(h, "maybe")
		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "invalid unresolved")
	})
}

func TestDiscoveryMethods_CreateNetwork(t *testing.T) {
	for _, tc := range discoveryMethodCases {
		t.Run(tc.sent, func(t *testing.T) {
			h, svc, ctrl := newNetworkHandlerWithMock(t)
			defer ctrl.Finish()

			network := makeNetwork(uuid.New(), "Lab", "10.0.0.0/24")
			network.DiscoveryMethod = tc.stored
			svc.EXPECT().
				CreateNetwork(gomock.Any(), "Lab", "10.0.0.0/24", "", tc.stored, true, true, "").
				Return(network, nil)

			body := fmt.Sprintf(`{"name":"Lab","cidr":"10.0.0.0/24","discovery_method":%q}`, tc.sent)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/networks", bytes.NewBufferString(body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			h.CreateNetwork(w, req)

			require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
			var raw map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
			assert.Equal(t, tc.stored, raw["discovery_method"])
		})
	}

	t.Run("rejects an unknown method naming the valid ones", func(t *testing.T) {
		h, _, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		body := `{"name":"Lab","cidr":"10.0.0.0/24","discovery_method":"tcp_connect"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/networks", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateNetwork(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		assert.Contains(t, raw["message"], "must be one of ping, tcp, arp, icmp, dns")
	})
}

func TestDiscoveryMethods_UpdateNetwork(t *testing.T) {
	for _, tc := range discoveryMethodCases {
		t.Run(tc.sent, func(t *testing.T) {
			h, svc, ctrl := newNetworkHandlerWithMock(t)
			defer ctrl.Finish()

			id := uuid.New()
			current := &services.NetworkWithExclusions{
				Network:    makeNetwork(id, "Lab", "10.0.0.0/24"),
				Exclusions: []*db.NetworkExclusion{},
			}
			updated := makeNetwork(id, "Lab", "10.0.0.0/24")
			updated.DiscoveryMethod = tc.stored
			svc.EXPECT().GetNetworkByID(gomock.Any(), id).Return(current, nil)
			svc.EXPECT().
				UpdateNetwork(gomock.Any(), id, "Lab", "10.0.0.0/24", "", tc.stored, true, true, nil).
				Return(updated, nil)

			body := fmt.Sprintf(`{"discovery_method":%q}`, tc.sent)
			router, _ := routerWithID(http.MethodPut, "/api/v1/networks/{id}", h.UpdateNetwork)
			req := httptest.NewRequest(http.MethodPut, "/api/v1/networks/"+id.String(), bytes.NewBufferString(body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			var raw map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
			assert.Equal(t, tc.stored, raw["discovery_method"])
		})
	}
}

func TestDiscoveryMethods_UpdateNetworkRejectsUnknown(t *testing.T) {
	h, _, ctrl := newNetworkHandlerWithMock(t)
	defer ctrl.Finish()

	id := uuid.New()
	router, _ := routerWithID(http.MethodPut, "/api/v1/networks/{id}", h.UpdateNetwork)
	req := httptest.NewRequest(http.MethodPut, "/api/v1/networks/"+id.String(),
		bytes.NewBufferString(`{"discovery_method":"tcp_connect"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
	assert.Equal(t, `invalid discovery_method "tcp_connect": must be one of ping, tcp, arp, icmp, dns`, raw["message"])
}

func TestDiscoveryMethods_ScheduleTargeting(t *testing.T) {
	for _, tc := range discoveryMethodCases {
		t.Run(tc.sent, func(t *testing.T) {
			req := &ScheduleRequest{Method: tc.sent}
			require.NoError(t, validateScheduleTargeting(req))
			assert.Equal(t, tc.stored, req.Method)
		})
	}

	t.Run("discover_first only on scan schedules", func(t *testing.T) {
		require.NoError(t, validateScheduleTargeting(&ScheduleRequest{Type: scheduleTypeKey, DiscoverFirst: true}))
		err := validateScheduleTargeting(&ScheduleRequest{Type: scheduleDiscoveryKey, DiscoverFirst: true})
		require.Error(t, err)
		assert.Equal(t, "discover_first applies only to scan schedules", err.Error())
	})

	t.Run("rejects an unknown method", func(t *testing.T) {
		err := validateScheduleTargeting(&ScheduleRequest{Method: "tcp_connect"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "must be one of ping, tcp, arp, icmp, dns")
	})
}
