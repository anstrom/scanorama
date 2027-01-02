package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/api/handlers/mocks"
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
	update bool
}

// expectStoredSchedule makes an update load a stored schedule that names no
// network or profile, so the request's references all count as changed.
func expectStoredSchedule(store *mocks.MockScheduleServicer, c scheduleWriteCase) {
	if c.update {
		store.EXPECT().GetSchedule(gomock.Any(), gomock.Any()).Return(makeSchedule(uuid.New(), "stored"), nil)
	}
}

func scheduleWriteCases(h *ScheduleHandler) ([]scheduleWriteCase, *mux.Router) {
	r := mux.NewRouter()
	r.HandleFunc("/api/v1/schedules", h.CreateSchedule).Methods(http.MethodPost)
	r.HandleFunc("/api/v1/schedules/{id}", h.UpdateSchedule).Methods(http.MethodPut)
	return []scheduleWriteCase{
		{name: "create", method: http.MethodPost, path: "/api/v1/schedules"},
		{name: "update", method: http.MethodPut, path: "/api/v1/schedules/" + uuid.NewString(), update: true},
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

type scheduleReadMock struct {
	nilScheduleServicer
	getFn func(context.Context, uuid.UUID) (*db.Schedule, error)
}

func (m *scheduleReadMock) GetSchedule(ctx context.Context, id uuid.UUID) (*db.Schedule, error) {
	return m.getFn(ctx, id)
}

// unusedScheduleFields are settings that older versions accepted and stored
// without acting on them, with a value each.
var unusedScheduleFields = map[string]any{
	"options":      map[string]any{"unused": "value"},
	"max_run_time": "1h", "retry_delay": "5m", "retry_on_error": true, "max_retries": float64(2),
	"notify_on_fail": true, "notify_emails": []any{"admin@example.com"}, "detect_os": true,
}

// oldJobConfig is a discovery schedule's settings as an older version stored them.
func oldJobConfig() map[string]any {
	config := maps.Clone(unusedScheduleFields)
	config["network_id"], config["method"] = unknownNetworkID, "arp"
	return config
}

func TestScheduleRead_OmitsUnusedSettingsFromOldJobs(t *testing.T) {
	svc := &scheduleReadMock{getFn: func(_ context.Context, id uuid.UUID) (*db.Schedule, error) {
		return &db.Schedule{ID: id, JobType: "discovery", JobConfig: oldJobConfig()}, nil
	}}
	router := mux.NewRouter()
	router.HandleFunc("/schedules/{id}", NewScheduleHandler(svc, createTestLogger(), nil).GetSchedule)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/schedules/"+uuid.NewString(), http.NoBody))
	require.Equal(t, http.StatusOK, w.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Equal(t, unknownNetworkID, raw["network_id"])
	assert.Equal(t, "arp", raw["method"])
	for field := range unusedScheduleFields {
		assert.NotContains(t, raw, field)
	}
}

func TestUpdateSchedule_DropsUnusedSettingsFromOldJobs(t *testing.T) {
	h, store, ctrl := newScheduleHandlerWithMock(t)
	defer ctrl.Finish()
	_, router := scheduleWriteCases(h)
	stored := makeSchedule(uuid.New(), "stored")
	stored.JobConfig = oldJobConfig()
	store.EXPECT().GetSchedule(gomock.Any(), stored.ID).Return(stored, nil)
	store.EXPECT().ValidateReferences(gomock.Any(), gomock.Any(), gomock.Any(), false).Return(nil)
	var saved map[string]any
	store.EXPECT().UpdateSchedule(gomock.Any(), stored.ID, gomock.Any()).DoAndReturn(
		func(_ context.Context, _ uuid.UUID, input db.UpdateScheduleInput) (*db.Schedule, error) {
			saved = input.JobConfig
			return stored, nil
		})

	body := `{"name":"n","cron_expr":"0 3 * * *","type":"discovery","method":"arp","network_id":"` +
		unknownNetworkID + `"}`
	w := sendScheduleWrite(router, http.MethodPut, "/api/v1/schedules/"+stored.ID.String(), body)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "arp", saved["method"])
	for field := range unusedScheduleFields {
		assert.NotContains(t, saved, field)
	}
}

func TestScheduleWrite_RejectsUnusedFields(t *testing.T) {
	// Decoding must stop before the handler looks up a network or writes a job.
	h := NewScheduleHandler(&scheduleReadMock{}, createTestLogger(), nil)
	cases, router := scheduleWriteCases(h)
	fields := append(slices.Sorted(maps.Keys(unusedScheduleFields)), "description")
	for _, field := range fields {
		for _, c := range cases {
			t.Run(c.name+"/"+field, func(t *testing.T) {
				body := fmt.Sprintf(`{"name":"n","cron_expr":"0 2 * * *","type":"discovery","network_id":%q,%q:null}`,
					unknownNetworkID, field)
				w := sendScheduleWrite(router, c.method, c.path, body)
				require.Equal(t, http.StatusBadRequest, w.Code)
				assert.Contains(t, decodeErrorMessage(t, w), `unknown field "`+field+`"`)
			})
		}
	}
}

func TestScheduleWrite_RejectsUnknownReferences(t *testing.T) {
	tests := []struct {
		name        string
		body        string
		wantProfile string
		serviceErr  error
		wantMessage string
		scan        bool
	}{
		{
			name:        "IPv6 scan network",
			scan:        true,
			body:        `{"name":"n","cron_expr":"0 2 * * *","type":"scan","network_id":"` + unknownNetworkID + `"}`,
			serviceErr:  errors.NewScanError(errors.CodeValidation, `IPv6 targets are not supported: "2001:db8::/64"`),
			wantMessage: `IPv6 targets are not supported: "2001:db8::/64"`,
		},
		{
			name: "unknown network",
			body: `{"name":"n","cron_expr":"0 2 * * *","type":"discovery","network_id":"` +
				unknownNetworkID + `"}`,
			serviceErr: errors.NewScanError(errors.CodeValidation,
				"network "+unknownNetworkID+" does not exist"),
			wantMessage: "does not exist",
		},
		{
			name: "unknown profile",
			scan: true,
			body: `{"name":"n","cron_expr":"0 2 * * *","type":"scan","network_id":"` +
				unknownNetworkID + `","profile_id":"no-such-profile"}`,
			wantProfile: "no-such-profile",
			serviceErr:  errors.NewScanError(errors.CodeValidation, `profile "no-such-profile" does not exist`),
			wantMessage: "does not exist",
		},
	}
	for _, tt := range tests {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		cases, router := scheduleWriteCases(h)
		for _, c := range cases {
			t.Run(tt.name+"/"+c.name, func(t *testing.T) {
				expectStoredSchedule(store, c)
				store.EXPECT().
					ValidateReferences(gomock.Any(), uuid.MustParse(unknownNetworkID), tt.wantProfile, tt.scan).
					Return(tt.serviceErr)
				// No CreateSchedule or UpdateSchedule: the request stops here.

				w := sendScheduleWrite(router, c.method, c.path, tt.body)

				assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
				assert.Contains(t, decodeErrorMessage(t, w), tt.wantMessage)
			})
		}
		ctrl.Finish()
	}
}

func TestScheduleWrite_ProfileOnlyCheckedForScanSchedules(t *testing.T) {
	h, store, ctrl := newScheduleHandlerWithMock(t)
	defer ctrl.Finish()
	_, router := scheduleWriteCases(h)

	// A discovery schedule does not store profile_id, so it is not looked up.
	store.EXPECT().
		ValidateReferences(gomock.Any(), uuid.MustParse(unknownNetworkID), "", false).
		Return(nil)
	store.EXPECT().
		CreateSchedule(gomock.Any(), gomock.Any()).
		Return(makeSchedule(uuid.New(), "n"), nil)

	body := `{"name":"n","cron_expr":"0 2 * * *","type":"discovery","network_id":"` +
		unknownNetworkID + `","profile_id":"ignored"}`
	w := sendScheduleWrite(router, http.MethodPost, "/api/v1/schedules", body)

	assert.Equal(t, http.StatusCreated, w.Code, w.Body.String())
}

func TestUpdateSchedule_ChecksOnlyChangedReferences(t *testing.T) {
	stored := makeSchedule(uuid.New(), "stored")
	stored.JobConfig = map[string]interface{}{"network_id": unknownNetworkID, "profile_id": "deleted-profile"}
	tests := []struct {
		name        string
		body        string
		wantNetwork uuid.UUID
		wantProfile string
	}{
		{
			// The edit form sends both back unchanged; a profile deleted since
			// must not block the edit.
			name: "unchanged network and profile",
			body: `{"name":"renamed","cron_expr":"0 3 * * *","type":"scan","network_id":"` + unknownNetworkID +
				`","profile_id":"deleted-profile"}`,
			wantNetwork: uuid.Nil,
		},
		{
			name: "changed profile",
			body: `{"name":"n","cron_expr":"0 3 * * *","type":"scan","network_id":"` + unknownNetworkID +
				`","profile_id":"linux-server"}`,
			wantNetwork: uuid.Nil,
			wantProfile: "linux-server",
		},
		{
			name: "changed network",
			body: `{"name":"n","cron_expr":"0 3 * * *","type":"scan","network_id":"` +
				"550e8400-e29b-41d4-a716-446655440000" + `","profile_id":"deleted-profile"}`,
			wantNetwork: uuid.MustParse("550e8400-e29b-41d4-a716-446655440000"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, store, ctrl := newScheduleHandlerWithMock(t)
			defer ctrl.Finish()
			_, router := scheduleWriteCases(h)

			store.EXPECT().GetSchedule(gomock.Any(), stored.ID).Return(stored, nil)
			store.EXPECT().ValidateReferences(gomock.Any(), tt.wantNetwork, tt.wantProfile, true).Return(nil)
			store.EXPECT().UpdateSchedule(gomock.Any(), stored.ID, gomock.Any()).Return(stored, nil)

			w := sendScheduleWrite(router, http.MethodPut, "/api/v1/schedules/"+stored.ID.String(), tt.body)

			assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
		})
	}
}

func TestUpdateSchedule_MissingScheduleIs404BeforeReferences(t *testing.T) {
	h, store, ctrl := newScheduleHandlerWithMock(t)
	defer ctrl.Finish()
	_, router := scheduleWriteCases(h)

	id := uuid.New()
	store.EXPECT().GetSchedule(gomock.Any(), id).Return(nil, notFoundErr("schedule", id.String()))
	// No ValidateReferences: an unknown schedule is reported first.

	body := `{"name":"n","cron_expr":"0 3 * * *","type":"scan","network_id":"` + unknownNetworkID + `"}`
	w := sendScheduleWrite(router, http.MethodPut, "/api/v1/schedules/"+id.String(), body)

	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestUpdateSchedule_LoadFailsIs500(t *testing.T) {
	h, store, ctrl := newScheduleHandlerWithMock(t)
	defer ctrl.Finish()
	_, router := scheduleWriteCases(h)

	id := uuid.New()
	store.EXPECT().GetSchedule(gomock.Any(), id).Return(nil, fmt.Errorf("connection refused"))

	body := `{"name":"n","cron_expr":"0 3 * * *","type":"scan","network_id":"` + unknownNetworkID + `"}`
	w := sendScheduleWrite(router, http.MethodPut, "/api/v1/schedules/"+id.String(), body)

	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

func TestScheduleWrite_ReferenceLookupFails(t *testing.T) {
	h, store, ctrl := newScheduleHandlerWithMock(t)
	defer ctrl.Finish()
	cases, router := scheduleWriteCases(h)

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			expectStoredSchedule(store, c)
			store.EXPECT().
				ValidateReferences(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				Return(fmt.Errorf("connection refused"))

			body := `{"name":"n","cron_expr":"0 2 * * *","type":"scan","network_id":"` + unknownNetworkID + `"}`
			w := sendScheduleWrite(router, c.method, c.path, body)

			assert.Equal(t, http.StatusInternalServerError, w.Code)
		})
	}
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
	past := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	zero := time.Time{}
	// "0 * * * *" fires at the top of the next hour.
	computed := func(t *testing.T, got any) {
		t.Helper()
		stamp, ok := got.(string)
		require.True(t, ok, "next_run is computed from the cron expression")
		next, err := time.Parse(time.RFC3339, stamp)
		require.NoError(t, err)
		assert.Zero(t, next.Minute())
		assert.True(t, next.After(time.Now()))
		assert.False(t, next.After(time.Now().Add(time.Hour)))
	}
	tests := []struct {
		name    string
		enabled bool
		cron    string
		nextRun *time.Time
		check   func(t *testing.T, got any)
	}{
		{"enabled with a stored next run", true, "0 * * * *", &future,
			func(t *testing.T, got any) { assert.Equal(t, future.Format(time.RFC3339), got) }},
		{"disabled keeps no next run", false, "0 * * * *", &future,
			func(t *testing.T, got any) { assert.Nil(t, got) }},
		{"zero time is computed", true, "0 * * * *", &zero, computed},
		{"no stored next run is computed", true, "0 * * * *", nil, computed},
		{"a stored next run in the past is computed", true, "0 * * * *", &past, computed},
		{"an unparsable cron has none", true, "not cron", nil,
			func(t *testing.T, got any) { assert.Nil(t, got) }},
	}
	h := createTestScheduleHandler(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := h.scheduleToResponse(&db.Schedule{
				ID: uuid.New(), Name: "s", CronExpression: tt.cron,
				Enabled: tt.enabled, NextRun: tt.nextRun,
				CreatedAt: future, UpdatedAt: future,
			})
			raw, err := json.Marshal(resp)
			require.NoError(t, err)
			var m map[string]any
			require.NoError(t, json.Unmarshal(raw, &m))
			tt.check(t, m["next_run"])
			assert.NotContains(t, string(raw), "0001-01-01")
		})
	}
}

