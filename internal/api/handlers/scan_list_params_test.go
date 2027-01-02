package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/db"
)

// #1313: an unknown ?status= used to match nothing and return an empty list;
// "cancelled", once documented, is not a scan status.
func TestScanHandler_ListAndExport_RejectUnknownStatus(t *testing.T) {
	for _, status := range []string{"bogus", "cancelled"} {
		for _, path := range []string{"/api/v1/scans", "/api/v1/scans/export"} {
			t.Run(status+" "+path, func(t *testing.T) {
				h, _, ctrl := newScanHandlerWithMock(t)
				defer ctrl.Finish()

				req := httptest.NewRequest(http.MethodGet, path+"?status="+status, nil)
				w := httptest.NewRecorder()
				if path == "/api/v1/scans/export" {
					h.ExportScans(w, req)
				} else {
					h.ListScans(w, req)
				}

				require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
				var raw map[string]any
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
				assert.Contains(t, raw["message"], `unknown status "`+status+`"`)
			})
		}
	}
}

func TestScanHandler_ListAndExport_RejectUnknownScanType(t *testing.T) {
	for _, path := range []string{"/api/v1/scans", "/api/v1/scans/export"} {
		t.Run(path, func(t *testing.T) {
			h, _, ctrl := newScanHandlerWithMock(t)
			defer ctrl.Finish()

			req := httptest.NewRequest(http.MethodGet, path+"?scan_type=bogus", nil)
			w := httptest.NewRecorder()
			if path == "/api/v1/scans/export" {
				h.ExportScans(w, req)
			} else {
				h.ListScans(w, req)
			}

			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			var raw map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
			assert.Contains(t, raw["message"], `unknown scan_type "bogus"`)
		})
	}
}

func TestScanHandler_ListScans_AcceptsEveryScanType(t *testing.T) {
	for _, scanType := range []string{"connect", "syn", "ack", "udp", "aggressive", "comprehensive"} {
		t.Run(scanType, func(t *testing.T) {
			h, store, ctrl := newScanHandlerWithMock(t)
			defer ctrl.Finish()

			store.EXPECT().
				ListScans(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, f db.ScanFilters, _, _ int) ([]*db.Scan, int64, error) {
					assert.Equal(t, scanType, f.ScanType)
					return []*db.Scan{}, 0, nil
				})

			req := httptest.NewRequest(http.MethodGet, "/api/v1/scans?scan_type="+scanType, nil)
			w := httptest.NewRecorder()
			h.ListScans(w, req)

			assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
		})
	}
}

func TestScanHandler_ListScans_AcceptsEveryStatus(t *testing.T) {
	for _, status := range []string{"pending", "running", "completed", "failed"} {
		t.Run(status, func(t *testing.T) {
			h, store, ctrl := newScanHandlerWithMock(t)
			defer ctrl.Finish()

			store.EXPECT().
				ListScans(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, f db.ScanFilters, _, _ int) ([]*db.Scan, int64, error) {
					assert.Equal(t, status, f.Status)
					return []*db.Scan{}, 0, nil
				})

			req := httptest.NewRequest(http.MethodGet, "/api/v1/scans?status="+status, nil)
			w := httptest.NewRecorder()
			h.ListScans(w, req)

			assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
		})
	}
}

// #1387: origin, result summary and the automatic-scan filters.
func TestScanHandler_ListScans_PassesSourceSearchFilters(t *testing.T) {
	h, store, ctrl := newScanHandlerWithMock(t)
	defer ctrl.Finish()

	var got db.ScanFilters
	store.EXPECT().ListScans(gomock.Any(), gomock.Any(), 0, gomock.Any()).DoAndReturn(
		func(_ context.Context, f db.ScanFilters, _, _ int) ([]*db.Scan, int64, error) {
			got = f
			return []*db.Scan{}, 0, nil
		})

	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/scans?source=auto&hide_automatic=true&unresolved=true&search=%20lab%20", nil)
	w := httptest.NewRecorder()
	h.ListScans(w, req)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "auto", got.Source)
	assert.True(t, got.HideAutomatic)
	assert.True(t, got.Unresolved)
	assert.Equal(t, "lab", got.Search)
	assert.Equal(t, "[]", gjsonData(t, w.Body.Bytes()))
}

