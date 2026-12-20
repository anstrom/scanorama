// Package db provides the discovery engine's persistence: saving job progress
// and recording the hosts a run finds.
package db

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
)

// DiscoveryResponseARP records an actual IPv4 ARP response, independent of the job method.
const DiscoveryResponseARP = "arp-response"

// DiscoveredHost is one host found by a discovery run. Empty Vendor and
// MACAddress and a ResponseTimeMS of zero or less mean "not measured": they
// are stored as NULL and leave any existing value untouched on update.
type DiscoveredHost struct {
	IPAddress         string
	Status            string
	Method            string
	DiscoveryResponse string // Empty when the response is unknown.
	Vendor            string
	MACAddress        string
	ResponseTimeMS    int
	RunID             uuid.UUID
	ObservedAt        time.Time
}

// args returns the statement arguments shared by the insert and the update.
func (h *DiscoveredHost) args() []any {
	var vendor, mac, rtt any
	if h.Vendor != "" {
		vendor = h.Vendor
	}
	if h.MACAddress != "" {
		mac = h.MACAddress
	}
	if h.ResponseTimeMS > 0 {
		rtt = h.ResponseTimeMS
	}
	return []any{h.IPAddress, h.Status, h.Method, vendor, mac, rtt}
}

// SaveDiscoveryJob inserts the job, or when it already exists and is still
// running updates its status, completion time, host counts and error message.
// A job that already ended (a user stopped it) is left as it is, so the
// run's final save cannot turn it back into "completed" or drop its reason.
// Inserting a running job on a network that already has one returns a
// conflict wrapping ErrDiscoveryAlreadyRunning. A job inserted without a
// network_id is linked, as CreateDiscoveryJob links it, to the saved network
// whose CIDR it targets exactly, so the run stamps that network's last
// discovery.
func (r *DiscoveryRepository) SaveDiscoveryJob(ctx context.Context, job *DiscoveryJob) error {
	query := `
		INSERT INTO discovery_jobs (id, network_id, network, method, status, created_at, completed_at,
			hosts_discovered, hosts_responsive, error_message, unprivileged)
		VALUES ($1, COALESCE($2::uuid, (SELECT id FROM networks WHERE cidr = $3::cidr)),
		        $3, $4, $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT (id) DO UPDATE SET
			status = EXCLUDED.status,
			completed_at = EXCLUDED.completed_at,
			hosts_discovered = EXCLUDED.hosts_discovered,
			hosts_responsive = EXCLUDED.hosts_responsive,
			error_message = EXCLUDED.error_message,
			unprivileged = EXCLUDED.unprivileged
		WHERE discovery_jobs.status = 'running'`

	_, err := r.db.ExecContext(ctx, query,
		job.ID,
		job.NetworkID,
		job.Network.String(),
		job.Method,
		job.Status,
		job.CreatedAt,
		job.CompletedAt,
		job.HostsDiscovered,
		job.HostsResponsive,
		job.ErrorMessage,
		job.Unprivileged,
	)
	if conflict := discoveryRunningConflict("save discovery job", err); conflict != nil {
		return conflict
	}
	return err
}

// DiscoveryJobStatus returns the job's status and completion time. The error
// is sql.ErrNoRows when the job does not exist (yet).
func (r *DiscoveryRepository) DiscoveryJobStatus(
	ctx context.Context, id uuid.UUID,
) (status string, completedAt *time.Time, err error) {
	query := `SELECT status, completed_at FROM discovery_jobs WHERE id = $1`
	err = r.db.QueryRowContext(ctx, query, id).Scan(&status, &completedAt)
	return status, completedAt, err
}

