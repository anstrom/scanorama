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

// DiscoveredHost is one host found by a discovery run. Empty Vendor and
// MACAddress and a ResponseTimeMS of zero or less mean "not measured": they
// are stored as NULL and leave any existing value untouched on update.
type DiscoveredHost struct {
	IPAddress      string
	Status         string
	Method         string
	Vendor         string
	MACAddress     string
	ResponseTimeMS int
	RunID          uuid.UUID
	ObservedAt     time.Time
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
		last_seen = NOW(),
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

const updateDiscoveredHostSQL = updateDiscoveredFields + ` WHERE ip_address = $1 AND retired_at IS NULL`

// Read the previous status under the same lock as the update. The host's
// previous_status column can describe a different run after a repeat sighting.
const updateObservedHostSQL = `WITH prior AS (
		SELECT id AS owner_id, NULLIF(status, 'up') AS status_from
		FROM hosts WHERE ip_address=$1 AND retired_at IS NULL FOR NO KEY UPDATE
	), saved AS (` + updateDiscoveredFields + `
		FROM prior WHERE id=prior.owner_id
		RETURNING id, ip_address, device_id, prior.status_from
	)` + discoveryObservationSQL

// UpdateDiscoveredHost records a new sighting of a known host: it refreshes
// status and last_seen, resets timeout_count and maintains the response time
// statistics.
func (r *DiscoveryRepository) UpdateDiscoveredHost(ctx context.Context, h *DiscoveredHost) error {
	if h.confirmed() {
		_, err := r.db.ExecContext(ctx, updateObservedHostSQL, h.observedArgs(false)...)
		return err
	}
	_, err := r.db.ExecContext(ctx, updateDiscoveredHostSQL, h.args()...)
	return err
}

const insertDiscoveredHostSQL = `
	INSERT INTO hosts (ip_address, status, discovery_method, first_seen, last_seen, discovery_count,
	                   vendor, mac_address,
	                   response_time_ms, response_time_min_ms, response_time_max_ms, response_time_avg_ms)
	VALUES ($1, $2, $3, NOW(), NOW(), 1, $4, $5::macaddr, $6, $6, $6, $6)`

const insertObservedHostSQL = `WITH saved AS (` + insertDiscoveredHostSQL + `
		RETURNING id, ip_address, device_id, NULL::text AS status_from
	)` + discoveryObservationSQL

// InsertDiscoveredHost stores a host seen for the first time.
func (r *DiscoveryRepository) InsertDiscoveredHost(ctx context.Context, h *DiscoveredHost) error {
	if h.confirmed() {
		_, err := r.db.ExecContext(ctx, insertObservedHostSQL, h.observedArgs(true)...)
		return err
	}
	_, err := r.db.ExecContext(ctx, insertDiscoveredHostSQL, h.args()...)
	return err
}

// Return the identity from the host write in the same statement, before a
// later relink can change it. Only the insert can claim creation.
// A run may have no registered network. Preserve its assigned CIDR if the
// job matches, otherwise keep the sighting without guessing from membership.
const discoveryObservationSQL = `
	INSERT INTO host_observations (host_id, observed_ip, device_id_at_observation,
		observation_kind, run_id, observer_kind, observer_id, observer_name, observed_at, created_host,
		discovery_status_from, observed_mac, observed_network, observed_network_id, discovery_method)
	SELECT s.id, s.ip_address, s.device_id, 'discovery', $7, ` + serverObserverSQL + `, $8, $9,
		s.status_from, NULLIF($10,'')::macaddr, j.network, j.network_id, j.method
	FROM saved s LEFT JOIN discovery_jobs j ON j.id=$7 AND s.ip_address <<= j.network
		AND j.method=$3 AND j.method IN ('ping','arp','icmp','tcp')
	ON CONFLICT (host_id, observation_kind, run_id) DO NOTHING`

func (h *DiscoveredHost) observedArgs(created bool) []any {
	return append(h.args(), h.RunID, h.ObservedAt, created, individualMAC(h.MACAddress))
}

func (h *DiscoveredHost) confirmed() bool {
	return h.RunID != uuid.Nil && !h.ObservedAt.IsZero() && h.Status == HostStatusUp && h.Method != DiscoveryMethodDNS
}
