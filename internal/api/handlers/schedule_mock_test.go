package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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
	"github.com/anstrom/scanorama/internal/scheduler"
)

// ── ScheduleHandler ───────────────────────────────────────────────────────────

func TestScheduleHandler_ListSchedules_Mock(t *testing.T) {
	t.Run("returns schedules from store", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		schedule := makeSchedule(id, "Nightly Scan")

		store.EXPECT().
			ListSchedules(gomock.Any(), gomock.Any(), 0, 50).
			Return([]*db.Schedule{schedule}, int64(1), nil)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/schedules", nil)
		w := httptest.NewRecorder()
		h.ListSchedules(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		data, ok := resp["data"].([]interface{})
		require.True(t, ok)
		assert.Len(t, data, 1)
	})

	t.Run("filters by a valid type", func(t *testing.T) {
		types := []string{db.ScheduledJobTypeScan, db.ScheduledJobTypeDiscovery, db.ScheduledJobTypeSmartScan}
		for _, typ := range types {
			h, store, ctrl := newScheduleHandlerWithMock(t)
			store.EXPECT().
				ListSchedules(gomock.Any(), db.ScheduleFilters{JobType: typ}, 0, 50).
				Return([]*db.Schedule{}, int64(0), nil)

			req := httptest.NewRequest(http.MethodGet, "/api/v1/schedules?type="+typ, nil)
			w := httptest.NewRecorder()
			h.ListSchedules(w, req)

			assert.Equal(t, http.StatusOK, w.Code, typ)
			var resp map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
			assert.Equal(t, []any{}, resp["data"], typ)
			ctrl.Finish()
		}
	})

	t.Run("returns 500 on store error", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		store.EXPECT().
			ListSchedules(gomock.Any(), gomock.Any(), 0, 50).
			Return(nil, int64(0), fmt.Errorf("db error"))

		req := httptest.NewRequest(http.MethodGet, "/api/v1/schedules", nil)
		w := httptest.NewRecorder()
		h.ListSchedules(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

func TestScheduleHandler_GetSchedule_Mock(t *testing.T) {
	t.Run("returns schedule by ID", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		schedule := makeSchedule(id, "Daily")
		store.EXPECT().GetSchedule(gomock.Any(), id).Return(schedule, nil)

		router, _ := routerWithID(http.MethodGet, "/api/v1/schedules/{id}", h.GetSchedule)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/schedules/%s", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, id.String(), resp["id"])
	})

	t.Run("returns 404 when not found", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		store.EXPECT().
			GetSchedule(gomock.Any(), id).
			Return(nil, notFoundErr("schedule", id.String()))

		router, _ := routerWithID(http.MethodGet, "/api/v1/schedules/{id}", h.GetSchedule)
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/schedules/%s", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("returns 400 for invalid UUID", func(t *testing.T) {
		h, _, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		router, _ := routerWithID(http.MethodGet, "/api/v1/schedules/{id}", h.GetSchedule)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/schedules/bad-id", nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})
}

func TestScheduleHandler_CreateSchedule_Mock(t *testing.T) {
	t.Run("creates schedule and returns 201", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		schedule := makeSchedule(id, "Weekly")

		store.EXPECT().
			ValidateReferences(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
			Return(nil)
		store.EXPECT().
			CreateSchedule(gomock.Any(), gomock.Any()).
			Return(schedule, nil)

		body := `{"name":"Weekly","cron_expr":"0 0 * * 0","type":"scan",` +
			`"network_id":"550e8400-e29b-41d4-a716-446655440000"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/schedules", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateSchedule(w, req)

		assert.Equal(t, http.StatusCreated, w.Code)
	})

	t.Run("stores the settings the scheduler reads and returns them", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		var stored db.CreateScheduleInput
		store.EXPECT().
			ValidateReferences(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
			Return(nil)
		store.EXPECT().
			CreateSchedule(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, in db.CreateScheduleInput) (*db.Schedule, error) {
				stored = in
				// Round-trip through JSON, as the JSONB column does.
				raw, err := json.Marshal(in.JobConfig)
				require.NoError(t, err)
				var cfg map[string]interface{}
				require.NoError(t, json.Unmarshal(raw, &cfg))
				return &db.Schedule{
					ID: uuid.New(), Name: in.Name, JobType: in.JobType,
					CronExpression: in.CronExpression, JobConfig: cfg, Enabled: in.Enabled,
				}, nil
			})

		body := `{"name":"Nightly","cron_expr":"0 2 * * *","type":"scan","enabled":true,` +
			`"network_id":"550e8400-e29b-41d4-a716-446655440000",` +
			`"live_hosts_only":true,"profile_id":"linux-server","os_family":["linux"],"max_age_hours":48,` +
			`"discover_first":true}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/schedules", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateSchedule(w, req)

		require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
		assert.Equal(t, true, stored.JobConfig["live_hosts_only"])
		assert.Equal(t, "linux-server", stored.JobConfig["profile_id"])
		assert.Equal(t, []string{"linux"}, stored.JobConfig["os_family"])
		assert.Equal(t, 48, stored.JobConfig["max_age_hours"])
		assert.Equal(t, true, stored.JobConfig["discover_first"])
		assert.NotContains(t, stored.JobConfig, "method", "discovery settings are not written for a scan")

		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		assert.Equal(t, true, raw["live_hosts_only"])
		assert.Equal(t, "linux-server", raw["profile_id"])
		assert.Equal(t, []any{"linux"}, raw["os_family"])
		assert.Equal(t, float64(48), raw["max_age_hours"])
		assert.Equal(t, true, raw["discover_first"])
	})

	t.Run("returns 409 for a name that is taken", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()
		store.EXPECT().
			ValidateReferences(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
			Return(nil)
		store.EXPECT().
			CreateSchedule(gomock.Any(), gomock.Any()).
			Return(nil, conflictErr("schedule", "name already in use"))

		body := `{"name":"Nightly","cron_expr":"0 2 * * *","type":"scan",` +
			`"network_id":"550e8400-e29b-41d4-a716-446655440000"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/schedules", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateSchedule(w, req)

		require.Equal(t, http.StatusConflict, w.Code)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		assert.Equal(t, `a schedule named "Nightly" already exists`, raw["message"])
	})

	t.Run("returns 400 for a negative max_age_hours", func(t *testing.T) {
		h, _, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		body := `{"name":"Nightly","cron_expr":"0 2 * * *","type":"scan",` +
			`"network_id":"550e8400-e29b-41d4-a716-446655440000","max_age_hours":-1}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/schedules", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateSchedule(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 400 for an unknown discovery method", func(t *testing.T) {
		h, _, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		body := `{"name":"Sweep","cron_expr":"0 2 * * *","type":"discovery",` +
			`"network_id":"550e8400-e29b-41d4-a716-446655440000","method":"smoke-signals"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/schedules", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateSchedule(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 400 for missing name", func(t *testing.T) {
		h, _, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		body := `{"cron_expr":"0 0 * * 0","type":"scan","network_id":"550e8400-e29b-41d4-a716-446655440000"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/schedules", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateSchedule(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 400 for invalid cron expression", func(t *testing.T) {
		h, _, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		body := `{"name":"Bad Cron","cron_expr":"not a cron","type":"scan",` +
			`"network_id":"550e8400-e29b-41d4-a716-446655440000"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/schedules", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.CreateSchedule(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})
}

func TestScheduleHandler_DeleteSchedule_Mock(t *testing.T) {
	t.Run("deletes schedule and returns 204", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		store.EXPECT().DeleteSchedule(gomock.Any(), id).Return(nil)

		router, _ := routerWithID(http.MethodDelete, "/api/v1/schedules/{id}", h.DeleteSchedule)
		req := httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/v1/schedules/%s", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNoContent, w.Code)
	})

	t.Run("returns 404 when not found", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		store.EXPECT().
			DeleteSchedule(gomock.Any(), id).
			Return(notFoundErr("schedule", id.String()))

		router, _ := routerWithID(http.MethodDelete, "/api/v1/schedules/{id}", h.DeleteSchedule)
		req := httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/v1/schedules/%s", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})
}

func TestScheduleHandler_EnableDisableSchedule_Mock(t *testing.T) {
	t.Run("enable returns 200 with updated schedule", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		active := makeSchedule(id, "Sched")

		store.EXPECT().EnableSchedule(gomock.Any(), id).Return(nil)
		store.EXPECT().GetSchedule(gomock.Any(), id).Return(active, nil)

		router, _ := routerWithID(http.MethodPost, "/api/v1/schedules/{id}/enable", h.EnableSchedule)
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/schedules/%s/enable", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		assert.Equal(t, id.String(), raw["schedule_id"])
		assert.Equal(t, "enabled", raw["status"])
		assert.Equal(t, "Schedule has been enabled", raw["message"])
		assert.Contains(t, raw, "timestamp")
		assert.Contains(t, raw, "request_id")
		assert.Contains(t, raw, "schedule", "enabling returns the updated schedule")
	})

	t.Run("disable returns 200 with updated schedule", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		// ExecuteStop only calls the stop func — no subsequent GetSchedule.
		store.EXPECT().DisableSchedule(gomock.Any(), id).Return(nil)

		router, _ := routerWithID(http.MethodPost, "/api/v1/schedules/{id}/disable", h.DisableSchedule)
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/schedules/%s/disable", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		assert.Equal(t, id.String(), raw["schedule_id"])
		assert.Equal(t, "disabled", raw["status"])
		assert.Contains(t, raw, "timestamp")
		assert.Contains(t, raw, "request_id")
		assert.NotContains(t, raw, "schedule", "disabling does not return the schedule")
	})

	t.Run("enable returns 404 when not found", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		store.EXPECT().
			EnableSchedule(gomock.Any(), id).
			Return(notFoundErr("schedule", id.String()))

		router, _ := routerWithID(http.MethodPost, "/api/v1/schedules/{id}/enable", h.EnableSchedule)
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/schedules/%s/enable", id), nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})
}

// ── ScheduleHandler (UpdateSchedule + GetScheduleNextRun) ────────────────────

func TestScheduleHandler_UpdateSchedule_Mock(t *testing.T) {
	const validBody = `{"name":"Updated Schedule","cron_expr":"0 0 * * 0","type":"scan",` +
		`"network_id":"550e8400-e29b-41d4-a716-446655440000"}`

	t.Run("updates schedule and returns 200", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		schedule := makeSchedule(id, "Updated Schedule")

		store.EXPECT().
			GetSchedule(gomock.Any(), id).
			Return(makeSchedule(id, "Stored"), nil)
		store.EXPECT().
			ValidateReferences(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
			Return(nil)
		store.EXPECT().
			UpdateSchedule(gomock.Any(), id, gomock.Any()).
			Return(schedule, nil)

		router, _ := routerWithID(http.MethodPut, "/api/v1/schedules/{id}", h.UpdateSchedule)
		req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/v1/schedules/%s", id),
			bytes.NewBufferString(validBody))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, id.String(), resp["id"])
	})

	t.Run("returns 400 for invalid body", func(t *testing.T) {
		h, _, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		router, _ := routerWithID(http.MethodPut, "/api/v1/schedules/{id}", h.UpdateSchedule)
		req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/v1/schedules/%s", id),
			bytes.NewBufferString("{bad json}"))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 404 when not found", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		store.EXPECT().
			GetSchedule(gomock.Any(), id).
			Return(makeSchedule(id, "Stored"), nil)
		store.EXPECT().
			ValidateReferences(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
			Return(nil)
		store.EXPECT().
			UpdateSchedule(gomock.Any(), id, gomock.Any()).
			Return(nil, notFoundErr("schedule", id.String()))

		router, _ := routerWithID(http.MethodPut, "/api/v1/schedules/{id}", h.UpdateSchedule)
		req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/v1/schedules/%s", id),
			bytes.NewBufferString(validBody))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("returns 500 on service error", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		store.EXPECT().
			GetSchedule(gomock.Any(), id).
			Return(makeSchedule(id, "Stored"), nil)
		store.EXPECT().
			ValidateReferences(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
			Return(nil)
		store.EXPECT().
			UpdateSchedule(gomock.Any(), id, gomock.Any()).
			Return(nil, fmt.Errorf("unexpected db error"))

		router, _ := routerWithID(http.MethodPut, "/api/v1/schedules/{id}", h.UpdateSchedule)
		req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/v1/schedules/%s", id),
			bytes.NewBufferString(validBody))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

func TestScheduleHandler_GetScheduleNextRun_Mock(t *testing.T) {
	// Convenience: builds a router for the next-run sub-resource.
	newRouter := func(h *ScheduleHandler) *mux.Router {
		r := mux.NewRouter()
		r.HandleFunc("/api/v1/schedules/{id}/next-run", h.GetScheduleNextRun).Methods(http.MethodGet)
		return r
	}

	t.Run("returns 200 with next_run field", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		nextRun := time.Now().Add(time.Hour).UTC().Truncate(time.Second)

		store.EXPECT().
			NextRun(gomock.Any(), id).
			Return(&nextRun, nil)

		req := httptest.NewRequest(http.MethodGet,
			fmt.Sprintf("/api/v1/schedules/%s/next-run", id), nil)
		w := httptest.NewRecorder()
		newRouter(h).ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, nextRun.Format(time.RFC3339), resp["next_run"])
		assert.Equal(t, id.String(), resp["schedule_id"])
	})

	t.Run("returns null next_run when the schedule has none", func(t *testing.T) {
		// The service returns nil for a disabled schedule and for a cron
		// expression that never fires; the zero time must never be sent.
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		store.EXPECT().
			NextRun(gomock.Any(), id).
			Return(nil, nil)

		req := httptest.NewRequest(http.MethodGet,
			fmt.Sprintf("/api/v1/schedules/%s/next-run", id), nil)
		w := httptest.NewRecorder()
		newRouter(h).ServeHTTP(w, req)

		require.Equal(t, http.StatusOK, w.Code)
		var resp map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		require.Contains(t, resp, "next_run")
		assert.Nil(t, resp["next_run"])
		assert.NotContains(t, w.Body.String(), "0001-01-01")
	})

	t.Run("returns 404 when not found", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		store.EXPECT().
			NextRun(gomock.Any(), id).
			Return(nil, notFoundErr("schedule", id.String()))

		req := httptest.NewRequest(http.MethodGet,
			fmt.Sprintf("/api/v1/schedules/%s/next-run", id), nil)
		w := httptest.NewRecorder()
		newRouter(h).ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("returns 400 for invalid UUID", func(t *testing.T) {
		h, _, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		req := httptest.NewRequest(http.MethodGet,
			"/api/v1/schedules/not-a-uuid/next-run", nil)
		w := httptest.NewRecorder()
		newRouter(h).ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("returns 500 on service error", func(t *testing.T) {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		id := uuid.New()
		store.EXPECT().
			NextRun(gomock.Any(), id).
			Return(nil, fmt.Errorf("unexpected error"))

		req := httptest.NewRequest(http.MethodGet,
			fmt.Sprintf("/api/v1/schedules/%s/next-run", id), nil)
		w := httptest.NewRecorder()
		newRouter(h).ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

func TestBuildScheduleJobConfig_IsWhatTheSchedulerReads(t *testing.T) {
	networkID := uuid.New()
	roundTrip := func(t *testing.T, req *ScheduleRequest, into any) {
		t.Helper()
		raw, err := json.Marshal(buildScheduleJobConfig(req))
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, into))
	}

	t.Run("discovery", func(t *testing.T) {
		var cfg scheduler.DiscoveryJobConfig
		roundTrip(t, &ScheduleRequest{
			Type: scheduleDiscoveryKey, NetworkID: networkID, Method: "arp", DetectOS: true,
		}, &cfg)
		assert.Equal(t, scheduler.DiscoveryJobConfig{NetworkID: networkID.String(), Method: "arp", DetectOS: true}, cfg)
	})

	t.Run("scan", func(t *testing.T) {
		var cfg scheduler.ScanJobConfig
		roundTrip(t, &ScheduleRequest{
			Type: scheduleTypeKey, NetworkID: networkID, LiveHostsOnly: true,
			ProfileID: "linux-server", OSFamily: []string{"linux"}, MaxAgeHours: 48,
			DiscoverFirst: true,
		}, &cfg)
		assert.Equal(t, scheduler.ScanJobConfig{
			NetworkID: networkID.String(), LiveHostsOnly: true,
			ProfileID: "linux-server", OSFamily: []string{"linux"}, MaxAge: 48,
			DiscoverFirst: true,
		}, cfg)
	})

	// A row written by the old CLI: targeting settings come back where they
	// exist, and a differently typed value is skipped rather than panicking.
	t.Run("legacy config is read without panicking", func(t *testing.T) {
		resp := ScheduleResponse{}
		applyJobConfigToScheduleResponse(map[string]interface{}{
			"network": "10.0.0.0/8", "method": "tcp", "detect_os": true, "os_family": "linux",
		}, &resp)
		assert.Equal(t, "tcp", resp.Method)
		assert.True(t, resp.DetectOS)
		assert.Empty(t, resp.OSFamily)
		assert.Empty(t, resp.NetworkID)
	})
}

// discovery_jobs.network is a CIDR column, which rejects host bits.
