package handlers

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/services"
)

// mockServiceInventoryStore wires only the methods a test case needs; an
// unset method panics, which proves validation stopped the request.
type mockServiceInventoryStore struct {
	devices           func(context.Context, string, string, int, int) ([]db.ReportDevice, int64, error)
	certificateReport func(context.Context, db.ReportFilters, int, int) (
		[]db.ReportGroup, int64, db.CertificateReportCounts, error,
	)
	report         func(context.Context, db.ReportFilters, int, int) ([]db.ReportGroup, int64, error)
	listServicesFn func(
		ctx context.Context, filters *db.ServiceListFilters, offset, limit int,
	) ([]db.ServiceGroup, int64, error)
	listServiceHostsFn func(
		ctx context.Context, filters *db.ServiceHostFilters, offset, limit int,
	) ([]db.ServiceHost, int64, error)
	getServiceSummaryFn func(ctx context.Context, filters db.ServiceListFilters) (*db.ServiceSummary, error)
}

func (m *mockServiceInventoryStore) ListReportDevices(ctx context.Context, kind, key string, offset, limit int) (
	[]db.ReportDevice, int64, error,
) {
	return m.devices(ctx, kind, key, offset, limit)
}

func (m *mockServiceInventoryStore) ListReport(ctx context.Context, f db.ReportFilters, offset, limit int) (
	[]db.ReportGroup, int64, error,
) {
	return m.report(ctx, f, offset, limit)
}

func (m *mockServiceInventoryStore) ListCertificateReport(ctx context.Context, f db.ReportFilters, offset, limit int) (
	[]db.ReportGroup, int64, db.CertificateReportCounts, error,
) {
	if m.certificateReport != nil {
		return m.certificateReport(ctx, f, offset, limit)
	}
	groups, total, err := m.report(ctx, f, offset, limit)
	return groups, total, db.CertificateReportCounts{}, err
}

func (m *mockServiceInventoryStore) ListServices(
	ctx context.Context, filters *db.ServiceListFilters, offset, limit int,
) ([]db.ServiceGroup, int64, error) {
	return m.listServicesFn(ctx, filters, offset, limit)
}

func (m *mockServiceInventoryStore) ListServiceHosts(
	ctx context.Context, filters *db.ServiceHostFilters, offset, limit int,
) ([]db.ServiceHost, int64, error) {
	return m.listServiceHostsFn(ctx, filters, offset, limit)
}

func (m *mockServiceInventoryStore) GetServiceSummary(
	ctx context.Context, filters db.ServiceListFilters,
) (*db.ServiceSummary, error) {
	return m.getServiceSummaryFn(ctx, filters)
}

// serveServices routes url through a router that mirrors setupServiceRoutes.
func serveServices(store ServiceInventoryStore, url string) *httptest.ResponseRecorder {
	h := NewServiceInventoryHandler(store, createTestLogger()).
		WithHostNames(services.NewHostNamer(stubHostIdentities{}, nil))
	r := mux.NewRouter()
	r.HandleFunc("/api/v1/services/reports/{kind}/{key}/devices", h.ListReportDevices).Methods("GET")
	r.HandleFunc("/api/v1/services/reports/{kind}", h.ListReport).Methods("GET")
	r.HandleFunc("/api/v1/services/summary", h.GetServiceSummary).Methods("GET")
	r.HandleFunc("/api/v1/services/hosts", h.ListServiceHosts).Methods("GET")
	r.HandleFunc("/api/v1/services", h.ListServices).Methods("GET")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, url, http.NoBody))
	return w
}

// ── GET /services ─────────────────────────────────────────────────────────────

