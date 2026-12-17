package handlers

import (
	"encoding/json"
	stderrors "errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/services"
)

func runScheduleRequest(h *ScheduleHandler, id string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/schedules/"+id+"/run", http.NoBody)
	req = mux.SetURLVars(req, map[string]string{"id": id})
	w := httptest.NewRecorder()
	h.RunSchedule(w, req)
	return w
}

func TestScheduleHandler_RunSchedule(t *testing.T) {
	id := uuid.New()

	t.Run("202 when the run starts", func(t *testing.T) {
		h, svc, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()
		svc.EXPECT().RunSchedule(gomock.Any(), id).Return(nil)

		w := runScheduleRequest(h, id.String())

		require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		assert.Equal(t, id.String(), raw["schedule_id"])
		assert.Equal(t, "started", raw["status"])
		assert.NotEmpty(t, raw["message"])
		assert.NotEmpty(t, raw["timestamp"])
	})

	t.Run("400 for a malformed id", func(t *testing.T) {
		h, _, ctrl := newScheduleHandlerWithMock(t)
		defer ctrl.Finish()

		w := runScheduleRequest(h, "not-a-uuid")

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	cases := []struct {
		name    string
		err     error
		code    int
		message string
	}{
		{"404 for an unknown schedule", errors.NewScanError(errors.CodeNotFound, "gone"),
			http.StatusNotFound, "schedule not found"},
		{"409 for a disabled schedule",
			errors.NewScanError(errors.CodeConflict, "schedule is disabled; enable it to run it"),
			http.StatusConflict, "schedule is disabled; enable it to run it"},
		{"409 keeps the scheduler's message through wrapping",
			stderrors.Join(errors.NewScanError(errors.CodeConflict, "schedule is already running")),
			http.StatusConflict, "schedule is already running"},
		{"503 without a scheduler", services.ErrSchedulerUnavailable,
			http.StatusServiceUnavailable, "the scheduler is not running"},
		{"500 for anything else", stderrors.New("db down"),
			http.StatusInternalServerError, "failed to run schedule: db down"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, svc, ctrl := newScheduleHandlerWithMock(t)
			defer ctrl.Finish()
			svc.EXPECT().RunSchedule(gomock.Any(), id).Return(tc.err)

			w := runScheduleRequest(h, id.String())

			assert.Equal(t, tc.code, w.Code)
			var raw map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
			assert.Equal(t, tc.message, raw["message"])
		})
	}
}
