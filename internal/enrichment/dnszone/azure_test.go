package dnszone

import (
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/enrichment/azuredns"
)

func azureZone(provider string) *db.DNSZoneWithSecret {
	return &db.DNSZoneWithSecret{
		DNSZone: db.DNSZone{
			ZoneName: testZone, Provider: provider,
			Config: db.DNSZoneConfig{
				TenantID: "tenant", ClientID: "client", SubscriptionID: "sub", ResourceGroup: "rg",
			},
		},
		Secret: "test+azure&secret",
	}
}

func testAzureSyncer(t *testing.T, handler http.HandlerFunc) *AzureSyncer {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	s := NewAzureSyncer()
	s.newClient = func(cfg azuredns.Config) (*azuredns.Client, error) {
		cfg.TokenEndpoint, cfg.ARMEndpoint = srv.URL, srv.URL
		return azuredns.NewClient(cfg)
	}
	return s
}

const azureTokenPath = "/tenant/oauth2/v2.0/token"

func TestAzureSyncer_Sync(t *testing.T) {
	const arm = "/subscriptions/sub/resourceGroups/rg/providers/Microsoft.Network/"
	for _, tc := range []struct{ provider, path string }{
		{db.DNSZoneProviderAzureDNS, arm + "dnsZones/example.test/all"},
		{db.DNSZoneProviderAzurePrivateDNS, arm + "privateDnsZones/example.test/ALL"},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			zone := azureZone(tc.provider)
			lastSerial := int64(7)
			zone.LastSerial = &lastSerial
			s := testAzureSyncer(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == azureTokenPath {
					assert.Equal(t, http.MethodPost, r.Method)
					assert.Equal(t, "client_credentials", r.FormValue("grant_type"))
					assert.Equal(t, "client", r.FormValue("client_id"))
					assert.Equal(t, zone.Secret, r.FormValue("client_secret"))
					_, _ = io.WriteString(w, `{"access_token":"test-token"}`)
					return
				}
				assert.Equal(t, http.MethodGet, r.Method)
				assert.Equal(t, "Bearer test-token", r.Header.Get("Authorization"))
				switch r.URL.Path {
				case tc.path:
					_, _ = fmt.Fprintf(w, `{"value":[
						{"name":"@","type":"SOA","properties":{"soaRecord":{"serialNumber":7}}},
						{"name":"app","type":"CNAME","properties":{"cnameRecord":{"cname":"LB.Example.Test."}}},
						{"name":"api","type":"CNAME","properties":{"cnameRecord":{"cname":"app.example.test"}}},
						{"name":"loop","type":"CNAME","properties":{"cnameRecord":{"cname":"loop.example.test"}}},
						{"name":"missing","type":"CNAME","properties":{"cnameRecord":{"cname":"none.example.test"}}},
						{"name":"cdn","type":"CNAME","properties":{"cnameRecord":{"cname":"edge.example.org"}}}
					],"nextLink":"http://%s/next"}`, r.Host)
				case "/next":
					_, _ = io.WriteString(w, `{"value":[
						{"name":"LB","type":"A","properties":{"TTL":60,
						 "ARecords":[{"ipv4Address":"192.0.2.2"},{"ipv4Address":"192.0.2.1"}]}},
						{"name":"lb","type":"AAAA","properties":{"ttl":120,
						 "aaaaRecords":[{"ipv6Address":"2001:db8::1"}]}},
						{"name":"@","type":"TXT","properties":{"txtRecords":[{"value":["one","two"]}]}},
						{"name":"_ldap._tcp","type":"SRV","properties":{"srvRecords":[
						 {"priority":1,"weight":2,"port":389,"target":"LB.Example.Test."}]}}
					]}`)
				default:
					http.NotFound(w, r)
				}
			})

			require.NoError(t, s.Validate(zone))
			res, err := s.Sync(t.Context(), zone)
			require.NoError(t, err)
			require.NotNil(t, res.Serial)
			assert.Equal(t, lastSerial, *res.Serial)
			assert.Len(t, res.Records, 14)
			ips := []string{"192.0.2.1", "192.0.2.2", "2001:db8::1"}
			assert.Equal(t, map[string][]string{
				"app.example.test": ips, "api.example.test": ips,
				"loop.example.test": {""}, "missing.example.test": {""}, "cdn.example.test": {""},
			}, resolved(res.Records))
			got := byName(res)
			assert.Equal(t, "192.0.2.2", got["A lb.example.test"][0].ResolvedIP.String())
			assert.Equal(t, 60, got["A lb.example.test"][0].TTL)
			assert.Equal(t, "2001:db8::1", got["AAAA lb.example.test"][0].ResolvedIP.String())
			assert.Equal(t, "onetwo", got["TXT example.test"][0].Value)
			assert.Equal(t, "1 2 389 lb.example.test", got["SRV _ldap._tcp.example.test"][0].Value)
		})
	}
}

