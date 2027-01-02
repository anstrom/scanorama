// Package db provides typed repository for discovery job database operations.
package db

import (
	"context"
	"database/sql"
	stderrors "errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"

	"github.com/anstrom/scanorama/internal/errors"
)

// DiscoveryRepository implements DiscoveryStore against a *DB connection.
type DiscoveryRepository struct {
	db *DB
}

// NewDiscoveryRepository creates a new DiscoveryRepository.
func NewDiscoveryRepository(db *DB) *DiscoveryRepository {
	return &DiscoveryRepository{db: db}
}

// ErrDiscoveryAlreadyRunning is wrapped by the error StartDiscoveryJob and
// SaveDiscoveryJob return when the job's network already has a running
// discovery job. That error is a CodeConflict DatabaseError, so the API
// answers it with 409.
var ErrDiscoveryAlreadyRunning = stderrors.New("a discovery job is already running on this network")

// oneRunningDiscoveryIndex is the partial unique index (migration 046) that
// allows at most one running discovery job per network_id.
const oneRunningDiscoveryIndex = "idx_discovery_jobs_one_running_per_network"

// discoveryRunningConflict returns a conflict error wrapping
// ErrDiscoveryAlreadyRunning when err is a violation of
// oneRunningDiscoveryIndex, and nil otherwise.
func discoveryRunningConflict(operation string, err error) error {
	pqErr := pq.As(err)
	if pqErr == nil || pqErr.Code != pqerror.UniqueViolation || pqErr.Constraint != oneRunningDiscoveryIndex {
		return nil
	}
	dbErr := errors.NewDatabaseError(errors.CodeConflict, ErrDiscoveryAlreadyRunning.Error())
	dbErr.Operation = operation
	dbErr.Cause = fmt.Errorf("%w: %w", ErrDiscoveryAlreadyRunning, err)
	return dbErr
}

// discoveryJobColumns is the column list every discovery job query returns,
// in the order scanDiscoveryJob reads it.
const discoveryJobColumns = `id, network_id, network, method, started_at, completed_at,
	hosts_discovered, hosts_responsive, status, created_at, updated_at, error_message, unprivileged, remote`

// scanDiscoveryJob reads one row of discoveryJobColumns.
func scanDiscoveryJob(row interface{ Scan(dest ...any) error }) (*DiscoveryJob, error) {
	job := &DiscoveryJob{}
	err := row.Scan(
		&job.ID,
		&job.NetworkID,
		&job.Network,
		&job.Method,
		&job.StartedAt,
		&job.CompletedAt,
		&job.HostsDiscovered,
		&job.HostsResponsive,
		&job.Status,
		&job.CreatedAt,
		&job.UpdatedAt,
		&job.ErrorMessage,
		&job.Unprivileged,
		&job.Remote,
	)
	return job, err
}

// DiscoveryStoppedByUser is the reason recorded on a discovery a user stopped.
const DiscoveryStoppedByUser = "stopped by user"

// unresolvedDiscoveryCondition selects the jobs DiscoveryFilters.Unresolved
// describes. A failure without a started_at is dated by completed_at, when it
// failed: a job that never ran may have been created long before. A completed
// run without one is a scheduled run recorded before they set it, dated by
// created_at.
const unresolvedDiscoveryCondition = `
		  AND d.status = 'failed'
		  AND COALESCE(d.completed_at, d.started_at, d.created_at) > NOW() - INTERVAL '24 hours'
		  AND COALESCE(d.error_message, '') <> '` + DiscoveryStoppedByUser + `'
		  AND NOT EXISTS (
			SELECT 1
			FROM discovery_jobs later
			WHERE later.status = 'completed'
			  AND later.network = d.network
			  AND COALESCE(later.started_at, later.created_at)
				> COALESCE(d.started_at, d.completed_at, d.created_at))`