func TestServiceInventory_ListServices_OK(t *testing.T) {
	first := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	networkID := uuid.New()
	var gotFilters *db.ServiceListFilters
	var gotOffset, gotLimit int
	store := &mockServiceInventoryStore{
		listServicesFn: func(
			_ context.Context, filters *db.ServiceListFilters, offset, limit int,
		) ([]db.ServiceGroup, int64, error) {
			gotFilters, gotOffset, gotLimit = filters, offset, limit
			return []db.ServiceGroup{{
				Service: "ssh", Product: "OpenSSH", Version: "9.6p1", Category: "remote",
				Ports: []string{"22/tcp"}, HostCount: 3, PortCount: 4, ServiceHostCount: 12, VersionCount: 5,
				FirstSeen: &first, Signals: []string{db.ServiceSignalVersionSpread},
			}}, 41, nil
		},
	}

	w := serveServices(store, "/api/v1/services?service=+SSH+&product=open&version=9.&search=ss&port=22"+
		"&protocol=tcp&network_id="+networkID.String()+"&attention=version_spread&new_days=30"+
		"&sort_by=last_seen&sort_order=DESC&page=3&page_size=20")

	require.Equal(t, http.StatusOK, w.Code)
	require.NotNil(t, gotFilters)
	assert.Equal(t, &db.ServiceListFilters{
		ServiceScope: db.ServiceScope{NetworkID: &networkID, Port: 22, Protocol: "tcp", NewDays: 30},
		Service:      "SSH", Product: "open", Version: "9.", Search: "ss",
		Attention: db.ServiceSignalVersionSpread, SortBy: "last_seen", SortOrder: "desc",
	}, gotFilters)
	assert.Equal(t, 40, gotOffset)
	assert.Equal(t, 20, gotLimit)

	raw := decodeRaw(t, w)
	data, ok := raw["data"].([]any)
	require.True(t, ok, "data must be an array")
	require.Len(t, data, 1)
	group, ok := data[0].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "ssh", group["service"])
	assert.Equal(t, "OpenSSH", group["product"])
	assert.Equal(t, "9.6p1", group["version"])
	assert.Equal(t, "remote", group["category"])
	assert.Equal(t, []any{"22/tcp"}, group["ports"])
	assert.EqualValues(t, 3, group["host_count"])
	assert.EqualValues(t, 4, group["port_count"])
	assert.EqualValues(t, 12, group["service_host_count"])
	assert.EqualValues(t, 5, group["version_count"])
	assert.Equal(t, "2026-12-01T08:00:00Z", group["first_seen"])
	assert.Nil(t, group["last_seen"])
	assert.Contains(t, group, "last_seen")
	assert.Equal(t, []any{"version_spread"}, group["signals"])

	pagination, ok := raw["pagination"].(map[string]any)
	require.True(t, ok)
	assert.EqualValues(t, 3, pagination["page"])
	assert.EqualValues(t, 20, pagination["page_size"])
	assert.EqualValues(t, 41, pagination["total_items"])
	assert.EqualValues(t, 3, pagination["total_pages"])
}

func TestServiceInventory_ListServices_EmptyIsArray(t *testing.T) {
	store := &mockServiceInventoryStore{
		listServicesFn: func(
			_ context.Context, filters *db.ServiceListFilters, _, limit int,
		) ([]db.ServiceGroup, int64, error) {
			assert.Equal(t, &db.ServiceListFilters{}, filters, "no parameters means no filters")
			assert.Equal(t, 50, limit)
			return nil, 0, nil
		},
	}

	w := serveServices(store, "/api/v1/services")

	require.Equal(t, http.StatusOK, w.Code)
	assert.JSONEq(t,
		`{"data":[],"pagination":{"page":1,"page_size":50,"total_items":0,"total_pages":0}}`, w.Body.String())
	assert.Contains(t, w.Body.String(), `"data":[]`, "an empty list is [] on the wire, not null")
}

func TestServiceInventory_ListServices_BadRequest(t *testing.T) {
	for name, query := range map[string]string{
		"page not a number":     "page=abc",
		"negative page size":    "page_size=-1",
		"port not a number":     "port=ssh",
		"port out of range":     "port=70000",
		"port zero":             "port=0",
		"port just above max":   "port=65536",
		"unknown protocol":      "protocol=sctp",
		"network_id not a UUID": "network_id=lan",
		"unknown attention":     "attention=scary",
		"new_days zero":         "new_days=0",
		"new_days too large":    "new_days=91",
		"new_days not a number": "new_days=week",
		"unknown sort column":   "sort_by=banner",
		"unknown sort order":    "sort_order=sideways",
	} {
		t.Run(name, func(t *testing.T) {
			// No store method is wired: reaching the store would panic.
			w := serveServices(&mockServiceInventoryStore{}, "/api/v1/services?"+query)

			require.Equal(t, http.StatusBadRequest, w.Code)
			raw := decodeRaw(t, w)
			assert.Equal(t, "Bad Request", raw["error"])
			assert.NotEmpty(t, raw["message"])
		})
	}
}

