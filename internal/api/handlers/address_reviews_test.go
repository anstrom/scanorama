package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/db"
)

func TestListAddressReviews(t *testing.T) {
	const path = "/devices/reviews/address-prefixes"
	router := mux.NewRouter()
	handler, svc, _ := newDeviceHandlerWithMock(t)
	router.HandleFunc(path, handler.ListAddressReviews).Methods(http.MethodGet)
	get := func(query string, status int) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path+query, http.NoBody))
		require.Equal(t, status, w.Code, w.Body.String())
		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		return raw
	}

	first, second, device := uuid.New(), uuid.New(), uuid.New()
	svc.EXPECT().ListAddressReviews(gomock.Any(), 5, 5).Return([]db.AddressReview{
		{IPAddress: "192.0.2.7", Records: []db.AddressReviewRecord{
			{HostID: first, StoredIP: "192.0.2.7/24"},
			{HostID: second, StoredIP: "192.0.2.7/32", DeviceID: &device},
		}},
	}, 6, nil)
	raw := get("?page=2&page_size=5", http.StatusOK)
	assert.Equal(t, map[string]any{"page": 2.0, "page_size": 5.0, "total_items": 6.0, "total_pages": 2.0},
		raw["pagination"])
	assert.Equal(t, []any{map[string]any{"ip_address": "192.0.2.7", "records": []any{
		map[string]any{"host_id": first.String(), "stored_ip": "192.0.2.7/24"},
		map[string]any{"host_id": second.String(), "stored_ip": "192.0.2.7/32", "device_id": device.String()},
	}}}, raw["data"])
	svc.EXPECT().ListAddressReviews(gomock.Any(), 0, 100).Return(nil, 0, nil)
	assert.Equal(t, []any{}, get("?page_size=101", http.StatusOK)["data"])
	get("?page_size=bad", http.StatusBadRequest)
	get("?page=-1", http.StatusBadRequest)
	svc.EXPECT().ListAddressReviews(gomock.Any(), 0, 50).Return(nil, 0, assert.AnError)
	get("", http.StatusInternalServerError)
}
