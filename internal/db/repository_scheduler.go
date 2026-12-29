// Package db provides the cron scheduler's persistence: its job table, the
// host selection for scheduled scans and the network checks that gate a run.
package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anstrom/scanorama/internal/osfamily"
	"github.com/google/uuid"
	"github.com/lib/pq"
)

// ScheduledScanFilter selects the hosts a scheduled scan job targets. Hosts
// with ignore_scanning or exclude_scheduled_scans set are never selected.
type ScheduledScanFilter struct {
	// LiveHostsOnly keeps only hosts whose status is up.
	LiveHostsOnly bool
	// MaxAgeHours keeps only hosts seen within that many hours; 0 disables it.
	MaxAgeHours int
	// OSFamily keeps only hosts in one of these OS families; empty disables it.
	OSFamily []string
	// Networks keeps only hosts inside (or equal to) one of these CIDRs;
	// empty disables it.
	Networks []string
}

// SchedulerRepository runs the cron scheduler's queries.
type SchedulerRepository struct {
	db *DB
}

// NewSchedulerRepository creates a new SchedulerRepository.
func NewSchedulerRepository(db *DB) *SchedulerRepository {
	return &SchedulerRepository{db: db}
}

// ListScheduledJobs returns every scheduled job, newest first.
func (r *SchedulerRepository) ListScheduledJobs(ctx context.Context) ([]*ScheduledJob, error) {
	query := `
		SELECT id, name, type, cron_expression, config, enabled, last_run, next_run, created_at
		FROM scheduled_jobs
		ORDER BY created_at DESC
	`

	rows, err := r.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("failed to query scheduled jobs: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var jobs []*ScheduledJob
	for rows.Next() {
		job, err := scanScheduledJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}

	return jobs, rows.Err()
}

// ListEnabledScheduledJobs returns the enabled jobs, oldest first, for loading
// into the cron scheduler. A row that cannot be read is reported in skipped
// and left out, so one bad row does not keep the other jobs from loading.
func (r *SchedulerRepository) ListEnabledScheduledJobs(
	ctx context.Context,
) (jobs []*ScheduledJob, skipped []error, err error) {
	query := `
		SELECT id, name, type, cron_expression, config, enabled, last_run, next_run, created_at
		FROM scheduled_jobs
		WHERE enabled = true
		ORDER BY created_at ASC
	`

	rows, err := r.db.QueryContext(ctx, query)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to query scheduled jobs: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		job, scanErr := scanScheduledJob(rows)
		if scanErr != nil {
			skipped = append(skipped, scanErr)
			continue
		}
		jobs = append(jobs, job)
	}

	return jobs, skipped, rows.Err()
}

func scanScheduledJob(rows *sql.Rows) (*ScheduledJob, error) {
	job := &ScheduledJob{}
	err := rows.Scan(
		&job.ID, &job.Name, &job.Type, &job.CronExpression,
		&job.Config, &job.Enabled, &job.LastRun, &job.NextRun, &job.CreatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to scan scheduled job: %w", err)
	}
	return job, nil
}

// InsertScheduledJob stores a new scheduled job.
func (r *SchedulerRepository) InsertScheduledJob(ctx context.Context, job *ScheduledJob) error {
	query := `
		INSERT INTO scheduled_jobs (id, name, type, cron_expression, config, enabled, last_run, next_run, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
	`

	_, err := r.db.ExecContext(ctx, query,
		job.ID, job.Name, job.Type, job.CronExpression, job.Config,
		job.Enabled, job.LastRun, job.NextRun, job.CreatedAt)

	return err
}

// DeleteScheduledJob removes a scheduled job.
func (r *SchedulerRepository) DeleteScheduledJob(ctx context.Context, jobID uuid.UUID) error {
	query := `DELETE FROM scheduled_jobs WHERE id = $1`
	_, err := r.db.ExecContext(ctx, query, jobID)
	return err
}

// SetScheduledJobEnabled enables or disables a scheduled job.
func (r *SchedulerRepository) SetScheduledJobEnabled(ctx context.Context, jobID uuid.UUID, enabled bool) error {
	query := `UPDATE scheduled_jobs SET enabled = $1 WHERE id = $2`
	_, err := r.db.ExecContext(ctx, query, enabled, jobID)
	return err
}

// Scheduled run statuses, the values of scheduled_jobs.last_run_status.
const (
	ScheduledRunSuccess = "success"
	ScheduledRunFailed  = "failed"
	// ScheduledRunSkipped is a run that had nothing it was allowed to do:
	// its network was disabled, or another run of it was in progress.
	ScheduledRunSkipped = "cancelled"
)

