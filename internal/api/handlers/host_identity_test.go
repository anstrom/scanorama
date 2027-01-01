package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/db"
	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/metrics"
	"github.com/anstrom/scanorama/internal/services"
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

// The list and the detail view load a host's names differently; they must
// still show the same one.
func TestHostHandler_ListAndGetHostAgreeOnDisplayName(t *testing.T) {
	const (
		zoneName = "k8s-node-1.lab.local"
		sysName  = "core-sw"
		mdnsName = "printer.local"
		custom   = "My switch"
	)
	str := func(s string) *string { return &s }
	tests := map[string]struct {
		custom, mdns, snmp, zone *string
		wantName, wantSource     string
	}{
		"snmp beats dns_zone":         {snmp: str(sysName), zone: str(zoneName), wantName: sysName, wantSource: "snmp"},
		"dns_zone beats ptr":          {zone: str(zoneName), wantName: zoneName, wantSource: "dns_zone"},
		"an empty sysName is no name": {snmp: str(""), zone: str(zoneName), wantName: zoneName, wantSource: "dns_zone"},
		"an unusable sysName is passed over": {
			snmp: str("bad\x01name"), zone: str(zoneName), wantName: zoneName, wantSource: "dns_zone",
		},
		"mdns beats snmp and dns_zone": {
			mdns: str(mdnsName), snmp: str(sysName), zone: str(zoneName), wantName: "printer", wantSource: "mdns",
		},
		"custom beats every source": {
			custom: str(custom), mdns: str(mdnsName), snmp: str(sysName), zone: str(zoneName),
			wantName: custom, wantSource: "custom",
		},
		"ptr without either": {wantName: "host.example.com", wantSource: "ptr"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			h, store, ctrl := newHostHandlerWithMock(t)
			defer ctrl.Finish()
			hostID := uuid.New()
			collected := time.Now()

			// What GetHost loads: the row, SNMP data and zone records.
			detail := makeHost(hostID, "10.0.0.5")
			detail.CustomName, detail.MDNSName = tc.custom, tc.mdns
			zoneRecords := make([]*db.HostDNSRecord, 0, 1)
			mockDB, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer mockDB.Close()
			snmpRows := sqlmock.NewRows([]string{
				"host_id", "sys_name", "sys_descr", "sys_location", "sys_contact", "sys_uptime",
				"if_count", "interfaces", "community", "collected_at", "sys_object_id",
			})
			// What ListHosts loads: the same row with the names attached.
			listed := *detail
			if tc.snmp != nil {
				snmpRows.AddRow(hostID, *tc.snmp, nil, nil, nil, nil, nil, []byte("[]"), nil, collected, nil)
				listed.SNMPName = &db.HostSNMPName{SysName: *tc.snmp, CollectedAt: collected}
			}
			if tc.zone != nil {
				zoneRecords = append(zoneRecords, hostZoneRecord(hostID, *tc.zone, "A", "10.0.0.5"))
				listed.DNSZoneNames = []db.HostDNSZoneName{{FQDN: *tc.zone, RecordType: "A", ZoneName: "lab.local"}}
			}
			mock.ExpectQuery("FROM host_snmp_data").WithArgs(hostID).WillReturnRows(snmpRows)
			h.WithSNMPRepository(db.NewSNMPRepository(&db.DB{DB: sqlx.NewDb(mockDB, "sqlmock")})).
				WithDNSZoneRepository(&mockHostDNSZoneRecordLister{
					listFn: func(context.Context, uuid.UUID) ([]*db.HostDNSRecord, error) { return zoneRecords, nil },
				})
			store.EXPECT().GetHost(gomock.Any(), hostID).Return(detail, nil)
			store.EXPECT().ListHosts(gomock.Any(), gomock.Any(), 0, gomock.Any()).
				Return([]*db.Host{&listed}, int64(1), nil)

			got := getHostJSON(t, h, hostID)
			w := httptest.NewRecorder()
			h.ListHosts(w, httptest.NewRequest(http.MethodGet, "/api/v1/hosts", http.NoBody))
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			var page map[string]any
			require.NoError(t, json.NewDecoder(w.Body).Decode(&page))
			row := page["data"].([]any)[0].(map[string]any)

			for view, raw := range map[string]map[string]any{"detail": got, "list": row} {
				assert.Equal(t, tc.wantName, raw["display_name"], view)
				assert.Equal(t, tc.wantSource, raw["display_name_source"], view)
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

// The stored hostname and the PTR records name a host the same way in the
// list, the detail view and the response to a change, and the candidate table
// shows the hostname with its real source.
func TestHostHandler_HostnameSourceAgreesAcrossViews(t *testing.T) {
	const ptrA, ptrB = "a.example.com", "b.example.com"
	str := func(s string) *string { return &s }
	tests := map[string]struct {
		hostname, source     *string
		ptrs                 []string
		wantName, wantSource string
		wantTyped            []string // the manual candidates
	}{
		"manual hostname and PTR record": {
			hostname: str("nas"), source: str("manual"), ptrs: []string{ptrA},
			wantName: "nas", wantSource: "manual", wantTyped: []string{"nas"},
		},
		"NULL source and another PTR record": {
			hostname: str("old"), ptrs: []string{ptrA}, wantName: ptrA, wantSource: "ptr",
		},
		"NULL source without PTR records": {hostname: str("old"), wantName: "old", wantSource: "hostname"},
		"ptr source and two PTR records": {
			hostname: str(ptrB), source: str("ptr"), ptrs: []string{ptrA, ptrB}, wantName: ptrB, wantSource: "ptr",
		},
		"no hostname and two PTR records": {ptrs: []string{ptrA, ptrB}, wantName: ptrA, wantSource: "ptr"},
		"no hostname and no PTR record":   {wantName: "192.0.2.5", wantSource: "ip"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			h, store, ctrl := newHostHandlerWithMock(t)
			defer ctrl.Finish()
			hostID := uuid.New()
			host := makeHost(hostID, "192.0.2.5")
			host.Hostname, host.HostnameSource = tc.hostname, tc.source
			listed := *host
			listed.PTRNames = tc.ptrs

			mockDB, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer mockDB.Close()
			for range 2 { // the detail view and the change
				rows := sqlmock.NewRows([]string{"id", "host_id", "record_type", "value", "ttl", "resolved_at"}).
					AddRow(uuid.New(), hostID, "A", "192.0.2.5", nil, time.Now())
				for _, value := range tc.ptrs {
					rows.AddRow(uuid.New(), hostID, "PTR", value, nil, time.Now())
				}
				mock.ExpectQuery("FROM host_dns_records").WithArgs(hostID).WillReturnRows(rows)
			}
			h.WithDNSRepository(db.NewDNSRepository(&db.DB{DB: sqlx.NewDb(mockDB, "sqlmock")}))
			store.EXPECT().GetHost(gomock.Any(), hostID).Return(host, nil)
			store.EXPECT().ListHosts(gomock.Any(), gomock.Any(), 0, gomock.Any()).
				Return([]*db.Host{&listed}, int64(1), nil)
			store.EXPECT().UpdateHost(gomock.Any(), hostID, gomock.Any()).Return(host, nil)

			detail := getHostJSON(t, h, hostID)
			w := httptest.NewRecorder()
			h.ListHosts(w, httptest.NewRequest(http.MethodGet, "/api/v1/hosts", http.NoBody))
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			var page map[string]any
			require.NoError(t, json.NewDecoder(w.Body).Decode(&page))
			router, _ := routerWithID(http.MethodPut, "/api/v1/hosts/{id}", h.UpdateHost)
			w = httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/hosts/"+hostID.String(),
				strings.NewReader(`{"notes":"checked"}`)))
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			var changed map[string]any
			require.NoError(t, json.NewDecoder(w.Body).Decode(&changed))

			for view, raw := range map[string]map[string]any{
				"list": page["data"].([]any)[0].(map[string]any), "detail": detail, "change": changed,
			} {
				assert.Equal(t, tc.wantName, raw["display_name"], view)
				assert.Equal(t, tc.wantSource, raw["display_name_source"], view)
			}
			assert.ElementsMatch(t, tc.wantTyped, candidateNamesBySource(detail, "manual"))
			assert.ElementsMatch(t, tc.ptrs, candidateNamesBySource(detail, "ptr"))
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

// A certificate name DNS resolves to the host is its name in the list and
// the detail view, ahead of its mDNS name; each certificate name is listed
// once, unchecked ones with their reason.
func TestHostHandler_VerifiedCertNameIsDisplayName(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()
	hostID := uuid.New()
	mdns := "scanorama.local"
	detail := makeHost(hostID, "10.0.0.60")
	detail.MDNSName = &mdns

	mockDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer mockDB.Close()
	mock.ExpectQuery("FROM port_banners").WithArgs(hostID).WillReturnRows(sqlmock.NewRows([]string{
		"id", "host_id", "port", "protocol", "raw_banner", "service", "version", "http_title",
		"ssh_key_fingerprint", "http_status_code", "http_redirect", "http_response_headers", "scanned_at",
	}))
	checked := time.Now()
	certCols := []string{
		"id", "host_id", "port", "subject_cn", "sans", "issuer", "not_before", "not_after", "key_type",
		"tls_version", "cipher_suite", "raw_banner", "scanned_at", "dns_names", "dns_checked_at",
		"subject_organizations", "subject_units",
	}
	mock.ExpectQuery("FROM certificates").WithArgs(hostID).WillReturnRows(sqlmock.NewRows(certCols).
		AddRow(uuid.New(), hostID, 443, "scanorama.s6.example.com",
			"{scanorama.s6.example.com,scanorama.example.com}", nil, nil, nil, nil, nil, nil, nil, checked,
			"{scanorama.s6.example.com,scanorama.example.com}", checked, nil, nil).
		AddRow(uuid.New(), hostID, 8443, "new.example.com",
			"{}", nil, nil, nil, nil, nil, nil, nil, checked, "{}", nil, nil, nil))
	h.WithBannerRepository(db.NewBannerRepository(&db.DB{DB: sqlx.NewDb(mockDB, "sqlmock")}))

	listed := *detail
	listed.CertDNSNames = []string{"scanorama.s6.example.com", "scanorama.example.com"}
	store.EXPECT().GetHost(gomock.Any(), hostID).Return(detail, nil)
	store.EXPECT().ListHosts(gomock.Any(), gomock.Any(), 0, gomock.Any()).
		Return([]*db.Host{&listed}, int64(1), nil)

	got := getHostJSON(t, h, hostID)
	w := httptest.NewRecorder()
	h.ListHosts(w, httptest.NewRequest(http.MethodGet, "/api/v1/hosts", http.NoBody))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var page map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&page))
	row := page["data"].([]any)[0].(map[string]any)

	for view, raw := range map[string]map[string]any{"detail": got, "list": row} {
		assert.Equal(t, "scanorama.s6.example.com", raw["display_name"], view)
		assert.Equal(t, "cert", raw["display_name_source"], view)
	}

	type candidate struct{ name, reason string }
	var certs []candidate
	for _, c := range got["name_candidates"].([]any) {
		m := c.(map[string]any)
		if m["source"] == "cert" {
			reason, _ := m["not_usable_reason"].(string)
			certs = append(certs, candidate{m["name"].(string), reason})
		}
	}
	assert.Equal(t, []candidate{
		{"scanorama.s6.example.com", ""},
		{"scanorama.example.com", ""},
		{"new.example.com", "not looked up in DNS yet"},
	}, certs)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestCertSubjectsPreferVerifiedThenSAN(t *testing.T) {
	cn := "legacy.example.com"
	shared := "SHARED.example.com."
	certs := []*db.Certificate{
		{SubjectCN: &cn, SANs: []string{"node.example.com"}},
		{SubjectCN: &shared, SANs: []string{"shared.example.com"}, DNSNames: []string{"shared.example.com"}},
		{SANs: []string{"only.example.com"}},
	}
	got := certSubjectsFromCerts(certs)
	require.Len(t, got, 4)
	assert.Equal(t, "shared.example.com", got[0].Name)
	assert.True(t, got[0].ForwardMatchesIP)
	assert.Equal(t, "san", got[0].Kind)
	assert.Equal(t, "node.example.com", got[1].Name)
	assert.Equal(t, "legacy.example.com", got[2].Name)
	assert.Equal(t, "cn", got[2].Kind)
	assert.Equal(t, "only.example.com", got[3].Name)
}

type mockHostIdentities struct {
	preview func(uuid.UUID, db.HostDecision) (*db.HostDecisionPreview, error)
	resolve func([]uuid.UUID) (map[uuid.UUID]identity.HostIdentity, error)
	decide  func(uuid.UUID, identity.OperatorDecision) error
	history func(uuid.UUID, int, int) ([]services.DecisionRecord, int, error)
}

func (m mockHostIdentities) PreviewHostDecision(
	_ context.Context, id uuid.UUID, req db.HostDecision,
) (*db.HostDecisionPreview, error) {
	return m.preview(id, req)
}

func (m mockHostIdentities) Identities(
	_ context.Context, ids []uuid.UUID, _ time.Time,
) (map[uuid.UUID]identity.HostIdentity, error) {
	if m.resolve != nil {
		return m.resolve(ids)
	}
	found := make(map[uuid.UUID]identity.HostIdentity)
	for _, id := range ids {
		found[id] = (&identity.Resolver{}).Resolve(&identity.ResolverInput{}, time.Now()).Identity
	}
	return found, nil
}

func (m mockHostIdentities) Decide(
	_ context.Context, id uuid.UUID, d identity.OperatorDecision,
) (*identity.OperatorDecision, error) {
	return &d, m.decide(id, d)
}

func (m mockHostIdentities) History(
	_ context.Context, id uuid.UUID, _ time.Time, offset, limit int,
) ([]services.DecisionRecord, int, error) {
	return m.history(id, offset, limit)
}

func TestHostIdentityPage(t *testing.T) {
	for _, count := range []int{1, 50, 500} {
		h, hosts, _ := newHostHandlerWithMock(t)
		page := make([]*db.Host, count)
		ids := make([]uuid.UUID, count)
		for i := range page {
			ids[i] = uuid.New()
			page[i] = makeHost(ids[i], "192.0.2.1")
		}
		// Even if a page exceeds the HTTP cap, resolution remains a single batch.
		hosts.EXPECT().ListHosts(gomock.Any(), gomock.Any(), 0, 50).Return(page, int64(count), nil)
		calls := 0
		h.WithHostIdentities(mockHostIdentities{resolve: func(
			got []uuid.UUID,
		) (map[uuid.UUID]identity.HostIdentity, error) {
			calls++
			require.Equal(t, ids, got)
			out, err := (mockHostIdentities{}).Identities(t.Context(), got, time.Now())
			for id, view := range out {
				view.Hardware.DecisionIDs = []string{id.String()}
				out[id] = view
			}
			return out, err
		}})
		router := mux.NewRouter()
		router.HandleFunc("/hosts", h.ListHosts)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/hosts", nil))
		require.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, 1, calls)
		var response struct{ Data []map[string]any }
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
		require.Len(t, response.Data, count)
		for _, row := range response.Data {
			answer := row["identity"].(map[string]any)["hardware"].(map[string]any)
			assert.Equal(t, []any{row["id"]}, answer["decision_ids"])
		}
	}
}

func TestHostsRequireIdentity(t *testing.T) {
	h, hosts, _ := newHostHandlerWithMock(t)
	host := makeHost(uuid.New(), "192.0.2.1")
	router := mux.NewRouter()
	router.HandleFunc("/hosts", h.ListHosts)
	router.HandleFunc("/hosts/{id}", h.GetHost)
	for _, tc := range []struct {
		err          error
		list, detail int
	}{
		{services.ErrIdentityCatalogUnavailable, 503, 503},
		{services.ErrHostRepositoryUnavailable, 503, 503},
		{fmt.Errorf("hidden"), 500, 500},
		{nil, 200, 404}, // the host was deleted since it was read
	} {
		h.WithHostIdentities(mockHostIdentities{resolve: func(
			[]uuid.UUID,
		) (map[uuid.UUID]identity.HostIdentity, error) {
			return nil, tc.err
		}})
		hosts.EXPECT().ListHosts(gomock.Any(), gomock.Any(), 0, 50).Return([]*db.Host{host}, int64(1), nil)
		hosts.EXPECT().GetHost(gomock.Any(), host.ID).Return(host, nil)
		for path, status := range map[string]int{"/hosts": tc.list, "/hosts/" + host.ID.String(): tc.detail} {
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
			assert.Equal(t, status, w.Code)
			assert.NotContains(t, w.Body.String(), "hidden")
			assert.NotContains(t, w.Body.String(), host.IPAddress.String(), "no host without its identity")
			if status == http.StatusOK {
				assert.Contains(t, w.Body.String(), `"data":[]`)
			}
		}
	}
}

// The change is stored by then, so the log tells of it.
func TestHostChangeWithoutIdentity(t *testing.T) {
	_, hosts, _ := newHostHandlerWithMock(t)
	var log bytes.Buffer
	h := NewHostHandler(hosts, slog.New(slog.NewTextHandler(&log, nil)), metrics.NewRegistry()).
		WithHostIdentities(mockHostIdentities{resolve: func(
			[]uuid.UUID,
		) (map[uuid.UUID]identity.HostIdentity, error) {
			return nil, services.ErrHostRepositoryUnavailable
		}})
	host := makeHost(uuid.New(), "192.0.2.1")
	hosts.EXPECT().CreateHost(gomock.Any(), gomock.Any()).Return(host, nil)
	w := httptest.NewRecorder()
	h.CreateHost(w, httptest.NewRequest(http.MethodPost, "/hosts", strings.NewReader(`{"ip_address":"192.0.2.1"}`)))
	assert.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), host.ID.String(), "no host without its identity")
	assert.Contains(t, log.String(), "Host created successfully")
	assert.Contains(t, log.String(), host.ID.String())

	log.Reset()
	hosts.EXPECT().UpdateHost(gomock.Any(), host.ID, gomock.Any()).Return(host, nil)
	router, _ := routerWithID(http.MethodPut, "/hosts/{id}", h.UpdateHost)
	w = httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/hosts/"+host.ID.String(),
		strings.NewReader(`{"notes":"checked"}`)))
	assert.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
	assert.Contains(t, log.String(), "Host updated successfully")
	assert.Contains(t, log.String(), host.ID.String())
}

