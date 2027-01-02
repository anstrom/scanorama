package handlers

import (
	"context"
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

func getScans(h *ScanHandler, query string, caller *db.Starter) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/scans?"+query, http.NoBody)
	w := httptest.NewRecorder()
	h.ListScans(w, req.WithContext(db.WithStarter(req.Context(), caller)))
	return w
}

func TestListScansCombinesSmartScans(t *testing.T) {
	h, store, _ := newScanHandlerWithMock(t)
	host, smart, last, single := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	h.WithHostNames(services.NewHostNamer(stubHostIdentities{hosts: []*db.Host{ptrNamedHost(host)}}, nil))
	me := &db.Starter{Kind: db.StarterUser, ID: "one", Name: "Example User"}
	store.EXPECT().ListScanRows(gomock.Any(), gomock.Any(), 0, 20).
		DoAndReturn(func(_ context.Context, f *db.ScanRowFilters, _, _ int) ([]*db.ScanRow, int64, error) {
			assert.Equal(t, db.ScanKindSmart, f.Kind)
			assert.Equal(t, "new.example", f.Search)
			assert.Equal(t, []uuid.UUID{host}, f.HostIDs)
			assert.True(t, f.HideAutomatic)
			return []*db.ScanRow{
				{
					Scan:   db.Scan{ID: smart, Name: "Smart Scan", Targets: []string{"192.0.2.10"}, Status: "running"},
					HostID: &host, StartedBy: me,
					Smart: &db.SmartScanRow{Run: true, LastScanID: &last, Step: 2, Steps: 4},
				},
				{
					Scan:  db.Scan{ID: single, Targets: []string{"192.0.2.11"}, Status: "completed"},
					Stage: "os_detection",
				},
			}, 2, nil
		})
	w := getScans(h, "combine_smart_scans=true&kind=smart&search=new.example&hide_automatic=true&page_size=20", me)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var raw struct {
		Data       []map[string]any
		Pagination map[string]any
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
	require.Len(t, raw.Data, 2)
	assert.EqualValues(t, 2, raw.Pagination["total_items"])
	row := raw.Data[0]
	assert.Equal(t, map[string]any{
		"id": host.String(), "display_name": "new.example.test", "display_name_source": "ptr"}, row["host"])
	assert.Equal(t, map[string]any{"kind": "user", "name": "Example User", "you": true}, row["started_by"])
	assert.Equal(t, map[string]any{"combined": true, "run": true, "last_scan_id": last.String(),
		"step": 2.0, "steps": 4.0}, row["smart_scan"])
	assert.NotContains(t, raw.Data[1], "host")
	assert.NotContains(t, raw.Data[1], "started_by")
	assert.Equal(t, map[string]any{"combined": false, "run": false, "stage": "os_detection"}, raw.Data[1]["smart_scan"])
}

func TestListScansWithoutCombiningIsUnchanged(t *testing.T) {
	h, store, _ := newScanHandlerWithMock(t)
	store.EXPECT().ListScans(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		Return([]*db.Scan{{ID: uuid.New(), Status: "completed"}}, int64(1), nil)
	w := getScans(h, "", nil)
	require.Equal(t, http.StatusOK, w.Code)
	for _, key := range []string{"smart_scan", "started_by", "host", "network_name"} {
		assert.NotContains(t, w.Body.String(), `"`+key+`"`)
	}
}

func TestScanStarterIsYouOnlyForTheSameUser(t *testing.T) {
	user := func(id string) *db.Starter { return &db.Starter{Kind: db.StarterUser, ID: id} }
	key := &db.Starter{Kind: db.StarterAPIKey, ID: "one"}
	for name, tt := range map[string]struct {
		caller, starter *db.Starter
		you             bool
	}{
		"same user":                 {user("one"), user("one"), true},
		"another user":              {user("two"), user("one"), false},
		"no sign-in":                {nil, user("one"), false},
		"no identity":               {user(""), user(""), false},
		"the key behind a session":  {user("one"), key, false},
		"a key reads its own scans": {key, key, false},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.you, scanStarter(db.WithStarter(t.Context(), tt.caller), tt.starter).You)
		})
	}
	assert.Nil(t, scanStarter(t.Context(), nil))
}

func TestListScansRejectsBadCombinedParams(t *testing.T) {
	for _, query := range []string{
		"combine_smart_scans=maybe", "combine_smart_scans=true&kind=other", "kind=smart",
		"combine_smart_scans=true&unresolved=true", "combine_smart_scans=true&page=x",
	} {
		h, _, _ := newScanHandlerWithMock(t)
		assert.Equal(t, http.StatusBadRequest, getScans(h, query, nil).Code, query)
	}
}

func TestListScansReportsCombinedFailures(t *testing.T) {
	down := errors.New("down")
	h, store, _ := newScanHandlerWithMock(t)
	store.EXPECT().ListScanRows(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, int64(0), down)
	assert.Equal(t, http.StatusInternalServerError, getScans(h, "combine_smart_scans=true", nil).Code)

	h, _, _ = newScanHandlerWithMock(t)
	h.WithHostNames(services.NewHostNamer(stubHostIdentities{err: down}, nil))
	assert.Equal(t, http.StatusInternalServerError, getScans(h, "combine_smart_scans=true&search=x", nil).Code)
}

func TestExportScansOfCombinedRows(t *testing.T) {
	h, store, _ := newScanHandlerWithMock(t)
	scan := &db.Scan{ID: uuid.New(), Targets: []string{"192.0.2.10"}, Status: "completed"}
	store.EXPECT().ListScanRowSteps(gomock.Any(), gomock.Any(), 0, gomock.Any()).
		DoAndReturn(func(_ context.Context, f *db.ScanRowFilters, _, _ int) ([]*db.Scan, int64, error) {
			assert.Equal(t, db.ScanKindSmart, f.Kind)
			return []*db.Scan{scan}, 1, nil
		})
	w := httptest.NewRecorder()
	h.ExportScans(w, httptest.NewRequest(http.MethodGet,
		"/api/v1/scans/export?format=csv&combine_smart_scans=true&kind=smart", http.NoBody))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), scan.ID.String())
}
