// Package scanning — helper that resolves a scan target to the registered
// network (if any) that should be stored as scan_jobs.network_id.
package scanning

import (
	"context"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
)

// findContainingNetworkSQL is the lookup query, for tests that match on it.
const findContainingNetworkSQL = db.FindContainingNetworkSQL

// findContainingNetwork returns the most-specific registered network that
// contains target, or uuid.Nil when there is none.
// See db.ScanJobRepository.FindContainingNetwork.
func findContainingNetwork(ctx context.Context, database *db.DB, target string) (uuid.UUID, error) {
	return db.NewScanJobRepository(database).FindContainingNetwork(ctx, target)
}
