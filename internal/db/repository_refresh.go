package db

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

// RefreshRepository reads existing discovery, host and scan records. A refresh
// itself has no persistent state.
type RefreshRepository struct{ db *DB }

func NewRefreshRepository(database *DB) *RefreshRepository {
	return &RefreshRepository{db: database}
}

// Discovery returns the job already covering this network during the refresh,
// even if it finished while another network was being discovered.
func (r *RefreshRepository) Discovery(ctx context.Context, network uuid.UUID, since time.Time) (string, error) {
	var status string
	err := r.db.GetContext(ctx, &status, `
		SELECT status FROM discovery_jobs WHERE network_id=$1 AND (status='running' OR completed_at >= $2)
		ORDER BY (status='running') DESC, completed_at DESC LIMIT 1`, network, since)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", sanitizeDBError("find refresh discovery", err)
	}
	return status, nil
}

// Hosts takes one finite snapshot after discovery. Overlapping networks
// cannot duplicate a host, and a batch limit cannot truncate the inventory.
func (r *RefreshRepository) Hosts(ctx context.Context, networks []uuid.UUID) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	err := r.db.SelectContext(ctx, &ids, `
		SELECT h.id FROM hosts h WHERE h.status='up' AND EXISTS (
			SELECT 1 FROM networks n WHERE n.id=ANY($1::uuid[]) AND n.is_active AND h.ip_address <<= n.cidr
		) ORDER BY h.id`, pq.Array(networks))
	if err != nil {
		return nil, sanitizeDBError("list refresh hosts", err)
	}
	return ids, nil
}

// Jobs waits for active scans, including manual full scans. Only automatic
// full TCP follow-ups and their timing samples are optional. StageCovered
// still sees every job when checking for a duplicate under the host lock.
func (r *RefreshRepository) Jobs(ctx context.Context, ids []uuid.UUID) ([]uuid.UUID, error) {
	var jobs []uuid.UUID
	err := r.db.SelectContext(ctx, &jobs, `
		SELECT sj.id FROM scan_jobs sj LEFT JOIN networks n ON n.id=sj.network_id
		WHERE (`+activeStageSQL+`)
		AND NOT (sj.source IS NOT DISTINCT FROM $2
			AND COALESCE(sj.smart_stage,'') IN ('full_tcp','timing_sample'))
		AND EXISTS (
			SELECT 1 FROM hosts h WHERE h.id=ANY($1::uuid[]) AND (
				(sj.smart_stage IS NULL AND `+scanTargetsHostSQL+`) OR
				(sj.stage_address=h.ip_address AND sj.address_period=address_period(h.ip_address) AND NOT h.ip_vacated))
		)`, pq.Array(ids), ScanSourceAuto)
	if err != nil {
		return nil, sanitizeDBError("list refresh jobs", err)
	}
	return jobs, nil
}

// StageCovered runs under the batch queue lock. Include jobs that finished
// during discovery or between planning and queueing, even failed attempts.
func (r *RefreshRepository) StageCovered(ctx context.Context, key StageKey, since time.Time) (bool, error) {
	var covered bool
	err := r.db.GetContext(ctx, &covered, `
		SELECT EXISTS (
			SELECT 1 FROM scan_jobs sj WHERE `+sameStageSQL+`
				AND (`+activeStageSQL+` OR (COALESCE(sj.stage_variant,'')=$4 AND sj.completed_at >= $5))
		)`, key.Address, key.Period, key.Stage, key.Variant, since)
	if err != nil {
		return false, sanitizeDBError("check refresh stage", err)
	}
	return covered, nil
}

// ScanStates reads a whole batch per poll. A removed job will be absent.
func (r *RefreshRepository) ScanStates(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	var rows []struct {
		ID     uuid.UUID `db:"id"`
		Status string    `db:"status"`
	}
	err := r.db.SelectContext(ctx, &rows, `SELECT id,status FROM scan_jobs WHERE id=ANY($1::uuid[])`, pq.Array(ids))
	if err != nil {
		return nil, sanitizeDBError("read refresh scan states", err)
	}
	states := make(map[uuid.UUID]string, len(rows))
	for _, row := range rows {
		states[row.ID] = row.Status
	}
	return states, nil
}