func TestAzureRecord(t *testing.T) {
	for _, rec := range []azuredns.Record{
		{FQDN: "badexample.test", Type: TypeA, Value: "192.0.2.1"},
		{FQDN: "example.test.org", Type: TypeTXT, Value: "outside"},
		{FQDN: testZone, Type: TypeA, Value: "bad"},
		{FQDN: testZone, Type: TypeA, Value: "2001:db8::1"},
		{FQDN: testZone, Type: TypeAAAA, Value: "192.0.2.1"},
		{FQDN: testZone, Type: TypeAAAA, Value: "fe80::1%eth0"},
	} {
		_, ok := azureRecord(rec, testZone)
		assert.False(t, ok, "%+v", rec)
	}
	r, ok := azureRecord(azuredns.Record{FQDN: testZone, Type: TypeTXT, TTL: math.MaxUint32}, testZone)
	require.True(t, ok)
	assert.Equal(t, math.MaxInt32, r.TTL)
}

func TestAzureSyncer_MaxRecords(t *testing.T) {
	s := testAzureSyncer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == azureTokenPath {
			_, _ = io.WriteString(w, `{"access_token":"token"}`)
			return
		}
		_, _ = io.WriteString(w, `{"value":[
			{"name":"@","type":"A","properties":{"aRecords":[{"ipv4Address":"192.0.2.1"},{"ipv4Address":"192.0.2.2"}]}},
			{"name":"www","type":"CNAME","properties":{"cnameRecord":{"cname":"example.test"}}}
		]}`)
	})
	zone := azureZone(db.DNSZoneProviderAzureDNS)
	s.maxRecords = 2
	res, err := s.Sync(t.Context(), zone)
	require.ErrorIs(t, err, ErrTooManyRecords)
	assert.NotContains(t, err.Error(), "expansion")
	assert.Nil(t, res)

	s.maxRecords = 3
	res, err = s.Sync(t.Context(), zone)
	require.ErrorIs(t, err, ErrTooManyRecords)
	assert.Contains(t, err.Error(), "after CNAME expansion")
	assert.Nil(t, res)

	s.maxRecords = 4
	res, err = s.Sync(t.Context(), zone)
	require.NoError(t, err)
	assert.Len(t, res.Records, 4)
	assert.Nil(t, res.Serial)
}

func TestAzureSyncer_Errors(t *testing.T) {
	zone := azureZone(db.DNSZoneProviderAzureDNS)
	s := testAzureSyncer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, r.FormValue("client_secret"), http.StatusUnauthorized)
	})
	res, err := s.Sync(t.Context(), zone)
	require.ErrorContains(t, err, "401")
	assert.NotContains(t, err.Error(), zone.Secret)
	assert.Nil(t, res)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = s.Sync(ctx, zone)
	require.ErrorIs(t, err, context.Canceled)

	zone.Config.ResourceGroup = "../other"
	_, err = s.Sync(t.Context(), zone)
	require.ErrorContains(t, err, "resource group")
	assert.NotContains(t, err.Error(), zone.Secret)
}

func TestAzureSyncer_Validate(t *testing.T) {
	s := NewAzureSyncer()
	for _, tc := range []struct {
		name   string
		change func(*db.DNSZoneWithSecret)
		want   string
	}{
		{"tenant", func(z *db.DNSZoneWithSecret) { z.Config.TenantID = "" }, "tenant ID"},
		{"client", func(z *db.DNSZoneWithSecret) { z.Config.ClientID = "" }, "credentials"},
		{"secret", func(z *db.DNSZoneWithSecret) { z.Secret = "" }, "credentials"},
		{"subscription", func(z *db.DNSZoneWithSecret) { z.Config.SubscriptionID = "" }, "subscription ID"},
		{"group", func(z *db.DNSZoneWithSecret) { z.Config.ResourceGroup = "" }, "resource group"},
		{"zone", func(z *db.DNSZoneWithSecret) { z.ZoneName = "../unsafe" }, "zone name"},
		{"path", func(z *db.DNSZoneWithSecret) { z.Config.TenantID = "other/tenant" }, "tenant ID"},
		{"server", func(z *db.DNSZoneWithSecret) { z.Config.Server = "ns" }, "AXFR"},
		{"key", func(z *db.DNSZoneWithSecret) { z.Config.TSIGName = "key" }, "AXFR"},
		{"algorithm", func(z *db.DNSZoneWithSecret) { z.Config.TSIGAlgorithm = "hmac-sha256" }, "AXFR"},
		{"provider", func(z *db.DNSZoneWithSecret) { z.Provider = "other" }, "unsupported"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			zone := azureZone(db.DNSZoneProviderAzurePrivateDNS)
			tc.change(zone)
			require.ErrorContains(t, s.Validate(zone), tc.want)
		})
	}
}

func TestAXFRSyncer_RejectsAzureSettings(t *testing.T) {
	for _, cfg := range []db.DNSZoneConfig{
		{TenantID: "tenant"}, {ClientID: "client"}, {SubscriptionID: "sub"}, {ResourceGroup: "rg"},
	} {
		require.ErrorContains(t, NewAXFRSyncer().Validate(axfrZone("ns", cfg, "")), "Azure DNS")
	}
}