func TestGetHostEmptyLinkedHosts(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()
	id := uuid.New()
	host := makeHost(id, "192.0.2.1")
	store.EXPECT().GetHost(gomock.Any(), id).Return(host, nil)
	assert.Equal(t, []any{}, getHostJSON(t, h, id)["linked_hosts"])
	list, err := json.Marshal(h.hostToResponse(host))
	require.NoError(t, err)
	assert.NotContains(t, string(list), "linked_hosts")
}

type linkedPlatform struct {
	peers   []db.LinkedHost
	members []db.KubernetesMember
}

func (linkedPlatform) HostPlatform(context.Context, []uuid.UUID) (map[uuid.UUID]db.HostPlatform, error) {
	return nil, nil
}

func (p linkedPlatform) KubernetesMembers(context.Context, uuid.UUID) ([]db.KubernetesMember, error) {
	return p.members, nil
}

func (p linkedPlatform) LinkedHosts(context.Context, uuid.UUID) ([]db.LinkedHost, error) {
	return p.peers, nil
}

func TestGetKubernetesAddress(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()
	id, peer := uuid.New(), uuid.New()
	host := makeHost(id, "192.0.2.1")
	host.IsVIP, host.VIPOrigin, host.KubernetesRole = true, "detected", "cluster_address"
	store.EXPECT().GetHost(gomock.Any(), id).Return(host, nil)
	h.WithHostPlatform(linkedPlatform{members: []db.KubernetesMember{
		{LinkedHost: db.LinkedHost{ID: id, IPAddress: "192.0.2.1"}, Role: "cluster_address"},
		{LinkedHost: db.LinkedHost{ID: peer, IPAddress: "192.0.2.2"}, Role: "control_plane", Answers: true},
	}})
	h.WithHostNames(services.NewHostNamer(stubHostIdentities{hosts: []*db.Host{ptrNamedHost(id)}}, nil))
	raw := getHostJSON(t, h, id)
	assert.Equal(t, "detected", raw["vip_origin"])
	assert.Equal(t, "cluster_address", raw["kubernetes_role"])
	cluster := raw["kubernetes"].(map[string]any)
	assert.Equal(t, "new.example.test", cluster["name"])
	assert.Len(t, cluster["members"], 1)
	assert.Equal(t, peer.String(), cluster["answering_node"].(map[string]any)["id"])
}

