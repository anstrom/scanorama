package services

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	apierrors "github.com/anstrom/scanorama/internal/errors"
)

// savedRankOrder is a rankOrderReader with one saved order; it counts reads.
type savedRankOrder struct {
	order []string
	err   error
	reads int
}

func (s *savedRankOrder) GetStringSliceSetting(_ context.Context, key string) ([]string, error) {
	s.reads++
	if key != "identity.rank_order" {
		return nil, errors.New("unexpected key " + key)
	}
	return s.order, s.err
}

func TestIdentityRanking_Order(t *testing.T) {
	tests := map[string]struct {
		saved savedRankOrder
		want  []string
	}{
		"saved order": {
			savedRankOrder{order: []string{"ptr", "dns_zone", "snmp", "mdns", "cert"}},
			[]string{"ptr", "dns_zone", "snmp", "mdns", "cert"},
		},
		"sources left out follow in default order": {
			savedRankOrder{order: []string{"snmp", "ptr"}},
			[]string{"snmp", "ptr", "cert", "mdns", "dns_zone"},
		},
		"unknown and repeated sources are dropped": {
			savedRankOrder{order: []string{"guess", "ptr", "manual", "ptr"}},
			[]string{"ptr", "cert", "mdns", "snmp", "dns_zone"},
		},
		"empty order": {savedRankOrder{order: []string{}}, DefaultIdentityRankOrder},
		"no setting":  {savedRankOrder{err: apierrors.ErrNotFound("setting")}, DefaultIdentityRankOrder},
		"unreadable setting": {
			savedRankOrder{err: errors.New("connection lost")}, DefaultIdentityRankOrder,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got := NewIdentityRanking(&tc.saved, discardLogger()).Order(t.Context())
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestIdentityRanking_Order_NilIsDefaultAndACopy(t *testing.T) {
	want := []string{"cert", "mdns", "snmp", "dns_zone", "ptr"}
	var ranking *IdentityRanking
	got := ranking.Order(t.Context())
	require.Equal(t, want, got)
	got[0] = "changed"
	assert.Equal(t, want, DefaultIdentityRankOrder, "callers cannot change the default")
}

// everySourceInputs has a usable name from each ranked source.
func everySourceInputs() IdentityInputs {
	return IdentityInputs{
		IPAddress:      "192.0.2.10",
		MDNSName:       strPtr("mdns-name.local"),
		SNMPSysName:    strPtr("snmp-name"),
		DNSZoneRecords: []DNSZoneObservation{{FQDN: "zone-name.example.test", RecordType: "A"}},
		PTRRecords:     ptrRecords("ptr-name.example.test"),
		CertSubjects: []CertSubject{
			{Name: "unverified.example.test"},
			{Name: "cert-name.example.test", ForwardMatchesIP: true, Checked: true},
		},
	}
}

// The candidate table explains the display name: the first usable row is it.
func TestListNameCandidates_FollowsRankOrder(t *testing.T) {
	for _, order := range [][]string{
		DefaultIdentityRankOrder,
		{"ptr", "dns_zone", "snmp", "mdns", "cert"},
		{"snmp", "cert", "ptr", "mdns", "dns_zone"},
	} {
		in := everySourceInputs()
		candidates := ListNameCandidates(in, order)
		require.Len(t, candidates, len(order)+1)
		for i, source := range order {
			assert.Equal(t, Source(source), candidates[i].Source)
		}
		assert.Equal(t, "unverified.example.test", candidates[len(order)].Name, "unusable certificate names stay last")

		got := ResolveDisplayName(in, order)
		assert.Equal(t, candidates[0].Name, got.Name)
		assert.Equal(t, candidates[0].Source, got.Source)
	}
}

func TestResolveDisplayName_UserNamesBeatAnyRankOrder(t *testing.T) {
	for _, order := range [][]string{DefaultIdentityRankOrder, {"ptr", "dns_zone", "snmp", "mdns", "cert"}} {
		in := everySourceInputs()
		in.Hostname, in.HostnameSource = strPtr("typed"), SourceManual
		assert.Equal(t, "typed", ResolveDisplayName(in, order).Name)
		in.CustomName = strPtr("Front desk")
		assert.Equal(t, "Front desk", ResolveDisplayName(in, order).Name)
	}
}

// Services read the saved order on every call, once however many hosts they
// name, so a change shows without a restart and they all agree.
func TestSavedRankOrder_AppliesToEveryService(t *testing.T) {
	mdns := "mdns-name.local"
	hosts := make([]*db.Host, 0, 3)
	changes := &db.HostChanges{}
	addresses := make([]db.AddressHost, 0, 3)
	for _, ip := range []string{"192.0.2.10", "192.0.2.11", "192.0.2.12"} {
		h := &db.Host{ID: uuid.New(), IPAddress: db.IPAddr{IP: net.ParseIP(ip)},
			MDNSName: &mdns, PTRNames: []string{"ptr-name.example.test"}}
		hosts = append(hosts, h)
		changes.Changes = append(changes.Changes, db.HostChange{Kind: "new", HostID: h.ID})
		addresses = append(addresses, db.AddressHost{ID: h.ID, IPAddress: ip, Status: "up"})
	}
	saved := &savedRankOrder{}
	ranking := NewIdentityRanking(saved, discardLogger())
	store := &fakeOverviewStore{
		networks: []*db.Network{overviewNetwork(t, "lab", "192.0.2.0/24")},
		hosts:    addresses, identities: hosts, changes: changes,
	}
	overview := NewOverviewService(store, store, ranking)
	namer := NewHostNamer(&fakeIdentityStore{hosts: hosts}, ranking)
	search := NewSearchService(&mockSearchHostRepo{
		listHostsFn: func(context.Context, *db.HostFilters, int, int) ([]*db.Host, int64, error) {
			return hosts, int64(len(hosts)), nil
		},
	}, &mockSearchScanRepo{}, &mockSearchProfileRepo{}, &mockSearchNetworkRepo{}, ranking, discardLogger())

	views := map[string]func(ctx context.Context) (any, error){
		"address map": func(ctx context.Context) (any, error) { return overview.AddressMap(ctx, time.Now()) },
		"changes":     func(ctx context.Context) (any, error) { return overview.HostChanges(ctx, time.Now(), 10) },
		"search":      func(ctx context.Context) (any, error) { return search.Search(ctx, "name", 10) },
		"host namer": func(ctx context.Context) (any, error) {
			names := make([]db.HostName, len(hosts))
			rows := make([]NamedHost, 0, len(hosts))
			for i, h := range hosts {
				rows = append(rows, NamedHost{ID: h.ID, IPAddress: h.IPAddress.String(), Name: &names[i]})
			}
			return names, namer.SetNames(ctx, rows)
		},
	}
	for name, view := range views {
		t.Run(name, func(t *testing.T) {
			for _, tc := range []struct {
				order      []string
				shown, not string
			}{
				{nil, "mdns-name", "ptr-name"},
				{[]string{"ptr", "mdns"}, "ptr-name", "mdns-name"},
				{[]string{"mdns", "ptr"}, "mdns-name", "ptr-name"},
			} {
				saved.order, saved.reads = tc.order, 0
				got, err := view(t.Context())
				require.NoError(t, err)
				body, err := json.Marshal(got)
				require.NoError(t, err)
				assert.Contains(t, string(body), tc.shown)
				assert.NotContains(t, string(body), tc.not)
				assert.Equal(t, 1, saved.reads, "one read for %d hosts", len(hosts))
			}
		})
	}
}

func TestHostService_ListHosts_SortByDisplayName_UsesTheRankOrder(t *testing.T) {
	host := func(ip, mdns, ptr string) *db.Host {
		return &db.Host{ID: uuid.New(), IPAddress: db.IPAddr{IP: net.ParseIP(ip)},
			MDNSName: &mdns, PTRNames: []string{ptr}}
	}
	a := host("192.0.2.1", "alpha.local", "zulu.example.test")
	b := host("192.0.2.2", "bravo.local", "yankee.example.test")
	repo := &mockHostRepo{
		listHostNamesFn: func(context.Context, *db.HostFilters) ([]*db.Host, error) { return []*db.Host{a, b}, nil },
	}
	for name, tc := range map[string]struct {
		order []string
		want  []uuid.UUID
	}{
		"no order given": {nil, []uuid.UUID{a.ID, b.ID}},
		"mdns first":     {[]string{"mdns", "ptr"}, []uuid.UUID{a.ID, b.ID}},
		"ptr first":      {[]string{"ptr", "mdns"}, []uuid.UUID{b.ID, a.ID}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := NewHostService(repo, discardLogger()).ListHostIDsByName(t.Context(),
				&db.HostFilters{SortBy: "display_name", SortOrder: "asc", NameRankOrder: tc.order})
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}
