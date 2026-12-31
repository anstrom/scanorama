// Package services — the landing page's address map and list of recent changes.
package services

import (
	"cmp"
	"context"
	"encoding/binary"
	"net/netip"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
)

// Address states shown on the map. A host counts as new, whether or not it
// answered, until its first week is over.
const (
	AddressAnswered = "answered"
	AddressNew      = "new"
	AddressNoAnswer = "no_answer"
	AddressGone     = "gone"
)

const (
	// maxCellBits caps a network's map at 2^10 = 1024 cells.
	maxCellBits = 10
	maxCells    = 1 << maxCellBits
	// cellPrefixStep is how much shorter a cell's prefix gets each time a
	// network is too large: 4 bits keep IPv4 blocks on round addresses
	// (/28, /24, /20, /16).
	cellPrefixStep = 4
)

// OverviewHostStore reads the hosts behind the overview;
// *db.HostRepository implements it.
type OverviewHostStore interface {
	ListAddressHosts(ctx context.Context) ([]db.AddressHost, error)
	ListHostIdentities(ctx context.Context, ids []uuid.UUID) ([]*db.Host, error)
	ListHostChanges(ctx context.Context, since time.Time, limit int) (*db.HostChanges, error)
}

// OverviewNetworkStore reads the networks behind the overview;
// *db.NetworkRepository implements it.
type OverviewNetworkStore interface {
	ListNetworks(ctx context.Context, filters db.NetworkFilters) ([]*db.Network, error)
	ApplicableUserExclusions(ctx context.Context, targets []string) (db.ExclusionList, error)
	RunningDiscoveries(ctx context.Context) (map[uuid.UUID]time.Time, error)
}

// OverviewService builds the landing page's view of the inventory.
type OverviewService struct {
	hosts    OverviewHostStore
	networks OverviewNetworkStore
	ranking  *IdentityRanking
}

// NewOverviewService creates an OverviewService; a nil ranking names hosts by
// the default order.
func NewOverviewService(
	hosts OverviewHostStore, networks OverviewNetworkStore, ranking *IdentityRanking,
) *OverviewService {
	return &OverviewService{hosts: hosts, networks: networks, ranking: ranking}
}

// AddressMap is every active network with the state of its addresses.
type AddressMap struct {
	DeviceCount int `json:"device_count"`
	// NewSince is the cutoff: hosts first seen after it are new.
	NewSince time.Time           `json:"new_since"`
	Networks []AddressMapNetwork `json:"networks"`
	// Totals counts every known host, on a network or not.
	Totals AddressTotals `json:"totals"`
	// HostsOutside counts hosts whose address is in no active network.
	HostsOutside int `json:"hosts_outside"`
}

// AddressTotals counts hosts by address state.
type AddressTotals struct {
	Answered int `json:"answered"`
	New      int `json:"new"`
	NoAnswer int `json:"no_answer"`
	Gone     int `json:"gone"`
}

// AddressMapNetwork is one network's map. An IPv4 network is divided into
// CellCount cells of prefix length CellPrefix, a single address (32) up to
// /22 and a block above that; Cells holds those with a host. An IPv6 network
// is too large to divide, so it has one cell per known host instead.
type AddressMapNetwork struct {
	ID         uuid.UUID `json:"id"`
	Name       string    `json:"name"`
	CIDR       string    `json:"cidr"`
	CellPrefix int       `json:"cell_prefix"`
	CellCount  int       `json:"cell_count"`
	HostCount  int       `json:"host_count"`
	NewCount   int       `json:"new_count"`
	// OmittedHosts counts IPv6 hosts left out because the network has more
	// than 1024.
	OmittedHosts  int        `json:"omitted_hosts"`
	LastDiscovery *time.Time `json:"last_discovery,omitempty"`
	// DiscoveryStartedAt is set while a discovery of the network is running.
	DiscoveryStartedAt *time.Time      `json:"discovery_started_at,omitempty"`
	Cells              []AddressCell   `json:"cells"`
	Excluded           []ExcludedCells `json:"excluded"`
}

