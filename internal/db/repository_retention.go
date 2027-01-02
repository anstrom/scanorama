package db

import (
	"context"
	"database/sql"
	stderrors "errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
)

const (
	// retentionJobsPerBatch bounds how many scans of a host one transaction
	// purges, so its locks are short and a cancelled run loses little work.
	retentionJobsPerBatch = 25
	// retentionRowsPerBatch bounds how many emptied scan jobs one statement
	// deletes.
	retentionRowsPerBatch = 500
	// retentionLockTimeout is how long a purge waits for a host a scan or a
	// merge holds before it leaves the host to the next run.
	retentionLockTimeout = "2s"
)

// SmartScanRecordDays is how long a smart scan stays on record after its results
// were purged, at least as long as it keeps its stage from being queued again.
// A full TCP scan or its timing sample stays for RetentionLimits.FullTCPCooldownDays instead.
const SmartScanRecordDays = 7

// RetentionLimits says which scan history has expired. Zero disables a limit.
type RetentionLimits struct {
	// MaxAgeDays expires scans that ended more than this many days ago.
	MaxAgeDays int
	// MaxScansPerHost expires a host's finished scans beyond its latest ones.
	MaxScansPerHost int
	// FullTCPCooldownDays is how long a full TCP smart scan stays on record.
	FullTCPCooldownDays int
}

// Enabled reports whether any limit is set.
func (l RetentionLimits) Enabled() bool { return l.MaxAgeDays > 0 || l.MaxScansPerHost > 0 }

// RetentionRepository deletes expired scan history. Before it deletes a host's
// results it stores the values that describe the host now (see migration 089).
type RetentionRepository struct {
	db *DB
}

// NewRetentionRepository creates a RetentionRepository.
func NewRetentionRepository(db *DB) *RetentionRepository {
	return &RetentionRepository{db: db}
}

// ScannedHosts returns up to limit hosts with scan history whose ID is after
// the given one, in ID order.
func (r *RetentionRepository) ScannedHosts(ctx context.Context, after uuid.UUID, limit int) ([]uuid.UUID, error) {
	ids := make([]uuid.UUID, 0)
	err := r.db.SelectContext(ctx, &ids, `
		SELECT h.id FROM hosts h
		WHERE h.id > $1
		  AND (EXISTS (SELECT 1 FROM port_scans ps WHERE ps.host_id = h.id)
		    OR EXISTS (SELECT 1 FROM host_scan_timings t WHERE t.host_id = h.id))
		ORDER BY h.id LIMIT $2`, after, limit)
	if err != nil {
		return nil, sanitizeDBError("list scanned hosts", err)
	}
	return ids, nil
}

// expiredHostJobsSQL locks and returns the scans whose results for host $1 have
// expired. A scan counts once per host, whether it stored ports, a timing or
// both. Only finished scans count or expire. The condition on the status is
// repeated outside, where the lock rechecks it on the current row. Scans
// another transaction holds are left for a later run.
const expiredHostJobsSQL = `
	WITH ranked AS (
		SELECT j.id, COALESCE(j.completed_at, j.started_at) AS ended_at,
			ROW_NUMBER() OVER (ORDER BY COALESCE(j.completed_at, j.started_at) DESC, j.id DESC) AS position
		FROM scan_jobs j
		WHERE j.status IN ('completed', 'failed')
		  AND j.id IN (
			SELECT job_id FROM port_scans WHERE host_id = $1
			UNION
			SELECT job_id FROM host_scan_timings WHERE host_id = $1)
	)
	SELECT j.id
	FROM scan_jobs j JOIN ranked r ON r.id = j.id
	WHERE j.status IN ('completed', 'failed')
	  AND (($2::int > 0 AND r.ended_at < NOW() - make_interval(days => $2::int))
	    OR ($3::bigint > 0 AND r.position > $3::bigint))
	ORDER BY r.ended_at, j.id
	LIMIT $4
	FOR NO KEY UPDATE OF j SKIP LOCKED`

