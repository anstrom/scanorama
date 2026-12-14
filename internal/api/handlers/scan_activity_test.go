package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/metrics"
)

// mockActivityScanServicer is a ScanServicer that delegates only GetScanActivity.
type mockActivityScanServicer struct {
	nilScanServicer
	getScanActivityFn func(ctx context.Context, days int) ([]db.ScanActivityDay, error)
}

func (m *mockActivityScanServicer) GetScanActivity(ctx context.Context, days int) ([]db.ScanActivityDay, error) {
	return m.getScanActivityFn(ctx, days)
}

func serveScanActivity(t *testing.T, svc ScanServicer, query string) *httptest.ResponseRecorder {
	t.Helper()
	h := NewScanHandler(svc, createTestLogger(), metrics.NewRegistry())
	req := httptest.NewRequest(http.MethodGet, "/api/v1/scans/activity"+query, http.NoBody)
	w := httptest.NewRecorder()
	h.GetScanActivity(w, req)
	return w
}

func TestScanHandler_GetScanActivity(t *testing.T) {
	t.Run("200 default window with snake_case keys", func(t *testing.T) {
		svc := &mockActivityScanServicer{
			getScanActivityFn: func(_ context.Context, days int) ([]db.ScanActivityDay, error) {
				assert.Equal(t, defaultScanActivityDays, days)
				return []db.ScanActivityDay{
					{Date: "2026-12-13", Completed: 5, Failed: 1, Running: 0},
					{Date: "2026-12-14", Completed: 2, Failed: 0, Running: 3},
				}, nil
			},
		}

		w := serveScanActivity(t, svc, "")

		require.Equal(t, http.StatusOK, w.Code)
		var raw []map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		require.Len(t, raw, 2)
		assert.Equal(t, "2026-12-13", raw[0]["date"])
		assert.InDelta(t, 5, raw[0]["completed"], 0)
		assert.InDelta(t, 1, raw[0]["failed"], 0)
		assert.InDelta(t, 3, raw[1]["running"], 0)
	})

	t.Run("200 passes days through", func(t *testing.T) {
		var got int
		svc := &mockActivityScanServicer{
			getScanActivityFn: func(_ context.Context, days int) ([]db.ScanActivityDay, error) {
				got = days
				return make([]db.ScanActivityDay, 0), nil
			},
		}

		w := serveScanActivity(t, svc, "?days=30")

		require.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, 30, got)
		assert.Equal(t, "[]\n", w.Body.String())
	})

	t.Run("400 non-integer days", func(t *testing.T) {
		w := serveScanActivity(t, nilScanServicer{}, "?days=week")

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "invalid days")
	})

	t.Run("400 out-of-range days from service validation", func(t *testing.T) {
		svc := &mockActivityScanServicer{
			getScanActivityFn: func(context.Context, int) ([]db.ScanActivityDay, error) {
				return nil, apierrors.NewScanError(apierrors.CodeValidation, "days must be between 1 and 90")
			},
		}

		w := serveScanActivity(t, svc, "?days=365")

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "between 1 and 90")
	})

	t.Run("500 service error", func(t *testing.T) {
		svc := &mockActivityScanServicer{
			getScanActivityFn: func(context.Context, int) ([]db.ScanActivityDay, error) {
				return nil, fmt.Errorf("database connection failed")
			},
		}

		w := serveScanActivity(t, svc, "")

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.NotContains(t, w.Body.String(), "database connection failed")
	})
}
