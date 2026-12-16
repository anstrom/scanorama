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

	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/services"
)

// postNetworkExclusion sends body to POST /networks/{networkID}/exclusions.
func postNetworkExclusion(h *NetworkHandler, networkID uuid.UUID, body string) *httptest.ResponseRecorder {
	router := mux.NewRouter()
	router.HandleFunc("/api/v1/networks/{id}/exclusions", h.CreateNetworkExclusion).Methods(http.MethodPost)
	url := fmt.Sprintf("/api/v1/networks/%s/exclusions", networkID)
	req := httptest.NewRequest(http.MethodPost, url, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

// A network's exclusion must lie inside the network's range (#1314).
func TestNetworkHandler_CreateNetworkExclusion_Scope(t *testing.T) {
	tests := []struct {
		name     string
		network  string
		excluded string
		created  string // the stored range on 201; "" expects 400
	}{
		{name: "range inside the network", network: "127.0.5.0/28", excluded: "127.0.5.8/29",
			created: "127.0.5.8/29"},
		{name: "single host inside the network", network: "127.0.5.0/28", excluded: "127.0.5.3/32",
			created: "127.0.5.3/32"},
		{name: "the whole network", network: "127.0.5.0/28", excluded: "127.0.5.0/28",
			created: "127.0.5.0/28"},
		{name: "IPv4-mapped range inside an IPv4 network", network: "10.0.0.0/16",
			excluded: "::ffff:10.0.1.0/120", created: "10.0.1.0/24"},
		{name: "IPv6 range inside an IPv6 network", network: "2001:db8::/48", excluded: "2001:db8:0:1::/64",
			created: "2001:db8:0:1::/64"},
		{name: "range that contains the network", network: "127.0.5.0/28", excluded: "10.0.0.0/8"},
		{name: "wider range around the network", network: "127.0.5.0/28", excluded: "127.0.5.0/24"},
		{name: "range beside the network", network: "127.0.5.0/28", excluded: "127.0.5.16/28"},
		{name: "host outside the network", network: "127.0.5.0/28", excluded: "127.0.6.1/32"},
		{name: "IPv6 range on an IPv4 network", network: "10.0.0.0/16", excluded: "2001:db8::/64"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, svc, ctrl := newNetworkHandlerWithMock(t)
			defer ctrl.Finish()

			networkID := uuid.New()
			svc.EXPECT().
				GetNetworkByID(gomock.Any(), networkID).
				Return(&services.NetworkWithExclusions{Network: makeNetwork(networkID, "lab", tt.network)}, nil)
			if tt.created != "" {
				svc.EXPECT().
					AddExclusion(gomock.Any(), &networkID, tt.created, "").
					Return(makeNetworkExclusion(uuid.New(), &networkID, tt.created), nil)
			}

			w := postNetworkExclusion(h, networkID, fmt.Sprintf(`{"excluded_cidr":%q}`, tt.excluded))

			if tt.created != "" {
				assert.Equal(t, http.StatusCreated, w.Code, w.Body.String())
				return
			}
			require.Equal(t, http.StatusBadRequest, w.Code)
			var raw map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
			assert.Contains(t, raw["message"], `is not inside network "lab" (`+tt.network+`)`)
		})
	}
}

func TestNetworkHandler_CreateNetworkExclusion_ReportedMessage(t *testing.T) {
	h, svc, ctrl := newNetworkHandlerWithMock(t)
	defer ctrl.Finish()

	networkID := uuid.New()
	svc.EXPECT().
		GetNetworkByID(gomock.Any(), networkID).
		Return(&services.NetworkWithExclusions{Network: makeNetwork(networkID, "lab", "127.0.5.0/28")}, nil)

	w := postNetworkExclusion(h, networkID, `{"excluded_cidr":"10.0.0.0/8"}`)

	require.Equal(t, http.StatusBadRequest, w.Code)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
	assert.Equal(t,
		`excluded_cidr 10.0.0.0/8 is not inside network "lab" (127.0.5.0/28); use a global exclusion for other ranges`,
		raw["message"])
}

func TestNetworkHandler_CreateNetworkExclusion_NetworkErrors(t *testing.T) {
	t.Run("returns 404 when the network does not exist", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		networkID := uuid.New()
		svc.EXPECT().
			GetNetworkByID(gomock.Any(), networkID).
			Return(nil, errors.NewDatabaseError(errors.CodeNotFound, "network not found"))

		w := postNetworkExclusion(h, networkID, `{"excluded_cidr":"10.0.0.1/32"}`)
		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("returns 500 when the network lookup fails", func(t *testing.T) {
		h, svc, ctrl := newNetworkHandlerWithMock(t)
		defer ctrl.Finish()

		networkID := uuid.New()
		svc.EXPECT().
			GetNetworkByID(gomock.Any(), networkID).
			Return(nil, errors.NewDatabaseError(errors.CodeDatabaseQuery, "db error"))

		w := postNetworkExclusion(h, networkID, `{"excluded_cidr":"10.0.0.1/32"}`)
		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}