// HostExistsByIP reports whether the address has a current host.
func (r *DiscoveryRepository) HostExistsByIP(ctx context.Context, ip string) (bool, error) {
	var existingID string
	checkQuery := `SELECT id FROM hosts WHERE ip_address = $1 AND retired_at IS NULL`
	err := r.db.QueryRowContext(ctx, checkQuery, ip).Scan(&existingID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	return existingID != "", nil
}

const updateDiscoveredFields = `
	UPDATE hosts SET
		status = $2,
		discovery_method = $3,
		last_seen = GREATEST(last_seen, clock_timestamp()),
		discovery_count = COALESCE(discovery_count, 0) + 1,
		vendor = COALESCE($4, vendor),
		mac_address = COALESCE($5::macaddr, mac_address),
		timeout_count = 0,
		response_time_ms = CASE WHEN $6::integer IS NOT NULL THEN $6::integer ELSE response_time_ms END,
		response_time_min_ms = CASE WHEN $6::integer IS NOT NULL
			THEN LEAST(COALESCE(response_time_min_ms, $6::integer), $6::integer)
			ELSE response_time_min_ms END,
		response_time_max_ms = CASE WHEN $6::integer IS NOT NULL
			THEN GREATEST(COALESCE(response_time_max_ms, $6::integer), $6::integer)
			ELSE response_time_max_ms END,
		response_time_avg_ms = CASE WHEN $6::integer IS NOT NULL
			THEN (COALESCE(response_time_avg_ms, 0) * COALESCE(discovery_count, 0) + $6::integer)
			     / (COALESCE(discovery_count, 0) + 1)
			ELSE response_time_avg_ms END`

// Unconfirmed results have no transaction or receipt. Apply the address
// guard in the write itself. For a registered run, also skip any address
// where the owner retired since the run began, even if review has cleared.
const unconfirmedAddressSQL = `host($1::inet)::inet=$1
	AND NOT EXISTS (SELECT 1 FROM host_address_review WHERE address=$1)
	AND NOT EXISTS (SELECT 1 FROM hosts prior WHERE prior.ip_address >>= $1::inet
		AND host(prior.ip_address)::inet=$1
		AND prior.retired_at >= (SELECT COALESCE(started_at,created_at) FROM discovery_jobs WHERE id=$7))`

// An unconfirmed result cannot replace an existing MAC or introduce a
// MAC on a linked host without checking the other device claims.
const updateDiscoveredHostSQL = updateDiscoveredFields + ` WHERE ip_address = $1 AND retired_at IS NULL
	AND ` + unconfirmedAddressSQL + `
	AND ($5::macaddr IS NULL OR mac_address = $5::macaddr OR (mac_address IS NULL AND device_id IS NULL))`

// UpdateDiscoveredHost records a new sighting of a known host: it refreshes
// status and last_seen, resets timeout_count and maintains the response time
// statistics.
func (r *DiscoveryRepository) UpdateDiscoveredHost(ctx context.Context, h *DiscoveredHost) error {
	if h.Confirmed() {
		_, err := r.RecordLocalDiscovery(ctx, *h)
		return err
	}
	_, err := r.db.ExecContext(ctx, updateDiscoveredHostSQL, append(h.args(), h.RunID)...)
	return err
}

const insertDiscoveredHostSQL = `
	INSERT INTO hosts (ip_address, status, discovery_method, first_seen, last_seen, discovery_count,
	                   vendor, mac_address,
	                   response_time_ms, response_time_min_ms, response_time_max_ms, response_time_avg_ms)
	SELECT $1, $2, $3, NOW(), NOW(), 1, $4, $5::macaddr, $6, $6, $6, $6`

// InsertDiscoveredHost stores a host seen for the first time.
func (r *DiscoveryRepository) InsertDiscoveredHost(ctx context.Context, h *DiscoveredHost) error {
	if h.Confirmed() {
		_, err := r.RecordLocalDiscovery(ctx, *h)
		return err
	}
	const insert = insertDiscoveredHostSQL + " WHERE " + unconfirmedAddressSQL
	_, err := r.db.ExecContext(ctx, insert, append(h.args(), h.RunID)...)
	return err
}

// Confirmed reports whether the result is a positive local observation.
func (h *DiscoveredHost) Confirmed() bool {
	return h.RunID != uuid.Nil && !h.ObservedAt.IsZero() && h.Status == HostStatusUp && h.Method != DiscoveryMethodDNS
}
