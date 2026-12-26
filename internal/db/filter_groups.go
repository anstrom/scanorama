package db

import (
	"context"
	"database/sql"
	stderrors "errors"
	"fmt"

	"github.com/lib/pq"

	"github.com/anstrom/scanorama/internal/errors"
)

const missingGroupQuery = `SELECT f.id FROM unnest($1::uuid[]) AS f(id)
	WHERE NOT EXISTS (SELECT 1 FROM host_groups g WHERE g.id = f.id) LIMIT 1`

// requireFilterGroups returns a validation error when expr names a group that
// does not exist. Without members, "is not in the group" would match every
// host, and a bulk action on all matching hosts would act on them all.
func (r *HostRepository) requireFilterGroups(ctx context.Context, expr *FilterExpr) error {
	ids := filterGroupIDs(expr, nil)
	if len(ids) == 0 {
		return nil
	}
	var missing string
	err := r.db.QueryRowContext(ctx, missingGroupQuery, pq.Array(ids)).Scan(&missing)
	if stderrors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return sanitizeDBError("check the groups of a filter", err)
	}
	return errors.NewScanError(errors.CodeValidation, fmt.Sprintf("invalid filter: group %s does not exist", missing))
}

// filterGroupIDs appends the group IDs in expr to ids.
func filterGroupIDs(expr *FilterExpr, ids []string) []string {
	if expr == nil {
		return ids
	}
	if expr.Field == filterFieldGroup {
		return append(ids, expr.Value)
	}
	for i := range expr.Conditions {
		ids = filterGroupIDs(&expr.Conditions[i], ids)
	}
	return ids
}
