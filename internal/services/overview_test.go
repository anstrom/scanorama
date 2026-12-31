package services

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

var overviewNow = time.Date(2026, 12, 23, 8, 0, 0, 0, time.UTC)

type fakeOverviewStore struct {
	networks   []*db.Network
	exclusions map[string][]string // by network CIDR
	running    map[uuid.UUID]time.Time
	hosts      []db.AddressHost
	identities []*db.Host
	changes    *db.HostChanges
	failOn     string

	askedIDs []uuid.UUID
}

func (f *fakeOverviewStore) fail(op string) error {
	if f.failOn == op {
		return errors.New(op + " failed")
	}
	return nil
}

func (f *fakeOverviewStore) ListNetworks(_ context.Context, filters db.NetworkFilters) ([]*db.Network, error) {
	if !filters.ActiveOnly {
		return nil, errors.New("the map shows active networks only")
	}
	return f.networks, f.fail("networks")
}

func (f *fakeOverviewStore) ApplicableUserExclusions(_ context.Context, targets []string) (db.ExclusionList, error) {
	var found []string
	for _, target := range targets {
		found = append(found, f.exclusions[target]...)
	}
	return db.ParseExclusionList(found), f.fail("exclusions")
}

func (f *fakeOverviewStore) RunningDiscoveries(context.Context) (map[uuid.UUID]time.Time, error) {
	return f.running, f.fail("running")
}

func (f *fakeOverviewStore) ListAddressHosts(context.Context) ([]db.AddressHost, error) {
	return f.hosts, f.fail("hosts")
}

func (f *fakeOverviewStore) ListHostIdentities(_ context.Context, ids []uuid.UUID) ([]*db.Host, error) {
	f.askedIDs = ids
	return f.identities, f.fail("identities")
}

func (f *fakeOverviewStore) ListHostChanges(context.Context, time.Time, int) (*db.HostChanges, error) {
	if err := f.fail("changes"); err != nil {
		return nil, err
	}
	return f.changes, nil
}

func overviewNetwork(t *testing.T, name, cidr string) *db.Network {
	t.Helper()
	_, ipnet, err := net.ParseCIDR(cidr)
	require.NoError(t, err)
	return &db.Network{ID: uuid.New(), Name: name, CIDR: db.NetworkAddr{IPNet: *ipnet}}
}

// overviewHost is a host first seen a month before the cutoff.
func overviewHost(ip, status string) db.AddressHost {
	return db.AddressHost{ID: uuid.New(), IPAddress: ip, Status: status, FirstSeen: overviewNow.AddDate(0, -1, 0)}
}

func addressMap(t *testing.T, store *fakeOverviewStore) *AddressMap {
	t.Helper()
	m, err := NewOverviewService(store, store, nil).AddressMap(context.Background(), overviewNow)
	require.NoError(t, err)
	return m
}

func TestOverviewService_AddressMap_StatesAndTotals(t *testing.T) {
	found := overviewHost("10.0.0.4", db.HostStatusUp)
	found.FirstSeen = overviewNow.Add(time.Hour)
	foundThenLost := overviewHost("10.0.0.5", db.HostStatusGone)
	foundThenLost.FirstSeen = overviewNow.Add(time.Hour)
	store := &fakeOverviewStore{
		networks: []*db.Network{overviewNetwork(t, "Office", "10.0.0.0/24")},
		hosts: []db.AddressHost{
			overviewHost("10.0.0.1", db.HostStatusUp),
			overviewHost("10.0.0.2", db.HostStatusDown),
			overviewHost("10.0.0.3", db.HostStatusUnknown),
			found, foundThenLost,
			overviewHost("192.168.9.9", db.HostStatusUp),
		},
	}

	m := addressMap(t, store)

	assert.Equal(t, AddressTotals{Answered: 2, New: 1, NoAnswer: 2, Gone: 1}, m.Totals)
	assert.Equal(t, 1, m.HostsOutside)
	require.Len(t, m.Networks, 1)
	n := m.Networks[0]
	assert.Equal(t, 5, n.HostCount)
	assert.Equal(t, 1, n.NewCount)
	assert.Equal(t, 32, n.CellPrefix)
	assert.Equal(t, 256, n.CellCount)
	states := map[int]string{}
	for _, c := range n.Cells {
		states[c.Offset] = c.State
		assert.NotNil(t, c.HostID)
	}
	assert.Equal(t, map[int]string{
		1: AddressAnswered, 2: AddressNoAnswer, 3: AddressNoAnswer, 4: AddressNew, 5: AddressGone,
	}, states)
}

