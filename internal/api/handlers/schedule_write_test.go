package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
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

func TestCreateSmartScanSchedule_ServiceErrors(t *testing.T) {
	tests := []struct {
		name       string
		serviceErr error
		wantStatus int
	}{
		{"validation error", errors.NewScanError(errors.CodeValidation, "bad cron"), http.StatusBadRequest},
		{"name taken", conflictErr("schedule", "name already in use"), http.StatusConflict},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, store, ctrl := newScheduleHandlerWithMock(t)
			defer ctrl.Finish()
			store.EXPECT().CreateSchedule(gomock.Any(), gomock.Any()).Return(nil, tt.serviceErr)

			body := `{"name":"smart","cron_expr":"0 * * * *"}`
			req := httptest.NewRequest(http.MethodPost, "/api/v1/schedules/smart-scan", bytes.NewBufferString(body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			h.CreateSmartScanSchedule(w, req)

			assert.Equal(t, tt.wantStatus, w.Code)
		})
	}
}

func TestScheduleToResponse_NextRun(t *testing.T) {
	future := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	zero := time.Time{}
	tests := []struct {
		name    string
		enabled bool
		nextRun *time.Time
		want    any
	}{
		{"enabled with a next run", true, &future, future.Format(time.RFC3339)},
		{"disabled keeps no next run", false, &future, nil},
		{"zero time is dropped", true, &zero, nil},
		{"no stored next run", true, nil, nil},
	}
	h := createTestScheduleHandler(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := h.scheduleToResponse(&db.Schedule{
				ID: uuid.New(), Name: "s", CronExpression: "0 * * * *",
				Enabled: tt.enabled, NextRun: tt.nextRun,
				CreatedAt: future, UpdatedAt: future,
			})
			raw, err := json.Marshal(resp)
			require.NoError(t, err)
			var m map[string]any
			require.NoError(t, json.Unmarshal(raw, &m))
			assert.Equal(t, tt.want, m["next_run"])
			assert.NotContains(t, string(raw), "0001-01-01")
		})
	}
}
