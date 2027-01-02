package services

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
)

// HostIdentityStore reads what names hosts; *db.HostRepository implements it.
type HostIdentityStore interface {
	ListHostIdentities(ctx context.Context, ids []uuid.UUID) ([]*db.Host, error)
	ListHostNames(ctx context.Context, filters *db.HostFilters) ([]*db.Host, error)
}

// HostNamer gives the display name to rows that show a host but are not built
// from a host row, such as the open ports of a service.
type HostNamer struct {
	hosts   HostIdentityStore
	ranking *IdentityRanking
}

// NewHostNamer creates a HostNamer; a nil ranking names by the default order.
func NewHostNamer(hosts HostIdentityStore, ranking *IdentityRanking) *HostNamer {
	return &HostNamer{hosts: hosts, ranking: ranking}
}

// NamedHost is one row to name: the host it shows and where its name goes.
type NamedHost struct {
	ID        uuid.UUID
	IPAddress string
	Name      *db.HostName
}

// SetNames resolves the display name of every row, the same one the host list
// shows. All rows are looked up together, so call it once per response: the
// number of queries does not depend on the number of rows. A host deleted
// meanwhile is named by its address. A nil n is a handler built without
// WithHostNames: that is an error, or no host would ever show its name.
func (n *HostNamer) SetNames(ctx context.Context, rows []NamedHost) error {
	if len(rows) == 0 {
		return nil
	}
	if n == nil {
		return errors.New("no host namer set to name the hosts shown")
	}
	byHost := make(map[uuid.UUID][]*db.HostName, len(rows))
	ids := make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		*row.Name = db.HostName{DisplayName: row.IPAddress, DisplayNameSource: string(SourceIP)}
		if byHost[row.ID] == nil {
			ids = append(ids, row.ID)
		}
		byHost[row.ID] = append(byHost[row.ID], row.Name)
	}
	hosts, err := n.hosts.ListHostIdentities(ctx, ids)
	if err != nil {
		return err
	}
	rankOrder := n.ranking.Order(ctx)
	for _, host := range hosts {
		res := HostDisplayName(host, rankOrder)
		if res.Source == SourceIP {
			continue
		}
		for _, name := range byHost[host.ID] {
			*name = db.HostName{DisplayName: res.Name, DisplayNameSource: string(res.Source)}
		}
	}
	return nil
}

// Matching returns the hosts whose display name contains search, whatever the
// case. All addresses of a device with that name count.
func (n *HostNamer) Matching(ctx context.Context, search string) ([]uuid.UUID, error) {
	if n == nil {
		return nil, errors.New("no host namer set to search host names")
	}
	hosts, err := n.hosts.ListHostNames(ctx, &db.HostFilters{Search: search})
	if err != nil {
		return nil, err
	}
	rankOrder := n.ranking.Order(ctx)
	ids := make([]uuid.UUID, 0, len(hosts))
	for _, host := range hosts {
		name := HostDisplayName(host, rankOrder)
		if name.Source == SourceIP || !strings.Contains(strings.ToLower(name.Name), strings.ToLower(search)) {
			continue
		}
		ids = append(ids, host.ID)
		if host.Device != nil {
			for _, member := range host.Device.Members {
				ids = append(ids, member.ID)
			}
		}
	}
	return ids, nil
}

// HostDisplayName resolves the display name of a host loaded with its names
// from other tables, as ListHosts and ListHostIdentities load it. rankOrder
// comes from IdentityRanking.Order.
func HostDisplayName(host *db.Host, rankOrder []string) IdentityResolution {
	if host.Device == nil {
		return ResolveDisplayName(HostIdentityInputs(host), rankOrder)
	}
	best := IdentityResolution{Name: host.IPAddress.String(), Source: SourceIP}
	sources := rankedSources(rankOrder)
	var chosen *db.Host
	for _, h := range host.Device.Members {
		name := ResolveDisplayName(HostIdentityInputs(h), rankOrder)
		if name.Source == SourceIP {
			continue
		}
		if chosen == nil || betterDeviceName(name.Source, best.Source, h, chosen, sources) {
			best, chosen = name, h
		}
	}
	return best
}

func betterDeviceName(a, b Source, h, chosen *db.Host, sources []Source) bool {
	userA, userB := a == SourceCustom || a == SourceManual, b == SourceCustom || b == SourceManual
	if userA != userB {
		return userA
	}
	if userA {
		return h.NameDecidedAt.After(chosen.NameDecidedAt)
	}
	return slices.Index(sources, a) < slices.Index(sources, b)
}