// Retain the latest record of the current owner where possible, even
// during a MAC conflict. The first opening still spans the entire history, and
// reopened_at keeps the earliest open sighting after the latest closure in the
// current address period so Smart Scan decisions stay unchanged after cleanup.
func retainPortsSQL(source string) string {
	const columns = `id, port, protocol, state, service_name, service_version, service_product, banner,
			scanned_at, first_open_at, first_open_job_id, origin, reopened_at`
	return `
	WITH incoming AS (` + source + `),
	candidates AS (
		SELECT id, port, COALESCE(protocol, 'tcp') AS protocol, state, service_name, service_version,
			service_product, banner, scanned_at, first_open_at, first_open_job_id, origin, reopened_at
		FROM incoming
		UNION ALL
		SELECT ` + columns + `
		FROM retained_port_states k
		WHERE k.host_id = $1 AND EXISTS (
			SELECT 1 FROM incoming i WHERE i.port = k.port AND COALESCE(i.protocol, 'tcp') = k.protocol)
	)
	INSERT INTO retained_port_states (host_id, ` + columns + `)
	SELECT DISTINCT ON (port, protocol) $1::uuid, id, port, protocol, state, service_name, service_version,
		service_product, banner, scanned_at,
		FIRST_VALUE(first_open_at) OVER opened, FIRST_VALUE(first_open_job_id) OVER opened, origin,
		MIN(COALESCE(reopened_at, first_open_at))
			FILTER (WHERE COALESCE(reopened_at, first_open_at) > ap.closed_at)
			OVER (PARTITION BY port, protocol)
	FROM candidates
	LEFT JOIN (
		SELECT h.ip_address, held.period, CASE WHEN NOT h.is_vip THEN h.mac_address END AS mac
		FROM hosts h JOIN address_periods held ON held.ip_address = h.ip_address
		WHERE h.id = $1 AND NOT h.ip_vacated
	) owner ON true
	LEFT JOIN (
		SELECT ip_address AS ap_ip, period AS ap_period, port AS ap_port,
			transport AS ap_protocol, closed_at
		FROM address_ports
	) ap ON ap.ap_ip = owner.ip_address AND ap.ap_period = owner.period
		AND ap.ap_port = candidates.port AND ap.ap_protocol = candidates.protocol
	WINDOW opened AS (PARTITION BY port, protocol ORDER BY first_open_at NULLS LAST, id)
	ORDER BY port, protocol, ` + ownedPort + ` DESC, ` + newestFirst + `
	ON CONFLICT (host_id, port, protocol) DO UPDATE SET
		id = EXCLUDED.id, state = EXCLUDED.state, service_name = EXCLUDED.service_name,
		service_version = EXCLUDED.service_version, service_product = EXCLUDED.service_product,
		banner = EXCLUDED.banner, scanned_at = EXCLUDED.scanned_at,
		first_open_at = EXCLUDED.first_open_at, first_open_job_id = EXCLUDED.first_open_job_id,
		origin = EXCLUDED.origin, reopened_at = EXCLUDED.reopened_at`
}

// retainServicesSQL preserves the newest recognized scan of the owner, even
// during a MAC conflict. Closures and ownership are checked on every read.
func retainServicesSQL(source string) string {
	const fields = "port, protocol, id, service_name, service_product, service_version, service_tls, banner, origin, " +
		"service_os, service_cpes"
	return `
	WITH incoming AS (` + source + `),
	candidates AS (
		SELECT ` + fields + ` FROM incoming
		UNION ALL
		SELECT ` + fields + ` FROM retained_service_scans r WHERE r.host_id = $1
			AND EXISTS (SELECT FROM incoming i WHERE i.port = r.port AND i.protocol = r.protocol)
	)
	INSERT INTO retained_service_scans (host_id, ` + fields + `)
	SELECT DISTINCT ON (port, protocol) $1::uuid, ` + fields + `
	FROM candidates
	LEFT JOIN (
		SELECT h.ip_address, held.period, CASE WHEN NOT h.is_vip THEN h.mac_address END AS mac
		FROM hosts h JOIN address_periods held ON held.ip_address = h.ip_address
		WHERE h.id = $1 AND NOT h.ip_vacated
	) owner ON true
	WHERE (origin).observed_at IS NOT NULL
	ORDER BY port, protocol, ` + ownedPort + ` DESC, (origin).observed_at DESC, id DESC
	ON CONFLICT (host_id, port, protocol) DO UPDATE SET
		id = EXCLUDED.id, service_name = EXCLUDED.service_name, service_product = EXCLUDED.service_product,
		service_version = EXCLUDED.service_version, service_tls = EXCLUDED.service_tls,
		banner = EXCLUDED.banner, origin = EXCLUDED.origin,
		service_os = EXCLUDED.service_os, service_cpes = EXCLUDED.service_cpes`
}