// ScheduledJobRun is how one run of a scheduled job went.
type ScheduledJobRun struct {
	// LastRun is when the run started.
	LastRun time.Time
	// NextRun is when the job runs next; zero when it has no next run (it
	// was disabled while it ran), stored as NULL.
	NextRun time.Time
	// Status is ScheduledRunSuccess, ScheduledRunFailed or ScheduledRunSkipped.
	Status   string
	Duration time.Duration
	// Error is why a failed run failed; ignored for other statuses.
	Error string
}

// UpdateScheduledJobRun records a finished run of a job: when it ran, when it
// runs next, its status, duration and error. Every run counts in run_count; a
// success also in success_count and resets consecutive_failures, a failure in
// error_count and consecutive_failures. A skipped run leaves those alone.
func (r *SchedulerRepository) UpdateScheduledJobRun(ctx context.Context, jobID uuid.UUID, run ScheduledJobRun) error {
	var next *time.Time
	if !run.NextRun.IsZero() {
		next = &run.NextRun
	}
	var lastError *string
	if run.Status == ScheduledRunFailed && run.Error != "" {
		lastError = &run.Error
	}
	query := `
		UPDATE scheduled_jobs SET
			last_run = $1,
			next_run = CASE WHEN enabled THEN $2::timestamptz END,
			last_run_status = $3::text,
			last_run_duration_ms = $4,
			last_error = $5,
			run_count = run_count + 1,
			success_count = success_count + CASE WHEN $3 = '` + ScheduledRunSuccess + `' THEN 1 ELSE 0 END,
			error_count = error_count + CASE WHEN $3 = '` + ScheduledRunFailed + `' THEN 1 ELSE 0 END,
			consecutive_failures = CASE $3
				WHEN '` + ScheduledRunSuccess + `' THEN 0
				WHEN '` + ScheduledRunFailed + `' THEN COALESCE(consecutive_failures, 0) + 1
				ELSE COALESCE(consecutive_failures, 0)
			END
		WHERE id = $6`
	_, err := r.db.ExecContext(ctx, query,
		run.LastRun, next, run.Status, run.Duration.Milliseconds(), lastError, jobID)
	return err
}

// scheduledScanHostQuery builds the host selection query for f.
func scheduledScanHostQuery(f ScheduledScanFilter, window evidenceWindow, systems osProjection) (
	query string, args []any, err error,
) {
	filters, values := addScheduledScanFilters("", nil, f)
	params := &sqlArgs{values: values}
	join := currentOSWithin(params.add(window.since), params.add(window.until))
	family, err := systems.familySQL(params, "hosts.id", currentFamilySQL)
	if err != nil {
		return "", nil, err
	}
	// The family filter is about the current OS. Only the profile chosen
	// after selection may use the displayed OS as a last resort.
	query = `
		SELECT id, ip_address, hostname, mac_address, vendor,
		       CASE WHEN use_hint THEN os_family ELSE current_family END,
		       CASE WHEN use_hint THEN os_name ELSE current_name END, os_version,
		       CASE WHEN use_hint THEN os_confidence ELSE current_accuracy END,
		       os_detected_at, os_method, os_details, discovery_method,
		       response_time_ms, discovery_count, ignore_scanning, first_seen, last_seen, status
		FROM (SELECT hosts.*, ` + family + ` AS current_family, ` + currentNameSQL + ` AS current_name,
			` + scanAccuracySQL + ` AS current_accuracy,
			NOT ` + osPinnedSQL + ` AND ` + noOSDetectionSQL + ` AS use_hint
			FROM hosts ` + join + `) h
		WHERE ignore_scanning = false AND exclude_scheduled_scans = false AND ip_vacated = false` +
		filters + " ORDER BY last_seen DESC"
	return query, params.values, nil
}

