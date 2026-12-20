package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/api/handlers"
	"github.com/anstrom/scanorama/internal/api/handlers/mocks"
	"github.com/anstrom/scanorama/internal/api/middleware"
	"github.com/anstrom/scanorama/internal/auth"
	"github.com/anstrom/scanorama/internal/db"
	apierrors "github.com/anstrom/scanorama/internal/errors"
)

func TestDeviceCorrectionRoute(t *testing.T) {
	router := mux.NewRouter()
	svc := mocks.NewMockDeviceServicer(gomock.NewController(t))
	(&Server{}).setupDeviceRoutes(router, handlers.NewDeviceHandler(svc, slog.Default(), nil))
	source, host, target, assignment := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	path := "/devices/" + source.String() + "/hosts/" + host.String() + "/correct"
	assert.True(t, auth.RoleAllows(auth.RoleAdmin, http.MethodPost, path))
	assert.False(t, auth.RoleAllows(auth.RoleOperator, http.MethodPost, path))
	assert.False(t, auth.RoleAllows(auth.RoleReadonly, http.MethodPost, path))
	key := &auth.APIKeyInfo{ID: uuid.NewString(), Name: "Reviewer"}
	actor := db.DecisionActor{Kind: "api_key", APIKeyID: key.ID, Name: key.Name}
	post := func(url, body string, status int) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, url, strings.NewReader(body))
		req = req.WithContext(context.WithValue(req.Context(), middleware.APIKeyInfoKey, key))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		require.Equal(t, status, w.Code, w.Body.String())
		return w.Body.String()
	}
	prefix := `{"assignment_id":"` + assignment.String() + `","identity_revision":0,"reason":"Correction",`
	move := prefix + `"target_device_id":"` + target.String() + `"}`
	split := prefix + `"new_device_name":"Laptop"}`
	input := db.DeviceAddressCorrection{AssignmentID: assignment, IdentityRevision: new(int64),
		Reason: "Correction", TargetDeviceID: &target}
	for _, body := range []string{move, split} {
		if body == split {
			input.TargetDeviceID = nil
			input.NewDeviceName = "Laptop"
		}
		svc.EXPECT().CorrectDeviceAddress(gomock.Any(), source, host, input, actor).Return(target, nil)
		var raw map[string]any
		require.NoError(t, json.Unmarshal([]byte(post(path, body, http.StatusOK)), &raw))
		assert.Equal(t, map[string]any{"device_id": target.String()}, raw)
	}
	for _, body := range []string{"{", "{}", prefix + `"actor":"spoof"}`, prefix + `"new_device_name":" "}`,
		strings.Replace(move, `"identity_revision":0,`, "", 1), strings.Replace(move, `:0,`, `:-1,`, 1),
		strings.Replace(move, "Correction", " ", 1), strings.Replace(move, target.String(), source.String(), 1),
		strings.Replace(move, "}", `,"new_device_name":"Laptop"}`, 1),
		strings.Replace(move, "}", `,"actor":"spoof"}`, 1)} {
		post(path, body, http.StatusBadRequest)
	}
	post(strings.Replace(path, source.String(), uuid.Nil.String(), 1), move, http.StatusBadRequest)
	post(strings.Replace(path, host.String(), uuid.Nil.String(), 1), move, http.StatusBadRequest)
	post(path, strings.Replace(move, "Correction", strings.Repeat("a", 501), 1), http.StatusBadRequest)
	post(strings.Replace(path, source.String(), "bad", 1), move, http.StatusBadRequest)
	post(strings.Replace(path, host.String(), "bad", 1), move, http.StatusBadRequest)
	for status, err := range map[int]error{
		http.StatusNotFound:            apierrors.ErrNotFoundWithID("host", host.String()),
		http.StatusConflict:            apierrors.ErrConflictWithReason("assignment", "changed"),
		http.StatusInternalServerError: assert.AnError,
	} {
		svc.EXPECT().CorrectDeviceAddress(gomock.Any(), source, host, input, actor).Return(uuid.Nil, err)
		post(path, split, status)
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, http.NoBody))
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}
