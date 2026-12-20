package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/db"
)

// History must work for legacy hosts with a NULL first_seen. Loading a full
// host to check existence would fail before the history query could run.
func TestHostHandler_GetHostScans_EmptyHistory(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	hostID := uuid.New()
	store.EXPECT().GetHostScans(gomock.Any(), hostID, 0, 50).Return([]*db.Scan{}, int64(0), nil)
	router, _ := routerWithID(http.MethodGet, "/api/v1/hosts/{id}/scans", h.GetHostScans)
	path := fmt.Sprintf("/api/v1/hosts/%s/scans", hostID)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, http.NoBody))
	require.Equal(t, http.StatusOK, w.Code)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
	assert.Equal(t, []any{}, raw["data"])

	bad := httptest.NewRecorder()
	router.ServeHTTP(bad, httptest.NewRequest(http.MethodGet, path+"?page=bad", http.NoBody))
	assert.Equal(t, http.StatusBadRequest, bad.Code)
}

// ── HostHandler: GetHostScans response shape ──────────────────────────────────

// A host's scan history must read like GET /scans: same JSON keys, real
// progress, and the fields that tell two scans of one host apart.
func TestHostHandler_GetHostScans_SharesScanListShape(t *testing.T) {
	hostID := uuid.New()
	started := time.Now().Add(-10 * time.Minute).UTC()
	completed := started.Add(5 * time.Minute)
	profile := "linux-server"
	ports := "22,80"
	hostTime := 17000
	scan := &db.Scan{
		ID: uuid.New(), Name: "smart-scan: ports", ScanType: "connect", Ports: ports,
		Targets: []string{"192.168.0.7"}, ProfileID: &profile, Status: "completed",
		CreatedAt: started, UpdatedAt: completed, StartedAt: &started, CompletedAt: &completed,
		PortsScanned: &ports, HostDurationMs: &hostTime,
	}

	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()
	store.EXPECT().GetHostScans(gomock.Any(), hostID, 0, 50).Return([]*db.Scan{scan}, int64(1), nil)

	router, _ := routerWithID(http.MethodGet, "/api/v1/hosts/{id}/scans", h.GetHostScans)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/hosts/%s/scans", hostID), nil))
	require.Equal(t, http.StatusOK, w.Code)

	var raw struct {
		Data []map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
	require.Len(t, raw.Data, 1)
	row := raw.Data[0]

	assert.Equal(t, scan.ID.String(), row["id"])
	assert.Equal(t, "smart-scan: ports", row["name"])
	assert.Equal(t, "linux-server", row["profile_id"])
	assert.Equal(t, "22,80", row["ports_scanned"])
	assert.Equal(t, float64(100), row["progress"])
	assert.Equal(t, started.Format(time.RFC3339Nano), row["started_at"])
	assert.Equal(t, completed.Format(time.RFC3339Nano), row["completed_at"])
	assert.NotEmpty(t, row["updated_at"])
	assert.Equal(t, float64(5*60*1000), row["duration_ms"])
	assert.Equal(t, float64(hostTime), row["host_duration_ms"])
	assert.NotContains(t, row, "duration")
	assert.NotContains(t, row, "start_time")
	assert.NotContains(t, row, "end_time")

	want, err := json.Marshal(scanToScanResponse(scan))
	require.NoError(t, err)
	got, err := json.Marshal(row)
	require.NoError(t, err)
	assert.JSONEq(t, string(want), string(got), "same scan, same shape as the scans list")
}