func TestScanHandler_ListScans_Stopped(t *testing.T) {
	yes, no := true, false
	for query, want := range map[string]*bool{"": nil, "?stopped=true": &yes, "?stopped=false": &no} {
		t.Run(query, func(t *testing.T) {
			h, store, ctrl := newScanHandlerWithMock(t)
			defer ctrl.Finish()
			reason, failure := "stopped by user", "timed out"
			store.EXPECT().ListScans(gomock.Any(), db.ScanFilters{Stopped: want}, 0, gomock.Any()).Return([]*db.Scan{
				{Status: "failed", ErrorMessage: &reason}, {Status: "failed", ErrorMessage: &failure},
			}, int64(2), nil)

			w := httptest.NewRecorder()
			h.ListScans(w, httptest.NewRequest(http.MethodGet, "/api/v1/scans"+query, nil))

			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			var rows []map[string]any
			require.NoError(t, json.Unmarshal([]byte(gjsonData(t, w.Body.Bytes())), &rows))
			require.Len(t, rows, 2)
			assert.Equal(t, true, rows[0]["stopped"])
			assert.Equal(t, "failed", rows[0]["status"])
			assert.Equal(t, false, rows[1]["stopped"])
		})
	}
}

// gjsonData returns the raw "data" member of a list response.
func gjsonData(t *testing.T, body []byte) string {
	t.Helper()
	var raw map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(body, &raw))
	return string(raw["data"])
}

func TestScanHandler_ListScans_SearchLengthCountsRunes(t *testing.T) {
	h, store, ctrl := newScanHandlerWithMock(t)
	defer ctrl.Finish()
	store.EXPECT().ListScans(gomock.Any(), gomock.Any(), 0, gomock.Any()).Return([]*db.Scan{}, int64(0), nil)

	// 255 two-byte characters are 510 bytes but within the limit.
	w := httptest.NewRecorder()
	h.ListScans(w, httptest.NewRequest(http.MethodGet,
		"/api/v1/scans?search="+strings.Repeat("%C3%A9", maxScanSearchLength), nil))
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

func TestScanHandler_ListScans_RejectsBadSourceParams(t *testing.T) {
	for name, tc := range map[string]struct{ query, want string }{
		"unknown source":         {"source=bogus", `unknown source "bogus"`},
		"non-boolean hide":       {"hide_automatic=maybe", `invalid hide_automatic "maybe"`},
		"non-boolean unresolved": {"unresolved=maybe", `invalid unresolved "maybe"`},
		"non-boolean stopped":    {"stopped=maybe", `invalid stopped "maybe"`},
		"search over the limit":  {"search=" + strings.Repeat("a", maxScanSearchLength+1), "search too long"},
	} {
		for _, path := range []string{"/api/v1/scans", "/api/v1/scans/export"} {
			t.Run(name+" "+path, func(t *testing.T) {
				h, _, ctrl := newScanHandlerWithMock(t)
				defer ctrl.Finish()

				w := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodGet, path+"?"+tc.query, nil)
				if path == "/api/v1/scans/export" {
					h.ExportScans(w, req)
				} else {
					h.ListScans(w, req)
				}

				require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
				var raw map[string]any
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
				assert.Contains(t, raw["message"], tc.want)
			})
		}
	}
}

func TestScanHandler_ListScans_OriginAndResultKeys(t *testing.T) {
	h, store, ctrl := newScanHandlerWithMock(t)
	defer ctrl.Finish()

	src, networkID := db.ScanSourceAPI, uuid.New()
	hostsUp, openPorts := 12, 7
	store.EXPECT().ListScans(gomock.Any(), gomock.Any(), 0, gomock.Any()).Return(
		[]*db.Scan{
			{ID: uuid.New(), Name: "Network scan: lab", Status: "completed",
				Source: &src, NetworkID: &networkID, HostsUp: &hostsUp, OpenPorts: &openPorts},
			{ID: uuid.New(), Name: "old", Status: "pending"},
		}, int64(2), nil)

	w := httptest.NewRecorder()
	h.ListScans(w, httptest.NewRequest(http.MethodGet, "/api/v1/scans", nil))

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	items := raw["data"].([]any)

	first := items[0].(map[string]any)
	assert.Equal(t, "api", first["source"])
	assert.Equal(t, networkID.String(), first["network_id"])
	assert.Equal(t, float64(12), first["hosts_up"])
	assert.Equal(t, float64(7), first["open_ports"])

	second := items[1].(map[string]any)
	for _, key := range []string{"source", "network_id", "hosts_up", "open_ports"} {
		assert.NotContains(t, second, key)
	}
}
