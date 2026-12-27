package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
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

func updateSmartScanRequest(h *ScheduleHandler, id, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPut, "/api/v1/schedules/"+id+"/smart-scan", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req = mux.SetURLVars(req, map[string]string{"id": id})
	w := httptest.NewRecorder()
	h.UpdateSmartScanSchedule(w, req)
	return w
}

const smartScanBody = `{"name":"Nightly smart","cron_expr":"0 3 * * *","enabled":true,` +
	`"score_threshold":70,"max_staleness_hours":48,"network_cidr":"10.0.0.0/23","limit":25}`

func TestScheduleHandler_UpdateSmartScanSchedule(t *testing.T) {
	id := uuid.New()
	smart := &db.Schedule{ID: id, Name: "old", JobType: db.ScheduledJobTypeSmartScan, CronExpression: "0 4 * * *"}

	t.Run("200 updates name, cron, enabled and settings", func(t *testing.T) {
		h, svc, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()
		svc.EXPECT().GetSchedule(gomock.Any(), id).Return(smart, nil)
		svc.EXPECT().UpdateSchedule(gomock.Any(), id, gomock.Any()).
			DoAndReturn(func(_ context.Context, _ uuid.UUID, in db.UpdateScheduleInput) (*db.Schedule, error) {
				require.NotNil(t, in.Name)
				require.NotNil(t, in.CronExpression)
				require.NotNil(t, in.Enabled)
				assert.Nil(t, in.JobType, "the type stays smart_scan")
				raw, err := json.Marshal(in.JobConfig)
				require.NoError(t, err)
				var cfg map[string]any
				require.NoError(t, json.Unmarshal(raw, &cfg))
				return &db.Schedule{
					ID: id, Name: *in.Name, JobType: db.ScheduledJobTypeSmartScan,
					CronExpression: *in.CronExpression, Enabled: *in.Enabled, JobConfig: cfg,
					CreatedAt: time.Now(), UpdatedAt: time.Now(),
				}, nil
			})

		w := updateSmartScanRequest(h, id.String(), smartScanBody)

		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		assert.Equal(t, "Nightly smart", raw["name"])
		assert.Equal(t, "smart_scan", raw["type"])
		assert.Equal(t, float64(70), raw["score_threshold"])
		assert.Equal(t, float64(48), raw["max_staleness_hours"])
		assert.Equal(t, "10.0.0.0/23", raw["network_cidr"])
		assert.Equal(t, float64(25), raw["limit"])
	})

	t.Run("400 for a malformed id", func(t *testing.T) {
		h, _, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()
		assert.Equal(t, http.StatusBadRequest, updateSmartScanRequest(h, "nope", smartScanBody).Code)
	})

	t.Run("400 for invalid settings", func(t *testing.T) {
		h, _, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()
		w := updateSmartScanRequest(h, id.String(),
			`{"name":"x","cron_expr":"0 3 * * *","score_threshold":101}`)
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("404 for an unknown schedule", func(t *testing.T) {
		h, svc, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()
		svc.EXPECT().GetSchedule(gomock.Any(), id).
			Return(nil, errors.NewScanError(errors.CodeNotFound, "gone"))
		assert.Equal(t, http.StatusNotFound, updateSmartScanRequest(h, id.String(), smartScanBody).Code)
	})

	t.Run("409 for a schedule of another type", func(t *testing.T) {
		h, svc, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()
		svc.EXPECT().GetSchedule(gomock.Any(), id).
			Return(&db.Schedule{ID: id, JobType: db.ScheduledJobTypeScan}, nil)

		w := updateSmartScanRequest(h, id.String(), smartScanBody)

		assert.Equal(t, http.StatusConflict, w.Code)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		assert.Equal(t, "schedule is not a smart scan schedule", raw["message"])
	})

	t.Run("409 for a taken name", func(t *testing.T) {
		h, svc, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()
		svc.EXPECT().GetSchedule(gomock.Any(), id).Return(smart, nil)
		svc.EXPECT().UpdateSchedule(gomock.Any(), id, gomock.Any()).
			Return(nil, errors.NewScanError(errors.CodeConflict, "duplicate"))
		assert.Equal(t, http.StatusConflict, updateSmartScanRequest(h, id.String(), smartScanBody).Code)
	})

	t.Run("500 when the update fails", func(t *testing.T) {
		h, svc, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()
		svc.EXPECT().GetSchedule(gomock.Any(), id).Return(smart, nil)
		svc.EXPECT().UpdateSchedule(gomock.Any(), id, gomock.Any()).Return(nil, stderrors.New("db down"))
		assert.Equal(t, http.StatusInternalServerError, updateSmartScanRequest(h, id.String(), smartScanBody).Code)
	})
}

// A smart scan schedule's settings come back on every read, so the form can
// show and edit them.
func TestScheduleToResponse_SmartScanSettings(t *testing.T) {
	h := createTestScheduleHandler(t)
	resp := h.scheduleToResponse(&db.Schedule{
		ID: uuid.New(), Name: "s", JobType: db.ScheduledJobTypeSmartScan, CronExpression: "0 4 * * *",
		JobConfig: map[string]interface{}{
			"score_threshold": float64(80), "max_staleness_hours": float64(12),
			"network_cidr": "192.168.0.0/24", "limit": float64(5),
		},
	})
	raw, err := json.Marshal(resp)
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(raw, &m))
	assert.Equal(t, float64(80), m["score_threshold"])
	assert.Equal(t, float64(12), m["max_staleness_hours"])
	assert.Equal(t, "192.168.0.0/24", m["network_cidr"])
	assert.Equal(t, float64(5), m["limit"])
}

// The generic update cannot rewrite a smart scan schedule into a scan or
// discovery schedule; it has its own endpoint.
func TestScheduleHandler_UpdateSchedule_RefusesSmartScan(t *testing.T) {
	id := uuid.New()
	h, svc, ctrl := newScheduleHandlerWithMock(t)
	defer ctrl.Finish()
	svc.EXPECT().GetSchedule(gomock.Any(), id).
		Return(&db.Schedule{ID: id, JobType: db.ScheduledJobTypeSmartScan, CronExpression: "0 4 * * *"}, nil)

	body := `{"name":"x","cron_expr":"0 3 * * *","type":"scan","network_id":"` + uuid.New().String() + `"}`
	req := httptest.NewRequest(http.MethodPut, "/api/v1/schedules/"+id.String(), bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req = mux.SetURLVars(req, map[string]string{"id": id.String()})
	w := httptest.NewRecorder()
	h.UpdateSchedule(w, req)

	assert.Equal(t, http.StatusConflict, w.Code)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
	assert.Equal(t, "a smart scan schedule is updated with PUT /schedules/{id}/smart-scan", raw["message"])
}

func TestSmartScanScheduleRejectsIPv6(t *testing.T) {
	h, _, ctrl := newScheduleHandlerWithMock(t)
	defer ctrl.Finish()
	r := mux.NewRouter()
	r.HandleFunc("/schedules/smart-scan", h.CreateSmartScanSchedule).Methods(http.MethodPost)
	r.HandleFunc("/schedules/{id}/smart-scan", h.UpdateSmartScanSchedule).Methods(http.MethodPut)
	for method, path := range map[string]string{
		http.MethodPost: "/schedules/smart-scan", http.MethodPut: "/schedules/" + uuid.NewString() + "/smart-scan",
	} {
		body := `{"name":"test","cron_expr":"0 3 * * *","network_cidr":"2001:db8::/64"}`
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, path, bytes.NewBufferString(body)))
		require.Equal(t, http.StatusBadRequest, w.Code)
		assert.Equal(t, `IPv6 targets are not supported: "2001:db8::/64"`, decodeErrorBody(t, w))
	}
}
