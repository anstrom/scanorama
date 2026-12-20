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

func TestHostIdentificationRoute(t *testing.T) {
	router := mux.NewRouter()
	svc := mocks.NewMockDeviceServicer(gomock.NewController(t))
	(&Server{}).setupDeviceRoutes(router, handlers.NewDeviceHandler(svc, slog.Default(), nil))
	host, target := uuid.New(), uuid.New()
	path := "/hosts/" + host.String() + "/identify"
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
	prefix := `{"identity_revision":0,"reason":"Label checked",`
	link := prefix + `"target_device_id":"` + target.String() + `"}`
	create := prefix + `"new_device_name":"Laptop"}`
	input := db.HostIdentification{IdentityRevision: new(int64), Reason: "Label checked", TargetDeviceID: &target}
	for _, body := range []string{link, create} {
		if body == create {
			input.TargetDeviceID = nil
			input.NewDeviceName = "Laptop"
		}
		svc.EXPECT().IdentifyHost(gomock.Any(), host, input, actor).Return(target, nil)
		var raw map[string]any
		require.NoError(t, json.Unmarshal([]byte(post(path, body, http.StatusOK)), &raw))
		assert.Equal(t, map[string]any{"device_id": target.String()}, raw)
	}
	for _, body := range []string{"{", "{}", prefix + `"new_device_name":" "}`,
		strings.Replace(link, `"identity_revision":0,`, "", 1), strings.Replace(link, `:0,`, `:-1,`, 1),
		strings.Replace(link, `:0,`, `:"0",`, 1), strings.Replace(link, "Label checked", " ", 1),
		strings.Replace(link, target.String(), uuid.Nil.String(), 1),
		strings.Replace(link, "}", `,"new_device_name":"Laptop"}`, 1),
		strings.Replace(link, "}", `,"actor":"spoof"}`, 1),
		strings.Replace(link, "Label checked", strings.Repeat("a", 501), 1),
		strings.Replace(create, "Laptop", strings.Repeat("a", 256), 1)} {
		post(path, body, http.StatusBadRequest)
	}
	post(strings.Replace(path, host.String(), uuid.Nil.String(), 1), link, http.StatusBadRequest)
	post(strings.Replace(path, host.String(), "bad", 1), link, http.StatusNotFound)
	for status, err := range map[int]error{
		http.StatusNotFound:            apierrors.ErrNotFoundWithID("host", host.String()),
		http.StatusConflict:            apierrors.ErrConflictWithReason("host", "changed"),
		http.StatusInternalServerError: assert.AnError,
	} {
		svc.EXPECT().IdentifyHost(gomock.Any(), host, input, actor).Return(uuid.Nil, err)
		post(path, create, status)
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, http.NoBody))
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}