func TestServiceInventory_ListServices_StoreError(t *testing.T) {
	store := &mockServiceInventoryStore{
		listServicesFn: func(context.Context, *db.ServiceListFilters, int, int) ([]db.ServiceGroup, int64, error) {
			return nil, 0, fmt.Errorf("connection refused")
		},
	}

	w := serveServices(store, "/api/v1/services")

	require.Equal(t, http.StatusInternalServerError, w.Code)
	assert.Contains(t, decodeRaw(t, w)["message"], "failed to list services")
}

// ── GET /services/hosts ───────────────────────────────────────────────────────

func TestServiceInventory_ListServiceHosts_OK(t *testing.T) {
	hostID := uuid.New()
	seen := time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC)
	var gotFilters *db.ServiceHostFilters
	store := &mockServiceInventoryStore{
		listServiceHostsFn: func(
			_ context.Context, filters *db.ServiceHostFilters, offset, limit int,
		) ([]db.ServiceHost, int64, error) {
			gotFilters = filters
			assert.Equal(t, 0, offset)
			assert.Equal(t, 10, limit)
			return []db.ServiceHost{{
				HostID: hostID, IPAddress: "10.0.0.5", Hostname: "nas", Status: "up", Port: 22, Protocol: "tcp",
				Service: "ssh", Product: "OpenSSH", Version: "9.6p1", Banner: "SSH OpenSSH_9.6p1",
				FirstSeen: &seen, LastSeen: &seen,
			}}, 1, nil
		},
	}

	w := serveServices(store, "/api/v1/services/hosts?service=ssh&product=OpenSSH&version=&port=22&page_size=10")

	require.Equal(t, http.StatusOK, w.Code)
	require.NotNil(t, gotFilters)
	assert.Equal(t, "ssh", gotFilters.Service)
	assert.Equal(t, 22, gotFilters.Port)
	require.NotNil(t, gotFilters.Product)
	assert.Equal(t, "OpenSSH", *gotFilters.Product)
	require.NotNil(t, gotFilters.Version, "an empty version is an exact match, not a missing filter")
	assert.Empty(t, *gotFilters.Version)

	raw := decodeRaw(t, w)
	data, ok := raw["data"].([]any)
	require.True(t, ok)
	require.Len(t, data, 1)
	host, ok := data[0].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, hostID.String(), host["host_id"])
	assert.Equal(t, "10.0.0.5", host["ip_address"])
	assert.Equal(t, "nas", host["hostname"])
	assert.Equal(t, "up", host["status"])
	assert.EqualValues(t, 22, host["port"])
	assert.Equal(t, "tcp", host["protocol"])
	assert.Equal(t, "ssh", host["service"])
	assert.Equal(t, "OpenSSH", host["product"])
	assert.Equal(t, "9.6p1", host["version"])
	assert.Equal(t, "SSH OpenSSH_9.6p1", host["banner"])
	assert.Equal(t, "2026-12-17T08:00:00Z", host["first_seen"])
	assert.Equal(t, "2026-12-17T08:00:00Z", host["last_seen"])
	pagination, ok := raw["pagination"].(map[string]any)
	require.True(t, ok)
	assert.EqualValues(t, 1, pagination["total_items"])
}

func TestServiceInventory_ListServiceHosts_DisplayName(t *testing.T) {
	hostID := uuid.New()
	store := &mockServiceInventoryStore{
		listServiceHostsFn: func(context.Context, *db.ServiceHostFilters, int, int) ([]db.ServiceHost, int64, error) {
			return []db.ServiceHost{
				{HostID: hostID, IPAddress: "192.0.2.10", Hostname: "old.example.test", Port: 80},
				{HostID: hostID, IPAddress: "192.0.2.10", Hostname: "old.example.test", Port: 8080},
			}, 2, nil
		},
	}
	serve := func(names stubHostIdentities) *httptest.ResponseRecorder {
		h := NewServiceInventoryHandler(store, createTestLogger()).WithHostNames(services.NewHostNamer(names, nil))
		w := httptest.NewRecorder()
		h.ListServiceHosts(w, httptest.NewRequest(http.MethodGet, "/api/v1/services/hosts?service=http", http.NoBody))
		return w
	}

	w := serve(stubHostIdentities{hosts: []*db.Host{ptrNamedHost(hostID)}})
	require.Equal(t, http.StatusOK, w.Code)
	rows, ok := decodeRaw(t, w)["data"].([]any)
	require.True(t, ok)
	require.Len(t, rows, 2)
	for _, row := range rows {
		assertPTRNamed(t, row)
	}

	w = serve(stubHostIdentities{err: fmt.Errorf("connection refused")})
	require.Equal(t, http.StatusInternalServerError, w.Code)
	assert.Contains(t, decodeRaw(t, w)["message"], "failed to name service hosts")
}

