package db

import (
	"context"
	"fmt"
	"strings"
	"time"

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
				return hosts, nil
			}
		}
	}
	return products[filter], nil
}

// The unfiltered host list includes gone hosts. Resolve all IDs together,
// including software and operator decisions, in one inventory snapshot.
func (r *HostRepository) productHosts(ctx context.Context) (map[string][]uuid.UUID, error) {
	repo := NewIdentityRepository(r.db)
	repo.SupportCatalog = r.db.identityCatalog
	catalog, err := repo.supportCatalog(ctx)
	if err != nil {
		return nil, err
	}
	tx, err := r.db.beginSnapshot(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin product inventory: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, "SELECT id FROM hosts")
	if err != nil {
		return nil, sanitizeDBError("list hosts for products", err)
	}
	defer closeRows(rows)
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, sanitizeDBError("read host for products", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, sanitizeDBError("read hosts for products", err)
	}
	products := make(map[string][]uuid.UUID)
	if len(ids) == 0 {
		return products, nil
	}
	page, err := repo.readResolverInputs(ctx, tx, ids, time.Now(), catalog.Rules)
	if err != nil {
		return nil, fmt.Errorf("identify hosts for products: %w", err)
	}
	page.eachResolution(catalog, func(id uuid.UUID, host *identity.Resolution) {
		for _, product := range host.Identity.DisplayProducts(catalog.Products) {
			products[product] = append(products[product], id)
		}
	})
	return products, nil
}
