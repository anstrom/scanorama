package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/db"
	apierrors "github.com/anstrom/scanorama/internal/errors"
)

type mockHostDNSZoneRecordLister struct {
	listFn func(ctx context.Context, hostID uuid.UUID) ([]*db.HostDNSRecord, error)
}

func (m *mockHostDNSZoneRecordLister) ListHostDNSRecords(
	ctx context.Context, hostID uuid.UUID,
) ([]*db.HostDNSRecord, error) {
	return m.listFn(ctx, hostID)
}

func hostZoneRecord(hostID uuid.UUID, fqdn, rtype, value string) *db.HostDNSRecord {
	ip := "10.0.0.5"
	return &db.HostDNSRecord{
		DNSZoneRecord: db.DNSZoneRecord{
			ID: uuid.New(), ZoneID: uuid.New(), FQDN: fqdn, RecordType: rtype, Value: value,
			ResolvedIP: &ip, TTL: 300, HostID: &hostID, LastSeen: time.Now(),
		},
		ZoneName:  "lab.local",
		ZoneLabel: "Lab",
	}
}

func getHostJSON(t *testing.T, h *HostHandler, hostID uuid.UUID) map[string]any {
	t.Helper()
	router, _ := routerWithID(http.MethodGet, "/api/v1/hosts/{id}", h.GetHost)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts/"+hostID.String(), http.NoBody)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	return raw
}

func candidateNamesBySource(raw map[string]any, source string) []string {
	names := []string{}
	cs, _ := raw["name_candidates"].([]any)
	for _, c := range cs {
		m, _ := c.(map[string]any)
		if m["source"] == source {
			names = append(names, m["name"].(string))
		}
	}
	return names
}

func TestHostHandler_GetHost_DNSZoneIdentity(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()
	hostID := uuid.New()
	store.EXPECT().GetHost(gomock.Any(), hostID).Return(makeHost(hostID, "10.0.0.5"), nil)
	var gotID uuid.UUID
	h.WithDNSZoneRepository(&mockHostDNSZoneRecordLister{
		listFn: func(_ context.Context, id uuid.UUID) ([]*db.HostDNSRecord, error) {
			gotID = id
			return []*db.HostDNSRecord{
				hostZoneRecord(hostID, "grafana.lab.local", "CNAME", "k8s-node-1.lab.local"),
				hostZoneRecord(hostID, "*.apps.lab.local", "A", "10.0.0.5"),
				hostZoneRecord(hostID, "k8s-node-1.lab.local", "A", "10.0.0.5"),
			}, nil
		},
	})

	raw := getHostJSON(t, h, hostID)

	assert.Equal(t, hostID, gotID)
	// The A record beats both the CNAME alias and the PTR hostname.
	assert.Equal(t, "k8s-node-1.lab.local", raw["display_name"])
	assert.Equal(t, "dns_zone", raw["display_name_source"])
	assert.Equal(t,
		[]string{"*.apps.lab.local", "k8s-node-1.lab.local", "grafana.lab.local"},
		candidateNamesBySource(raw, "dns_zone"))
	assert.Equal(t, []string{"host.example.com"}, candidateNamesBySource(raw, "ptr"))

	for _, c := range raw["name_candidates"].([]any) {
		m := c.(map[string]any)
		if m["name"] == "*.apps.lab.local" {
			assert.Equal(t, false, m["usable"])
			assert.Equal(t, "wildcard DNS record", m["not_usable_reason"])
		}
	}

	records, ok := raw["dns_zone_records"].([]any)
	require.True(t, ok, "dns_zone_records must be present")
	require.Len(t, records, 3)
	first := records[0].(map[string]any)
	assert.Equal(t, "grafana.lab.local", first["fqdn"])
	assert.Equal(t, "CNAME", first["record_type"])
	assert.Equal(t, "k8s-node-1.lab.local", first["value"])
	assert.Equal(t, "lab.local", first["zone_name"])
	assert.Equal(t, "Lab", first["zone_label"])
	assert.Equal(t, "10.0.0.5", first["resolved_ip"])
	assert.Equal(t, hostID.String(), first["host_id"])
}

