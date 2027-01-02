//go:build integration

package services

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/capability"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

func (s *storedInventory) searchNameReply(id uuid.UUID, source, name string) {
	s.t.Helper()
	output, ok := capability.Field(source, "name")
	require.True(s.t, ok)
	data, err := json.Marshal([]capability.StoredFact{
		{Source: source + ".name", ParserRef: output.ParserRef, Value: name},
	})
	require.NoError(s.t, err)
	s.exec(`INSERT INTO identity_observations
		(host_id,address,observed_at,port,transport,state,source,evidence,period,probe_state)
		SELECT id,ip_address,now(),7000,'tcp','collected',$2,$3,address_period(ip_address),$4
		FROM hosts WHERE id=$1`, id, source, string(data), probe.Open)
}

func TestSearchFindsDisplayNameSources(t *testing.T) {
	s := newStoredInventory(t)
	ctx := t.Context()
	airplay := s.host("192.0.2.10")
	cast := s.host("192.0.2.11")
	s.searchNameReply(airplay, capability.AirPlayInfo, "  Projector lounge  ")
	s.searchNameReply(cast, capability.CastInfo, "Meeting display")

	// Keep one fixture for every source the configured resolver can select.
	// Assert the resolved source before searching so a broken fixture cannot pass.
	fixtures := map[Source]uuid.UUID{
		SourceAirPlay:  airplay,
		SourceCast:     cast,
		SourceCustom:   s.host("192.0.2.12"),
		SourceManual:   s.host("192.0.2.13"),
		SourceHostname: s.host("192.0.2.14"),
		SourceMDNS:     s.host("192.0.2.15"),
		SourceSNMP:     s.host("192.0.2.16"),
		SourcePTR:      s.host("192.0.2.17"),
		SourceCert:     s.host("192.0.2.18"),
		SourceDNSZone:  s.host("192.0.2.19"),
		SourceIP:       s.host("192.0.2.20"),
	}
	s.exec(`UPDATE hosts SET custom_name='  Custom unit  ' WHERE id=$1`, fixtures[SourceCustom])
	s.exec(`UPDATE hosts SET hostname='  Manual unit  ', hostname_source='manual' WHERE id=$1`, fixtures[SourceManual])
	s.exec(`UPDATE hosts SET hostname='stored.example.test' WHERE id=$1`, fixtures[SourceHostname])
	s.exec(`UPDATE hosts SET mdns_name='  multicast-unit.LOCAL  ' WHERE id=$1`, fixtures[SourceMDNS])
	s.exec(`INSERT INTO host_snmp_data (host_id,sys_name) VALUES ($1,'  snmp-unit  ')`, fixtures[SourceSNMP])
	s.exec(`INSERT INTO host_dns_records (host_id,record_type,value) VALUES ($1,'PTR','reverse.example.test')`,
		fixtures[SourcePTR])
	s.exec(`INSERT INTO certificates (host_id,port,dns_names) VALUES ($1,443,'{certificate.example.test}')`,
		fixtures[SourceCert])
	s.exec(`WITH zone AS (
		INSERT INTO dns_zones (name,zone_name,provider) VALUES ('search fixture','zone.test','axfr') RETURNING id
	)
	INSERT INTO dns_zone_records (zone_id,fqdn,record_type,value,resolved_ip)
	SELECT id,'node.zone.test','A','192.0.2.19','192.0.2.19' FROM zone`)

	search := NewSearchService(s.hosts, db.NewScanRepository(s.db), db.NewProfileRepository(s.db),
		db.NewNetworkRepository(s.db), nil)
	sources := append(rankedSources(DefaultIdentityRankOrder), SourceCustom, SourceIP)
	for _, source := range sources {
		t.Run(string(source), func(t *testing.T) {
			id, ok := fixtures[source]
			require.True(t, ok, "add a search fixture for this display name source")
			listed, err := s.hosts.ListHostsByID(ctx, []uuid.UUID{id})
			require.NoError(t, err)
			require.Len(t, listed, 1)
			display := ResolveDisplayName(HostIdentityInputs(listed[0]), DefaultIdentityRankOrder)
			require.Equal(t, source, display.Source)
			result, err := search.Search(ctx, display.Name, 10)
			require.NoError(t, err)
			found := result.Results[searchTypeHost]
			if assert.Len(t, found, 1) {
				assert.Equal(t, id.String(), found[0].ID)
			}
		})
	}
}