// retainHostHistorySQL stores the earliest first scan and the latest timing
// among what the two sources select and what is already retained for host $1.
// firsts yields (job_id, scanned_at, id), timings (job_id, completed_at,
// duration_ms, port_count).
func retainHostHistorySQL(firsts, timings string) string {
	return `
	WITH first_scan AS (
		SELECT job_id, scanned_at FROM (` + firsts + `
			UNION ALL
			SELECT first_job_id, first_scanned_at, NULL::uuid FROM retained_host_history
			WHERE host_id = $1 AND first_job_id IS NOT NULL
		) f ORDER BY scanned_at NULLS LAST, id NULLS FIRST LIMIT 1
	), timing AS (
		SELECT job_id, completed_at, duration_ms, port_count FROM (` + timings + `
			UNION ALL
			SELECT timing_job_id, timing_completed_at, duration_ms, port_count FROM retained_host_history
			WHERE host_id = $1 AND duration_ms IS NOT NULL
		) t ORDER BY completed_at DESC NULLS LAST, job_id DESC LIMIT 1
	)
	INSERT INTO retained_host_history (host_id, first_job_id, first_scanned_at,
		timing_job_id, timing_completed_at, duration_ms, port_count)
	SELECT $1::uuid, f.job_id, f.scanned_at, t.job_id, t.completed_at, t.duration_ms, t.port_count
	FROM (SELECT 1) one LEFT JOIN first_scan f ON true LEFT JOIN timing t ON true
	WHERE f.job_id IS NOT NULL OR t.job_id IS NOT NULL
	ON CONFLICT (host_id) DO UPDATE SET
		first_job_id = EXCLUDED.first_job_id, first_scanned_at = EXCLUDED.first_scanned_at,
		timing_job_id = EXCLUDED.timing_job_id, timing_completed_at = EXCLUDED.timing_completed_at,
		duration_ms = EXCLUDED.duration_ms, port_count = EXCLUDED.port_count`
}

// purgeHostStatements move the results of scans $2 for host $1 out of the
// history, in this order: what must survive is stored before it is deleted.
var purgeHostStatements = []struct{ name, query string }{
	{"retain port states", retainPortsSQL(
		`SELECT * FROM port_observations WHERE host_id = $1 AND job_id = ANY($2::uuid[])`)},
	{"retain recognized services", retainServicesSQL(`
		SELECT port, COALESCE(protocol, 'tcp') AS protocol, id,
			service_name, service_product, service_version, service_tls, banner, origin, service_os, service_cpes
		FROM port_scans WHERE host_id = $1 AND job_id = ANY($2::uuid[])
			AND recognized_scan_service(state, service_name, service_product, service_method)`)},
	{"retain host history", retainHostHistorySQL(
		`SELECT job_id, scanned_at, id FROM port_scans WHERE host_id = $1 AND job_id = ANY($2::uuid[])`,
		`SELECT s.job_id, j.completed_at, s.duration_ms, s.port_count
		FROM host_scan_timings s JOIN scan_jobs j ON j.id = s.job_id
		WHERE s.host_id = $1 AND s.job_id = ANY($2::uuid[]) AND j.status = 'completed'
		  AND NOT scan_has_fixed_cost(j.execution_details)`)},
	{"purge port scans", `DELETE FROM port_scans WHERE host_id = $1 AND job_id = ANY($2::uuid[])`},
	{"purge scan timings", `DELETE FROM host_scan_timings WHERE host_id = $1 AND job_id = ANY($2::uuid[])`},
}

// mergeRetainedStatements fold what is retained for host $2 into host $1 when
// the two are merged.
var mergeRetainedStatements = []struct{ name, query string }{
	{"merge retained port states", retainPortsSQL(
		`SELECT * FROM retained_port_states WHERE host_id = $2`)},
	{"merge retained services", retainServicesSQL(
		`SELECT * FROM retained_service_scans WHERE host_id = $2`)},
	{"merge retained host history", retainHostHistorySQL(
		`SELECT first_job_id AS job_id, first_scanned_at AS scanned_at, NULL::uuid AS id
		FROM retained_host_history WHERE host_id = $2 AND first_job_id IS NOT NULL`,
		`SELECT timing_job_id AS job_id, timing_completed_at AS completed_at, duration_ms, port_count
		FROM retained_host_history WHERE host_id = $2 AND duration_ms IS NOT NULL`)},
}