func TestServiceInventory_ListServiceHosts_OmittedProductMatchesAny(t *testing.T) {
	store := &mockServiceInventoryStore{
		listServiceHostsFn: func(
			_ context.Context, filters *db.ServiceHostFilters, _, _ int,
		) ([]db.ServiceHost, int64, error) {
			assert.Nil(t, filters.Product)
			assert.Nil(t, filters.Version)
			return nil, 0, nil
		},
	}

	w := serveServices(store, "/api/v1/services/hosts?service=http")

	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"data":[]`, "an empty list is [] on the wire, not null")
}

func TestServiceInventory_ListServiceHosts_BadRequest(t *testing.T) {
	for name, query := range map[string]string{
		"service missing":       "product=nginx",
		"service blank":         "service=+",
		"page not a number":     "service=ssh&page=x",
		"port out of range":     "service=ssh&port=65536",
		"unknown protocol":      "service=ssh&protocol=icmp",
		"network_id not a UUID": "service=ssh&network_id=1",
	} {
		t.Run(name, func(t *testing.T) {
			w := serveServices(&mockServiceInventoryStore{}, "/api/v1/services/hosts?"+query)

			require.Equal(t, http.StatusBadRequest, w.Code)
			assert.NotEmpty(t, decodeRaw(t, w)["message"])
		})
	}
}

func TestServiceInventory_ListServiceHosts_StoreError(t *testing.T) {
	store := &mockServiceInventoryStore{
		listServiceHostsFn: func(context.Context, *db.ServiceHostFilters, int, int) ([]db.ServiceHost, int64, error) {
			return nil, 0, fmt.Errorf("connection refused")
		},
	}

	w := serveServices(store, "/api/v1/services/hosts?service=ssh")

	require.Equal(t, http.StatusInternalServerError, w.Code)
	assert.Contains(t, decodeRaw(t, w)["message"], "failed to list service hosts")
}

// ── GET /services/summary ─────────────────────────────────────────────────────

func TestServiceInventory_GetServiceSummary_OK(t *testing.T) {
	networkID := uuid.New()
	store := &mockServiceInventoryStore{
		getServiceSummaryFn: func(_ context.Context, filters db.ServiceListFilters) (*db.ServiceSummary, error) {
			assert.Equal(t, db.ServiceListFilters{
				ServiceScope: db.ServiceScope{NetworkID: &networkID, NewDays: 14},
				Service:      "ssh", Product: "Open", Version: "9", Search: "shell",
			}, filters)
			return &db.ServiceSummary{
				OpenPorts: 80, Hosts: 36, Services: 15, Products: 9,
				Attention: db.ServiceAttentionCounts{
					Cleartext: 1, Database: 2, SingleHost: 4, New: 3, VersionSpread: 5,
				},
				VersionSpread: []db.ServiceVersionSpread{{
					Service: "ssh", Product: "OpenSSH", HostCount: 6,
					Versions: []db.ServiceVersionCount{{Version: "7.4p1", HostCount: 1}},
				}},
			}, nil
		},
	}

	w := serveServices(store, "/api/v1/services/summary?new_days=14&network_id="+networkID.String()+
		"&service=ssh&product=Open&version=9&search=+shell+&attention=new")

	require.Equal(t, http.StatusOK, w.Code)
	raw := decodeRaw(t, w)
	assert.EqualValues(t, 80, raw["open_ports"])
	assert.EqualValues(t, 36, raw["hosts"])
	assert.EqualValues(t, 15, raw["services"])
	assert.EqualValues(t, 9, raw["products"])
	assert.Equal(t, map[string]any{
		"all": 0.0, "cleartext": 1.0, "database": 2.0, "single_host": 4.0, "new": 3.0, "version_spread": 5.0,
	}, raw["attention"])
	spread, ok := raw["version_spread"].([]any)
	require.True(t, ok)
	require.Len(t, spread, 1)
	assert.Equal(t, map[string]any{
		"service": "ssh", "product": "OpenSSH", "host_count": 6.0, "ports": nil,
		"versions": []any{map[string]any{"version": "7.4p1", "host_count": 1.0}},
	}, spread[0])
}

func TestServiceInventory_GetServiceSummary_EmptySpreadIsArray(t *testing.T) {
	store := &mockServiceInventoryStore{
		getServiceSummaryFn: func(context.Context, db.ServiceListFilters) (*db.ServiceSummary, error) {
			return &db.ServiceSummary{}, nil
		},
	}

	w := serveServices(store, "/api/v1/services/summary")

	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"version_spread":[]`)
}

