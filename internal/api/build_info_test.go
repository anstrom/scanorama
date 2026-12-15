package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The /version and /status endpoints must report what SetBuildInfo was given,
// not the "dev"/"none"/"unknown" defaults. (The daemon start path once skipped
// SetBuildInfo entirely; that call site lives in cmd/cli and is not covered
// here.)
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
	assert.Equal(t, "scanorama-api", st["service"])
	assert.Contains(t, st, "timestamp")
	assert.Contains(t, st, "uptime")
}

func TestAdminStatus_JSONKeys(t *testing.T) {
	s := &Server{httpServer: &http.Server{
		Addr:         "127.0.0.1:8080",
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 15 * time.Second,
	}}

	rec := httptest.NewRecorder()
	s.adminStatusHandler(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/status", http.NoBody))
	require.Equal(t, http.StatusOK, rec.Code)

	var raw map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &raw))
	assert.Equal(t, "active", raw["admin_status"])
	assert.Contains(t, raw, "timestamp")
	// Timeouts are integer nanoseconds on the wire.
	assert.Equal(t, map[string]any{
		"address":       "127.0.0.1:8080",
		"read_timeout":  float64(10 * time.Second),
		"write_timeout": float64(15 * time.Second),
	}, raw["server_info"])
	// No database configured: reported, not omitted.
	assert.Equal(t, map[string]any{
		"configured":           false,
		"connected":            false,
		"open_connections":     float64(0),
		"in_use":               float64(0),
		"idle":                 float64(0),
		"max_open_connections": float64(0),
	}, raw["database"])
}

func TestLiveness_JSONKeys(t *testing.T) {
	s := &Server{startTime: time.Now()}

	rec := httptest.NewRecorder()
	s.livenessHandler(rec, httptest.NewRequest(http.MethodGet, "/api/v1/liveness", http.NoBody))
	require.Equal(t, http.StatusOK, rec.Code)

	var raw map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &raw))
	assert.Equal(t, "alive", raw["status"])
	assert.Contains(t, raw, "timestamp")
	assert.Contains(t, raw, "uptime")
}