// ListDiscoveryJobs retrieves discovery jobs with filtering and pagination.
func (r *DiscoveryRepository) ListDiscoveryJobs(
	ctx context.Context,
	filters DiscoveryFilters,
	offset, limit int,
) ([]*DiscoveryJob, int64, error) {
	where := `
		WHERE ($1 = '' OR status = $1)
		  AND ($2 = '' OR method = $2)`
	if filters.Unresolved {
		where += unresolvedDiscoveryCondition
	}
	// where is built from constants only; the filter values are bound as $1 and $2.
	// nosemgrep: go.lang.security.audit.database.string-formatted-query.string-formatted-query
	countQuery := `
		SELECT COUNT(*)
		FROM discovery_jobs d` + where

	var total int64
	if err := r.db.QueryRowContext(ctx, countQuery, filters.Status, filters.Method).Scan(&total); err != nil {
		return nil, 0, sanitizeDBError("count discovery jobs", err)
	}

	listQuery := `
		SELECT ` + discoveryJobColumns + `
		FROM discovery_jobs d` + where + `
		ORDER BY created_at DESC
		LIMIT $3 OFFSET $4`

	rows, err := r.db.QueryContext(ctx, listQuery, filters.Status, filters.Method, limit, offset)
	if err != nil {
		return nil, 0, sanitizeDBError("list discovery jobs", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			slog.Warn("failed to close rows", "error", err)
		}
	}()

	jobs := []*DiscoveryJob{}
	for rows.Next() {
		job, err := scanDiscoveryJob(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("failed to scan discovery job row: %w", err)
		}
		jobs = append(jobs, job)
	}

	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("failed to iterate discovery job rows: %w", err)
	}

	return jobs, total, nil
}

// CreateDiscoveryJob creates a new discovery job.
func (r *DiscoveryRepository) CreateDiscoveryJob(
	ctx context.Context, input CreateDiscoveryJobInput,
) (*DiscoveryJob, error) {
	if len(input.Networks) == 0 {
		return nil, fmt.Errorf("networks are required and must be a string array")
	}

	method, err := DiscoveryJobMethod(input.Method)
	if err != nil {
		return nil, err
	}

	network := input.Networks[0]
	if input.NetworkID != nil {
		if err := r.checkJobNetwork(ctx, *input.NetworkID, network); err != nil {
			return nil, err
		}
	}

	jobID := uuid.New()
	now := time.Now().UTC()

	// A job without a network_id is linked to the saved network whose CIDR
	// it targets exactly, so its run updates that network's last discovery
	// and appears in its discovery history whichever client created it.
	query := `
		INSERT INTO discovery_jobs
		    (id, network_id, network, method, status, created_at, hosts_discovered, hosts_responsive)
		VALUES ($1, COALESCE($2::uuid, (SELECT id FROM networks WHERE cidr = $3::cidr)),
		        $3, $4, 'pending', $5, 0, 0)
		RETURNING ` + discoveryJobColumns + `
	`

	job, err := scanDiscoveryJob(r.db.QueryRowContext(ctx, query, jobID, input.NetworkID, network, method, now))
	if err != nil {
		return nil, sanitizeDBError("create discovery job", err)
	}

	return job, nil
}

// checkJobNetwork verifies that the saved network a job is linked to exists
// and has the job's CIDR, so a job is never linked to another network.
func (r *DiscoveryRepository) checkJobNetwork(ctx context.Context, networkID uuid.UUID, network string) error {
	var cidr string
	var matches bool
	err := r.db.QueryRowContext(ctx,
		`SELECT cidr::text, cidr = $2::cidr FROM networks WHERE id = $1`, networkID, network,
	).Scan(&cidr, &matches)
	if stderrors.Is(err, sql.ErrNoRows) {
		return errors.ErrNotFoundWithID("network", networkID.String())
	}
	if err != nil {
		return sanitizeDBError("check discovery job network", err)
	}
	if !matches {
		return errors.NewScanError(errors.CodeValidation, fmt.Sprintf(
			"network_id %s is network %s, not %s", networkID, cidr, network))
	}
	return nil
}

// GetDiscoveryJob retrieves a discovery job by ID.
func (r *DiscoveryRepository) GetDiscoveryJob(ctx context.Context, id uuid.UUID) (*DiscoveryJob, error) {
	query := `
		SELECT ` + discoveryJobColumns + `
		FROM discovery_jobs
		WHERE id = $1`

	job, err := scanDiscoveryJob(r.db.QueryRowContext(ctx, query, id))
	if err != nil {
		if stderrors.Is(err, sql.ErrNoRows) {
			return nil, errors.ErrNotFoundWithID("discovery job", id.String())
		}
		return nil, sanitizeDBError("get discovery job", err)
	}

	return job, nil
}

