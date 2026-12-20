package api

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/api/handlers"
	"github.com/anstrom/scanorama/internal/api/handlers/mocks"
)

func TestListAddressReviewsRoute(t *testing.T) {
	const path = "/devices/reviews/address-prefixes"
	router := mux.NewRouter()
	svc := mocks.NewMockDeviceServicer(gomock.NewController(t))
	(&Server{}).setupDeviceRoutes(router, handlers.NewDeviceHandler(svc, slog.Default(), nil))
	svc.EXPECT().ListAddressReviews(gomock.Any(), 0, 5).Return(nil, 0, nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path+"?page_size=5", http.NoBody))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"data":[]`)
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(method, path, http.NoBody))
		assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
	}
}
