package services

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
)

const vendorBackfillBatch = 500

// vendorBackfillRepository is the part of db.HostRepository used to fill in
// vendors for hosts that have a MAC address but no vendor.
type vendorBackfillRepository interface {
	ListHostsMissingVendor(ctx context.Context, after uuid.UUID, limit int) ([]db.HostMAC, error)
	SetVendorIfEmpty(ctx context.Context, id uuid.UUID, vendor string) (bool, error)
	RefreshDeviceType(ctx context.Context, hostID uuid.UUID) error
}

// BackfillVendors gives every host that has a MAC address and no vendor the
// vendor vendorFor returns for it (empty means none: the host is left as is),
// then re-runs the device type classifier for it, since the vendor is a
// classifier signal. Callers pass a registry-only lookup: a locally
// administered MAC may belong to a VM or container, so the randomized label
// is left to discovery. It returns how many hosts it updated.
func BackfillVendors(
	ctx context.Context, repo vendorBackfillRepository, vendorFor func(mac string) string, logger *slog.Logger,
) (int, error) {
	filled := 0
	var after uuid.UUID
	for {
		hosts, err := repo.ListHostsMissingVendor(ctx, after, vendorBackfillBatch)
		if err != nil {
			return filled, fmt.Errorf("list hosts missing vendor: %w", err)
		}
		if len(hosts) == 0 {
			return filled, nil
		}
		for _, h := range hosts {
			after = h.ID
			if err := ctx.Err(); err != nil {
				return filled, err
			}
			vendor := vendorFor(h.MAC)
			if vendor == "" {
				continue
			}
			changed, err := repo.SetVendorIfEmpty(ctx, h.ID, vendor)
			if err != nil {
				logger.Warn("vendor backfill: update failed", "host_id", h.ID, "error", err)
				continue
			}
			if !changed {
				continue // a concurrent discovery run filled it first
			}
			filled++
			if err := repo.RefreshDeviceType(ctx, h.ID); err != nil {
				logger.Warn("vendor backfill: device type refresh failed", "host_id", h.ID, "error", err)
			}
		}
	}
}