// UpdateDiscoveryJob updates an existing discovery job.
func (r *DiscoveryRepository) UpdateDiscoveryJob(
	ctx context.Context, id uuid.UUID, input UpdateDiscoveryJobInput,
) (*DiscoveryJob, error) {
	const existsQuery = "SELECT EXISTS(SELECT 1 FROM discovery_jobs WHERE id = $1)"
	if err := requireRow(ctx, r.db, existsQuery, "discovery job", id); err != nil {
		return nil, err
	}

	// Build dynamic SET clause from non-nil pointer fields.
	var setParts []string
	var args []interface{}
	argIndex := 1

	if input.Method != nil {
		method, err := DiscoveryJobMethod(*input.Method)
		if err != nil {
			return nil, err
		}
		setParts = append(setParts, fmt.Sprintf("method = $%d", argIndex))
		args = append(args, method)
		argIndex++
	}
	if input.Status != nil {
		setParts = append(setParts, fmt.Sprintf("status = $%d", argIndex))
		args = append(args, *input.Status)
		argIndex++
	}
	if input.HostsDiscovered != nil {
		setParts = append(setParts, fmt.Sprintf("hosts_discovered = $%d", argIndex))
		args = append(args, *input.HostsDiscovered)
		argIndex++
	}
	if input.HostsResponsive != nil {
		setParts = append(setParts, fmt.Sprintf("hosts_responsive = $%d", argIndex))
		args = append(args, *input.HostsResponsive)
		argIndex++
	}
	if input.StartedAt != nil {
		setParts = append(setParts, fmt.Sprintf("started_at = $%d", argIndex))
		args = append(args, *input.StartedAt)
		argIndex++
	}
	if input.Unprivileged != nil {
		setParts = append(setParts, fmt.Sprintf("unprivileged = $%d", argIndex))
		args = append(args, *input.Unprivileged)
		argIndex++
	}
	if input.CompletedAt != nil {
		setParts = append(setParts, fmt.Sprintf("completed_at = $%d", argIndex))
		args = append(args, *input.CompletedAt)
		argIndex++
	}

	if len(setParts) == 0 {
		return nil, fmt.Errorf("no valid fields to update")
	}

	args = append(args, id)

	jobID := "id = $" + strconv.Itoa(argIndex)
	query := "UPDATE discovery_jobs SET " + strings.Join(setParts, ", ") + " WHERE " + jobID + input.statusGuard()
	if input.Status != nil {
		query = lockDiscoveryNetworkPrefix + jobID + lockDiscoveryNetworkSuffix + query + discoveryNetworksLockedSQL
	}
	job, err := scanDiscoveryJob(r.db.QueryRowContext(ctx, query+" RETURNING "+discoveryJobColumns, args...))
	if err != nil {
		return nil, sanitizeDBError("update discovery job", err)
	}

	return job, nil
}

