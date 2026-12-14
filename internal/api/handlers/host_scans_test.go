package handlers

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

// ── HostHandler: GetHostScans host pre-flight ─────────────────────────────────

func TestHostHandler_GetHostScans_Preflight(t *testing.T) {
	t.Run("returns 500 when host lookup fails with unexpected error", func(t *testing.T) {
		h, store, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		hostID := uuid.New()
		store.EXPECT().
			GetHost(gomock.Any(), hostID).
			Return(nil, fmt.Errorf("disk full"))

		router, _ := routerWithID(http.MethodGet, "/api/v1/hosts/{id}/scans", h.GetHostScans)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/hosts/%s/scans", hostID), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}