func TestServiceInventory_GetServiceSummary_BadRequest(t *testing.T) {
	for name, query := range map[string]string{
		"network_id not a UUID": "network_id=lan",
		"port out of range":     "port=-5",
		"unknown protocol":      "protocol=both",
		"new_days too large":    "new_days=365",
	} {
		t.Run(name, func(t *testing.T) {
			w := serveServices(&mockServiceInventoryStore{}, "/api/v1/services/summary?"+query)

			require.Equal(t, http.StatusBadRequest, w.Code)
			assert.NotEmpty(t, decodeRaw(t, w)["message"])
		})
	}
}

func TestServiceInventory_GetServiceSummary_StoreError(t *testing.T) {
	store := &mockServiceInventoryStore{
		getServiceSummaryFn: func(context.Context, db.ServiceListFilters) (*db.ServiceSummary, error) {
			return nil, fmt.Errorf("connection refused")
		},
	}

	w := serveServices(store, "/api/v1/services/summary")

	require.Equal(t, http.StatusInternalServerError, w.Code)
	assert.Contains(t, decodeRaw(t, w)["message"], "failed to summarize services")
}

func TestServiceReport(t *testing.T) {
	const path = "/api/v1/services/reports/"
	store := &mockServiceInventoryStore{}
	for _, query := range []string{"other", "ssh?page=-1", "web?sort_by=expires", "certificates?sort_order=up"} {
		assert.Equal(t, http.StatusBadRequest, serveServices(store, path+query).Code)
	}
	store.report = func(_ context.Context, f db.ReportFilters, offset, limit int) ([]db.ReportGroup, int64, error) {
		switch f.Kind {
		case db.ReportCertificates:
			assert.Equal(t, "expires", f.SortBy)
			assert.Equal(t, "asc", f.SortOrder)
			return nil, 0, nil
		case db.ReportSSH:
			return nil, 0, fmt.Errorf("read report")
		}
		assert.Equal(t, 25, offset)
		assert.Equal(t, 25, limit)
		assert.Equal(t, "sample", f.Search)
		assert.Equal(t, "host_count", f.SortBy)
		assert.Equal(t, "desc", f.SortOrder)
		return []db.ReportGroup{{Key: "row", Name: "Sample", Versions: []string{"1"}, HostCount: 1}}, 26, nil
	}
	w := serveServices(store, path+"web?search=sample&page=2&page_size=25")
	require.Equal(t, http.StatusOK, w.Code)
	raw := decodeRaw(t, w)
	assert.EqualValues(t, 26, raw["pagination"].(map[string]any)["total_items"])
	row := raw["data"].([]any)[0].(map[string]any)
	assert.Equal(t, "row", row["key"])
	assert.Equal(t, "Sample", row["name"])
	assert.Equal(t, []any{"1"}, row["versions"])
	assert.NotContains(t, row, "version")
	assert.NotContains(t, row, "devices")
	assert.EqualValues(t, 1, row["host_count"])
	assert.Equal(t, []any{}, decodeRaw(t, serveServices(store, path+"certificates"))["data"])
	assert.Equal(t, http.StatusInternalServerError, serveServices(store, path+"ssh").Code)
}