func TestGetHostLinkedNames(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()
	id, peer := uuid.New(), uuid.New()
	store.EXPECT().GetHost(gomock.Any(), id).Return(makeHost(id, "192.0.2.1"), nil)
	h.WithHostPlatform(linkedPlatform{peers: []db.LinkedHost{{ID: peer, IPAddress: "198.51.100.2"}}})
	h.WithHostNames(services.NewHostNamer(stubHostIdentities{hosts: []*db.Host{ptrNamedHost(peer)}}, nil))
	raw := getHostJSON(t, h, id)
	assert.Equal(t, []any{map[string]any{
		"id": peer.String(), "ip_address": "198.51.100.2", "display_name": "new.example.test",
	}}, raw["linked_hosts"])
	assert.NotEqual(t, "new.example.test", raw["display_name"])
}

func TestHostHandler_ListHosts_OtherNames(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()
	plain := makeHost(uuid.New(), "192.0.2.1")
	plain.Hostname = new("main.example.test")
	plain.MDNSName = new("invalid.example.test")
	plain.PTRNames = []string{"MAIN.example.test."}
	one := makeHost(uuid.New(), "192.0.2.2")
	one.Hostname = new("stored.example.test")
	one.HostnameSource = nil
	one.CustomName = new("Desk")
	many := makeHost(uuid.New(), "192.0.2.3")
	many.Hostname = new("reverse.example.test")
	many.CustomName = new("Lab")
	many.CertDNSNames = []string{"web.example.test"}
	many.DNSZoneNames = []db.HostDNSZoneName{{FQDN: "WEB.example.test.", RecordType: "CNAME"}}
	many.PTRNames = []string{"Web.example.test.", "web.example.test"}
	store.EXPECT().ListHosts(gomock.Any(), gomock.Any(), 0, gomock.Any()).
		Return([]*db.Host{plain, one, many}, int64(3), nil)

	w := httptest.NewRecorder()
	h.ListHosts(w, httptest.NewRequest(http.MethodGet, "/api/v1/hosts", http.NoBody))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	rows := raw["data"].([]any)
	require.Len(t, rows, 3)
	assert.NotContains(t, rows[0], "other_names")
	assert.Equal(t, []any{
		map[string]any{"name": "stored.example.test", "sources": []any{"hostname"}},
	}, rows[1].(map[string]any)["other_names"])
	assert.Equal(t, []any{
		map[string]any{"name": "web.example.test", "sources": []any{"cert", "dns_zone", "ptr"}},
		map[string]any{"name": "reverse.example.test", "sources": []any{"ptr"}},
	}, rows[2].(map[string]any)["other_names"])
}