// DeleteDiscoveryJob deletes a discovery job by ID.
func (r *DiscoveryRepository) DeleteDiscoveryJob(ctx context.Context, id uuid.UUID) error {
	result, err := r.db.ExecContext(ctx, "DELETE FROM discovery_jobs WHERE id = $1", id)
	if err != nil {
		return sanitizeDBError("delete discovery job", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}

	if rowsAffected == 0 {
		return errors.ErrNotFoundWithID("discovery job", id.String())
	}

	return nil
}

// StartDiscoveryJob moves a pending discovery job to running. It claims the
// job; started_at is set when the run begins (MarkDiscoveryJobStarted), which
// is later when the job waits for a worker. It returns not found when there is
// no such job and a conflict naming the status when the job is not pending.
// When the job's network already has a running job it returns a conflict
// wrapping ErrDiscoveryAlreadyRunning and leaves the job pending: the database
// checks this atomically, so of two concurrent starts on one network only one
// wins.
func (r *DiscoveryRepository) StartDiscoveryJob(ctx context.Context, id uuid.UUID) error {
	const operation = "start discovery job"
	query := `
		UPDATE discovery_jobs
		SET status = 'running'
		WHERE id = $1 AND status = 'pending'`

	result, err := r.db.ExecContext(ctx, query, id)
	if err != nil {
		if conflict := discoveryRunningConflict(operation, err); conflict != nil {
			return conflict
		}
		return sanitizeDBError(operation, err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}

	if rowsAffected == 0 {
		return r.startRefusal(ctx, id)
	}

	return nil
}

// startRefusal says why a start changed no row: the job does not exist, or it
// is in a status that cannot be started.
func (r *DiscoveryRepository) startRefusal(ctx context.Context, id uuid.UUID) error {
	var status string
	err := r.db.QueryRowContext(ctx, `SELECT status FROM discovery_jobs WHERE id = $1`, id).Scan(&status)
	if stderrors.Is(err, sql.ErrNoRows) {
		return errors.ErrNotFoundWithID("discovery job", id.String())
	}
	if err != nil {
		return sanitizeDBError("check discovery job status", err)
	}
	return errors.NewScanError(errors.CodeConflict,
		fmt.Sprintf("discovery job is in state %q, expected %q", status, DiscoveryJobStatusPending))
}

// CountRunningDiscoveryJobs returns how many discovery jobs are running.
func (r *DiscoveryRepository) CountRunningDiscoveryJobs(ctx context.Context) (int, error) {
	var n int
	if err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM discovery_jobs WHERE status = $1`, DiscoveryJobStatusRunning,
	).Scan(&n); err != nil {
		return 0, sanitizeDBError("count running discovery jobs", err)
	}
	return n, nil
}

// ListDiscoveryJobsByNetwork retrieves discovery jobs linked to a specific network,
// ordered most-recent first, with pagination.
func (r *DiscoveryRepository) ListDiscoveryJobsByNetwork(
	ctx context.Context, networkID uuid.UUID, offset, limit int,
) ([]*DiscoveryJob, int64, error) {
	var total int64
	if err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM discovery_jobs WHERE network_id = $1`, networkID,
	).Scan(&total); err != nil {
		return nil, 0, sanitizeDBError("count discovery jobs by network", err)
	}
	if total == 0 {
		if err := requireRow(ctx, r.db, networkExistsQuery, "network", networkID); err != nil {
			return nil, 0, err
		}
		return []*DiscoveryJob{}, 0, nil
	}

	rows, err := r.db.QueryContext(ctx, `
		SELECT `+discoveryJobColumns+`
		FROM discovery_jobs
		WHERE network_id = $1
		ORDER BY created_at DESC
		LIMIT $2 OFFSET $3`,
		networkID, limit, offset,
	)
	if err != nil {
		return nil, 0, sanitizeDBError("list discovery jobs by network", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			slog.Warn("failed to close rows", "error", err)
		}
	}()

	jobs := []*DiscoveryJob{}
	for rows.Next() {
		job, err := scanDiscoveryJob(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("failed to scan discovery job row: %w", err)
		}
		jobs = append(jobs, job)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("failed to iterate discovery job rows: %w", err)
	}
	return jobs, total, nil
}

// Discovery status changes can stamp the network from a job trigger. Consume
// this CTE before updating the job so network deletion can take the same order.
const lockDiscoveryNetworkPrefix = `WITH locked_networks AS MATERIALIZED (
	SELECT id FROM networks
	WHERE id IN (SELECT network_id FROM discovery_jobs WHERE `

const lockDiscoveryNetworkSuffix = `)
	ORDER BY id FOR NO KEY UPDATE
) `

const discoveryNetworksLockedSQL = ` AND (SELECT count(*) FROM locked_networks) >= 0`

// StopDiscoveryJob ends a running discovery job as failed and records why,
// for example "stopped by user" or the error the run ended with.
func (r *DiscoveryRepository) StopDiscoveryJob(ctx context.Context, id uuid.UUID, reason string) error {
	query := lockDiscoveryNetworkPrefix + "id = $1" + lockDiscoveryNetworkSuffix + `
		UPDATE discovery_jobs
		SET status = 'failed', completed_at = NOW(), error_message = NULLIF($2, '')
		WHERE id = $1 AND status = 'running'` + discoveryNetworksLockedSQL

	result, err := r.db.ExecContext(ctx, query, id, reason)
	if err != nil {
		return sanitizeDBError("stop discovery job", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}

	if rowsAffected == 0 {
		return errors.ErrNotFoundWithID("discovery job", id.String())
	}

	return nil
}

// GetDiscoveryDiff computes a diff for a single discovery run, returning the
// sets of new, gone, and changed hosts along with an unchanged count.
// Returns a not-found error (convertible to HTTP 404) when the job does not exist.
func (r *DiscoveryRepository) GetDiscoveryDiff(ctx context.Context, jobID uuid.UUID) (*DiscoveryDiff, error) {
	// ── existence check ────────────────────────────────────────────────────
	var exists bool
	if err := r.db.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM discovery_jobs WHERE id = $1)`, jobID,
	).Scan(&exists); err != nil {
		return nil, sanitizeDBError("check discovery job for diff", err)
	}
	if !exists {
		return nil, errors.ErrNotFoundWithID("discovery job", jobID.String())
	}

	// ── new hosts ──────────────────────────────────────────────────────────
	newHosts, err := r.queryDiffHosts(ctx, `
		SELECT h.id, host(h.ip_address) AS ip_address, h.hostname,
		       h.status, h.previous_status, h.vendor, h.mac_address::text, h.last_seen, h.first_seen
		FROM hosts h
		JOIN discovery_jobs dj ON dj.id = $1
		WHERE h.ip_address <<= dj.network::cidr
		  AND h.first_seen >= dj.created_at
		  AND (dj.completed_at IS NULL OR h.first_seen <= dj.completed_at)
		ORDER BY h.first_seen ASC`, jobID, "query new hosts for diff")
	if err != nil {
		return nil, err
	}

	// ── gone hosts ─────────────────────────────────────────────────────────
	goneHosts, err := r.queryDiffHosts(ctx, `
		SELECT h.id, host(h.ip_address) AS ip_address, h.hostname,
		       h.status, h.previous_status, h.vendor, h.mac_address::text, h.last_seen, h.first_seen
		FROM hosts h
		JOIN host_timeout_events te ON te.host_id = h.id
		WHERE te.discovery_run_id = $1
		ORDER BY h.last_seen DESC`, jobID, "query gone hosts for diff")
	if err != nil {
		return nil, err
	}

	// ── changed hosts ──────────────────────────────────────────────────────
	changedHosts, err := r.queryDiffHosts(ctx, `
		SELECT DISTINCT ON (h.id)
		       h.id, host(h.ip_address) AS ip_address, h.hostname,
		       h.status, h.previous_status, h.vendor, h.mac_address::text, h.last_seen, h.first_seen
		FROM hosts h
		JOIN host_status_events se ON se.host_id = h.id
		JOIN discovery_jobs dj ON dj.id = $1
		WHERE h.ip_address <<= dj.network::cidr
		  AND se.changed_at >= dj.created_at
		  AND (dj.completed_at IS NULL OR se.changed_at <= dj.completed_at)
		  AND se.to_status != 'gone'
		  AND h.first_seen < dj.created_at
		ORDER BY h.id, se.changed_at DESC`, jobID, "query changed hosts for diff")
	if err != nil {
		return nil, err
	}

	// ── total hosts in network ─────────────────────────────────────────────
	var total int
	if err := r.db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM hosts h
		JOIN discovery_jobs dj ON dj.id = $1
		WHERE h.ip_address <<= dj.network::cidr`, jobID,
	).Scan(&total); err != nil {
		return nil, sanitizeDBError("count total hosts for diff", err)
	}

	unchanged := total - len(newHosts) - len(goneHosts) - len(changedHosts)
	if unchanged < 0 {
		unchanged = 0
	}

	return &DiscoveryDiff{
		JobID:          jobID,
		NewHosts:       newHosts,
		GoneHosts:      goneHosts,
		ChangedHosts:   changedHosts,
		UnchangedCount: unchanged,
	}, nil
}

