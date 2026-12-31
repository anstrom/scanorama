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
	SweepStarted   time.Time // start of the local or imported sweep
	// LocalInterfaceMAC is direct evidence from the scanner even in a DNS sweep.
	LocalInterfaceMAC bool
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
	return []any{h.IPAddress, h.Status, h.Method, vendor, mac, rtt, h.observed(), h.macSource()}
}

func (h *DiscoveredHost) macSource() string {
	if h.LocalInterfaceMAC {
		return MACSourceInterface
	}
	return MACSourceARP
}

// observed reports whether the sighting is an answer from the host itself. A
// DNS sweep finds a PTR record that can outlive the device. Only an exact
// local interface address supplies direct evidence during that sweep.
func (h *DiscoveredHost) observed() bool {
	return h.Status == HostStatusUp && (h.Method != DiscoveryMethodDNS || h.LocalInterfaceMAC)
}

// responseTimeStatsSQL is the part of an UPDATE of hosts that records the
// response time of a sighting, $6 as in DiscoveredHost.args. NULL leaves
// everything as it is: LEAST and GREATEST ignore it. The average comes from the
// sum and the count of the measured response times, not from discovery_count,
// which also counts sightings without one, nor from the rounded average.
const responseTimeStatsSQL = `response_time_ms = COALESCE($6::integer, response_time_ms),
			response_time_min_ms = LEAST(response_time_min_ms, $6::integer),
			response_time_max_ms = GREATEST(response_time_max_ms, $6::integer),
			response_time_count = response_time_count + CASE WHEN $6::integer IS NULL THEN 0 ELSE 1 END,
			response_time_sum_ms = response_time_sum_ms + COALESCE($6::integer, 0),
			response_time_avg_ms = CASE WHEN $6::integer IS NULL THEN response_time_avg_ms
				ELSE ROUND((response_time_sum_ms + $6::integer)::numeric / (response_time_count + 1)) END`

// SaveDiscoveryJob inserts the job, or when it already exists and is still
// running updates its status, completion time, host counts and error message.
// A job that already ended (a user stopped it) is left as it is, so the
// run's final save cannot turn it back into "completed" or drop its reason.
// Inserting a running job on a network that already has one returns a
// conflict wrapping ErrDiscoveryAlreadyRunning. Whether the job is remote is
// stored when it is inserted and not changed after. A job inserted without a
// network_id is linked, as CreateDiscoveryJob links it, to the saved network
// whose CIDR it targets exactly, so the run stamps that network's last
// discovery.
func (r *DiscoveryRepository) SaveDiscoveryJob(ctx context.Context, job *DiscoveryJob) error {
	method, err := DiscoveryJobMethod(job.Method)
	if err != nil {
		return err
	}
	query := `
		WITH target AS MATERIALIZED (
			SELECT COALESCE($2::uuid, (SELECT id FROM networks WHERE cidr = $3::cidr)) AS id
		), locked_networks AS MATERIALIZED (
			SELECT id FROM networks WHERE id = (SELECT id FROM target)
				OR id = (SELECT network_id FROM discovery_jobs WHERE id = $1)
			ORDER BY id FOR NO KEY UPDATE
		)
		INSERT INTO discovery_jobs (id, network_id, network, method, status, created_at, completed_at,
			hosts_discovered, hosts_responsive, error_message, unprivileged, remote)
		SELECT $1, target.id, $3, $4, $5, $6::timestamptz, $7::timestamptz,
		       $8::integer, $9::integer, $10, $11::boolean, $12::boolean FROM target
		WHERE (SELECT count(*) FROM locked_networks) >= 0
		ON CONFLICT (id) DO UPDATE SET
			status = EXCLUDED.status,
			completed_at = EXCLUDED.completed_at,
			hosts_discovered = EXCLUDED.hosts_discovered,
			hosts_responsive = EXCLUDED.hosts_responsive,
			error_message = EXCLUDED.error_message,
			unprivileged = EXCLUDED.unprivileged
		WHERE discovery_jobs.status = 'running'`

	_, err = r.db.ExecContext(ctx, query,
		job.ID,
		job.NetworkID,
		job.Network.String(),
		method,
		job.Status,
		job.CreatedAt,
		job.CompletedAt,
		job.HostsDiscovered,
		job.HostsResponsive,
		job.ErrorMessage,
		job.Unprivileged,
		job.Remote,
	)
	if conflict := discoveryRunningConflict("save discovery job", err); conflict != nil {
		return conflict
	}
	return err
}

