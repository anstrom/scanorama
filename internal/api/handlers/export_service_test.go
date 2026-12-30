package handlers

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

func serveServiceExport(store ServiceInventoryStore, url string) *httptest.ResponseRecorder {
	h := NewServiceInventoryHandler(store, createTestLogger())
	r := mux.NewRouter()
	r.HandleFunc("/api/v1/services/export", h.ExportServices).Methods("GET")
	r.HandleFunc("/api/v1/services", h.ListServices).Methods("GET")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, url, http.NoBody))
	return w
}

func exportGroup() db.ServiceGroup {
	first := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	last := time.Date(2026, 12, 17, 9, 30, 0, 0, time.UTC)
	return db.ServiceGroup{
		Service: "ssh", Product: "OpenSSH", Version: "9.6p1", Category: "remote",
		Ports: []string{"22/tcp", "2222/tcp"}, HostCount: 3, PortCount: 4,
		FirstSeen: &first, LastSeen: &last,
		Signals: []string{db.ServiceSignalVersionSpread, "new"},
	}
}

func TestServiceInventory_Export_CSV(t *testing.T) {
	var gotFilters *db.ServiceListFilters
	var gotOffset, gotLimit int
	store := &mockServiceInventoryStore{
		listServicesFn: func(
			_ context.Context, filters *db.ServiceListFilters, offset, limit int,
		) ([]db.ServiceGroup, int64, error) {
			gotFilters, gotOffset, gotLimit = filters, offset, limit
			return []db.ServiceGroup{exportGroup()}, 1, nil
		},
	}

	w := serveServiceExport(store, "/api/v1/services/export?attention=new&service=ssh&sort_by=last_seen&sort_order=asc")

	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "text/csv; charset=utf-8", w.Header().Get("Content-Type"))
	assert.Contains(t, w.Header().Get("Content-Disposition"), "services-")
	assert.Contains(t, w.Header().Get("Content-Disposition"), ".csv")
	rows, err := csv.NewReader(w.Body).ReadAll()
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, []string{
		"service", "product", "version", "category", "ports",
		"host_count", "port_count", "first_seen", "last_seen", "signals",
	}, rows[0])
	assert.Equal(t, []string{
		"ssh", "OpenSSH", "9.6p1", "remote", "22/tcp;2222/tcp",
		"3", "4", "2026-12-01T08:00:00Z", "2026-12-17T09:30:00Z", "version_spread;new",
	}, rows[1])

	// The export applies the list's filters and sort, from the first row.
	require.NotNil(t, gotFilters)
	assert.Equal(t, "new", gotFilters.Attention)
	assert.Equal(t, "ssh", gotFilters.Service)
	assert.Equal(t, "last_seen", gotFilters.SortBy)
	assert.Equal(t, "asc", gotFilters.SortOrder)
	assert.True(t, gotFilters.SkipTotal, "the export does not count the groups")
	assert.Equal(t, 0, gotOffset)
	assert.Equal(t, exportPageSize, gotLimit)
}

func TestServiceInventory_Export_DefaultsToCSV(t *testing.T) {
	store := &mockServiceInventoryStore{
		listServicesFn: func(context.Context, *db.ServiceListFilters, int, int) ([]db.ServiceGroup, int64, error) {
			return nil, 0, nil
		},
	}
	w := serveServiceExport(store, "/api/v1/services/export")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "text/csv; charset=utf-8", w.Header().Get("Content-Type"))
	// An empty inventory still has the header row.
	assert.True(t, strings.HasPrefix(w.Body.String(), "service,product,version,"))
}

