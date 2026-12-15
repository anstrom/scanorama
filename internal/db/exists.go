package db

import (
	"context"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/errors"
)

// Queries that report whether the parent of a sub-resource list exists.
const (
	groupExistsQuery           = "SELECT EXISTS(SELECT 1 FROM host_groups WHERE id = $1)"
	hostExistsQuery            = "SELECT EXISTS(SELECT 1 FROM hosts WHERE id = $1)"
	networkExistsQuery         = "SELECT EXISTS(SELECT 1 FROM networks WHERE id = $1)"
	webhookEndpointExistsQuery = "SELECT EXISTS(SELECT 1 FROM webhook_endpoints WHERE id = $1)"
)

// requireRow returns a not-found error naming resource when existsQuery,
// a SELECT EXISTS(...) taking the ID as $1, reports no row with that ID.
// List methods call it when they find nothing, so that a list under a
// parent that doesn't exist is reported as not found rather than empty.
func requireRow(ctx context.Context, database *DB, existsQuery, resource string, id uuid.UUID) error {
	var exists bool
	if err := database.QueryRowContext(ctx, existsQuery, id).Scan(&exists); err != nil {
		return sanitizeDBError("check "+resource+" existence", err)
	}
	if !exists {
		return errors.ErrNotFoundWithID(resource, id.String())
	}
	return nil
}
