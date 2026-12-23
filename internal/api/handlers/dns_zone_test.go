package handlers

import (
	"context"
	"encoding/json"
	stderrors "errors"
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

	appcrypto "github.com/anstrom/scanorama/internal/crypto"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/services"
)

// mockDNSZoneServicer wires only the methods a test needs.
type mockDNSZoneServicer struct {
	syncFn        func(ctx context.Context, id uuid.UUID) (*services.DNSZoneSyncSummary, error)
	listRecordsFn func(ctx context.Context, id uuid.UUID, f db.DNSZoneRecordFilter,
		offset, limit int) ([]*db.DNSZoneRecord, int64, error)
	deleteFn func(ctx context.Context, id uuid.UUID) error
	getFn    func(ctx context.Context, id uuid.UUID) (*db.DNSZone, error)
	listFn   func(ctx context.Context, f db.DNSZoneFilter) ([]*db.DNSZone, error)
	createFn func(ctx context.Context, in db.DNSZoneInput) (*db.DNSZone, error)
	updateFn func(ctx context.Context, id uuid.UUID, in db.DNSZoneInput) (*db.DNSZone, error)
}

func (m *mockDNSZoneServicer) ListZones(ctx context.Context, f db.DNSZoneFilter) ([]*db.DNSZone, error) {
	return m.listFn(ctx, f)
}
func (m *mockDNSZoneServicer) CreateZone(ctx context.Context, in db.DNSZoneInput) (*db.DNSZone, error) {
	return m.createFn(ctx, in)
}
func (m *mockDNSZoneServicer) GetZone(ctx context.Context, id uuid.UUID) (*db.DNSZone, error) {
	return m.getFn(ctx, id)
}
func (m *mockDNSZoneServicer) UpdateZone(ctx context.Context, id uuid.UUID, in db.DNSZoneInput) (*db.DNSZone, error) {
	return m.updateFn(ctx, id, in)
}
func (m *mockDNSZoneServicer) DeleteZone(ctx context.Context, id uuid.UUID) error {
	return m.deleteFn(ctx, id)
}
func (m *mockDNSZoneServicer) SyncZone(ctx context.Context, id uuid.UUID) (*services.DNSZoneSyncSummary, error) {
	return m.syncFn(ctx, id)
}
func (m *mockDNSZoneServicer) ListRecords(
	ctx context.Context, id uuid.UUID, f db.DNSZoneRecordFilter, offset, limit int,
) ([]*db.DNSZoneRecord, int64, error) {
	return m.listRecordsFn(ctx, id, f, offset, limit)
}

