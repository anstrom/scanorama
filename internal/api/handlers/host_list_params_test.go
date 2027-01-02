package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/metrics"
	"github.com/anstrom/scanorama/internal/services"
)

type scanningFilterService struct {
	nilHostServicer
	list func(*db.HostFilters, int, int) ([]*db.Host, int64, error)
}

func (s scanningFilterService) ListHosts(
	_ context.Context, filters *db.HostFilters, offset, limit int,
) ([]*db.Host, int64, error) {
	return s.list(filters, offset, limit)
}

func TestListHosts_PendingMAC(t *testing.T) {
	svc := scanningFilterService{list: func(f *db.HostFilters, _, _ int) ([]*db.Host, int64, error) {
		require.NotNil(t, f.PendingMAC)
		require.True(t, *f.PendingMAC)
		host := makeHost(uuid.New(), "192.0.2.5")
		host.PendingMACConflicts = 2
		return []*db.Host{host}, 1, nil
	}}
	h := NewHostHandler(svc, createTestLogger(), metrics.NewRegistry()).WithHostIdentities(mockHostIdentities{})
	router := mux.NewRouter()
	router.HandleFunc("/hosts", h.ListHosts).Methods(http.MethodGet)
	for _, q := range []string{"invalid", "", "true&pending_mac=false", "true"} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/hosts?pending_mac="+q, nil))
		if q != "true" {
			require.Equal(t, http.StatusBadRequest, w.Code)
			continue
		}
		require.Equal(t, http.StatusOK, w.Code)
		var raw map[string]any
		require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
		require.EqualValues(t, 2, raw["data"].([]any)[0].(map[string]any)["pending_mac_conflicts"])
	}
}

func TestListHosts_IgnoreScanning(t *testing.T) {
	for _, tc := range []struct {
		query string
		code  int
	}{
		{"true", http.StatusOK},
		{"false", http.StatusOK},
		{"invalid", http.StatusBadRequest},
		{"", http.StatusBadRequest},
		{"true&ignore_scanning=false", http.StatusBadRequest},
		{"true", http.StatusInternalServerError},
	} {
		t.Run(tc.query+" "+http.StatusText(tc.code), func(t *testing.T) {
			svc := scanningFilterService{list: func(f *db.HostFilters, offset, limit int) ([]*db.Host, int64, error) {
				require.NotEqual(t, http.StatusBadRequest, tc.code, "invalid filter reached the service")
				require.NotNil(t, f.IgnoreScanning)
				assert.Equal(t, tc.query == "true", *f.IgnoreScanning)
				assert.Equal(t, 1, offset)
				assert.Equal(t, 1, limit)
				if tc.code == http.StatusInternalServerError {
					return nil, 0, assert.AnError
				}
				host := makeHost(uuid.New(), "192.0.2.10")
				host.IgnoreScanning = *f.IgnoreScanning
				return []*db.Host{host}, 2, nil
			}}
			h := NewHostHandler(svc, createTestLogger(), metrics.NewRegistry()).
				WithHostIdentities(mockHostIdentities{})
			router := mux.NewRouter()
			router.HandleFunc("/hosts", h.ListHosts).Methods(http.MethodGet)
			w := httptest.NewRecorder()
			path := "/hosts?page=2&page_size=1&ignore_scanning=" + tc.query
			router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
			require.Equal(t, tc.code, w.Code, w.Body.String())
			var raw map[string]any
			require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
			if tc.code != http.StatusOK {
				assert.NotEmpty(t, raw["message"])
				return
			}
			assert.EqualValues(t, 2, raw["pagination"].(map[string]any)["total_items"])
			row := raw["data"].([]any)[0].(map[string]any)
			assert.Equal(t, tc.query == "true", row["ignore_scanning"])
		})
	}
}

// hostListPaths are the two endpoints that read the host list filters.
var hostListPaths = []string{"/api/v1/hosts", "/api/v1/hosts/export"}