func TestSearchIgnoresNamesThatCannotBeShown(t *testing.T) {
	s := newStoredInventory(t)
	duplicate := s.host("192.0.2.21")
	s.searchNameReply(duplicate, capability.AirPlayInfo, "Cinema.local")
	s.exec(`UPDATE hosts SET mdns_name='Cinema.local' WHERE id=$1`, duplicate)
	conflict := s.host("192.0.2.22")
	s.searchNameReply(conflict, capability.AirPlayInfo, "West Room")
	s.searchNameReply(conflict, capability.CastInfo, "East Room")
	expired := s.host("192.0.2.23")
	s.searchNameReply(expired, capability.CastInfo, "Old Screen")
	s.exec(`UPDATE identity_observations SET observed_at=now()-interval '1 year' WHERE host_id=$1`, expired)

	for _, term := range []string{"Cinema.local", "West Room", "East Room", "Old Screen"} {
		t.Run(term, func(t *testing.T) {
			filters := &db.HostFilters{Search: term}
			listed, total, err := s.hosts.ListHosts(t.Context(), filters, 0, 10)
			require.NoError(t, err)
			assert.Empty(t, listed)
			assert.Zero(t, total)
			selected, err := s.hosts.ListHostIDs(t.Context(), filters, 10)
			require.NoError(t, err)
			assert.Empty(t, selected)
		})
	}
}

func TestSearchFindsShownHardware(t *testing.T) {
	s := newStoredInventory(t).withRules(storedRules[0])
	ctx := t.Context()
	id := s.host("192.0.2.30")
	peer := s.host("192.0.2.31")
	s.exec(`UPDATE hosts SET vendor='Adapter Works' WHERE id=$1`, id)
	s.observe(id, "192.0.2.30", db.InventoryTime(ctx))
	require.NoError(t, s.hosts.JoinHosts(ctx, []uuid.UUID{id, peer}))

	identities := db.NewIdentityRepository(s.db)
	service := NewHostIdentityService(identities, db.NewDecisionRepository(s.db), s.IdentityCatalog)
	database := s.db.WithIdentityCatalog(service.SupportCatalog)
	repo := db.NewHostRepository(database)
	read, err := db.NewIdentityRepository(database).BeginInventory(ctx)
	require.NoError(t, err)
	t.Cleanup(read.Close)
	readCtx := read.Context(ctx)
	product, total, err := repo.ListHosts(readCtx, &db.HostFilters{Product: "local-player"}, 0, 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, product, 1)
	shown := read.DeviceIdentity(product[0], read.AddressIdentity(product[0].ID)).Hardware.Shown
	require.NotNil(t, shown)
	require.Equal(t, "Lab player", shown.Label)
	read.Close()

	search := NewSearchService(repo, nil, nil, nil, nil)
	for _, term := range []string{"lab player", "Example Labs"} {
		t.Run(term, func(t *testing.T) {
			filters := &db.HostFilters{Search: term}
			listed, total, err := repo.ListHosts(ctx, filters, 0, 10)
			require.NoError(t, err)
			assert.EqualValues(t, 1, total)
			if assert.Len(t, listed, 1) {
				assert.Equal(t, product[0].ID, listed[0].ID)
				assert.Len(t, listed[0].Device.Members, 2)
			}
			found, err := search.searchHosts(ctx, term, 10)
			require.NoError(t, err)
			if assert.Len(t, found, 1) {
				assert.Equal(t, product[0].ID.String(), found[0].ID)
			}
			selected, err := repo.ListHostIDs(ctx, filters, 10)
			require.NoError(t, err)
			assert.ElementsMatch(t, []uuid.UUID{id, peer}, selected)
		})
	}
	for _, vendor := range []string{"Adapter Works", "example labs"} {
		t.Run(vendor, func(t *testing.T) {
			listed, total, err := repo.ListHosts(ctx, &db.HostFilters{Vendor: vendor}, 0, 10)
			require.NoError(t, err)
			assert.EqualValues(t, 1, total)
			if assert.Len(t, listed, 1) {
				assert.Equal(t, product[0].ID, listed[0].ID)
			}
		})
	}

	// A hardware decision on one address replaces the suggestion displayed
	// for the whole device. The suggestion still belongs to the Product filter.
	_, err = service.Decide(ctx, peer, identity.OperatorDecision{
		Kind: productcatalog.Hardware, Action: identity.ActionSelect, Scope: identity.HostScope(),
		Target:     identity.Target{ProductID: "apple-homepod-mini"},
		Supersedes: []string{}, Reason: "Confirmed model",
	})
	require.NoError(t, err)
	product, total, err = repo.ListHosts(ctx, &db.HostFilters{Product: "local-player"}, 0, 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, product, 1)
	for _, tc := range []struct {
		filters db.HostFilters
		count   int
	}{
		{db.HostFilters{Search: "lab player"}, 0},
		{db.HostFilters{Vendor: "Example Labs"}, 0},
		{db.HostFilters{Search: "HomePod mini"}, 1},
		{db.HostFilters{Search: "Apple"}, 1},
		{db.HostFilters{Vendor: "Apple"}, 1},
	} {
		listed, total, err := repo.ListHosts(ctx, &tc.filters, 0, 10)
		require.NoError(t, err)
		assert.EqualValues(t, tc.count, total, "%+v", tc.filters)
		assert.Len(t, listed, tc.count, "%+v", tc.filters)
	}
}
