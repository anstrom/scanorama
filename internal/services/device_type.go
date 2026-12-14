package services

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/google/uuid"
)

// deviceTypeBackfillBatch is how many unclassified hosts BackfillDeviceTypes
// loads per query.
const deviceTypeBackfillBatch = 200

// deviceTypeBackfillRepository is the part of db.HostRepository used to
// classify hosts that predate device type classification.
type deviceTypeBackfillRepository interface {
	ListUnclassifiedHostIDs(ctx context.Context, limit int) ([]uuid.UUID, error)
	RefreshDeviceType(ctx context.Context, hostID uuid.UUID) error
}

// BackfillDeviceTypes classifies every host that has never been classified,
// in batches, and returns how many it classified. Each classified host gets
// a device_type_source, so it drops out of the next batch; the loop stops
// when no host is left or when a whole batch fails, which keeps a
// persistent error from looping forever. Manual types are never touched.
func BackfillDeviceTypes(
	ctx context.Context, repo deviceTypeBackfillRepository, logger *slog.Logger,
) (int, error) {
	total := 0
	for {
		ids, err := repo.ListUnclassifiedHostIDs(ctx, deviceTypeBackfillBatch)
		if err != nil {
			return total, fmt.Errorf("list unclassified hosts: %w", err)
		}
		if len(ids) == 0 {
			return total, nil
		}
		classified := 0
		for _, id := range ids {
			if err := ctx.Err(); err != nil {
				return total + classified, err
			}
			if err := repo.RefreshDeviceType(ctx, id); err != nil {
				logger.Warn("device type backfill: classification failed", "host_id", id, "error", err)
				continue
			}
			classified++
		}
		total += classified
		if classified == 0 {
			return total, fmt.Errorf("device type backfill: none of %d hosts could be classified", len(ids))
		}
	}
}
