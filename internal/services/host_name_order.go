package services

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
)

// ListHostIDsByName returns the IDs of all hosts matching filters in the order
// of their display names, resolved with filters.NameRankOrder, in the direction
// of filters.SortOrder. Case does not
// count. Hosts shown by their address, having no name, come last in either
// direction, as NULLs do when sorting by a column, and are ordered by address.
//
// The names decide the order and are resolved in Go, so this reads the names
// of every matching host, not only of the page wanted.
func (s *HostService) ListHostIDsByName(ctx context.Context, filters *db.HostFilters) ([]uuid.UUID, error) {
	filters, err := resolveNameFilter(ctx, s.repo, filters)
	if err != nil {
		return nil, err
	}
	hosts, err := s.repo.ListHostNames(ctx, filters)
	if err != nil {
		return nil, err
	}
	rankOrder := completeRankOrder(filters.NameRankOrder)
	return orderHostsByName(hosts, rankOrder, strings.EqualFold(filters.SortOrder, "asc")), nil
}

// ListHostsByID returns the hosts with the given IDs in the order of ids,
// without those that no longer exist.
func (s *HostService) ListHostsByID(ctx context.Context, ids []uuid.UUID) ([]*db.Host, error) {
	return s.repo.ListHostsByID(ctx, ids)
}

func (s *HostService) listHostsByName(
	ctx context.Context, filters *db.HostFilters, offset, limit int,
) ([]*db.Host, int64, error) {
	ids, err := s.ListHostIDsByName(ctx, filters)
	if err != nil {
		return nil, 0, err
	}
	start := min(max(offset, 0), len(ids))
	hosts, err := s.repo.ListHostsByID(ctx, ids[start:min(start+limit, len(ids))])
	if err != nil {
		return nil, 0, err
	}
	return hosts, int64(len(ids)), nil
}

func orderHostsByName(hosts []*db.Host, rankOrder []string, ascending bool) []uuid.UUID {
	type entry struct {
		host *db.Host
		name string // lower case; empty when the host has no name
	}
	entries := make([]entry, 0, len(hosts))
	for _, host := range hosts {
		e := entry{host: host}
		if name := HostDisplayName(host, rankOrder); name.Source != SourceIP {
			e.name = strings.ToLower(name.Name)
		}
		entries = append(entries, e)
	}
	slices.SortFunc(entries, func(a, b entry) int {
		if (a.name == "") != (b.name == "") {
			if a.name == "" {
				return 1
			}
			return -1
		}
		order := cmp.Or(
			strings.Compare(a.name, b.name),
			slices.Compare(a.host.IPAddress.To16(), b.host.IPAddress.To16()),
		)
		if !ascending {
			order = -order
		}
		// The ID keeps equal hosts in place from page to page.
		return cmp.Or(order, slices.Compare(a.host.ID[:], b.host.ID[:]))
	})
	ids := make([]uuid.UUID, 0, len(entries))
	for _, e := range entries {
		ids = append(ids, e.host.ID)
	}
	return ids
}