// AddressCell is a cell with at least one host.
type AddressCell struct {
	// Offset is the cell's position in the network, from 0.
	Offset int `json:"offset"`
	// Address is the host's address, or the block in CIDR notation.
	Address string `json:"address"`
	// State is the host's state. A block has the first that applies to one
	// of its hosts: new, answered, no_answer, gone.
	State string `json:"state" enums:"answered,new,no_answer,gone"`
	// HostID and Name are set for a single address; Name only when the host
	// has one.
	HostID *uuid.UUID `json:"host_id,omitempty"`
	Name   string     `json:"name,omitempty"`
	// Hosts is the number of hosts in the cell.
	Hosts int `json:"hosts"`
}

// ExcludedCells is a run of cells that scans and discoveries skip entirely.
type ExcludedCells struct {
	Offset int `json:"offset"`
	Count  int `json:"count"`
}

// AddressMap returns the map of every active network, in address order. Hosts
// first seen after newSince are new.
func (s *OverviewService) AddressMap(ctx context.Context, newSince time.Time) (*AddressMap, error) {
	networks, err := s.networks.ListNetworks(ctx, db.NetworkFilters{ActiveOnly: true})
	if err != nil {
		return nil, err
	}
	running, err := s.networks.RunningDiscoveries(ctx)
	if err != nil {
		return nil, err
	}
	hosts, err := s.hosts.ListAddressHosts(ctx)
	if err != nil {
		return nil, err
	}

	grids := make([]*networkGrid, 0, len(networks))
	for _, n := range networks {
		g, ok := newNetworkGrid(n)
		if !ok {
			continue
		}
		if err := s.excludeCells(ctx, g); err != nil {
			return nil, err
		}
		if startedAt, ok := running[n.ID]; ok {
			g.out.DiscoveryStartedAt = &startedAt
		}
		g.newSince = newSince
		grids = append(grids, g)
	}
	slices.SortFunc(grids, func(a, b *networkGrid) int {
		return cmp.Or(a.prefix.Addr().Compare(b.prefix.Addr()), cmp.Compare(a.prefix.Bits(), b.prefix.Bits()))
	})

	out := &AddressMap{NewSince: newSince, Networks: make([]AddressMapNetwork, 0, len(grids))}
	out.DeviceCount, err = db.InventoryFrom(ctx).MapDevices(ctx, hosts)
	if err != nil {
		return nil, err
	}
	placeHosts(out, grids, hosts)
	if err := s.nameCells(ctx, grids); err != nil {
		return nil, err
	}
	for _, g := range grids {
		out.Networks = append(out.Networks, g.finish())
	}
	return out, nil
}

// excludeCells marks the cells that a scan or discovery of the whole network
// skips. It asks for the exclusions the way those do, so the map also shows
// the ones that belong to an overlapping network.
func (s *OverviewService) excludeCells(ctx context.Context, g *networkGrid) error {
	if !g.prefix.Addr().Is4() {
		return nil
	}
	exclusions, err := s.networks.ApplicableUserExclusions(ctx, []string{g.prefix.String()})
	if err != nil {
		return err
	}
	g.exclude(exclusions)
	return nil
}

// placeHosts counts every host and puts it on each network that contains it.
func placeHosts(out *AddressMap, grids []*networkGrid, hosts []db.AddressHost) {
	for i := range hosts {
		h := &hosts[i]
		state := addressState(h, out.NewSince)
		out.Totals.add(state)
		addr, err := netip.ParseAddr(h.IPAddress)
		if err != nil {
			continue
		}
		addr = addr.Unmap()
		placed := false
		for _, g := range grids {
			if g.prefix.Contains(addr) {
				g.place(addr, h, state)
				placed = true
			}
		}
		if !placed {
			out.HostsOutside++
		}
	}
}

// nameCells looks up the names of the hosts that have a cell of their own.
func (s *OverviewService) nameCells(ctx context.Context, grids []*networkGrid) error {
	var ids []uuid.UUID
	for _, g := range grids {
		for _, c := range g.cells {
			if c.HostID != nil {
				ids = append(ids, *c.HostID)
			}
		}
	}
	hosts, err := s.identities(ctx, ids)
	if err != nil {
		return err
	}
	rankOrder := s.ranking.Order(ctx)
	for _, g := range grids {
		for _, c := range g.cells {
			if c.HostID == nil {
				continue
			}
			if h, ok := hosts[*c.HostID]; ok {
				c.Name = hostName(h, rankOrder)
			}
		}
	}
	return nil
}