// serveHostList sends req to the handler for path.
func serveHostList(h *HostHandler, path string, w http.ResponseWriter, req *http.Request) {
	if path == "/api/v1/hosts/export" {
		h.ExportHosts(w, req)
		return
	}
	h.ListHosts(w, req)
}

// #1220: an invalid ?filter= used to be dropped, listing every host.
func TestHostHandler_ListAndExport_RejectInvalidFilter(t *testing.T) {
	tests := []struct {
		name, filter, wantMsg string
	}{
		{"not JSON", "not-json", "invalid filter expression JSON"},
		{"empty filter", "", "invalid filter expression JSON"},
		{"unknown field", `{"field":"bogus_field","cmp":"is","value":"x"}`, `unknown filter field "bogus_field"`},
		{"unknown device type", `{"field":"device_type","cmp":"is","value":"toaster"}`, `unknown device type`},
		{"group name, not ID", `{"field":"group","cmp":"is","value":"Servers"}`, `group "Servers" is not a group ID`},
		{"operator not valid for field", `{"field":"hostname","cmp":"gt","value":"x"}`, `operator "gt"`},
		{"port out of range", `{"field":"open_port","cmp":"is","value":"99999"}`, "port"},
		{"date not a timestamp", `{"field":"last_seen","cmp":"gt","value":"yesterday"}`, "invalid date/time"},
		{"scan count not a number", `{"field":"scan_count","cmp":"gt","value":"many"}`, "scan_count"},
		{"leaf with conditions", `{"field":"status","cmp":"is","value":"up","conditions":[]}`,
			`leaf cannot contain "conditions"`},
		{"unknown key in group", `{"op":"AND","conditions":[{"field":"status","cmp":"is","value":"up","extra":true}]}`,
			`condition[0]: unknown key "extra"`},
	}
	for _, tt := range tests {
		for _, path := range hostListPaths {
			t.Run(tt.name+" "+path, func(t *testing.T) {
				h, _, ctrl := newHostHandlerWithMock(t)
				defer ctrl.Finish()

				req := httptest.NewRequest(http.MethodGet, path+"?filter="+url.QueryEscape(tt.filter), nil)
				w := httptest.NewRecorder()
				serveHostList(h, path, w, req)

				require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
				var raw map[string]any
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
				assert.Contains(t, raw["message"], "invalid filter: ")
				assert.Contains(t, raw["message"], tt.wantMsg)
			})
		}
	}
}