func TestOverviewService_AddressMap_CellSizes(t *testing.T) {
	for _, tc := range []struct {
		cidr          string
		prefix, cells int
	}{
		{"10.0.0.7/32", 32, 1},
		{"10.0.0.0/27", 32, 32},
		{"10.0.0.0/22", 32, 1024},
		{"10.0.0.0/21", 28, 128},
		{"10.0.0.0/16", 24, 256},
		{"10.0.0.0/8", 16, 256},
		{"0.0.0.0/0", 8, 256},
	} {
		t.Run(tc.cidr, func(t *testing.T) {
			m := addressMap(t, &fakeOverviewStore{networks: []*db.Network{overviewNetwork(t, "n", tc.cidr)}})
			require.Len(t, m.Networks, 1)
			assert.Equal(t, tc.prefix, m.Networks[0].CellPrefix)
			assert.Equal(t, tc.cells, m.Networks[0].CellCount)
			assert.NotNil(t, m.Networks[0].Cells)
			assert.NotNil(t, m.Networks[0].Excluded)
		})
	}
}

func TestOverviewService_AddressMap_BlocksOfALargeNetwork(t *testing.T) {
	fresh := overviewHost("10.1.3.200", db.HostStatusDown)
	fresh.FirstSeen = overviewNow.Add(time.Hour)
	store := &fakeOverviewStore{
		networks: []*db.Network{overviewNetwork(t, "Campus", "10.1.0.0/16")},
		hosts: []db.AddressHost{
			overviewHost("10.1.3.1", db.HostStatusGone),
			overviewHost("10.1.3.2", db.HostStatusUp),
			fresh,
			overviewHost("10.1.255.255", db.HostStatusGone),
		},
	}

	n := addressMap(t, store).Networks[0]

	assert.Equal(t, []AddressCell{
		{Offset: 3, Address: "10.1.3.0/24", State: AddressNew, Hosts: 3},
		{Offset: 255, Address: "10.1.255.0/24", State: AddressGone, Hosts: 1},
	}, n.Cells)
	assert.Empty(t, store.askedIDs, "a block has no single host to name")
}

func TestOverviewService_AddressMap_IPv6ShowsKnownHosts(t *testing.T) {
	store := &fakeOverviewStore{networks: []*db.Network{overviewNetwork(t, "v6", "fd00::/64")}}
	const extra = 3
	for i := range maxCells + extra {
		store.hosts = append(store.hosts, overviewHost(fmt.Sprintf("fd00::%x", i+1), db.HostStatusUp))
	}

	n := addressMap(t, store).Networks[0]

	assert.Equal(t, maxCells, n.CellCount)
	assert.Len(t, n.Cells, maxCells)
	assert.Equal(t, "fd00::1", n.Cells[0].Address)
	assert.Equal(t, extra, n.OmittedHosts)
	assert.Equal(t, maxCells+extra, n.HostCount)
}

func TestOverviewService_AddressMap_Exclusions(t *testing.T) {
	office := overviewNetwork(t, "Office", "10.0.0.0/24")
	campus := overviewNetwork(t, "Campus", "10.1.0.0/16")
	store := &fakeOverviewStore{
		networks: []*db.Network{office, campus},
		exclusions: map[string][]string{
			"10.0.0.0/24": {"10.0.0.32/28", "10.0.0.9/32", "172.16.0.0/12"}, // in no particular order
			"10.1.0.0/16": {
				"10.1.4.0/22",
				"10.1.9.0/25", // covers only half a cell
				"172.16.0.0/12",
			},
		},
	}

	m := addressMap(t, store)

	assert.Equal(t, []ExcludedCells{{Offset: 9, Count: 1}, {Offset: 32, Count: 16}}, m.Networks[0].Excluded)
	assert.Equal(t, []ExcludedCells{{Offset: 4, Count: 4}}, m.Networks[1].Excluded)

	store.exclusions = map[string][]string{"10.0.0.0/24": {"10.0.0.0/8"}}
	assert.Equal(t, []ExcludedCells{{Offset: 0, Count: 256}}, addressMap(t, store).Networks[0].Excluded)
}

func TestOverviewService_AddressMap_OrderOverlapAndDiscovery(t *testing.T) {
	inner := overviewNetwork(t, "A inner", "10.0.1.0/24")
	outer := overviewNetwork(t, "Z outer", "10.0.0.0/22")
	startedAt := overviewNow.Add(-time.Minute)
	store := &fakeOverviewStore{
		networks: []*db.Network{inner, outer},
		running:  map[uuid.UUID]time.Time{inner.ID: startedAt},
		hosts:    []db.AddressHost{overviewHost("10.0.1.5", db.HostStatusUp)},
	}

	m := addressMap(t, store)

	require.Len(t, m.Networks, 2)
	assert.Equal(t, "Z outer", m.Networks[0].Name, "networks are in address order")
	assert.Nil(t, m.Networks[0].DiscoveryStartedAt)
	assert.Equal(t, &startedAt, m.Networks[1].DiscoveryStartedAt)
	assert.Equal(t, 1, m.Networks[0].HostCount)
	assert.Equal(t, 1, m.Networks[1].HostCount)
	assert.Equal(t, 1, m.Totals.Answered, "a host on two networks counts once")
}

