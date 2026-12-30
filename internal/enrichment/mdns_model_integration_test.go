//go:build integration

package enrichment

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/miekg/dns"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/test/helpers"
)

func TestMDNSBrowsePreservesDeviceClaims(t *testing.T) {
	ctx := t.Context()
	database, _, err := helpers.ConnectToTestDatabase(ctx)
	if err != nil {
		t.Skipf("test database unavailable: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	const ip = "192.0.2.231"
	host := &db.Host{ID: uuid.New(), IPAddress: db.IPAddr{IP: net.ParseIP(ip)}}
	_, err = database.ExecContext(ctx, `INSERT INTO hosts(id,ip_address,status) VALUES($1,$2,'up')`, host.ID, ip)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := database.ExecContext(context.Background(), `DELETE FROM hosts WHERE id=$1`, host.ID)
		assert.NoError(t, err)
	})
	txt := func(service, field string) dns.RR {
		return &dns.TXT{Hdr: dns.RR_Header{Name: "lab." + service, Rrtype: dns.TypeTXT}, Txt: []string{field}}
	}
	collector := NewMDNSEnricher()
	collector.lookup = func(context.Context, string) (db.MDNSInfo, error) {
		info := db.MDNSInfo{Name: "lab.local"}
		owner := mdnsOwner{fqdn: "lab.local.", ip: net.ParseIP(ip)}
		owner.readModel([]dns.RR{
			txt(deviceInfoService, "model=WiiM Pro Plus Receiver"),
			txt(airPlayService, "model=AppleTV6,2"),
			txt(raopService, "am=Example Speaker"),
		}, &info)
		return info, nil
	}
	ids := collector.EnrichHosts(ctx, []*db.Host{host}, db.NewHostRepository(database))
	require.Equal(t, []uuid.UUID{host.ID}, ids)
	catalog, err := identity.DefaultCatalog()
	require.NoError(t, err)
	devices, err := identity.DefaultDeviceRecognition()
	require.NoError(t, err)
	rules := db.ResolverRules{Catalog: catalog, Devices: devices}
	page, err := db.NewIdentityRepository(database).ResolverInputs(ctx, ids, time.Now(), rules)
	require.NoError(t, err)
	in := page.Hosts[host.ID]
	assert.Len(t, in.Reports, 3)
	got := page.Resolver(catalog.ProductInfo).Resolve(in, page.At).Identity.Hardware
	assert.Nil(t, got.ProductID)
	assert.Equal(t, identity.SuggestionsConflicting, got.SuggestionState)
	assert.Equal(t, identity.SupportNotAssessed, got.Support)
}
