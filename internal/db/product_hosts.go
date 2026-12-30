package db

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/identity"
)

// ProductCounts uses the same membership as the host filter, before paging.
func (r *HostRepository) ProductCounts(ctx context.Context) (map[string]int, error) {
	hosts, err := r.productHosts(ctx)
	if err != nil {
		return nil, err
	}
	counts := make(map[string]int, len(hosts))
	for product, ids := range hosts {
		counts[product] = len(ids)
	}
	return counts, nil
}

func (r *HostRepository) hostsForProduct(ctx context.Context, filter string) ([]uuid.UUID, error) {
	products, err := r.productHosts(ctx)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(filter, "~") {
		for id, hosts := range products {
			if identity.LocalProductFilter(id) == filter {
				return r.productAddresses(ctx, hosts), nil
			}
		}
	}
	return r.productAddresses(ctx, products[filter]), nil
}

func (r *HostRepository) productAddresses(ctx context.Context, ids []uuid.UUID) []uuid.UUID {
	if v := r.db.inventory(ctx); v != nil && len(v.groups) > 0 {
		return v.groups.expand(ids)
	}
	return ids
}

// The unfiltered host list includes gone hosts. Resolve all IDs together,
// including software and operator decisions, in one inventory snapshot.
func (r *HostRepository) productHosts(ctx context.Context) (map[string][]uuid.UUID, error) {
	v := r.db.inventory(ctx)
	if v == nil {
		var err error
		v, err = NewIdentityRepository(r.db).BeginInventory(ctx)
		if err != nil {
			return nil, err
		}
		defer v.Close()
	}
	if v.products != nil {
		return v.products, nil
	}
	if err := v.all(ctx); err != nil {
		return nil, fmt.Errorf("identify hosts for products: %w", err)
	}
	v.products = make(map[string][]uuid.UUID)
	if len(v.hosts) == 0 {
		return v.products, nil
	}
	groups, err := v.membership(ctx)
	if err != nil {
		return nil, err
	}
	seen := make(map[uuid.UUID]map[string]bool)
	for id, host := range v.hosts {
		for _, product := range host.Products {
			key := id
			if members := groups[id]; members != nil {
				key = members[0]
				if seen[key] == nil {
					seen[key] = make(map[string]bool)
				}
				if seen[key][product] {
					continue
				}
				seen[key][product] = true
			}
			v.products[product] = append(v.products[product], key)
		}
	}
	return v.products, nil
}