// PurgeHost deletes one batch of a host's expired scan results, in one
// transaction, and returns how many scans they came from. more reports whether
// the batch was full, so another may follow. The scans themselves stay: other
// hosts may still need them (see DeleteEmptiedJobs).
func (r *RetentionRepository) PurgeHost(
	ctx context.Context, hostID uuid.UUID, limits RetentionLimits,
) (purged int, more bool, err error) {
	if !limits.Enabled() {
		return 0, false, nil
	}
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return 0, false, sanitizeDBError("begin retention purge", err)
	}
	defer rollbackTx(tx)

	jobs, err := lockExpiredHostJobs(ctx, tx, hostID, limits)
	if err != nil || len(jobs) == 0 {
		return 0, false, err
	}
	for _, stmt := range purgeHostStatements {
		if _, err := tx.ExecContext(ctx, stmt.query, hostID, pq.Array(jobs)); err != nil {
			return 0, false, sanitizeDBError(stmt.name, err)
		}
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE scan_jobs SET results_purged_at = NOW() WHERE id = ANY($1::uuid[])`, pq.Array(jobs)); err != nil {
		return 0, false, sanitizeDBError("mark purged scans", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, false, sanitizeDBError("commit retention purge", err)
	}
	return len(jobs), len(jobs) == retentionJobsPerBatch, nil
}

// lockExpiredHostJobs locks the host and then the scans to purge for it. The
// host lock keeps a merge from moving its history at the same time, and two
// purges from storing over each other. It comes first and in a statement of its
// own, so that the next one sees what a transaction it waited for committed.
func lockExpiredHostJobs(
	ctx context.Context, tx *sqlx.Tx, hostID uuid.UUID, limits RetentionLimits,
) ([]uuid.UUID, error) {
	if _, err := tx.ExecContext(ctx, `SET LOCAL lock_timeout = '`+retentionLockTimeout+`'`); err != nil {
		return nil, sanitizeDBError("set retention lock timeout", err)
	}
	var locked uuid.UUID
	err := tx.QueryRowContext(ctx, `SELECT id FROM hosts WHERE id = $1 FOR NO KEY UPDATE`, hostID).Scan(&locked)
	if stderrors.Is(err, sql.ErrNoRows) {
		return nil, nil // deleted or merged since it was listed
	}
	if err != nil {
		return nil, sanitizeDBError("lock host for retention purge", err)
	}
	var jobs []uuid.UUID
	if err := tx.SelectContext(ctx, &jobs, expiredHostJobsSQL,
		hostID, limits.MaxAgeDays, limits.MaxScansPerHost, retentionJobsPerBatch); err != nil {
		return nil, sanitizeDBError("list expired scans", err)
	}
	return jobs, nil
}

// deleteEmptiedJobsSQL deletes finished scans that hold no results any more:
// those a purge emptied, and those past the age limit $1 that never had any.
//
// Recent scans stay, without results, while something still depends on the
// record that they ran. For a day that is the loop guard of auto-progression,
// which goes by created_at, and the list of unresolved failures, which goes by
// the end of the scan (unresolvedScanCondition). A smart scan also keeps its stage from
// running again, for $2 days if it is a full TCP scan or its timing sample and
// $3 days otherwise: without the record the same stage would be queued after every cleanup.
const deleteEmptiedJobsSQL = `
	DELETE FROM scan_jobs WHERE id IN (
		SELECT j.id FROM scan_jobs j
		WHERE j.status IN ('completed', 'failed')
		  AND (j.results_purged_at IS NOT NULL
		    OR ($1::int > 0 AND COALESCE(j.completed_at, j.started_at) < NOW() - make_interval(days => $1::int)))
		  AND NOT EXISTS (SELECT 1 FROM port_scans ps WHERE ps.job_id = j.id)
		  AND NOT EXISTS (SELECT 1 FROM host_scan_timings t WHERE t.job_id = j.id)
		  AND GREATEST(j.created_at, COALESCE(j.completed_at, j.started_at)) < NOW() - INTERVAL '1 day'
		  AND (j.smart_stage IS NULL
		    OR j.created_at < NOW() - make_interval(days =>
				CASE WHEN j.smart_stage IN ('full_tcp','timing_sample') THEN $2::int ELSE $3::int END))
		LIMIT $4
		FOR UPDATE OF j SKIP LOCKED
	)`

// deleteEmptiedSmartScansSQL deletes the Smart Scans whose scans are all gone.
// A day keeps one whose first scan is not stored yet.
const deleteEmptiedSmartScansSQL = `
	DELETE FROM smart_scans s
	WHERE s.state IS DISTINCT FROM 'running' AND s.created_at < NOW() - INTERVAL '1 day'
	  AND NOT EXISTS (SELECT 1 FROM scan_jobs j WHERE j.smart_scan_id = s.id)`

// DeleteEmptiedJobs deletes one batch of finished scans without results. more
// reports whether the batch was full. After the last batch, the Smart Scans left
// without scans go too.
func (r *RetentionRepository) DeleteEmptiedJobs(
	ctx context.Context, limits RetentionLimits,
) (deleted int, more bool, err error) {
	if !limits.Enabled() {
		return 0, false, nil
	}
	result, err := r.db.ExecContext(ctx, deleteEmptiedJobsSQL,
		limits.MaxAgeDays, limits.FullTCPCooldownDays, SmartScanRecordDays, retentionRowsPerBatch)
	if err != nil {
		return 0, false, sanitizeDBError("delete emptied scans", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return 0, false, fmt.Errorf("count deleted scans: %w", err)
	}
	if n == retentionRowsPerBatch {
		return int(n), true, nil
	}
	if _, err := r.db.ExecContext(ctx, deleteEmptiedSmartScansSQL); err != nil {
		return int(n), false, sanitizeDBError("delete emptied Smart Scans", err)
	}
	return int(n), false, nil
}

// Use the same expiration test for a discovery and the events its diff reads.
// The latest finished job of each registered network survives even when idle.
const latestDiscoveriesCTE = `latest_per_network AS MATERIALIZED (
		SELECT DISTINCT ON (network_id) id
		FROM discovery_jobs
		WHERE network_id IS NOT NULL AND status IN ('completed', 'failed')
		ORDER BY network_id, COALESCE(completed_at, started_at, created_at) DESC, id DESC
	)`

const expiredDiscoverySQL = `d.status IN ('completed', 'failed')
		  AND d.created_at < NOW() - make_interval(days => $1::int)
		  AND COALESCE(d.completed_at, d.started_at, d.created_at) < NOW() - make_interval(days => $1::int)
		  AND GREATEST(d.created_at, COALESCE(d.completed_at, d.started_at)) < NOW() - INTERVAL '1 day'
		  AND (d.network_id IS NULL OR d.id NOT IN (SELECT id FROM latest_per_network))`

// deleteExpiredTimeoutEventsSQL deletes one batch of host_timeout_events older
// than $1 days, leaving any event attached to a discovery job that retention
// keeps (so GetDiscoveryDiff and activity counts stay unchanged).
// Uses idx_host_timeout_events_recorded_at and tid-scans the locked batch.
const deleteExpiredTimeoutEventsSQL = `
	WITH ` + latestDiscoveriesCTE + `,
	batch AS (
		SELECT te.ctid FROM host_timeout_events te
		WHERE te.recorded_at < NOW() - make_interval(days => $1::int)
		  AND (te.discovery_run_id IS NULL OR te.discovery_run_id IN (
			SELECT d.id FROM discovery_jobs d WHERE ` + expiredDiscoverySQL + `
		  ))
		ORDER BY te.recorded_at
		LIMIT $2
		FOR UPDATE OF te SKIP LOCKED
	)
	DELETE FROM host_timeout_events te WHERE te.ctid = ANY(ARRAY(SELECT ctid FROM batch))`

// deleteExpiredStatusEventsSQL deletes one batch of host_status_events older
// than $1 days that have already been checked against alert rules and do not
// fall in a kept discovery job's GetDiscoveryDiff window. Rows with
// alert_evaluated_at IS NULL are pending alerts and stay until evaluated.
// Uses idx_host_status_events_changed_at (backward scan) and tid-scans the batch.
const deleteExpiredStatusEventsSQL = `
	WITH ` + latestDiscoveriesCTE + `,
	kept_old_discoveries AS MATERIALIZED (
		SELECT d.network, d.created_at, d.completed_at
		FROM discovery_jobs d
		WHERE d.created_at < NOW() - make_interval(days => $1::int)
		  AND NOT (` + expiredDiscoverySQL + `)
	),
	batch AS (
		SELECT se.ctid FROM host_status_events se
		WHERE se.changed_at < NOW() - make_interval(days => $1::int)
		  AND se.alert_evaluated_at IS NOT NULL
		  AND NOT EXISTS (
			SELECT 1
			FROM kept_old_discoveries k
			JOIN hosts h ON h.id = se.host_id
			WHERE h.ip_address <<= k.network::cidr
			  AND se.to_status <> 'gone' AND h.first_seen < k.created_at
			  AND se.changed_at >= k.created_at
			  AND (k.completed_at IS NULL OR se.changed_at <= k.completed_at)
		  )
		ORDER BY se.changed_at
		LIMIT $2
		FOR UPDATE OF se SKIP LOCKED
	)
	DELETE FROM host_status_events se WHERE se.ctid = ANY(ARRAY(SELECT ctid FROM batch))`

// deleteExpiredDiscoveryJobsSQL deletes one batch of finished discovery_jobs
// older than $1 days. Active jobs (pending/running), jobs from the last 24
// hours (covering unresolved-failure queries), and each registered network's
// latest finished discovery job are kept.
// Uses idx_discovery_jobs_created_at; latest_per_network is materialized only
// when at least one candidate row exists.
const deleteExpiredDiscoveryJobsSQL = `
	WITH ` + latestDiscoveriesCTE + `,
	batch AS (
		SELECT d.ctid FROM discovery_jobs d
		WHERE ` + expiredDiscoverySQL + `
		ORDER BY d.created_at
		LIMIT $2
		FOR UPDATE OF d SKIP LOCKED
	)
	DELETE FROM discovery_jobs d WHERE d.ctid = ANY(ARRAY(SELECT ctid FROM batch))`

// deleteExpiredWebhookLogsSQL deletes one batch of webhook_delivery_log rows
// older than $1 days. Webhook deliveries are retried in memory and logged only
// after attempts finish; any unattempted row (delivered_at IS NULL,
// attempt_count = 0, last_error IS NULL) is kept.
// Uses idx_webhook_delivery_log_created_at and tid-scans the locked batch.
const deleteExpiredWebhookLogsSQL = `
	WITH batch AS (
		SELECT w.ctid FROM webhook_delivery_log w
		WHERE w.created_at < NOW() - make_interval(days => $1::int)
		  AND (w.delivered_at IS NOT NULL OR w.attempt_count > 0 OR w.last_error IS NOT NULL)
		ORDER BY w.created_at
		LIMIT $2
		FOR UPDATE OF w SKIP LOCKED
	)
	DELETE FROM webhook_delivery_log w WHERE w.ctid = ANY(ARRAY(SELECT ctid FROM batch))`

// DeleteExpiredTimeoutEvents deletes one batch of expired host_timeout_events.
// Nothing is deleted when maxAgeDays <= 0.
func (r *RetentionRepository) DeleteExpiredTimeoutEvents(
	ctx context.Context, maxAgeDays int,
) (deleted int, more bool, err error) {
	return r.deleteExpiredBatch(ctx, "delete expired host timeout events", deleteExpiredTimeoutEventsSQL, maxAgeDays)
}

// DeleteExpiredStatusEvents deletes one batch of expired, alert-evaluated
// host_status_events. Nothing is deleted when maxAgeDays <= 0.
func (r *RetentionRepository) DeleteExpiredStatusEvents(
	ctx context.Context, maxAgeDays int,
) (deleted int, more bool, err error) {
	return r.deleteExpiredBatch(ctx, "delete expired host status events", deleteExpiredStatusEventsSQL, maxAgeDays)
}

// DeleteExpiredDiscoveryJobs deletes one batch of expired finished
// discovery_jobs, preserving each registered network's latest finished run.
// Nothing is deleted when maxAgeDays <= 0.
func (r *RetentionRepository) DeleteExpiredDiscoveryJobs(
	ctx context.Context, maxAgeDays int,
) (deleted int, more bool, err error) {
	return r.deleteExpiredBatch(ctx, "delete expired discovery jobs", deleteExpiredDiscoveryJobsSQL, maxAgeDays)
}

// DeleteExpiredWebhookLogs deletes one batch of expired webhook_delivery_log
// rows. Nothing is deleted when maxAgeDays <= 0.
func (r *RetentionRepository) DeleteExpiredWebhookLogs(
	ctx context.Context, maxAgeDays int,
) (deleted int, more bool, err error) {
	return r.deleteExpiredBatch(ctx, "delete expired webhook delivery logs", deleteExpiredWebhookLogsSQL, maxAgeDays)
}

func (r *RetentionRepository) deleteExpiredBatch(
	ctx context.Context, op, query string, maxAgeDays int,
) (deleted int, more bool, err error) {
	if maxAgeDays <= 0 {
		return 0, false, nil
	}
	result, err := r.db.ExecContext(ctx, query, maxAgeDays, retentionRowsPerBatch)
	if err != nil {
		return 0, false, sanitizeDBError(op, err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return 0, false, fmt.Errorf("%s: count rows: %w", op, err)
	}
	return int(n), n == retentionRowsPerBatch, nil
}