// identities returns the hosts with the given IDs, by ID.
func (s *OverviewService) identities(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]*db.Host, error) {
	hosts, err := s.hosts.ListHostIdentities(ctx, ids)
	if err != nil {
		return nil, err
	}
	byID := make(map[uuid.UUID]*db.Host, len(hosts))
	for _, h := range hosts {
		byID[h.ID] = h
	}
	return byID, nil
}

// hostName returns the host's display name, or "" when it has none and the
// address stands in for it.
func hostName(h *db.Host, rankOrder []string) string {
	res := HostDisplayName(h, rankOrder)
	if res.Source == SourceIP {
		return ""
	}
	return res.Name
}

func addressState(h *db.AddressHost, newSince time.Time) string {
	switch {
	case h.Status == db.HostStatusGone:
		return AddressGone
	case h.FirstSeen.After(newSince):
		return AddressNew
	case h.Status == db.HostStatusUp:
		return AddressAnswered
	default:
		return AddressNoAnswer
	}
}

// statePriority orders the states of the hosts in a block; the highest is
// the block's state.
var statePriority = map[string]int{AddressGone: 1, AddressNoAnswer: 2, AddressAnswered: 3, AddressNew: 4}

func (t *AddressTotals) add(state string) {
	switch state {
	case AddressAnswered:
		t.Answered++
	case AddressNew:
		t.New++
	case AddressNoAnswer:
		t.NoAnswer++
	case AddressGone:
		t.Gone++
	}
}

// networkGrid collects one network's cells.
type networkGrid struct {
	prefix   netip.Prefix
	out      AddressMapNetwork
	cells    map[int]*AddressCell
	devices  map[uuid.UUID]bool
	newSince time.Time
}

// newNetworkGrid returns an empty grid for a network, or false when its CIDR
// cannot be parsed.
func newNetworkGrid(n *db.Network) (*networkGrid, bool) {
	prefix, err := netip.ParsePrefix(n.CIDR.String())
	if err != nil {
		return nil, false
	}
	prefix = prefix.Masked()
	g := &networkGrid{
		prefix: prefix,
		cells:  make(map[int]*AddressCell),
		out: AddressMapNetwork{
			ID: n.ID, Name: n.Name, CIDR: prefix.String(), LastDiscovery: n.LastDiscovery,
			CellPrefix: prefix.Addr().BitLen(), Excluded: make([]ExcludedCells, 0),
		},
	}
	if prefix.Addr().Is4() {
		for g.out.CellPrefix-prefix.Bits() > maxCellBits {
			g.out.CellPrefix -= cellPrefixStep
		}
		g.out.CellCount = 1 << (g.out.CellPrefix - prefix.Bits())
	}
	return g, true
}

// offset returns the position of the cell holding an IPv4 address of the
// network.
func (g *networkGrid) offset(addr netip.Addr) int {
	return int((ipv4Uint(addr) - ipv4Uint(g.prefix.Addr())) >> (addr.BitLen() - g.out.CellPrefix))
}

func ipv4Uint(addr netip.Addr) uint32 {
	b := addr.As4()
	return binary.BigEndian.Uint32(b[:])
}

// exclude marks the cells of an IPv4 network that one of the exclusions
// covers completely, in address order.
func (g *networkGrid) exclude(exclusions db.ExclusionList) {
	for _, e := range exclusions {
		p, err := netip.ParsePrefix(e.String())
		if err != nil || !p.Overlaps(g.prefix) || p.Bits() > g.out.CellPrefix {
			continue
		}
		run := ExcludedCells{Count: g.out.CellCount}
		if p.Bits() > g.prefix.Bits() {
			run = ExcludedCells{Offset: g.offset(p.Masked().Addr()), Count: 1 << (g.out.CellPrefix - p.Bits())}
		}
		g.out.Excluded = append(g.out.Excluded, run)
	}
	slices.SortFunc(g.out.Excluded, func(a, b ExcludedCells) int {
		return cmp.Or(cmp.Compare(a.Offset, b.Offset), cmp.Compare(b.Count, a.Count))
	})
}

