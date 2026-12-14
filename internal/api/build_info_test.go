package api

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apihandlers "github.com/anstrom/scanorama/internal/api/handlers"
)

// The /version and /status endpoints must report what SetBuildInfo was given,
// not the "dev"/"none"/"unknown" defaults. (The daemon start path once skipped
// SetBuildInfo entirely; that call site lives in cmd/cli and is not covered
// here.) SetBuildInfo must also reach the handlers package, which keeps its
// own copy for its health endpoints.
func TestSetBuildInfo_ReportedByVersionAndStatus(t *testing.T) {
	prevV, prevC, prevB := buildVersion, buildCommit, buildTimestamp
	t.Cleanup(func() { SetBuildInfo(prevV, prevC, prevB) })

	SetBuildInfo("v9.9.9", "abc1234", "2026-12-14T00:00:00Z")
	s := &Server{}

	rec := httptest.NewRecorder()
	s.versionHandler(rec, httptest.NewRequest(http.MethodGet, "/api/v1/version", http.NoBody))
	require.Equal(t, http.StatusOK, rec.Code)
	var ver map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &ver))
	assert.Equal(t, "v9.9.9", ver["version"])
	assert.Equal(t, "abc1234", ver["commit"])
	assert.Equal(t, "2026-12-14T00:00:00Z", ver["build_time"])

	rec = httptest.NewRecorder()
	s.statusHandler(rec, httptest.NewRequest(http.MethodGet, "/api/v1/status", http.NoBody))
	var st map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &st))
	assert.Equal(t, "v9.9.9", st["version"])

	// The handlers package's copy must match too.
	hh := apihandlers.NewHealthHandler(nil, slog.Default(), nil)
	rec = httptest.NewRecorder()
	hh.Version(rec, httptest.NewRequest(http.MethodGet, "/api/v1/version", http.NoBody))
	require.Equal(t, http.StatusOK, rec.Code)
	var hv map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &hv))
	assert.Equal(t, "v9.9.9", hv["version"])
	assert.Equal(t, "abc1234", hv["commit"])
	assert.Equal(t, "2026-12-14T00:00:00Z", hv["build_time"])
}