// MarkDiscoveryJobStarted records that the run of a running job began at the
// given time, and reports whether it did. It does not for a job that does not
// exist or is no longer running, because it was stopped before its run began:
// that job is left as it is, and neither is an error.
func (r *DiscoveryRepository) MarkDiscoveryJobStarted(
	ctx context.Context, id uuid.UUID, at time.Time,
) (bool, error) {
	result, err := r.db.ExecContext(ctx,
		`UPDATE discovery_jobs SET started_at = $2 WHERE id = $1 AND status = 'running'`, id, at)
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return rows > 0, nil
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

// HostExistsByIP reports whether a host with the given IP address is stored.
func (r *DiscoveryRepository) HostExistsByIP(ctx context.Context, ip string) (bool, error) {
	var existingID string
	checkQuery := `SELECT id FROM hosts WHERE ip_address = $1 AND NOT ip_vacated`
	err := r.db.QueryRowContext(ctx, checkQuery, ip).Scan(&existingID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	return existingID != "", nil
}

// A new MAC replaces the vendor even if its maker is unknown.
const discoveredVendorSQL = `vendor = CASE WHEN $5::macaddr IS NOT NULL AND $5::macaddr IS DISTINCT FROM mac_address
				THEN $4
				ELSE COALESCE(NULLIF($4, 'Randomized MAC'), vendor, $4) END,
			` + discoveryVendorEvidenceSQL

// Reclassification refreshes inferred roles but skips confirmed ones. For
// the same adapter, correct a confirmed role's vendor detail only if the old
// spelling exactly matches nmap's byte escaping of the newly observed name.
// Never change the role, a manual reason, or evidence of a different vendor.
const discoveryVendorEvidenceSQL = `device_type_evidence = CASE
		WHEN device_type_source = 'confirmed' AND mac_address = $5::macaddr
		 AND vendor <> $4 AND vendor = convert_from(convert_to($4::text, 'UTF8'), 'LATIN1')
		 AND jsonb_typeof(device_type_evidence) = 'array'
		THEN (SELECT COALESCE(jsonb_agg(CASE
			WHEN item->>'source' = 'vendor' AND item->>'detail' = vendor
			THEN jsonb_set(item, '{detail}', to_jsonb($4::text))
			ELSE item END ORDER BY pos), '[]'::jsonb)
			FROM jsonb_array_elements(device_type_evidence) WITH ORDINALITY AS entries(item, pos))
		ELSE device_type_evidence END,`

const updateDiscoveredHostSQL = `
		UPDATE hosts SET
			status = $2,
			discovery_method = $3,
			last_seen = NOW(),
			discovery_count = COALESCE(discovery_count, 0) + 1,
			` + discoveredVendorSQL + `
			mac_address = COALESCE($5::macaddr, mac_address),
			mac_source = CASE WHEN $5::macaddr IS NULL THEN mac_source
				WHEN mac_address = $5::macaddr AND mac_source = 'interface' THEN mac_source
				ELSE $8::varchar END,
			timeout_count = 0,
			` + sightingObservedSQL + `,
			` + responseTimeStatsSQL

const updateDiscoveredHostByIPSQL = updateDiscoveredHostSQL + ` WHERE ip_address = $1 AND NOT ip_vacated`

// UpdateDiscoveredHost records a new sighting of a known host: it refreshes
// status and last_seen, resets timeout_count and maintains the response time
// statistics.
func (r *DiscoveryRepository) UpdateDiscoveredHost(ctx context.Context, h *DiscoveredHost) error {
	_, err := r.db.ExecContext(ctx, updateDiscoveredHostByIPSQL, h.args()...)
	return err
}

const insertDiscoveredHostSQL = `
		INSERT INTO hosts (ip_address, status, discovery_method, first_seen, last_seen, discovery_count,
		                   vendor, mac_address, mac_source,
		                   response_time_ms, response_time_min_ms, response_time_max_ms, response_time_avg_ms,
		                   response_time_count, response_time_sum_ms, last_observed_at)
		VALUES ($1, $2, $3, NOW(), NOW(), 1, $4, $5::macaddr,
		        CASE WHEN $5::macaddr IS NOT NULL THEN $8::varchar END, $6, $6, $6, $6,
		        CASE WHEN $6::integer IS NULL THEN 0 ELSE 1 END, COALESCE($6::integer, 0),
		        ` + sightingObservedAtSQL + `)`

// InsertDiscoveredHost stores a host seen for the first time.
func (r *DiscoveryRepository) InsertDiscoveredHost(ctx context.Context, h *DiscoveredHost) error {
	_, err := r.db.ExecContext(ctx, insertDiscoveredHostSQL, h.args()...)
	return err
}
