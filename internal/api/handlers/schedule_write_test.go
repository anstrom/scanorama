package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const unknownNetworkID = "00000000-0000-0000-0000-000000000001"

// scheduleWriteCase sends one schedule write: POST /schedules or
// PUT /schedules/{id}.
type scheduleWriteCase struct {
	name   string
	method string
	path   string
}

func scheduleWriteCases(h *ScheduleHandler) ([]scheduleWriteCase, *mux.Router) {
	r := mux.NewRouter()
	r.HandleFunc("/api/v1/schedules", h.CreateSchedule).Methods(http.MethodPost)
	r.HandleFunc("/api/v1/schedules/{id}", h.UpdateSchedule).Methods(http.MethodPut)
	return []scheduleWriteCase{
		{name: "create", method: http.MethodPost, path: "/api/v1/schedules"},
		{name: "update", method: http.MethodPut, path: "/api/v1/schedules/" + uuid.NewString()},
	}, r
}

func sendScheduleWrite(r *mux.Router, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func decodeErrorMessage(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var raw map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
	msg, _ := raw["message"].(string)
	return msg
}

func TestScheduleWrite_RejectsCronThatNeverFires(t *testing.T) {
	h, _, ctrl := newScheduleHandlerWithMock(t)
	defer ctrl.Finish()
	cases, router := scheduleWriteCases(h)

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// February 30: valid syntax, no fire time. Rejected before the
			// service is called, so the mock expects nothing.
			body := `{"name":"n","cron_expr":"0 0 30 2 *","type":"scan","network_id":"` + unknownNetworkID + `"}`
			w := sendScheduleWrite(router, c.method, c.path, body)

			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, decodeErrorMessage(t, w), "never fires")
		})
	}
}

func TestCreateSmartScanSchedule_RejectsCronThatNeverFires(t *testing.T) {
	h, _, ctrl := newScheduleHandlerWithMock(t)
	defer ctrl.Finish()

	body := `{"name":"smart","cron_expr":"0 0 30 2 *"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/schedules/smart-scan", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.CreateSmartScanSchedule(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, decodeErrorMessage(t, w), "never fires")
}