// #1380: the list's Network column reads network_name.
func TestScheduleToResponse_NetworkName(t *testing.T) {
	h := createTestScheduleHandler(t)
	resp := h.scheduleToResponse(&db.Schedule{
		ID: uuid.New(), Name: "s", JobType: "scan", CronExpression: "0 * * * *",
		NetworkName: "Office LAN",
		JobConfig:   map[string]interface{}{"network_id": "550e8400-e29b-41d4-a716-446655440000"},
	})
	raw, err := json.Marshal(resp)
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(raw, &m))
	assert.Equal(t, "Office LAN", m["network_name"])
	assert.Equal(t, "550e8400-e29b-41d4-a716-446655440000", m["network_id"])
}

// #1461: a schedule's run counters, last duration and last error are returned.
func TestScheduleHandler_GetSchedule_RunCounts(t *testing.T) {
	h, store, ctrl := newScheduleHandlerWithMock(t)
	defer ctrl.Finish()

	id := uuid.New()
	schedule := makeSchedule(id, "Daily")
	durationMs := 2500
	schedule.RunCount, schedule.SuccessCount, schedule.ErrorCount = 5, 3, 1
	schedule.LastRunDurationMs = &durationMs
	schedule.LastError = "1 of 4 host scans failed"
	store.EXPECT().GetSchedule(gomock.Any(), id).Return(schedule, nil)

	router, _ := routerWithID(http.MethodGet, "/api/v1/schedules/{id}", h.GetSchedule)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/schedules/"+id.String(), nil))

	require.Equal(t, http.StatusOK, w.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Equal(t, float64(5), raw["run_count"])
	assert.Equal(t, float64(3), raw["success_count"])
	assert.Equal(t, float64(1), raw["error_count"])
	assert.Equal(t, "1 of 4 host scans failed", raw["last_error"])
	assert.Equal(t, float64(2500*time.Millisecond), raw["last_duration"])
}

// A schedule that never ran has zero counts and no last duration or error.
func TestScheduleToResponse_NeverRun(t *testing.T) {
	h := createTestScheduleHandler(t)
	raw, err := json.Marshal(h.scheduleToResponse(makeSchedule(uuid.New(), "New")))
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(raw, &m))
	assert.Equal(t, float64(0), m["run_count"])
	assert.NotContains(t, m, "last_duration")
	assert.NotContains(t, m, "last_error")
}

