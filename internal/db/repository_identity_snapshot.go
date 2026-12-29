package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/lifecycle"
)

// Snapshot uses the newest available data, even after an offline upgrade.
func (r *IdentityRepository) Snapshot(ctx context.Context) (lifecycle.Snapshot, error) {
	return activeIdentitySnapshot(ctx, r.database)
}

func activeIdentitySnapshot(ctx context.Context, q queryExecer) (lifecycle.Snapshot, error) {
	s := lifecycle.Bundled()
	var data []byte
	err := q.QueryRowContext(ctx, `SELECT snapshot FROM identity_schedules
 WHERE fetched_at >= $1 ORDER BY fetched_at DESC,id DESC LIMIT 1`, s.FetchedAt).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return s, nil
	}
	if err != nil {
		return lifecycle.Snapshot{}, err
	}
	return lifecycle.Decode(data)
}

func (r *IdentityRepository) SaveSnapshot(ctx context.Context, s lifecycle.Snapshot) error {
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if _, err = lifecycle.Decode(data); err != nil {
		return ErrInvalidIdentity
	}
	_, err = r.database.ExecContext(ctx, `INSERT INTO identity_schedules(id,fetched_at,snapshot)
 VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, s.ID, s.FetchedAt, string(data))
	return err
}

// Reevaluate runs without probing hosts. Fetch schedules only when the operator
// opts in. A failed refresh must not stop evaluation of cached data.
func (r *IdentityRepository) Reevaluate(ctx context.Context, online bool) error {
	var refreshErr error
	if online {
		refreshErr = r.refreshIfDue(ctx)
	}
	var ids []uuid.UUID
	if err := r.database.SelectContext(ctx, &ids, `SELECT DISTINCT host_id FROM identity_observations
		UNION SELECT host_id FROM port_banners
			WHERE version IS NOT NULL OR http_response_headers ? 'Server'
				OR raw_banner LIKE 'SSH-%' OR script_banner LIKE 'SSH-%'
		UNION SELECT host_id FROM identity_live_decisions
		UNION SELECT host_id FROM identity_findings`); err != nil {
		return err
	}
	var firstErr error
	for _, id := range ids {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		_, err := r.updateSupport(ctx, id, nil, false)
		if err != nil && !errors.Is(err, sql.ErrNoRows) && firstErr == nil {
			firstErr = err
		}
	}
	return errors.Join(refreshErr, firstErr)
}

func (r *IdentityRepository) refreshIfDue(ctx context.Context) error {
	const refreshAfter = 24 * time.Hour
	s, err := r.Snapshot(ctx)
	if err != nil || time.Since(s.FetchedAt) < refreshAfter {
		return err
	}
	next, err := lifecycle.Fetch(ctx)
	if err != nil {
		return err
	}
	return r.SaveSnapshot(ctx, next)
}