// serveDNSZones sends a request through a router that mirrors setupDNSZoneRoutes.
func serveDNSZones(t *testing.T, svc DNSZoneServicer, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	h := NewDNSZoneHandler(svc, createTestLogger())
	r := mux.NewRouter()
	r.HandleFunc("/dns-zones", h.ListDNSZones).Methods("GET")
	r.HandleFunc("/dns-zones", h.CreateDNSZone).Methods("POST")
	r.HandleFunc("/dns-zones/{id}", h.GetDNSZone).Methods("GET")
	r.HandleFunc("/dns-zones/{id}", h.UpdateDNSZone).Methods("PUT")
	r.HandleFunc("/dns-zones/{id}", h.DeleteDNSZone).Methods("DELETE")
	r.HandleFunc("/dns-zones/{id}/sync", h.SyncDNSZone).Methods("POST")
	r.HandleFunc("/dns-zones/{id}/records", h.ListDNSZoneRecords).Methods("GET")

	var req *http.Request
	if body != "" {
		req = httptest.NewRequest(method, target, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	} else {
		req = httptest.NewRequest(method, target, http.NoBody)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func decodeMap(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	return raw
}

func sampleZone() *db.DNSZone {
	serial := int64(7)
	return &db.DNSZone{
		ID: uuid.New(), Name: "lab", ZoneName: "lab.example.com", Provider: db.DNSZoneProviderAXFR,
		Config:    db.DNSZoneConfig{Server: "ns1.lab:53", TSIGName: "xfr"},
		HasSecret: true, Enabled: true, SyncIntervalMinutes: 60, LastSerial: &serial,
		LastRecordCount: 12, LastMatchedHosts: 3, CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
}

func TestDNSZoneHandler_List(t *testing.T) {
	t.Run("200 with zones and no secret", func(t *testing.T) {
		zone := sampleZone()
		zone.CredentialError = db.ErrDNSZoneSecretDecrypt.Error()
		svc := &mockDNSZoneServicer{listFn: func(context.Context, db.DNSZoneFilter) ([]*db.DNSZone, error) {
			return []*db.DNSZone{zone}, nil
		}}
		w := serveDNSZones(t, svc, "GET", "/dns-zones", "")
		require.Equal(t, http.StatusOK, w.Code)
		raw := decodeMap(t, w)
		zones := raw["zones"].([]any)
		require.Len(t, zones, 1)
		z := zones[0].(map[string]any)
		assert.NotContains(t, z, "secret")
		assert.NotContains(t, z, "secret_enc")
		assert.Equal(t, "lab.example.com", z["zone_name"])
		assert.Equal(t, true, z["has_secret"])
		assert.Contains(t, z["credential_error"], "re-enter")
		assert.Equal(t, float64(60), z["sync_interval_minutes"])
		assert.Equal(t, float64(12), z["last_record_count"])
		assert.Equal(t, float64(3), z["last_matched_hosts"])
		assert.Equal(t, float64(7), z["last_serial"])
		assert.Equal(t, "xfr", z["config"].(map[string]any)["tsig_name"])
	})

	t.Run("empty list is []", func(t *testing.T) {
		svc := &mockDNSZoneServicer{listFn: func(context.Context, db.DNSZoneFilter) ([]*db.DNSZone, error) {
			return make([]*db.DNSZone, 0), nil
		}}
		w := serveDNSZones(t, svc, "GET", "/dns-zones", "")
		require.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, "{\"zones\":[]}\n", w.Body.String())
	})

	t.Run("network_id filter", func(t *testing.T) {
		nid := uuid.New()
		svc := &mockDNSZoneServicer{listFn: func(_ context.Context, f db.DNSZoneFilter) ([]*db.DNSZone, error) {
			require.NotNil(t, f.NetworkID)
			assert.Equal(t, nid, *f.NetworkID)
			return make([]*db.DNSZone, 0), nil
		}}
		w := serveDNSZones(t, svc, "GET", "/dns-zones?network_id="+nid.String(), "")
		assert.Equal(t, http.StatusOK, w.Code)
	})

	t.Run("400 bad network_id", func(t *testing.T) {
		w := serveDNSZones(t, &mockDNSZoneServicer{}, "GET", "/dns-zones?network_id=nope", "")
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("500", func(t *testing.T) {
		svc := &mockDNSZoneServicer{listFn: func(context.Context, db.DNSZoneFilter) ([]*db.DNSZone, error) {
			return nil, stderrors.New("db down")
		}}
		w := serveDNSZones(t, svc, "GET", "/dns-zones", "")
		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

func TestDNSZoneHandler_Create(t *testing.T) {
	t.Run("201 with defaults applied and secret passed through", func(t *testing.T) {
		var got db.DNSZoneInput
		svc := &mockDNSZoneServicer{createFn: func(_ context.Context, in db.DNSZoneInput) (*db.DNSZone, error) {
			got = in
			return sampleZone(), nil
		}}
		body := `{"name":"lab","zone_name":"lab.example.com","provider":"axfr",
			"config":{"server":"ns1.lab","tsig_name":"xfr"},"secret":"c2VjcmV0"}`
		w := serveDNSZones(t, svc, "POST", "/dns-zones", body)
		require.Equal(t, http.StatusCreated, w.Code)
		assert.True(t, got.Enabled, "enabled defaults to true")
		assert.Equal(t, 60, got.SyncIntervalMinutes, "interval defaults to 60")
		assert.Equal(t, "c2VjcmV0", got.Secret)
		assert.Equal(t, "ns1.lab", got.Config.Server)
		assert.NotContains(t, w.Body.String(), "c2VjcmV0")
		assert.Equal(t, true, decodeMap(t, w)["has_secret"])
	})

	t.Run("explicit enabled false and manual-only interval", func(t *testing.T) {
		var got db.DNSZoneInput
		svc := &mockDNSZoneServicer{createFn: func(_ context.Context, in db.DNSZoneInput) (*db.DNSZone, error) {
			got = in
			return sampleZone(), nil
		}}
		w := serveDNSZones(t, svc, "POST", "/dns-zones",
			`{"name":"lab","zone_name":"z","provider":"axfr","enabled":false,"sync_interval_minutes":0}`)
		require.Equal(t, http.StatusCreated, w.Code)
		assert.False(t, got.Enabled)
		assert.Equal(t, 0, got.SyncIntervalMinutes)
	})

	t.Run("400 malformed body", func(t *testing.T) {
		w := serveDNSZones(t, &mockDNSZoneServicer{}, "POST", "/dns-zones", `{"name":`)
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("400 unknown config field", func(t *testing.T) {
		w := serveDNSZones(t, &mockDNSZoneServicer{}, "POST", "/dns-zones",
			`{"name":"lab","zone_name":"z","provider":"azure_dns","config":{"arm_endpoint":"x"}}`)
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("400 validation from the service", func(t *testing.T) {
		svc := &mockDNSZoneServicer{createFn: func(context.Context, db.DNSZoneInput) (*db.DNSZone, error) {
			return nil, errors.NewScanError(errors.CodeValidation, "config.server is required")
		}}
		w := serveDNSZones(t, svc, "POST", "/dns-zones", `{"name":"lab","zone_name":"z","provider":"axfr"}`)
		require.Equal(t, http.StatusBadRequest, w.Code)
		assert.Equal(t, "config.server is required", decodeMap(t, w)["message"])
	})

	t.Run("409 duplicate name", func(t *testing.T) {
		svc := &mockDNSZoneServicer{createFn: func(context.Context, db.DNSZoneInput) (*db.DNSZone, error) {
			return nil, errors.NewDatabaseError(errors.CodeConflict, "Resource already exists")
		}}
		w := serveDNSZones(t, svc, "POST", "/dns-zones", `{"name":"lab","zone_name":"z","provider":"axfr"}`)
		assert.Equal(t, http.StatusConflict, w.Code)
	})
}

func TestDNSZoneHandler_GetUpdateDelete(t *testing.T) {
	id := uuid.New()
	notFound := errors.ErrNotFound("dns_zone")

	t.Run("get 200", func(t *testing.T) {
		svc := &mockDNSZoneServicer{getFn: func(_ context.Context, got uuid.UUID) (*db.DNSZone, error) {
			assert.Equal(t, id, got)
			return sampleZone(), nil
		}}
		w := serveDNSZones(t, svc, "GET", "/dns-zones/"+id.String(), "")
		require.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, "lab", decodeMap(t, w)["name"])
	})

	t.Run("get 400 bad id", func(t *testing.T) {
		w := serveDNSZones(t, &mockDNSZoneServicer{}, "GET", "/dns-zones/not-a-uuid", "")
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("get 404", func(t *testing.T) {
		svc := &mockDNSZoneServicer{getFn: func(context.Context, uuid.UUID) (*db.DNSZone, error) {
			return nil, notFound
		}}
		w := serveDNSZones(t, svc, "GET", "/dns-zones/"+id.String(), "")
		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("update 200 passes clear_secret", func(t *testing.T) {
		var got db.DNSZoneInput
		svc := &mockDNSZoneServicer{updateFn: func(
			_ context.Context, _ uuid.UUID, in db.DNSZoneInput,
		) (*db.DNSZone, error) {
			got = in
			return sampleZone(), nil
		}}
		w := serveDNSZones(t, svc, "PUT", "/dns-zones/"+id.String(),
			`{"name":"lab","zone_name":"z","provider":"axfr","clear_secret":true}`)
		require.Equal(t, http.StatusOK, w.Code)
		assert.True(t, got.ClearSecret)
		assert.Empty(t, got.Secret)
	})

	t.Run("update 400 bad body", func(t *testing.T) {
		w := serveDNSZones(t, &mockDNSZoneServicer{}, "PUT", "/dns-zones/"+id.String(), `[]`)
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("update 404", func(t *testing.T) {
		svc := &mockDNSZoneServicer{updateFn: func(context.Context, uuid.UUID, db.DNSZoneInput) (*db.DNSZone, error) {
			return nil, notFound
		}}
		w := serveDNSZones(t, svc, "PUT", "/dns-zones/"+id.String(), `{"name":"lab"}`)
		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("delete 204", func(t *testing.T) {
		svc := &mockDNSZoneServicer{deleteFn: func(context.Context, uuid.UUID) error { return nil }}
		w := serveDNSZones(t, svc, "DELETE", "/dns-zones/"+id.String(), "")
		assert.Equal(t, http.StatusNoContent, w.Code)
	})

	t.Run("delete 404", func(t *testing.T) {
		svc := &mockDNSZoneServicer{deleteFn: func(context.Context, uuid.UUID) error { return notFound }}
		w := serveDNSZones(t, svc, "DELETE", "/dns-zones/"+id.String(), "")
		assert.Equal(t, http.StatusNotFound, w.Code)
	})
}

func TestDNSZoneHandler_Sync(t *testing.T) {
	id := uuid.New()

	t.Run("200 summary", func(t *testing.T) {
		serial := int64(2026122101)
		svc := &mockDNSZoneServicer{syncFn: func(context.Context, uuid.UUID) (*services.DNSZoneSyncSummary, error) {
			return &services.DNSZoneSyncSummary{ZoneID: id, Serial: &serial, RecordCount: 40, MatchedHosts: 9,
				DurationMS: 120, SyncedAt: time.Now()}, nil
		}}
		w := serveDNSZones(t, svc, "POST", "/dns-zones/"+id.String()+"/sync", "")
		require.Equal(t, http.StatusOK, w.Code)
		raw := decodeMap(t, w)
		assert.Equal(t, id.String(), raw["zone_id"])
		assert.Equal(t, float64(40), raw["record_count"])
		assert.Equal(t, float64(9), raw["matched_hosts"])
		assert.Equal(t, float64(serial), raw["serial"])
		assert.Equal(t, float64(120), raw["duration_ms"])
		assert.Contains(t, raw, "synced_at")
	})

	cases := []struct {
		name string
		err  error
		want int
	}{
		{"404 missing zone", errors.ErrNotFound("dns_zone"), http.StatusNotFound},
		{"409 already syncing", errors.ErrConflictWithReason("dns_zone", "a sync is running"), http.StatusConflict},
		{"409 zone updated during the sync",
			errors.WrapScanError(errors.CodeConflict, "settings changed", db.ErrDNSZoneConfigChanged),
			http.StatusConflict},
		{"503 missing key", fmt.Errorf("sync dns zone: %w", appcrypto.ErrMissingKey), http.StatusServiceUnavailable},
		{"500 undecryptable secret", fmt.Errorf("sync dns zone: %w", db.ErrDNSZoneSecretDecrypt),
			http.StatusInternalServerError},
		{"502 provider failure", fmt.Errorf("%w: %w", services.ErrDNSZoneSyncFailed, stderrors.New("refused")),
			http.StatusBadGateway},
		{"500 storage failure", stderrors.New("disk full"), http.StatusInternalServerError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := &mockDNSZoneServicer{syncFn: func(context.Context, uuid.UUID) (*services.DNSZoneSyncSummary, error) {
				return nil, tc.err
			}}
			w := serveDNSZones(t, svc, "POST", "/dns-zones/"+id.String()+"/sync", "")
			assert.Equal(t, tc.want, w.Code)
		})
	}

	t.Run("400 bad id", func(t *testing.T) {
		w := serveDNSZones(t, &mockDNSZoneServicer{}, "POST", "/dns-zones/x/sync", "")
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})
}

func TestDNSZoneHandler_ListRecords(t *testing.T) {
	id := uuid.New()

	t.Run("200 paginated with filters", func(t *testing.T) {
		ip := "10.0.0.10"
		hostID := uuid.New()
		var gotFilter db.DNSZoneRecordFilter
		var gotOffset, gotLimit int
		svc := &mockDNSZoneServicer{listRecordsFn: func(
			_ context.Context, _ uuid.UUID, f db.DNSZoneRecordFilter, offset, limit int,
		) ([]*db.DNSZoneRecord, int64, error) {
			gotFilter, gotOffset, gotLimit = f, offset, limit
			return []*db.DNSZoneRecord{{
				ID: uuid.New(), ZoneID: id, FQDN: "app.lab", RecordType: "CNAME", Value: "lb.lab",
				ResolvedIP: &ip, TTL: 300, HostID: &hostID, LastSeen: time.Now(),
			}}, 21, nil
		}}
		w := serveDNSZones(t, svc, "GET",
			"/dns-zones/"+id.String()+"/records?matched=true&type=cname&search=app&page=2&page_size=10", "")
		require.Equal(t, http.StatusOK, w.Code)
		require.NotNil(t, gotFilter.Matched)
		assert.True(t, *gotFilter.Matched)
		assert.Equal(t, "CNAME", gotFilter.RecordType)
		assert.Equal(t, "app", gotFilter.Search)
		assert.Equal(t, 10, gotOffset)
		assert.Equal(t, 10, gotLimit)

		raw := decodeMap(t, w)
		rec := raw["data"].([]any)[0].(map[string]any)
		assert.Equal(t, "app.lab", rec["fqdn"])
		assert.Equal(t, "CNAME", rec["record_type"])
		assert.Equal(t, "10.0.0.10", rec["resolved_ip"])
		assert.Equal(t, hostID.String(), rec["host_id"])
		assert.Equal(t, float64(21), raw["pagination"].(map[string]any)["total_items"])
	})

	t.Run("empty page is []", func(t *testing.T) {
		svc := &mockDNSZoneServicer{listRecordsFn: func(
			context.Context, uuid.UUID, db.DNSZoneRecordFilter, int, int,
		) ([]*db.DNSZoneRecord, int64, error) {
			return make([]*db.DNSZoneRecord, 0), 0, nil
		}}
		w := serveDNSZones(t, svc, "GET", "/dns-zones/"+id.String()+"/records", "")
		require.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, []any{}, decodeMap(t, w)["data"])
	})

	for _, q := range []string{"matched=maybe", "type=MX", "page=-1"} {
		t.Run("400 "+q, func(t *testing.T) {
			w := serveDNSZones(t, &mockDNSZoneServicer{}, "GET", "/dns-zones/"+id.String()+"/records?"+q, "")
			assert.Equal(t, http.StatusBadRequest, w.Code)
		})
	}

	t.Run("404 missing zone", func(t *testing.T) {
		svc := &mockDNSZoneServicer{listRecordsFn: func(
			context.Context, uuid.UUID, db.DNSZoneRecordFilter, int, int,
		) ([]*db.DNSZoneRecord, int64, error) {
			return nil, 0, errors.ErrNotFound("dns_zone")
		}}
		w := serveDNSZones(t, svc, "GET", "/dns-zones/"+id.String()+"/records", "")
		assert.Equal(t, http.StatusNotFound, w.Code)
	})
}

func TestDNSZoneHandler_Azure(t *testing.T) {
	for _, provider := range []string{db.DNSZoneProviderAzureDNS, db.DNSZoneProviderAzurePrivateDNS} {
		t.Run(provider, func(t *testing.T) {
			zone := sampleZone()
			zone.Provider = provider
			zone.Config = db.DNSZoneConfig{
				TenantID: "tenant", ClientID: "client", SubscriptionID: "sub", ResourceGroup: "rg",
			}
			svc := &mockDNSZoneServicer{
				createFn: func(_ context.Context, in db.DNSZoneInput) (*db.DNSZone, error) {
					assert.Equal(t, provider, in.Provider)
					assert.Equal(t, zone.Config, in.Config)
					assert.Equal(t, "write-only", in.Secret)
					return zone, nil
				},
				updateFn: func(_ context.Context, id uuid.UUID, in db.DNSZoneInput) (*db.DNSZone, error) {
					assert.Equal(t, zone.ID, id)
					assert.Equal(t, provider, in.Provider)
					assert.Equal(t, zone.Config, in.Config)
					assert.Empty(t, in.Secret)
					if in.ClearSecret {
						return nil, errors.NewScanError(errors.CodeValidation, "missing Azure DNS credentials")
					}
					return zone, nil
				},
			}
			body := fmt.Sprintf(`{"name":"lab","zone_name":"lab.example.com","provider":%q,
				"config":{"tenant_id":"tenant","client_id":"client",
					"subscription_id":"sub","resource_group":"rg"}`, provider)
			w := serveDNSZones(t, svc, "POST", "/dns-zones", body+`,"secret":"write-only"}`)
			require.Equal(t, http.StatusCreated, w.Code)
			assert.NotContains(t, w.Body.String(), "write-only")
			raw := decodeMap(t, w)
			assert.Equal(t, provider, raw["provider"])
			assert.Equal(t, true, raw["has_secret"])
			assert.NotContains(t, raw, "secret")
			assert.Equal(t, map[string]any{
				"tenant_id": "tenant", "client_id": "client", "subscription_id": "sub", "resource_group": "rg",
			}, raw["config"])

			path := "/dns-zones/" + zone.ID.String()
			w = serveDNSZones(t, svc, "PUT", path, body+"}")
			require.Equal(t, http.StatusOK, w.Code)
			assert.Equal(t, true, decodeMap(t, w)["has_secret"])
			w = serveDNSZones(t, svc, "PUT", path, body+`,"clear_secret":true}`)
			require.Equal(t, http.StatusBadRequest, w.Code)
			assert.Equal(t, "missing Azure DNS credentials", decodeMap(t, w)["message"])
		})
	}
}

func TestDNSZoneHandler_MissingKey(t *testing.T) {
	err := fmt.Errorf("encrypt dns zone secret: %w", appcrypto.ErrMissingKey)
	svc := &mockDNSZoneServicer{
		createFn: func(context.Context, db.DNSZoneInput) (*db.DNSZone, error) { return nil, err },
		updateFn: func(context.Context, uuid.UUID, db.DNSZoneInput) (*db.DNSZone, error) { return nil, err },
	}
	for method, path := range map[string]string{"POST": "/dns-zones", "PUT": "/dns-zones/" + uuid.NewString()} {
		w := serveDNSZones(t, svc, method, path, `{"secret":"sensitive"}`)
		require.Equal(t, http.StatusServiceUnavailable, w.Code)
		assert.Equal(t, appcrypto.ErrMissingKey.Error(), decodeMap(t, w)["message"])
	}
}
