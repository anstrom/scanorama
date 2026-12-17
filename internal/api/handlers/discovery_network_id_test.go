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
	"github.com/anstrom/scanorama/internal/errors"
)

// postDiscoveryWithNetwork creates a discovery job for 10.0.0.0/24 linked to
// networkID and returns the response.
func postDiscoveryWithNetwork(t *testing.T, h *DiscoveryHandler, networkID uuid.UUID) *httptest.ResponseRecorder {
	t.Helper()
	body := fmt.Sprintf(`{"method":"tcp","networks":["10.0.0.0/24"],"network_id":%q}`, networkID)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/discovery", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.CreateDiscoveryJob(w, req)
	return w
}

// A client-supplied network_id is checked by the store (#1377 review): the
// handler maps its answers onto 201, 404, 400 and 500.
func TestDiscoveryHandler_CreateDiscoveryJob_NetworkID(t *testing.T) {
	networkID := uuid.New()

	t.Run("links the job to the network", func(t *testing.T) {
		h, store, ctrl := newDiscoveryHandlerWithMock(t)
		defer ctrl.Finish()
		store.EXPECT().CreateDiscoveryJob(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, in db.CreateDiscoveryJobInput) (*db.DiscoveryJob, error) {
				require.NotNil(t, in.NetworkID)
				assert.Equal(t, networkID, *in.NetworkID)
				return makeDiscoveryJob(uuid.New(), in.Method, "pending"), nil
			})

		w := postDiscoveryWithNetwork(t, h, networkID)
		assert.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	})

	t.Run("404 when the network does not exist", func(t *testing.T) {
		h, store, ctrl := newDiscoveryHandlerWithMock(t)
		defer ctrl.Finish()
		store.EXPECT().CreateDiscoveryJob(gomock.Any(), gomock.Any()).
			Return(nil, errors.ErrNotFoundWithID("network", networkID.String()))

		w := postDiscoveryWithNetwork(t, h, networkID)
		require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		assert.Contains(t, raw["message"], "network")
	})

	t.Run("400 when the network has another CIDR", func(t *testing.T) {
		h, store, ctrl := newDiscoveryHandlerWithMock(t)
		defer ctrl.Finish()
		store.EXPECT().CreateDiscoveryJob(gomock.Any(), gomock.Any()).
			Return(nil, errors.NewScanError(errors.CodeValidation,
				"network_id is network 10.9.0.0/24, not 10.0.0.0/24"))

		w := postDiscoveryWithNetwork(t, h, networkID)
		assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	})

	t.Run("500 on a database failure", func(t *testing.T) {
		h, store, ctrl := newDiscoveryHandlerWithMock(t)
		defer ctrl.Finish()
		store.EXPECT().CreateDiscoveryJob(gomock.Any(), gomock.Any()).
			Return(nil, fmt.Errorf("connection reset"))

		w := postDiscoveryWithNetwork(t, h, networkID)
		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}