func TestCertificateReportCounts(t *testing.T) {
	const path = "/api/v1/services/reports/certificates"
	store := &mockServiceInventoryStore{
		certificateReport: func(_ context.Context, f db.ReportFilters, offset, limit int) (
			[]db.ReportGroup, int64, db.CertificateReportCounts, error,
		) {
			assert.Equal(t, db.CertificatesExpired, f.Expiry)
			assert.Equal(t, 25, offset)
			assert.Equal(t, 25, limit)
			return nil, 2, db.CertificateReportCounts{All: 31, Expired: 2, Next30Days: 1, Hosts: 7}, nil
		},
	}
	w := serveServices(store, path+"?expiry=expired&page=2&page_size=25")
	require.Equal(t, http.StatusOK, w.Code)
	raw := decodeRaw(t, w)
	assert.Equal(t, []any{}, raw["data"])
	assert.Equal(t, map[string]any{"all": 31.0, "expired": 2.0, "next_30_days": 1.0, "hosts": 7.0}, raw["counts"])
	assert.EqualValues(t, 2, raw["pagination"].(map[string]any)["total_items"])
	assert.Equal(t, http.StatusBadRequest, serveServices(store, path+"?expiry=unknown").Code)
	assert.Equal(t, http.StatusBadRequest, serveServices(store, "/api/v1/services/reports/web?expiry=expired").Code)
	store.certificateReport = func(context.Context, db.ReportFilters, int, int) (
		[]db.ReportGroup, int64, db.CertificateReportCounts, error,
	) {
		return nil, 0, db.CertificateReportCounts{}, fmt.Errorf("read certificates")
	}
	assert.Equal(t, http.StatusInternalServerError, serveServices(store, path).Code)
}

func TestReportDevices(t *testing.T) {
	id := uuid.New()
	key := strings.Repeat("a", 64)
	path := "/api/v1/services/reports/"
	store := &mockServiceInventoryStore{}
	for _, query := range []string{"other/" + key + "/devices", "ssh/invalid/devices",
		"web/" + key + "/devices?page=-1"} {
		assert.Equal(t, http.StatusBadRequest, serveServices(store, path+query).Code)
	}
	store.devices = func(_ context.Context, kind, k string, offset, limit int) ([]db.ReportDevice, int64, error) {
		assert.Equal(t, key, k)
		if kind == "ssh" {
			return nil, 0, fmt.Errorf("load devices")
		}
		if kind == "certificates" {
			return nil, 0, nil
		}
		assert.Equal(t, 25, offset)
		assert.Equal(t, 25, limit)
		return []db.ReportDevice{{HostID: id, Endpoints: []db.ReportEndpoint{
			{HostID: id, Address: "192.0.2.1", Port: 80, Title: "Sample"},
		}}}, 26, nil
	}
	h := NewServiceInventoryHandler(store, createTestLogger()).WithHostNames(
		services.NewHostNamer(stubHostIdentities{hosts: []*db.Host{ptrNamedHost(id)}}, nil))
	router := mux.NewRouter()
	router.HandleFunc(path+"{kind}/{key}/devices", h.ListReportDevices)
	w := httptest.NewRecorder()
	router.ServeHTTP(w,
		httptest.NewRequest(http.MethodGet, path+"web/"+key+"/devices?page=2&page_size=25", http.NoBody))
	require.Equal(t, http.StatusOK, w.Code)
	raw := decodeRaw(t, w)
	assert.EqualValues(t, 26, raw["pagination"].(map[string]any)["total_items"])
	device := raw["data"].([]any)[0].(map[string]any)
	assert.Equal(t, "new.example.test", device["display_name"])
	assert.Equal(t, id.String(), device["host_id"])
	ep := device["endpoints"].([]any)[0].(map[string]any)
	assert.Equal(t, "192.0.2.1", ep["address"])
	assert.EqualValues(t, 80, ep["port"])
	assert.Equal(t, "Sample", ep["title"])
	assert.Equal(t, "", ep["version"])
	assert.Equal(t, "", ep["redirect"])

	assert.Equal(t, []any{}, decodeRaw(t, serveServices(store, path+"certificates/"+key+"/devices"))["data"])
	assert.Equal(t, http.StatusInternalServerError, serveServices(store, path+"ssh/"+key+"/devices").Code)
}