func TestHostHandler_GetHost_DNSZoneLookupErrorFallsBack(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()
	hostID := uuid.New()
	store.EXPECT().GetHost(gomock.Any(), hostID).Return(makeHost(hostID, "10.0.0.5"), nil)
	h.WithDNSZoneRepository(&mockHostDNSZoneRecordLister{
		listFn: func(context.Context, uuid.UUID) ([]*db.HostDNSRecord, error) {
			return nil, errors.New("db down")
		},
	})

	raw := getHostJSON(t, h, hostID)

	assert.NotContains(t, raw, "dns_zone_records")
	assert.Equal(t, "host.example.com", raw["display_name"])
	assert.Equal(t, "ptr", raw["display_name_source"])
}

func TestHostHandler_GetHost_NoDNSZoneRecordsOmitsField(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()
	hostID := uuid.New()
	store.EXPECT().GetHost(gomock.Any(), hostID).Return(makeHost(hostID, "10.0.0.5"), nil)
	h.WithDNSZoneRepository(&mockHostDNSZoneRecordLister{
		listFn: func(context.Context, uuid.UUID) ([]*db.HostDNSRecord, error) {
			return make([]*db.HostDNSRecord, 0), nil
		},
	})

	raw := getHostJSON(t, h, hostID)

	assert.NotContains(t, raw, "dns_zone_records")
	assert.Equal(t, "ptr", raw["display_name_source"])
	assert.Empty(t, candidateNamesBySource(raw, "dns_zone"))
}

func TestHostHandler_GetHost_NotFoundWithDNSZoneRepo(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()
	hostID := uuid.New()
	store.EXPECT().GetHost(gomock.Any(), hostID).
		Return(nil, apierrors.NewScanError(apierrors.CodeNotFound, "host not found"))
	h.WithDNSZoneRepository(&mockHostDNSZoneRecordLister{
		listFn: func(context.Context, uuid.UUID) ([]*db.HostDNSRecord, error) {
			t.Fatal("zone records must not load for a missing host")
			return nil, nil
		},
	})

	router, _ := routerWithID(http.MethodGet, "/api/v1/hosts/{id}", h.GetHost)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts/"+hostID.String(), http.NoBody)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestHostHandler_ListHosts_DNSZoneDisplayNameAndSearch(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()
	host := makeHost(uuid.New(), "10.0.0.5")
	host.DNSZoneNames = []db.HostDNSZoneName{
		{FQDN: "grafana.lab.local", RecordType: "CNAME", ZoneName: "lab.local"},
		{FQDN: "k8s-node-1.lab.local", RecordType: "A", ZoneName: "lab.local"},
	}
	plain := makeHost(uuid.New(), "10.0.0.6")
	var gotFilters *db.HostFilters
	store.EXPECT().ListHosts(gomock.Any(), gomock.Any(), 0, gomock.Any()).
		DoAndReturn(func(_ context.Context, f *db.HostFilters, _, _ int) ([]*db.Host, int64, error) {
			gotFilters = f
			return []*db.Host{host, plain}, int64(2), nil
		})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts?search=grafana.lab", http.NoBody)
	w := httptest.NewRecorder()
	h.ListHosts(w, req)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NotNil(t, gotFilters)
	assert.Equal(t, "grafana.lab", gotFilters.Search)

	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	rows := raw["data"].([]any)
	require.Len(t, rows, 2)
	first := rows[0].(map[string]any)
	assert.Equal(t, "k8s-node-1.lab.local", first["display_name"])
	assert.Equal(t, "dns_zone", first["display_name_source"])
	assert.NotContains(t, first, "dns_zone_records", "list rows carry no zone records")
	second := rows[1].(map[string]any)
	assert.Equal(t, "ptr", second["display_name_source"])
}
