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

type deviceMergeRoute struct {
	t      *testing.T
	router *mux.Router
	svc    *mocks.MockDeviceServicer
	key    *auth.APIKeyInfo
}

func newDeviceMergeRoute(t *testing.T) *deviceMergeRoute {
	router := mux.NewRouter()
	svc := mocks.NewMockDeviceServicer(gomock.NewController(t))
	(&Server{}).setupDeviceRoutes(router, handlers.NewDeviceHandler(svc, slog.Default(), nil))
	return &deviceMergeRoute{t: t, router: router, svc: svc,
		key: &auth.APIKeyInfo{ID: uuid.NewString(), Name: "Reviewer"}}
}

func (f *deviceMergeRoute) do(method, url, body string, status int) string {
	f.t.Helper()
	req := httptest.NewRequest(method, url, strings.NewReader(body))
	req = req.WithContext(context.WithValue(req.Context(), middleware.APIKeyInfoKey, f.key))
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, req)
	require.Equal(f.t, status, w.Code, w.Body.String())
	return w.Body.String()
}

func TestDeviceMergeRoleAccess(t *testing.T) {
	path := "/devices/" + uuid.NewString() + "/merge/" + uuid.NewString()
	for _, role := range []string{auth.RoleAdmin, auth.RoleOperator, auth.RoleReadonly} {
		assert.True(t, auth.RoleAllows(role, http.MethodGet, path), role)
	}
	assert.True(t, auth.RoleAllows(auth.RoleAdmin, http.MethodPost, path))
	assert.False(t, auth.RoleAllows(auth.RoleOperator, http.MethodPost, path))
	assert.False(t, auth.RoleAllows(auth.RoleReadonly, http.MethodPost, path))
}

func TestDeviceMergePreviewRoute(t *testing.T) {
	f := newDeviceMergeRoute(t)
	source, target := uuid.New(), uuid.New()
	path := "/devices/" + source.String() + "/merge/" + target.String()
	preview := &db.DeviceMergePreview{
		EvidenceVersion: strings.Repeat("a", 64),
		Source:          db.DeviceMergeDevice{ID: source, Name: "Old laptop"},
		Target:          db.DeviceMergeDevice{ID: target, Name: "Laptop"},
		SharedMACs:      make([]string, 0), Conflicts: make([]string, 0),
		TargetAddresses: make([]db.DeviceMergeAddress, 0), Addresses: make([]db.DeviceMergeAddress, 0),
		MACs: make([]string, 0), Names: make([]db.DeviceMergeKnownName, 0),
	}
	f.svc.EXPECT().PreviewDeviceMerge(gomock.Any(), source, target).Return(preview, nil)
	var raw map[string]any
	require.NoError(t, json.Unmarshal([]byte(f.do(http.MethodGet, path, "", http.StatusOK)), &raw))
	assert.Equal(t, preview.EvidenceVersion, raw["evidence_version"])
	assert.Equal(t, "Old laptop", raw["source"].(map[string]any)["name"])
	assert.Equal(t, target.String(), raw["target"].(map[string]any)["id"])
	for _, key := range []string{"shared_macs", "conflicts", "target_addresses", "addresses", "macs", "names"} {
		assert.Equal(t, []any{}, raw[key], key)
	}
	assert.Contains(t, raw, "pending_mac_comparisons")
	assert.Contains(t, raw, "result")

	for _, bad := range []string{
		"/devices/bad/merge/" + target.String(),
		"/devices/" + source.String() + "/merge/bad",
		"/devices/" + uuid.Nil.String() + "/merge/" + target.String(),
		"/devices/" + source.String() + "/merge/" + source.String(),
	} {
		f.do(http.MethodGet, bad, "", http.StatusBadRequest)
	}
	for status, err := range map[int]error{
		http.StatusNotFound:            apierrors.ErrNotFoundWithID("device", target.String()),
		http.StatusConflict:            apierrors.ErrConflictWithReason("device", "name both devices before merging"),
		http.StatusInternalServerError: assert.AnError,
	} {
		f.svc.EXPECT().PreviewDeviceMerge(gomock.Any(), source, target).Return(nil, err)
		f.do(http.MethodGet, path, "", status)
	}
}

func TestDeviceMergeConfirmRoute(t *testing.T) {
	f := newDeviceMergeRoute(t)
	source, target := uuid.New(), uuid.New()
	path := "/devices/" + source.String() + "/merge/" + target.String()
	version := strings.Repeat("ab", 32)
	body := `{"evidence_version":"` + version + `","reason":"Same laptop"}`
	change := db.DeviceMergeRequest{EvidenceVersion: version, Reason: "Same laptop"}
	actor := db.DecisionActor{Kind: "api_key", APIKeyID: f.key.ID, Name: f.key.Name}

	f.svc.EXPECT().MergeDevices(gomock.Any(), source, target, change, actor).Return(nil)
	assert.Empty(t, f.do(http.MethodPost, path, body, http.StatusNoContent))

	for _, bad := range []string{"{", "{}", `{"reason":"Same laptop"}`,
		strings.Replace(body, version, version[:63], 1),
		strings.Replace(body, version, strings.ToUpper(version), 1),
		strings.Replace(body, "Same laptop", " ", 1),
		strings.Replace(body, "Same laptop", strings.Repeat("a", 501), 1),
		strings.Replace(body, "}", `,"actor":"spoof"}`, 1),
	} {
		f.do(http.MethodPost, path, bad, http.StatusBadRequest)
	}
	for _, bad := range []string{
		"/devices/bad/merge/" + target.String(),
		"/devices/" + source.String() + "/merge/" + uuid.Nil.String(),
		"/devices/" + source.String() + "/merge/" + source.String(),
	} {
		f.do(http.MethodPost, bad, body, http.StatusBadRequest)
	}
	stale := apierrors.ErrConflictWithReason("device merge", "devices changed, review again")
	for status, err := range map[int]error{
		http.StatusNotFound:            apierrors.ErrNotFoundWithID("device", source.String()),
		http.StatusConflict:            stale,
		http.StatusInternalServerError: assert.AnError,
	} {
		f.svc.EXPECT().MergeDevices(gomock.Any(), source, target, change, actor).Return(err)
		f.do(http.MethodPost, path, body, status)
	}
	f.do(http.MethodDelete, path, "", http.StatusMethodNotAllowed)
}
