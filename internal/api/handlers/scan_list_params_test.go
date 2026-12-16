package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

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