func TestServiceInventory_Export_JSON(t *testing.T) {
	g := exportGroup()
	store := &mockServiceInventoryStore{
		listServicesFn: func(context.Context, *db.ServiceListFilters, int, int) ([]db.ServiceGroup, int64, error) {
			return []db.ServiceGroup{g, {Service: "http"}}, 2, nil
		},
	}
	w := serveServiceExport(store, "/api/v1/services/export?format=json")

	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "application/json", w.Header().Get("Content-Type"))
	assert.Contains(t, w.Header().Get("Content-Disposition"), ".json")
	var raw []map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	require.Len(t, raw, 2)
	assert.Equal(t, "OpenSSH", raw[0]["product"])
	assert.Equal(t, "9.6p1", raw[0]["version"])
	assert.EqualValues(t, 3, raw[0]["host_count"])
	assert.EqualValues(t, 4, raw[0]["port_count"])
	assert.Equal(t, "2026-12-01T08:00:00Z", raw[0]["first_seen"])
	assert.Equal(t, "2026-12-17T09:30:00Z", raw[0]["last_seen"])
	assert.Equal(t, []any{"22/tcp", "2222/tcp"}, raw[0]["ports"])
	assert.Equal(t, []any{"version_spread", "new"}, raw[0]["signals"])
	// A group without ports, signals or times still has the same keys.
	assert.Equal(t, []any{}, raw[1]["ports"])
	assert.Equal(t, []any{}, raw[1]["signals"])
	assert.Equal(t, "", raw[1]["first_seen"])
}

func TestServiceInventory_Export_NeutralizesFormulas(t *testing.T) {
	store := &mockServiceInventoryStore{
		listServicesFn: func(context.Context, *db.ServiceListFilters, int, int) ([]db.ServiceGroup, int64, error) {
			return []db.ServiceGroup{{
				Service: "=cmd|' /C calc'!A0", Product: "+SUM(1+1)", Version: "@evil", Category: "-1",
				Ports: []string{"80/tcp"},
			}}, 1, nil
		},
	}
	w := serveServiceExport(store, "/api/v1/services/export")

	rows, err := csv.NewReader(w.Body).ReadAll()
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, "'=cmd|' /C calc'!A0", rows[1][0])
	assert.Equal(t, "'+SUM(1+1)", rows[1][1])
	assert.Equal(t, "'@evil", rows[1][2])
	assert.Equal(t, "'-1", rows[1][3])
}

func TestServiceInventory_Export_PagesThroughEveryGroup(t *testing.T) {
	var offsets []int
	store := &mockServiceInventoryStore{
		listServicesFn: func(
			_ context.Context, _ *db.ServiceListFilters, offset, _ int,
		) ([]db.ServiceGroup, int64, error) {
			offsets = append(offsets, offset)
			n := exportPageSize
			if offset > 0 {
				n = 3
			}
			return make([]db.ServiceGroup, n), int64(exportPageSize + 3), nil
		},
	}
	w := serveServiceExport(store, "/api/v1/services/export")

	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, []int{0, exportPageSize}, offsets)
	rows, err := csv.NewReader(w.Body).ReadAll()
	require.NoError(t, err)
	assert.Len(t, rows, 1+exportPageSize+3)
}

func TestServiceInventory_Export_BadInput(t *testing.T) {
	// An unset store method panics, which proves validation stopped the request.
	store := &mockServiceInventoryStore{}
	for _, url := range []string{
		"/api/v1/services/export?format=xml",
		"/api/v1/services/export?attention=bogus",
		"/api/v1/services/export?port=70000",
		"/api/v1/services/export?protocol=icmp",
		"/api/v1/services/export?sort_by=password",
		"/api/v1/services/export?network_id=nope",
	} {
		t.Run(url, func(t *testing.T) {
			w := serveServiceExport(store, url)
			require.Equal(t, http.StatusBadRequest, w.Code)
			var raw map[string]any
			require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
			assert.NotEmpty(t, raw["error"])
		})
	}
}

func TestServiceInventory_Export_LateError(t *testing.T) {
	for _, format := range []string{"csv", "json"} {
		t.Run(format, func(t *testing.T) {
			store := &mockServiceInventoryStore{
				listServicesFn: func(
					_ context.Context, _ *db.ServiceListFilters, offset, _ int,
				) ([]db.ServiceGroup, int64, error) {
					if offset == 0 {
						return make([]db.ServiceGroup, exportPageSize), exportPageSize + 1, nil
					}
					return nil, 0, errors.New("db error")
				},
			}
			assertExportFailure(t, serveServiceExport(store, "/api/v1/services/export?format="+format))
		})
	}
}
