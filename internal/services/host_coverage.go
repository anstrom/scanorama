package services

import (
	"context"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
)

// hostNameLister loads the hosts matching filters with all their names.
type hostNameLister interface {
	ListHostNames(ctx context.Context, filters *db.HostFilters) ([]*db.Host, error)
}

// HostCoverage counts the hosts matching filters and those that lack a name,
// OS, device type or MAC address, over all of them rather than one page.
func (s *HostService) HostCoverage(ctx context.Context, filters *db.HostFilters) (*db.HostCoverage, error) {
	if filters == nil {
		filters = &db.HostFilters{}
	}
	filters, err := resolveNameFilter(ctx, s.repo, filters)
	if err != nil {
		return nil, err
	}
	coverage, err := s.repo.HostCoverage(ctx, filters)
	if err != nil {
		return nil, err
	}
	hosts, err := s.repo.ListHostNames(ctx, filters)
	if err != nil {
		return nil, err
	}
	coverage.MissingName = len(namelessHosts(hosts))
	return coverage, nil
}

// HostCoverageDetails returns the port and certificate details of the hosts in
// ids.
func (s *HostService) HostCoverageDetails(
	ctx context.Context, ids []uuid.UUID,
) ([]db.HostCoverageDetail, error) {
	return s.repo.HostCoverageDetails(ctx, ids)
}

// namelessHosts returns the IDs of the hosts shown by their address. The saved
// rank order only picks between the names of a host, so any order holding every
// source finds the same hosts.
func namelessHosts(hosts []*db.Host) []uuid.UUID {
	rankOrder := completeRankOrder(nil)
	ids := make([]uuid.UUID, 0)
	for _, host := range hosts {
		if HostDisplayName(host, rankOrder).Source == SourceIP {
			ids = append(ids, host.ID)
		}
	}
	return ids
}

// resolveNameFilter finds the hosts without a name when the filter expression
// asks for them. Names are resolved in Go, so the database cannot tell. Every
// service method that passes a host filter on to the repository calls this;
// an unresolved condition matches nothing. Other filters are returned as is.
func resolveNameFilter(ctx context.Context, repo hostNameLister, filters *db.HostFilters) (*db.HostFilters, error) {
	if filters == nil || !filters.Expr.NeedsNames() {
		return filters, nil
	}
	candidates := *filters
	candidates.Expr = nil
	hosts, err := repo.ListHostNames(ctx, &candidates)
	if err != nil {
		return nil, err
	}
	resolved := *filters
	resolved.Expr = filters.Expr.WithNameless(namelessHosts(hosts))
	return &resolved, nil
}