// queryDiffHosts runs a single diff-host query and scans the results into a
// []DiffHost slice. It is a shared helper used by GetDiscoveryDiff.
func (r *DiscoveryRepository) queryDiffHosts(
	ctx context.Context, query string, jobID uuid.UUID, operation string,
) ([]DiffHost, error) {
	rows, err := r.db.QueryContext(ctx, query, jobID)
	if err != nil {
		return nil, sanitizeDBError(operation, err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			slog.Warn("failed to close diff-host rows", "error", err)
		}
	}()

	hosts := []DiffHost{}
	for rows.Next() {
		var h DiffHost
		if err := rows.Scan(
			&h.ID,
			&h.IPAddress,
			&h.Hostname,
			&h.Status,
			&h.PreviousStatus,
			&h.Vendor,
			&h.MACAddress,
			&h.LastSeen,
			&h.FirstSeen,
		); err != nil {
			return nil, fmt.Errorf("failed to scan diff host row: %w", err)
		}
		hosts = append(hosts, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to iterate diff host rows: %w", err)
	}

	return hosts, nil
}

// queryDiffHostsTwo runs a diff-host query parameterised with two UUIDs
// ($1 = jobA, $2 = jobB) and scans the results into a []DiffHost slice.
// It is used by CompareDiscoveryRuns for queries that reference both runs.
func (r *DiscoveryRepository) queryDiffHostsTwo(
	ctx context.Context, query string, jobA, jobB uuid.UUID, operation string,
) ([]DiffHost, error) {
	rows, err := r.db.QueryContext(ctx, query, jobA, jobB)
	if err != nil {
		return nil, sanitizeDBError(operation, err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			slog.Warn("failed to close diff-host rows", "error", err)
		}
	}()

	hosts := []DiffHost{}
	for rows.Next() {
		var h DiffHost
		if err := rows.Scan(
			&h.ID,
			&h.IPAddress,
			&h.Hostname,
			&h.Status,
			&h.PreviousStatus,
			&h.Vendor,
			&h.MACAddress,
			&h.LastSeen,
			&h.FirstSeen,
		); err != nil {
			return nil, fmt.Errorf("failed to scan diff host row: %w", err)
		}
		hosts = append(hosts, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to iterate diff host rows: %w", err)
	}

	return hosts, nil
}

// compareRunInfo holds the fields needed from a discovery_job row for comparison.
type compareRunInfo struct {
	network     string
	completedAt *time.Time
}

// loadCompareRunInfo loads the network and completedAt for a discovery job.
// Returns ErrNotFound if the job does not exist.
func (r *DiscoveryRepository) loadCompareRunInfo(
	ctx context.Context, id uuid.UUID,
) (*compareRunInfo, error) {
	var info compareRunInfo
	err := r.db.QueryRowContext(ctx,
		`SELECT network, completed_at FROM discovery_jobs WHERE id = $1`, id,
	).Scan(&info.network, &info.completedAt)
	if err != nil {
		if stderrors.Is(err, sql.ErrNoRows) {
			return nil, errors.ErrNotFoundWithID("discovery job", id.String())
		}
		return nil, sanitizeDBError("get discovery run for compare", err)
	}
	return &info, nil
}

// compareCountHosts returns the number of hosts currently within the network
// of the given discovery job.
func (r *DiscoveryRepository) compareCountHosts(ctx context.Context, jobID uuid.UUID) (int, error) {
	var total int
	err := r.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM hosts h
		WHERE h.ip_address <<= (SELECT network::cidr FROM discovery_jobs WHERE id = $1)`, jobID,
	).Scan(&total)
	if err != nil {
		return 0, sanitizeDBError("count total hosts for compare", err)
	}
	return total, nil
}

// compareGoneHosts returns the hosts that became gone after jobA completed, in
// jobB or a run between the two, and had not come back when jobB completed. There
// are none if jobB is the earlier one. The two sides of the UNION each use an index.
func (r *DiscoveryRepository) compareGoneHosts(ctx context.Context, jobA, jobB uuid.UUID) ([]DiffHost, error) {
	return r.queryDiffHostsTwo(ctx, `
		WITH span AS MATERIALIZED (
			SELECT b.id, b.network::cidr AS network, COALESCE(a.completed_at, a.created_at) AS since,
			       COALESCE(b.completed_at, NOW()) AS until
			FROM discovery_jobs a, discovery_jobs b
			WHERE a.id = $1 AND b.id = $2
			  AND COALESCE(b.completed_at, NOW()) > COALESCE(a.completed_at, a.created_at)
		), went AS (
			SELECT te.host_id, te.recorded_at
			FROM span JOIN host_timeout_events te ON te.discovery_run_id = span.id
			UNION
			SELECT te.host_id, te.recorded_at
			FROM span JOIN host_timeout_events te ON te.recorded_at > span.since AND te.recorded_at <= span.until
		)
		SELECT h.id, host(h.ip_address) AS ip_address, h.hostname,
		       h.status, h.previous_status, h.vendor, h.mac_address::text, h.last_seen, h.first_seen
		FROM hosts h
		JOIN span ON h.ip_address <<= span.network
		WHERE EXISTS (
			SELECT FROM went
			WHERE went.host_id = h.id AND NOT EXISTS (
				SELECT FROM host_status_events se
				WHERE se.host_id = h.id AND se.from_status = 'gone'
				  AND se.changed_at > went.recorded_at AND se.changed_at <= span.until))
		ORDER BY h.last_seen DESC`,
		jobA, jobB, "compare gone hosts",
	)
}

// CompareDiscoveryRuns computes the diff between two discovery runs
// (jobA = baseline, jobB = current).
// Returns ErrNotFound if either run doesn't exist, and a descriptive error if
// the networks differ.
// If jobA == jobB the result has all existing hosts as unchanged and empty
// new/gone/changed slices.
func (r *DiscoveryRepository) CompareDiscoveryRuns(
	ctx context.Context, jobA, jobB uuid.UUID,
) (*DiscoveryCompareDiff, error) {
	runA, err := r.loadCompareRunInfo(ctx, jobA)
	if err != nil {
		return nil, err
	}
	runB, err := r.loadCompareRunInfo(ctx, jobB)
	if err != nil {
		return nil, err
	}

	if runA.network != runB.network {
		return nil, fmt.Errorf(
			"cannot compare runs on different networks: %s vs %s",
			runA.network, runB.network,
		)
	}

	// Edge case: same run — all hosts unchanged, nothing new/gone/changed.
	if jobA == jobB {
		total, err := r.compareCountHosts(ctx, jobB)
		if err != nil {
			return nil, err
		}
		return &DiscoveryCompareDiff{
			RunAID: jobA, RunBID: jobB,
			NewHosts: []DiffHost{}, GoneHosts: []DiffHost{}, ChangedHosts: []DiffHost{},
			UnchangedCount: total,
		}, nil
	}

	// New hosts in B: first seen after A completed, on or before B completed.
	newHosts, err := r.queryDiffHostsTwo(ctx, `
		SELECT h.id, host(h.ip_address) AS ip_address, h.hostname,
		       h.status, h.previous_status, h.vendor, h.mac_address::text, h.last_seen, h.first_seen
		FROM hosts h
		WHERE h.ip_address <<= (SELECT network::cidr FROM discovery_jobs WHERE id = $2)
		  AND h.first_seen > COALESCE((SELECT completed_at FROM discovery_jobs WHERE id = $1),
		                              (SELECT created_at  FROM discovery_jobs WHERE id = $1))
		  AND h.first_seen <= COALESCE((SELECT completed_at FROM discovery_jobs WHERE id = $2), NOW())
		ORDER BY h.first_seen ASC`,
		jobA, jobB, "compare new hosts",
	)
	if err != nil {
		return nil, err
	}

	goneHosts, err := r.compareGoneHosts(ctx, jobA, jobB)
	if err != nil {
		return nil, err
	}

	// Changed hosts in B: status changes between A.completed and B.completed,
	// excluding brand-new and gone hosts.
	changedHosts, err := r.queryDiffHostsTwo(ctx, `
		SELECT DISTINCT ON (h.id)
		       h.id, host(h.ip_address) AS ip_address, h.hostname,
		       h.status, h.previous_status, h.vendor, h.mac_address::text, h.last_seen, h.first_seen
		FROM hosts h
		JOIN host_status_events se ON se.host_id = h.id
		WHERE h.ip_address <<= (SELECT network::cidr FROM discovery_jobs WHERE id = $2)
		  AND se.changed_at > COALESCE((SELECT completed_at FROM discovery_jobs WHERE id = $1),
		                               (SELECT created_at  FROM discovery_jobs WHERE id = $1))
		  AND se.changed_at <= COALESCE((SELECT completed_at FROM discovery_jobs WHERE id = $2), NOW())
		  AND se.to_status != 'gone'
		  AND h.first_seen <= COALESCE((SELECT completed_at FROM discovery_jobs WHERE id = $1),
		                               (SELECT created_at  FROM discovery_jobs WHERE id = $1))
		ORDER BY h.id, se.changed_at DESC`,
		jobA, jobB, "compare changed hosts",
	)
	if err != nil {
		return nil, err
	}

	total, err := r.compareCountHosts(ctx, jobB)
	if err != nil {
		return nil, err
	}

	unchanged := total - len(newHosts) - len(goneHosts) - len(changedHosts)
	if unchanged < 0 {
		unchanged = 0
	}

	return &DiscoveryCompareDiff{
		RunAID:         jobA,
		RunBID:         jobB,
		NewHosts:       newHosts,
		GoneHosts:      goneHosts,
		ChangedHosts:   changedHosts,
		UnchangedCount: unchanged,
	}, nil
}