// addScheduledScanFilters appends one condition per active filter to query.
// The status condition is always the first placeholder, so it uses $1.
func addScheduledScanFilters(
	query string, args []any, f ScheduledScanFilter,
) (filtered string, filteredArgs []any) {
	argCount := len(args)

	if f.LiveHostsOnly {
		query += " AND status = $1"
		argCount++
		args = append(args, HostStatusUp)
	}

	if f.MaxAgeHours > 0 {
		query += fmt.Sprintf(" AND last_seen >= NOW() - INTERVAL '%d hours'", f.MaxAgeHours)
	}

	if len(f.OSFamily) > 0 {
		argCount++
		// Hosts store a normalized family ("Linux", "BSD"); a schedule may
		// say "linux" or a name from before normalization ("FreeBSD").
		query += fmt.Sprintf(" AND LOWER(current_family) = ANY($%d)", argCount)
		families := make([]string, len(f.OSFamily))
		for i, family := range f.OSFamily {
			families[i] = strings.ToLower(osfamily.Canonical(family))
		}
		args = append(args, pq.Array(families))
	}

	if len(f.Networks) > 0 {
		networkConditions := make([]string, 0, len(f.Networks))
		for _, network := range f.Networks {
			argCount++
			networkConditions = append(networkConditions, fmt.Sprintf("ip_address <<= $%d", argCount))
			args = append(args, network)
		}
		query += " AND (" + strings.Join(networkConditions, " OR ") + ")"
	}

	return query, args
}

// HostsForScheduledScan returns the hosts matching f, most recently seen first.
func (r *SchedulerRepository) HostsForScheduledScan(ctx context.Context, f ScheduledScanFilter) ([]*Host, error) {
	window := r.db.evidenceWindow(time.Now())
	var systems osProjection
	var err error
	if len(f.OSFamily) > 0 {
		systems, err = r.db.operatingSystems(ctx, window, nil)
		if err != nil {
			return nil, err
		}
	}
	query, args, err := scheduledScanHostQuery(f, window, systems)
	if err != nil {
		return nil, err
	}
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to query hosts to scan: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var hosts []*Host
	for rows.Next() {
		host := &Host{}
		err := rows.Scan(
			&host.ID, &host.IPAddress, &host.Hostname, &host.MACAddress, &host.Vendor,
			&host.OSFamily, &host.OSName, &host.OSVersion, &host.OSConfidence,
			&host.OSDetectedAt, &host.OSMethod, &host.OSDetails, &host.DiscoveryMethod,
			&host.ResponseTimeMS, &host.DiscoveryCount, &host.IgnoreScanning,
			&host.FirstSeen, &host.LastSeen, &host.Status,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan host: %w", err)
		}
		hosts = append(hosts, host)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := r.db.projectPage(ctx, hosts, window, systems); err != nil {
		return nil, err
	}
	return hosts, nil
}

// HostHoldsAddress reports whether ip is still the current address of the host
// with the given ID: false once the host is gone, moved, was deleted, or lost
// the address to another host.
func (r *SchedulerRepository) HostHoldsAddress(ctx context.Context, id uuid.UUID, ip IPAddr) (bool, error) {
	var holds bool
	err := r.db.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM hosts
			WHERE id = $1 AND ip_address = $2::inet AND NOT ip_vacated AND status IS DISTINCT FROM 'gone')`,
		id, ip.String()).Scan(&holds)
	if err != nil {
		return false, fmt.Errorf("failed to check the host's address: %w", err)
	}
	return holds, nil
}

// NetworkDiscoveryTarget returns the CIDR and discovery method of the network
// with the given ID, and whether it is active (enabled for discovery).
func (r *SchedulerRepository) NetworkDiscoveryTarget(
	ctx context.Context, networkID string,
) (cidr, method string, isActive bool, err error) {
	err = r.db.QueryRowContext(
		ctx,
		`SELECT cidr::text, discovery_method, is_active FROM networks WHERE id = $1`,
		networkID,
	).Scan(&cidr, &method, &isActive)
	return cidr, method, isActive, err
}

// NetworkScanTarget returns the CIDR of the network with the given ID and
// whether scans may target it: it must be active with scanning enabled.
func (r *SchedulerRepository) NetworkScanTarget(
	ctx context.Context, networkID string,
) (cidr string, scanAllowed bool, err error) {
	err = r.db.QueryRowContext(
		ctx,
		`SELECT cidr::text, is_active AND scan_enabled FROM networks WHERE id = $1`,
		networkID,
	).Scan(&cidr, &scanAllowed)
	return cidr, scanAllowed, err
}

// RegisteredNetworkFlags looks up the registered network whose CIDR is cidr
// (normalized, so host bits are ignored) and returns its flags. found is
// false when no registered network has that CIDR.
func (r *SchedulerRepository) RegisteredNetworkFlags(
	ctx context.Context, cidr string,
) (found, isActive, scanEnabled bool, err error) {
	err = r.db.QueryRowContext(ctx,
		`SELECT is_active, scan_enabled FROM networks WHERE cidr = network($1::inet)`,
		cidr,
	).Scan(&isActive, &scanEnabled)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, false, nil
	}
	if err != nil {
		return false, false, false, err
	}
	return true, isActive, scanEnabled, nil
}