func TestOverviewService_AddressMap_VacatedAddressGoesToItsNewHost(t *testing.T) {
	previous := overviewHost("10.0.0.5", db.HostStatusGone)
	previous.Vacated = true
	current := overviewHost("10.0.0.5", db.HostStatusUp)
	store := &fakeOverviewStore{
		networks: []*db.Network{overviewNetwork(t, "Office", "10.0.0.0/24")},
		hosts:    []db.AddressHost{previous, current},
	}

	m := addressMap(t, store)

	require.Len(t, m.Networks[0].Cells, 1)
	assert.Equal(t, current.ID, *m.Networks[0].Cells[0].HostID)
	assert.Equal(t, AddressTotals{Answered: 1, Gone: 1}, m.Totals)
	assert.Equal(t, 2, m.Networks[0].HostCount, "the network's host list has both")
	assert.Zero(t, m.HostsOutside)
}

func TestOverviewService_AddressMap_VacatedAddressCountsInItsBlock(t *testing.T) {
	previous := overviewHost("10.0.2.5", db.HostStatusGone)
	previous.Vacated = true
	store := &fakeOverviewStore{
		networks: []*db.Network{overviewNetwork(t, "Campus", "10.0.0.0/16")},
		hosts:    []db.AddressHost{previous, overviewHost("10.0.2.5", db.HostStatusUp)},
	}

	m := addressMap(t, store)

	require.Len(t, m.Networks[0].Cells, 1)
	assert.Equal(t, 2, m.Networks[0].Cells[0].Hosts)
	assert.Equal(t, 2, m.Networks[0].HostCount)
}

func TestOverviewService_AddressMap_Names(t *testing.T) {
	custom, plain, generated := "Front desk", "nas", "dhcp-4.example.com"
	named := overviewHost("10.0.0.1", db.HostStatusUp)
	hostname := overviewHost("10.0.0.2", db.HostStatusUp)
	unnamed := overviewHost("10.0.0.3", db.HostStatusUp)
	unusable := overviewHost("10.0.0.4", db.HostStatusUp)
	store := &fakeOverviewStore{
		networks: []*db.Network{overviewNetwork(t, "Office", "10.0.0.0/24")},
		hosts:    []db.AddressHost{named, hostname, unnamed, unusable},
		identities: []*db.Host{
			{ID: named.ID, CustomName: &custom, Hostname: &plain},
			{ID: hostname.ID, Hostname: &plain},
			{ID: unnamed.ID},
			{ID: unusable.ID, Hostname: &generated},
		},
	}

	cells := addressMap(t, store).Networks[0].Cells

	assert.Equal(t, "Front desk", cells[0].Name)
	assert.Equal(t, "nas", cells[1].Name, "a bare hostname is shown, as in the hosts list")
	assert.Empty(t, cells[2].Name)
	assert.Empty(t, cells[3].Name, "a hostname the resolver rejects is no name")
}

func TestOverviewService_AddressMap_EmptyAndErrors(t *testing.T) {
	m := addressMap(t, &fakeOverviewStore{})
	assert.NotNil(t, m.Networks)
	assert.Equal(t, overviewNow, m.NewSince)

	for _, op := range []string{"networks", "exclusions", "running", "hosts", "identities"} {
		store := &fakeOverviewStore{networks: []*db.Network{overviewNetwork(t, "Office", "10.0.0.0/24")}, failOn: op}
		_, err := NewOverviewService(store, store, nil).AddressMap(context.Background(), overviewNow)
		assert.ErrorContains(t, err, op+" failed")
	}
}

func TestOverviewService_HostChanges(t *testing.T) {
	vendor, deviceType, name := "Espressif Inc.", "camera", "cam-01"
	known, deleted := uuid.New(), uuid.New()
	away := overviewNow.AddDate(0, 0, -12)
	store := &fakeOverviewStore{
		changes: &db.HostChanges{
			NewCount: 5, GoneCount: 2, ReturnedCount: 1,
			Changes: []db.HostChange{
				{Kind: db.HostChangeReturned, At: overviewNow, HostID: known, AwaySince: &away},
				{Kind: db.HostChangeNew, At: overviewNow, HostID: deleted},
			},
		},
		identities: []*db.Host{{
			ID: known, IPAddress: db.IPAddr{IP: net.ParseIP("10.0.0.9")},
			Hostname: &name, Vendor: &vendor, DeviceType: &deviceType,
		}},
	}
	svc := NewOverviewService(store, store, nil)

	got, err := svc.HostChanges(context.Background(), overviewNow, 10)
	require.NoError(t, err)
	assert.Equal(t, 5, got.NewCount)
	assert.Equal(t, 2, got.GoneCount)
	assert.Equal(t, 1, got.ReturnedCount)
	assert.Equal(t, []HostChange{{
		Change: "returned", At: overviewNow, HostID: known, IPAddress: "10.0.0.9", Name: name,
		Vendor: vendor, DeviceType: deviceType, AwaySince: &away,
	}}, got.Changes)

	for _, op := range []string{"changes", "identities"} {
		store.failOn = op
		_, err = svc.HostChanges(context.Background(), overviewNow, 10)
		assert.ErrorContains(t, err, op+" failed")
	}
}
