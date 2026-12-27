package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/services"
)

func TestScanHandler_GetScanResults_HostNames(t *testing.T) {
	named, unnamed, scanID := uuid.New(), uuid.New(), uuid.New()
	rows := []*db.ScanResult{
		{ID: uuid.New(), HostID: named, HostIP: "192.0.2.10", Port: 22},
		{ID: uuid.New(), HostID: named, HostIP: "192.0.2.10", Port: 80},
		{ID: uuid.New(), HostID: unnamed, HostIP: "192.0.2.11", Port: 22},
	}
	serve := func(t *testing.T, names stubHostIdentities) *httptest.ResponseRecorder {
		t.Helper()
		h, store, _ := newScanHandlerWithMock(t)
		h.WithHostNames(services.NewHostNamer(names, nil))
		store.EXPECT().GetScan(gomock.Any(), scanID).Return(makeScan(scanID, "T", "completed", "connect"), nil)
		store.EXPECT().GetScanResults(gomock.Any(), scanID, 0, 50, "").Return(rows, int64(len(rows)), nil)
		store.EXPECT().GetScanSummary(gomock.Any(), scanID).Return(&db.ScanSummary{ScanID: scanID}, nil)

		router, _ := routerWithID(http.MethodGet, "/api/v1/scans/{id}/results", h.GetScanResults)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/scans/"+scanID.String()+"/results", nil))
		return w
	}

	t.Run("names every row by its host", func(t *testing.T) {
		w := serve(t, stubHostIdentities{hosts: []*db.Host{ptrNamedHost(named)}})

		require.Equal(t, http.StatusOK, w.Code)
		var resp struct {
			Results []map[string]any `json:"results"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		require.Len(t, resp.Results, 3)
		for _, row := range resp.Results[:2] {
			assert.Equal(t, "new.example.test", row["hostname"])
			assert.Equal(t, "new.example.test", row["display_name"])
			assert.Equal(t, "ptr", row["display_name_source"])
		}
		assert.NotContains(t, resp.Results[2], "hostname")
		assert.Equal(t, "192.0.2.11", resp.Results[2]["display_name"])
		assert.Equal(t, "ip", resp.Results[2]["display_name_source"])
	})

	t.Run("returns 500 when the names cannot be read", func(t *testing.T) {
		w := serve(t, stubHostIdentities{err: errors.New("connection refused")})

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}
