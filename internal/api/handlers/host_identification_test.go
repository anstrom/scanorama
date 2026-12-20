package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// Host detail exposes the reviewed revision, including zero, only when the store sets it.
func TestHostHandler_GetHost_IdentityRevision(t *testing.T) {
	id := uuid.New()
	zero, later := int64(0), int64(4)
	for _, revision := range []*int64{nil, &zero, &later} {
		h, store, ctrl := newHostHandlerWithMock(t)
		host := makeHost(id, "192.0.2.84")
		host.IdentityRevision = revision
		store.EXPECT().GetHost(gomock.Any(), id).Return(host, nil)
		router, _ := routerWithID(http.MethodGet, "/api/v1/hosts/{id}", h.GetHost)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/hosts/"+id.String(), http.NoBody))
		ctrl.Finish()

		require.Equal(t, http.StatusOK, w.Code)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		if revision == nil {
			assert.NotContains(t, raw, "identity_revision")
		} else {
			assert.Equal(t, float64(*revision), raw["identity_revision"])
		}
	}
}