// place adds a host at addr, which the network contains. A vacated address
// belongs to the host that took it over: its previous holder counts, as it
// does in the network's host list, but gets no cell of its own.
func (g *networkGrid) place(addr netip.Addr, h *db.AddressHost, state string) {
	g.countDevice(h, state)
	if h.Vacated && g.out.CellPrefix == addr.BitLen() {
		return
	}
	if !addr.Is4() {
		// Hosts arrive in address order, so the next free cell keeps it.
		if len(g.cells) == maxCells {
			g.out.OmittedHosts++
			return
		}
		i := len(g.cells)
		g.cells[i] = &AddressCell{Offset: i, Address: addr.String(), State: state, HostID: &h.ID, Hosts: 1}
		g.out.CellCount = len(g.cells)
		return
	}

	i := g.offset(addr)
	if c, ok := g.cells[i]; ok {
		c.Hosts++
		if statePriority[state] > statePriority[c.State] {
			c.State = state
		}
		return
	}
	c := &AddressCell{Offset: i, State: state, Hosts: 1}
	if g.out.CellPrefix == addr.BitLen() {
		c.Address, c.HostID = addr.String(), &h.ID
	} else {
		c.Address = netip.PrefixFrom(addr, g.out.CellPrefix).Masked().String()
	}
	g.cells[i] = c
}

// finish returns the network with its cells in order.
func (g *networkGrid) finish() AddressMapNetwork {
	g.out.Cells = make([]AddressCell, 0, len(g.cells))
	for _, c := range g.cells {
		g.out.Cells = append(g.out.Cells, *c)
	}
	slices.SortFunc(g.out.Cells, func(a, b AddressCell) int { return cmp.Compare(a.Offset, b.Offset) })
	return g.out
}

// HostChanges is the most recent changes to the inventory.
type HostChanges struct {
	Since         time.Time    `json:"since"`
	NewCount      int          `json:"new_count"`
	GoneCount     int          `json:"gone_count"`
	ReturnedCount int          `json:"returned_count"`
	Changes       []HostChange `json:"changes"`
}

// HostChange is a host that was found, marked gone, or seen again after that.
type HostChange struct {
	Change     string    `json:"change" enums:"new,gone,returned"`
	At         time.Time `json:"at"`
	HostID     uuid.UUID `json:"host_id"`
	IPAddress  string    `json:"ip_address"`
	Name       string    `json:"name,omitempty"`
	Vendor     string    `json:"vendor,omitempty"`
	DeviceType string    `json:"device_type,omitempty"`
	// AwaySince is when a returned host had been marked gone, if recorded.
	AwaySince *time.Time `json:"away_since,omitempty"`
}

// HostChanges returns up to limit of the changes after since, newest first.
// The counts cover all of them.
func (s *OverviewService) HostChanges(ctx context.Context, since time.Time, limit int) (*HostChanges, error) {
	found, err := s.hosts.ListHostChanges(ctx, since, limit)
	if err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, 0, len(found.Changes))
	for i := range found.Changes {
		ids = append(ids, found.Changes[i].HostID)
	}
	hosts, err := s.identities(ctx, ids)
	if err != nil {
		return nil, err
	}

	out := &HostChanges{
		Since: since, NewCount: found.NewCount, GoneCount: found.GoneCount, ReturnedCount: found.ReturnedCount,
		Changes: make([]HostChange, 0, len(found.Changes)),
	}
	rankOrder := s.ranking.Order(ctx)
	for _, c := range found.Changes {
		h, ok := hosts[c.HostID]
		if !ok {
			continue // deleted between the two queries
		}
		change := HostChange{
			Change: c.Kind, At: c.At, HostID: c.HostID, AwaySince: c.AwaySince,
			IPAddress: h.IPAddress.String(), Name: hostName(h, rankOrder),
		}
		if h.Vendor != nil {
			change.Vendor = *h.Vendor
		}
		if h.DeviceType != nil {
			change.DeviceType = *h.DeviceType
		}
		out.Changes = append(out.Changes, change)
	}
	return out, nil
}

func (g *networkGrid) countDevice(h *db.AddressHost, state string) {
	if h.DeviceID == uuid.Nil || !g.devices[h.DeviceID] {
		g.out.HostCount++
		if h.DeviceID == uuid.Nil && state == AddressNew || h.DeviceID != uuid.Nil && h.DeviceFirst.After(g.newSince) {
			g.out.NewCount++
		}
		if h.DeviceID != uuid.Nil {
			if g.devices == nil {
				g.devices = make(map[uuid.UUID]bool)
			}
			g.devices[h.DeviceID] = true
		}
	}
}