// A saved filter can hold the ID of a group deleted since. The export has to
// find out before it sends the 200 of the download.
func TestHostHandler_ListAndExport_RejectMissingGroup(t *testing.T) {
	const filter = `{"field":"group","cmp":"is_not","value":"a1b2c3d4-e5f6-7890-abcd-ef1234567890"}`
	missing := errors.NewScanError(errors.CodeValidation, "invalid filter: group does not exist")
	for _, path := range hostListPaths {
		t.Run(path, func(t *testing.T) {
			h, store, ctrl := newHostHandlerWithMock(t)
			defer ctrl.Finish()
			if path == "/api/v1/hosts/export" {
				store.EXPECT().ListHostIDs(gomock.Any(), gomock.Any(), 1).Return(nil, missing)
			} else {
				store.EXPECT().ListHosts(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(nil, int64(0), missing)
			}

			req := httptest.NewRequest(http.MethodGet, path+"?filter="+url.QueryEscape(filter), nil)
			w := httptest.NewRecorder()
			serveHostList(h, path, w, req)

			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			assert.Empty(t, w.Header().Get("Content-Disposition"))
			var raw map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
			assert.Contains(t, raw["message"], "group does not exist")
		})
	}
}

func TestHostHandler_ExportHosts_PassesValidFilter(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()
	store.EXPECT().ListHostIDs(gomock.Any(), gomock.Any(), 1).Return([]uuid.UUID{}, nil)
	store.EXPECT().ListHosts(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, f *db.HostFilters, _, _ int) ([]*db.Host, int64, error) {
			require.NotNil(t, f.Expr)
			assert.Equal(t, "hostname", f.Expr.Field)
			return []*db.Host{}, 0, nil
		})

	filter := url.QueryEscape(`{"field":"hostname","cmp":"contains","value":"web"}`)
	w := httptest.NewRecorder()
	h.ExportHosts(w, httptest.NewRequest(http.MethodGet, "/api/v1/hosts/export?filter="+filter, nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

func TestHostHandler_ListHosts_PassesValidFilter(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	store.EXPECT().
		ListHosts(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, f *db.HostFilters, _, _ int) ([]*db.Host, int64, error) {
			require.NotNil(t, f.Expr)
			assert.Equal(t, "hostname", f.Expr.Field)
			return []*db.Host{}, 0, nil
		})

	filter := url.QueryEscape(`{"field":"hostname","cmp":"contains","value":"web"}`)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts?filter="+filter, nil)
	w := httptest.NewRecorder()
	h.ListHosts(w, req)

	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

// #1313: an unknown ?status= used to match nothing and return an empty list.
func TestHostHandler_ListAndExport_RejectUnknownStatus(t *testing.T) {
	for _, path := range hostListPaths {
		t.Run(path, func(t *testing.T) {
			h, _, ctrl := newHostHandlerWithMock(t)
			defer ctrl.Finish()

			req := httptest.NewRequest(http.MethodGet, path+"?status=bogus", nil)
			w := httptest.NewRecorder()
			serveHostList(h, path, w, req)

			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			var raw map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
			assert.Contains(t, raw["message"], `unknown status "bogus"`)
		})
	}
}

func TestHostHandler_ListHosts_AcceptsEveryStatus(t *testing.T) {
	for _, status := range []string{"up", "down", "unknown", "gone"} {
		t.Run(status, func(t *testing.T) {
			h, store, ctrl := newHostHandlerWithMock(t)
			defer ctrl.Finish()

			store.EXPECT().
				ListHosts(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, f *db.HostFilters, _, _ int) ([]*db.Host, int64, error) {
					assert.Equal(t, status, f.Status)
					return []*db.Host{}, 0, nil
				})

			req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts?status="+status, nil)
			w := httptest.NewRecorder()
			h.ListHosts(w, req)

			assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
		})
	}
}

// #1314: an unknown ?format= used to fall back to CSV.
func TestExport_RejectsUnknownFormat(t *testing.T) {
	t.Run("hosts", func(t *testing.T) {
		h, _, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()

		req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts/export?format=xml", nil)
		w := httptest.NewRecorder()
		h.ExportHosts(w, req)

		assertUnknownFormat(t, w)
	})
	t.Run("scans", func(t *testing.T) {
		h, _, ctrl := newScanHandlerWithMock(t)
		defer ctrl.Finish()

		req := httptest.NewRequest(http.MethodGet, "/api/v1/scans/export?format=xml", nil)
		w := httptest.NewRecorder()
		h.ExportScans(w, req)

		assertUnknownFormat(t, w)
	})
}

func assertUnknownFormat(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Empty(t, w.Header().Get("Content-Disposition"))
	var raw map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
	assert.Equal(t, `unknown format "xml": must be csv or json`, raw["message"])
}

func TestHostHandler_ListHosts_DeviceTypeSourceAndConfidence(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	store.EXPECT().
		ListHosts(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, f *db.HostFilters, _, _ int) ([]*db.Host, int64, error) {
			assert.Equal(t, "inferred", f.DeviceTypeSource)
			require.NotNil(t, f.MaxConfidence)
			assert.Equal(t, 59, *f.MaxConfidence)
			assert.Equal(t, "device_type_confidence", f.SortBy)
			return []*db.Host{}, 0, nil
		})

	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/hosts?device_type_source=inferred&max_confidence=59&sort_by=device_type_confidence", nil)
	w := httptest.NewRecorder()
	h.ListHosts(w, req)
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

func TestHostHandler_ListAndExport_RejectBadDeviceTypeSourceParams(t *testing.T) {
	for _, q := range []string{
		"device_type_source=guessed", "max_confidence=101", "max_confidence=-1", "max_confidence=low",
	} {
		for _, path := range hostListPaths {
			t.Run(q+" "+path, func(t *testing.T) {
				h, _, ctrl := newHostHandlerWithMock(t)
				defer ctrl.Finish()
				w := httptest.NewRecorder()
				serveHostList(h, path, w, httptest.NewRequest(http.MethodGet, path+"?"+q, nil))
				assert.Equal(t, http.StatusBadRequest, w.Code)
			})
		}
	}
}

func TestHostTimingResponse(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()
	ms, count := 10000, 100
	store.EXPECT().ListHosts(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		Return([]*db.Host{{ScanDurationMs: &ms, ScanPortCount: &count, SlowScan: true}, {}}, int64(2), nil)
	w := httptest.NewRecorder()
	h.ListHosts(w, httptest.NewRequest(http.MethodGet, "/api/v1/hosts", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var response struct {
		Data []map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
	require.Len(t, response.Data, 2)
	assert.Equal(t, float64(ms), response.Data[0]["scan_duration_ms"])
	assert.Equal(t, float64(count), response.Data[0]["scan_port_count"])
	assert.Equal(t, []any{"slow-scan"}, response.Data[0]["automatic_tags"])
	assert.NotContains(t, response.Data[1], "automatic_tags")
	assert.NotContains(t, response.Data[1], "scan_duration_ms")
}

func TestSlowTargetsFilter(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()
	store.EXPECT().ListHosts(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, f *db.HostFilters, _, _ int) ([]*db.Host, int64, error) {
			assert.Equal(t, []string{"192.0.2.0/24", "server.test"}, f.SlowTargets)
			return []*db.Host{}, 0, nil
		})
	cases := map[string]int{"192.0.2.0/24,server.test": http.StatusOK, "192.0.2.0/99": http.StatusBadRequest}
	for query, want := range cases {
		w := httptest.NewRecorder()
		h.ListHosts(w, httptest.NewRequest(http.MethodGet, "/api/v1/hosts?slow_targets="+query, nil))
		assert.Equal(t, want, w.Code)
	}
}

// The stored scan has no leading zeros, so the preview must not see them.
func TestSlowTargetsFilter_PaddedOctets(t *testing.T) {
	h := &HostHandler{}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts?slow_targets=192.0.2.001,192.0.2.01-10", nil)

	filters, err := h.getHostFilters(req)
	require.NoError(t, err)
	assert.Equal(t, []string{"192.0.2.1", "192.0.2.1-10"}, filters.SlowTargets)
}

func TestListHosts_ExcludeVacated(t *testing.T) {
	for value, tc := range map[string]struct {
		code int
		want bool
	}{
		"":      {http.StatusOK, false},
		"true":  {http.StatusOK, true},
		"false": {http.StatusOK, false},
		"maybe": {http.StatusBadRequest, false},
	} {
		t.Run("value "+value, func(t *testing.T) {
			h, svc, ctrl := newHostHandlerWithMock(t)
			defer ctrl.Finish()
			if tc.code == http.StatusOK {
				filters := &db.HostFilters{ExcludeVacated: tc.want, NameRankOrder: services.DefaultIdentityRankOrder}
				svc.EXPECT().ListHosts(gomock.Any(), filters, gomock.Any(), gomock.Any()).
					Return([]*db.Host{}, int64(0), nil)
			}

			w := httptest.NewRecorder()
			h.ListHosts(w, httptest.NewRequest(http.MethodGet, "/api/v1/hosts?exclude_vacated="+value, nil))

			assert.Equal(t, tc.code, w.Code)
		})
	}
}

func TestHostListRejectsUnknownSort(t *testing.T) {
	for _, path := range hostListPaths {
		h, _, ctrl := newHostHandlerWithMock(t)
		w := httptest.NewRecorder()
		serveHostList(h, path, w, httptest.NewRequest(http.MethodGet, path+"?sort_by=bogus", nil))
		ctrl.Finish()
		require.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "sort_by")
	}
}