func TestUpdateScheduleRechecksScanNetwork(t *testing.T) {
	for _, kind := range []string{db.ScheduledJobTypeDiscovery, db.ScheduledJobTypeScan} {
		h, store, ctrl := newScheduleHandlerWithMock(t)
		t.Cleanup(ctrl.Finish)
		_, router := scheduleWriteCases(h)
		saved := makeSchedule(uuid.New(), "saved")
		saved.JobType = kind
		saved.NetworkName = "test"
		saved.JobConfig = map[string]any{"network_id": unknownNetworkID}
		store.EXPECT().GetSchedule(gomock.Any(), saved.ID).Return(saved, nil)
		const reason = `IPv6 targets are not supported: "2001:db8::/64"`
		store.EXPECT().ValidateReferences(gomock.Any(), uuid.MustParse(unknownNetworkID), "", true).
			Return(errors.NewScanError(errors.CodeValidation, reason))
		body := `{"name":"n","cron_expr":"0 2 * * *","type":"scan","network_id":"` + unknownNetworkID + `"}`
		w := sendScheduleWrite(router, http.MethodPut, "/api/v1/schedules/"+saved.ID.String(), body)
		require.Equal(t, http.StatusBadRequest, w.Code)
		assert.Equal(t, reason, decodeErrorBody(t, w))
	}
}
