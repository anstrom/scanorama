// Package db provides typed repository for host-related database operations.
package db

import (
	"context"
	"database/sql"
	stderrors "errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/macidentity"
	"github.com/anstrom/scanorama/internal/osfamily"
	"github.com/anstrom/scanorama/internal/oui"
)

// HostRepository handles host operations.
type HostRepository struct {
	db           *DB
	scanSnapshot string
	selectedHost uuid.UUID
	// remoteScan holds a host whose MAC contradicts the scan's, and one that
	// is known more recently than the scan saw it (ForRemoteScan).
	remoteScan bool
	// remoteSeenAt is when a remote scan had its answer about the host.
	remoteSeenAt time.Time
}

// NewHostRepository creates a new host repository.
func NewHostRepository(db *DB) *HostRepository {
	return &HostRepository{db: db}
}

// ScanSnapshot captures transaction visibility before nmap starts. No
// transaction or connection has to stay open while the scanner runs.
func (r *HostRepository) ScanSnapshot(ctx context.Context) (string, error) {
	var snapshot string
	if err := r.db.GetContext(ctx, &snapshot, "SELECT pg_current_snapshot()::text"); err != nil {
		return "", sanitizeDBError("capture scan snapshot", err)
	}
	return snapshot, nil
}

// ForScan binds the first up or down write to the ownership seen before
// nmap ran. A selected host must also still own the address.
func (r HostRepository) ForScan(snapshot string, selected uuid.UUID) *HostRepository {
	r.scanSnapshot, r.selectedHost = snapshot, selected
	return &r
}

// ForRemoteScan is ForScan for a scan another machine ran, with the snapshot
// from before that scan. Such a scan may have reached another device than
// the one known here at the address: a segment elsewhere can use the same
// address range. So a MAC that is neither the host's own nor a known one raises
// no MAC conflict. The host is left alone all the same (see UpsertForScan).
//
// Its report can also arrive long after the scan. seenAt is when the scan had
// its answer about the host, and what is known of the host more recently than
// that stays:
//
//   - A host that got another status than the scan's after seenAt is held,
//     and so is one that has another status and missed a discovery run after
//     seenAt: the miss confirms that status. One that a later scan probed the
//     ports of (last_port_scan_at) is held too.
//   - A host the scan found down is held when it was seen, observed or changed
//     after seenAt.
//   - A host found up is last seen at seenAt, or when it was seen since, never
//     when the report is stored: storing a report is not a sighting. A miss
//     counted after seenAt stays counted.
//
// A host that was only seen again since, or that already has the scan's
// status, is not held: a server that sights the hosts between the scan and
// the report would otherwise lose most of every report, and a report can be
// stored again after a failed attempt. Without seenAt nothing says how old the
// result is, and a known host is held.
//
// The ports and matching adapter of a late report have their own times.
// RecordLateSighting checks who held the address when the scan ran.
func (r HostRepository) ForRemoteScan(snapshot string, seenAt time.Time) *HostRepository {
	r.scanSnapshot, r.selectedHost, r.remoteScan, r.remoteSeenAt = snapshot, uuid.Nil, true, seenAt
	return &r
}

// remoteSeenAtArg is remoteSeenAt as a query argument: NULL when unknown.
func (r *HostRepository) remoteSeenAtArg() *time.Time {
	if r.remoteSeenAt.IsZero() {
		return nil
	}
	return &r.remoteSeenAt
}

// CreateOrUpdate creates a new host or updates existing one. An update leaves
// discovery_count alone: only a sighting by discovery counts (see
// DiscoveryRepository).
//
// It writes the whole host, so a host that was read earlier puts back what
// others have changed since. A scan stores what it found through UpsertForScan
// and UpdateDetectedOS instead.
func (r *HostRepository) CreateOrUpdate(ctx context.Context, host *Host) error {
	// An update without details keeps the stored ones.
	updateDetails := ""
	if host.OSDetails != nil {
		updateDetails = `os_details = EXCLUDED.os_details || jsonb_strip_nulls(jsonb_build_object(
				'manual_reason', hosts.os_details->'manual_reason')),`
	}
	query := `
		INSERT INTO hosts (
			id, ip_address, hostname, mac_address, vendor,
			os_family, os_name, os_version, os_confidence, os_detected_at, os_method, os_details,
			status, discovery_method, response_time_ms, discovery_count
		)
		VALUES (
			:id, :ip_address, :hostname, :mac_address, :vendor,
			NULLIF(:os_family, ''), NULLIF(:os_name, ''), NULLIF(:os_version, ''),
			:os_confidence, :os_detected_at, :os_method, :os_details,
			:status, :discovery_method, :response_time_ms, :discovery_count
		)
		ON CONFLICT (ip_address) WHERE NOT ip_vacated
		DO UPDATE SET
			hostname = COALESCE(EXCLUDED.hostname, hosts.hostname),
			mac_address = COALESCE(EXCLUDED.mac_address, hosts.mac_address),
			-- The MAC may be the one the caller read, so only a new MAC is a local sighting.
			mac_source = CASE
				WHEN EXCLUDED.mac_address IS NOT NULL AND EXCLUDED.mac_address IS DISTINCT FROM hosts.mac_address
				THEN 'arp' ELSE hosts.mac_source END,
			vendor = CASE WHEN EXCLUDED.mac_address IS NOT NULL
				AND EXCLUDED.mac_address IS DISTINCT FROM hosts.mac_address THEN EXCLUDED.vendor
				ELSE COALESCE(EXCLUDED.vendor, hosts.vendor) END,
			-- A manual or confirmed OS survives scans; os_details still records nmap's match.
			-- Otherwise NULL keeps the stored family, name or version and '' clears it to NULL.
			-- EXCLUDED has NULL for both, so these three read the parameters.
			os_family = CASE WHEN hosts.os_source IN ('manual', 'confirmed') THEN hosts.os_family
				ELSE NULLIF(COALESCE(:os_family, hosts.os_family), '') END,
			os_name = CASE WHEN hosts.os_source IN ('manual', 'confirmed') THEN hosts.os_name
				ELSE NULLIF(COALESCE(:os_name, hosts.os_name), '') END,
			os_version = CASE WHEN hosts.os_source IN ('manual', 'confirmed') THEN hosts.os_version
				ELSE NULLIF(COALESCE(:os_version, hosts.os_version), '') END,
			-- Such an OS has no detection confidence; os_details.accuracy keeps nmap's.
			os_confidence = CASE WHEN hosts.os_source IN ('manual', 'confirmed') THEN hosts.os_confidence
				ELSE COALESCE(EXCLUDED.os_confidence, hosts.os_confidence) END,
			-- When a scan last detected an OS (the one in os_details), also under a manual or confirmed OS.
			os_detected_at = COALESCE(EXCLUDED.os_detected_at, hosts.os_detected_at),
			os_method = COALESCE(EXCLUDED.os_method, hosts.os_method),
			` + updateDetails + `
			status = EXCLUDED.status,
			discovery_method = EXCLUDED.discovery_method,
			response_time_ms = EXCLUDED.response_time_ms,
			last_seen = NOW()
		RETURNING
			first_seen, last_seen`

	if host.ID == uuid.Nil {
		host.ID = uuid.New()
	}

	rows, err := r.db.NamedQueryContext(ctx, query, host)
	if err != nil {
		return sanitizeDBError("create or update host", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			slog.Warn("failed to close rows", "error", err)
		}
	}()

	if rows.Next() {
		if err := rows.Scan(&host.FirstSeen, &host.LastSeen); err != nil {
			return sanitizeDBError("scan created/updated host", err)
		}
	}

	return nil
}

// ErrHostHeld means a scan must leave the host at its address alone: ownership
// changed or a pending MAC conflict makes the answer ambiguous.
var ErrHostHeld = stderrors.New("scan cannot establish address ownership")

// noMACConflictSQL holds for a stored host that is not held by a MAC conflict.
// A floating address changes MAC by design and is never held. It reads the
// statement's snapshot; a write that can wait for the host needs a check after
// the lock instead (enrichment_host, scan_write_owner).
const noMACConflictSQL = `hosts.is_vip
		OR NOT EXISTS (SELECT 1 FROM host_mac_conflicts c WHERE c.host_id = hosts.id)`

// HeldByMACConflict reports whether a pending MAC conflict holds the host, so
// that what answers at its address is not known to be it.
func (r *HostRepository) HeldByMACConflict(ctx context.Context, hostID uuid.UUID) (bool, error) {
	const query = `SELECT NOT (` + noMACConflictSQL + `) FROM hosts WHERE id = $1`

	var held bool
	if err := r.db.QueryRowContext(ctx, query, hostID).Scan(&held); err != nil {
		return false, sanitizeDBError("check host mac conflict", err)
	}
	return held, nil
}

// UpsertForScan atomically inserts or updates the host at an address. It
// returns the host so callers can link port results without another SELECT.
//
// seenMAC is the MAC that answered the scan, empty when the scan saw none. It
// decides as in discovery (scan_sighting_owner, migration 102). A host without a MAC
// learns it. One that is neither the host's own nor a known one is another device's:
// nothing is written to the host, ErrHostHeld is returned, and a local scan raises a
// MAC conflict for the operator. A host with a pending MAC conflict is updated only
// when seenMAC is its own or a known one. All that is checked once the host is
// locked, so what discovery commits while this write waits for the host counts too.
//
// observedAt is when the scan got the host's answer (see host_observation.go).
// A local scan raises last_seen to that time. A later status change or miss
// preserves the stored status, and a later miss keeps the miss count. Without
// a time the scan leaves all three alone on an existing host. A new host then
// defaults to its creation time. ForRemoteScan also checks report age.
//
// The hostname is stored without a source; UpsertForScanWithPTR is for a name
// from a PTR record. Both leave a hostname with another known source alone.
//
// This replaces the old get-then-create pattern which had a TOCTOU race: two
// concurrent scan goroutines could both see "not found" and then both attempt
// an INSERT, causing a constraint violation.
func (r *HostRepository) UpsertForScan(
	ctx context.Context, ipAddr IPAddr, status, hostname, seenMAC string, observedAt time.Time,
) (*Host, error) {
	return r.upsertForScan(ctx, ipAddr, status, hostname, "", seenMAC, observedAt)
}

// UpsertForScanWithPTR is UpsertForScan for a hostname the scan read from the
// PTR record of the address.
func (r *HostRepository) UpsertForScanWithPTR(
	ctx context.Context, ipAddr IPAddr, status, ptrName, seenMAC string, observedAt time.Time,
) (*Host, error) {
	return r.upsertForScan(ctx, ipAddr, status, ptrName, HostnameSourcePTR, seenMAC, observedAt)
}

// keepHostnameSQL holds when a scan leaves the stored hostname as it is: the
// scan has no name, or the stored one has a known source other than ptr.
const keepHostnameSQL = `EXCLUDED.hostname IS NULL
				OR (COALESCE(hosts.hostname, '') <> '' AND COALESCE(hosts.hostname_source, 'ptr') <> 'ptr')`

// $9 says that another machine ran the scan. $10 is the sighting time for
// either kind of scan. Leave first_seen at inventory creation even when the
// answer predates it.
const upsertForScanSQL = `
		WITH eligible AS MATERIALIZED (
			SELECT owner FROM scan_sighting_owner(
				$1::inet, NULLIF($7, '')::pg_snapshot, $8, $4::macaddr, $11, $10, $9)
		), stored AS (
		INSERT INTO hosts (ip_address, status, hostname, hostname_source, last_observed_at, last_seen,
			mac_address, mac_source, vendor)
		SELECT $1, $2, NULLIF($3, ''), CASE WHEN $3 <> '' THEN NULLIF($5, '') END, $6::timestamptz,
			COALESCE($10::timestamptz, NOW()), $4::macaddr, CASE WHEN $4 IS NOT NULL THEN 'arp' END, $11
		FROM eligible
		ON CONFLICT (ip_address) WHERE NOT ip_vacated
		DO UPDATE SET
			-- A late local result can still supply ports. Keep newer state
			-- here so the status trigger records only genuine transitions.
			status = CASE WHEN $10::timestamptz IS NULL
				OR GREATEST(hosts.status_changed_at, hosts.last_timeout_at) > $10::timestamptz
				THEN hosts.status ELSE EXCLUDED.status END,
			-- Use the answer directly. EXCLUDED.last_seen defaults to now for an untimed insert.
			last_seen = GREATEST(hosts.last_seen, $10::timestamptz),
			timeout_count = CASE WHEN $10::timestamptz IS NULL OR hosts.last_timeout_at > $10::timestamptz
				THEN hosts.timeout_count ELSE 0 END,
			last_observed_at = GREATEST(hosts.last_observed_at, $6::timestamptz),
			last_unobserved_seen_at = CASE
				WHEN hosts.last_unobserved_seen_at <= GREATEST(hosts.last_observed_at, $6::timestamptz)
				THEN NULL ELSE hosts.last_unobserved_seen_at END,
			hostname   = CASE WHEN ` + keepHostnameSQL + ` THEN hosts.hostname ELSE EXCLUDED.hostname END,
			-- The name a PTR record gave keeps that source when it is also the scan target.
			hostname_source = CASE WHEN ` + keepHostnameSQL + ` THEN hosts.hostname_source
				WHEN EXCLUDED.hostname = hosts.hostname
				THEN COALESCE(EXCLUDED.hostname_source, hosts.hostname_source)
				ELSE EXCLUDED.hostname_source END,
			-- Only a host without a MAC learns the one that answered.
			mac_address = COALESCE(hosts.mac_address, EXCLUDED.mac_address),
			mac_source = CASE WHEN hosts.mac_address IS NULL OR
				(hosts.mac_source IS NULL AND hosts.mac_address = EXCLUDED.mac_address)
				THEN EXCLUDED.mac_source ELSE hosts.mac_source END,
			vendor = CASE WHEN hosts.mac_address IS NULL AND EXCLUDED.mac_address IS NOT NULL
				THEN EXCLUDED.vendor ELSE hosts.vendor END
		-- An insert racing a first discovery must never update its winner.
		WHERE hosts.id = (SELECT owner FROM eligible)
			-- The report of a scan another machine ran ($9) replaces no status or summary
			-- stored since the scan. Its ports have an order of their own.
			AND NOT ($9 AND ($10::timestamptz IS NULL
				OR (hosts.last_port_scan_at > $10::timestamptz) IS TRUE
				OR (hosts.status IS DISTINCT FROM EXCLUDED.status
					AND GREATEST(hosts.status_changed_at, hosts.last_timeout_at) > $10::timestamptz) IS TRUE))
		RETURNING
			id, ip_address, hostname, mac_address, vendor,
			os_family, os_name, os_version, os_confidence,
			os_detected_at, os_method, os_details,
			discovery_method, response_time_ms, ignore_scanning,
			first_seen, last_seen, status, hostname_source, is_vip
		), known AS (
			-- MAC history is independent of the current address.
			-- The MAC of a floating address is that of its current node.
			INSERT INTO host_known_macs (host_id, mac_address, first_seen, last_seen)
			SELECT id, mac_address, $10, $10 FROM stored
			WHERE mac_address = $4::macaddr AND NOT is_vip AND $10::timestamptz IS NOT NULL
			ON CONFLICT (host_id, mac_address) DO UPDATE
			SET first_seen = LEAST(host_known_macs.first_seen, EXCLUDED.first_seen),
				last_seen = GREATEST(host_known_macs.last_seen, EXCLUDED.last_seen)
		)
		SELECT id, ip_address, hostname, mac_address, vendor,
			os_family, os_name, os_version, os_confidence,
			os_detected_at, os_method, os_details,
			discovery_method, response_time_ms, ignore_scanning,
			first_seen, last_seen, status, hostname_source
		FROM stored
		CROSS JOIN LATERAL record_adapter_sighting(stored.ip_address, $4, $11,
			CASE WHEN $7 <> '' THEN $10 END, NULLIF($7, '')::pg_snapshot)
	`

func (r *HostRepository) upsertForScan(
	ctx context.Context, ipAddr IPAddr, status, hostname, hostnameSource, seenMAC string, observedAt time.Time,
) (*Host, error) {
	host := &Host{}
	var ipAddrStr string
	var hostnameVal, hostnameSourceVal, macAddrStr, vendor, osFamily, osName, osVersion, osMethod *string
	var osConfidence, responseTimeMS *int
	var discoveryMethod *string
	var ignoreScanning *bool
	var osDetectedAt *time.Time
	var osDetails JSONB

	// Without a time the write is no observation: storing a result is not one.
	var observed *time.Time
	if !observedAt.IsZero() {
		observed = &observedAt
	}
	seen := observed
	if r.remoteScan {
		seen = r.remoteSeenAtArg()
	}

	var mac, macVendor *string
	if parsed, err := normalizeMACParam(seenMAC); err == nil {
		mac = &parsed
		if name := oui.VendorFor(parsed); name != "" {
			macVendor = &name
		}
	}

	err := r.db.QueryRowContext(ctx, upsertForScanSQL,
		ipAddr.String(), status, hostname, mac, hostnameSource, observed, r.scanSnapshot, r.selectedHost,
		r.remoteScan, seen, macVendor,
	).Scan(
		&host.ID,
		&ipAddrStr,
		&hostnameVal,
		&macAddrStr,
		&vendor,
		&osFamily,
		&osName,
		&osVersion,
		&osConfidence,
		&osDetectedAt,
		&osMethod,
		&osDetails,
		&discoveryMethod,
		&responseTimeMS,
		&ignoreScanning,
		&host.FirstSeen,
		&host.LastSeen,
		&host.Status,
		&hostnameSourceVal,
	)
	// No eligible owner, a racing insert, a pending MAC conflict, another device's
	// MAC, or a remote scan that is older than what is known of the host.
	if stderrors.Is(err, sql.ErrNoRows) {
		return nil, ErrHostHeld
	}
	if err != nil {
		return nil, sanitizeDBError("upsert host for scan", err)
	}

	host.IPAddress = IPAddr{IP: net.ParseIP(ipAddrStr)}
	assignStringPtr(&host.Hostname, hostnameVal)
	assignStringPtr(&host.HostnameSource, hostnameSourceVal)
	assignMACAddress(&host.MACAddress, macAddrStr)
	assignStringPtr(&host.Vendor, vendor)
	assignStringPtr(&host.OSFamily, osFamily)
	assignStringPtr(&host.OSName, osName)
	assignStringPtr(&host.OSVersion, osVersion)
	assignIntPtr(&host.OSConfidence, osConfidence)
	host.OSDetectedAt = osDetectedAt
	assignStringPtr(&host.OSMethod, osMethod)
	host.OSDetails = osDetails
	assignStringPtr(&host.DiscoveryMethod, discoveryMethod)
	assignIntPtr(&host.ResponseTimeMS, responseTimeMS)
	assignBoolFromPtr(&host.IgnoreScanning, ignoreScanning)

	return host, nil
}

// updateOSSQL shows a stored detection on its host. Of two detections of the same time
// the one with the higher observation ID is newer, as in currentOSReportsSQL.
// Only the varchar display cache is bounded. PostgreSQL left counts characters,
// so even a multibyte match remains intact in the JSON observation.
const updateOSSQL = `
	UPDATE hosts SET
		os_family = CASE WHEN ` + osPinnedSQL + ` THEN os_family ELSE NULLIF($2, '') END,
		os_name = CASE WHEN ` + osPinnedSQL + ` THEN os_name ELSE NULLIF(left($3, 255), '') END,
		os_version = CASE WHEN ` + osPinnedSQL + ` THEN os_version ELSE NULLIF($4, '') END,
		os_confidence = CASE WHEN ` + osPinnedSQL + ` THEN os_confidence ELSE COALESCE($5, os_confidence) END,
		os_method = COALESCE($6, os_method),
		os_details = CASE WHEN $7::jsonb IS NULL THEN os_details ELSE $7::jsonb ||
			jsonb_strip_nulls(jsonb_build_object('manual_reason', os_details->'manual_reason')) END,
		os_detected_at = $8
	WHERE id = $1 AND (os_detected_at IS NULL OR os_detected_at < $8 OR os_detected_at > clock_timestamp()
		OR os_detected_at = $8 AND NOT EXISTS (SELECT 1 FROM identity_observations o
			WHERE o.host_id = $1 AND o.source = 'host-os' AND o.state = '' AND o.observed_at = $8 AND o.id > $9))`

// UpdateDetectedOS stores the OS a scan of ip detected on the host with host.ID,
// from the OS fields of host. It creates no host. read says who answered: an answer
// that may not be the host's (see evidenceOwner) is not stored.
//
// Each detection reaching this writer for the host becomes an observation.
// Late remote results can be discarded before this point. The OS columns
// show the latest one: they change, and the result is true, unless the detection they
// show is later than host.OSDetectedAt, which must be set. A clock that was ahead
// does not block later detections: a stored time in the future gives way to any
// detection, and one is never stored. That is judged by clock_timestamp(), since
// NOW() is when the transaction started, and a detection committed while it waited
// for the host would look like one from the future.
//
// The family, name and version replace the stored ones together, and an empty
// or nil one is stored as NULL. A nil confidence, method or details keeps the
// stored value.
//
// An OS a user set or confirmed stays, with its reason and without a confidence.
// os_details, os_method and os_detected_at still describe the detection.
func (r *HostRepository) UpdateDetectedOS(
	ctx context.Context, ip string, read EvidenceRead, host *Host,
) (bool, error) {
	if host.OSDetectedAt == nil {
		return false, stderrors.New("update detected os: no detection time")
	}
	tx, err := r.db.BeginTx(ctx)
	if err != nil {
		return false, sanitizeDBError("begin detected os", err)
	}
	defer rollbackTx(tx)
	id, at, err := insertOSDetection(ctx, tx, ip, read, host)
	if stderrors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, sanitizeDBError("store detected os", err)
	}
	result, err := tx.ExecContext(ctx, updateOSSQL, host.ID, host.OSFamily, host.OSName, host.OSVersion,
		host.OSConfidence, host.OSMethod, host.OSDetails, at, id)
	if err != nil {
		return false, sanitizeDBError("update detected os", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("update detected os: rows affected: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, sanitizeDBError("commit detected os", err)
	}
	return n > 0, nil
}

// MarkDownForScan sets the status of an existing host to "down" after a scan
// found it down. It never inserts a row: an address that does not answer is
// not a host. last_seen and every other column are left alone, since a down
// host was not seen. A host that is already down is not updated again, so the
// hosts update triggers do not fire for it. A host with a pending MAC conflict
// is left alone too, checked as in UpsertForScan: an address that does not
// answer shows no MAC.
func (r *HostRepository) MarkDownForScan(ctx context.Context, ipAddr IPAddr) error {
	// For a remote scan ($5, which had its answer at $6) a host known more
	// recently than that stays as it is (ForRemoteScan).
	const query = `UPDATE hosts SET status = $2 WHERE ip_address = $1 AND NOT ip_vacated AND status IS DISTINCT FROM $2
		AND id = (SELECT owner FROM scan_write_owner($1::inet, NULLIF($3, '')::pg_snapshot, $4, NULL))
		AND NOT ($5 AND ($6::timestamptz IS NULL
			OR (GREATEST(last_seen, last_observed_at, status_changed_at) > $6::timestamptz) IS TRUE))`

	_, err := r.db.ExecContext(ctx, query, ipAddr.String(), HostStatusDown, r.scanSnapshot, r.selectedHost,
		r.remoteScan, r.remoteSeenAtArg())
	if err != nil {
		return sanitizeDBError("mark host down for scan", err)
	}
	return nil
}

// consecutiveMissesSQL is the number of discovery runs in a row, this one
// included, that got no answer from the host. A host seen after its last miss,
// by discovery or a scan, starts over.
const consecutiveMissesSQL = `CASE
	WHEN last_timeout_at IS NULL OR last_timeout_at < last_seen THEN 1
	ELSE timeout_count + 1 END`

// MarkGoneHosts records a miss for the "up" and "gone" hosts within networkCIDR
// whose IP address is not in discoveredIPs, and marks the up ones "gone" once
// they have missed minMisses runs in a row. It is called at the end of a
// discovery run so that hosts that didn't respond are distinguished from hosts
// that are merely down. Hosts inside excludedCIDRs were not probed, so they
// are left alone.
//
// Hosts that are already "gone" are not transitioned again (the status CASE
// keeps them as "gone"), but their timeout_count is still incremented so
// consecutive misses are tracked.
//
// The database trigger track_host_status_change fires only when status
// actually changes (up → gone), so it records the transition in
// host_status_events and updates previous_status / status_changed_at
// automatically without any extra work here.
//
// A row is also inserted into host_timeout_events for every host that is gone
// after the run. A discovery's diff and activity list the hosts of these rows
// as gone, so a host that stays up for now gets none.
//
// Returns the number of gone hosts (newly gone + already gone).
func (r *HostRepository) MarkGoneHosts(
	ctx context.Context,
	networkCIDR string,
	discoveredIPs []string,
	excludedCIDRs []string,
	discoveryRunID uuid.UUID,
	minMisses int,
) (int, error) {
	return r.markGoneHosts(ctx, networkCIDR, discoveredIPs, excludedCIDRs, discoveryRunID, minMisses, nil)
}

// MarkGoneHostsUnseenSince is MarkGoneHosts for a sweep another machine ran,
// which began at since and is stored later. A host that was seen, observed or
// changed status after since is left alone: what the server learned of it is
// newer than the sweep that missed it.
func (r *HostRepository) MarkGoneHostsUnseenSince(
	ctx context.Context,
	networkCIDR string,
	discoveredIPs []string,
	excludedCIDRs []string,
	discoveryRunID uuid.UUID,
	minMisses int,
	since time.Time,
) (int, error) {
	return r.markGoneHosts(ctx, networkCIDR, discoveredIPs, excludedCIDRs, discoveryRunID, minMisses, &since)
}

func (r *HostRepository) markGoneHosts(
	ctx context.Context,
	networkCIDR string,
	discoveredIPs []string,
	excludedCIDRs []string,
	discoveryRunID uuid.UUID,
	minMisses int,
	since *time.Time,
) (int, error) {
	// A NULL array would make the NOT ... ANY test NULL and skip every host.
	if discoveredIPs == nil {
		discoveredIPs = []string{}
	}
	if excludedCIDRs == nil {
		excludedCIDRs = []string{}
	}

	args := []any{
		HostStatusUp,
		HostStatusGone,
		networkCIDR,
		pq.Array(discoveredIPs),
		discoveryRunID,
		pq.Array(excludedCIDRs),
		minMisses,
	}
	// Only a sweep another machine ran has the condition and its argument.
	unseenSince := ""
	if since != nil {
		unseenSince = `
			   AND (GREATEST(last_seen, last_observed_at, status_changed_at) > $8::timestamptz) IS NOT TRUE`
		args = append(args, *since)
	}

	// A single CTE atomically updates the hosts and inserts one timeout event
	// per gone host, keyed to the discovery run that triggered the miss.
	query := `
		WITH updated AS (
			UPDATE hosts
			   SET status          = CASE WHEN ` + consecutiveMissesSQL + ` >= $7::int THEN $2 ELSE status END,
			       timeout_count   = ` + consecutiveMissesSQL + `,
			       last_timeout_at = NOW()
			 WHERE id IN (
				SELECT id FROM hosts
				WHERE ip_address <<= $3::cidr
				  AND NOT ip_vacated
				  AND status IN ($1, $2)
				  AND NOT (ip_address = ANY($4::inet[]))
				  AND NOT (ip_address <<= ANY($6::cidr[]))` + unseenSince + `
				ORDER BY id FOR NO KEY UPDATE
			 )
			RETURNING id, status
		)
		INSERT INTO host_timeout_events (host_id, source, discovery_run_id)
		SELECT id, 'discovery', $5
		FROM updated
		WHERE status = $2`

	result, err := r.db.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, sanitizeDBError("mark gone hosts", err)
	}

	n, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("mark gone hosts: rows affected: %w", err)
	}

	return int(n), nil
}

// AddressesNotUpSince returns those of addresses whose host got a status
// other than up after since. A sweep that began at since and saw such a host
// up is older than what is known of it.
func (r *HostRepository) AddressesNotUpSince(
	ctx context.Context, addresses []string, since time.Time,
) ([]string, error) {
	held := make([]string, 0)
	if len(addresses) == 0 {
		return held, nil
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT host(ip_address) FROM hosts
		WHERE ip_address = ANY($1::inet[]) AND NOT ip_vacated
		  AND status <> $2 AND status_changed_at > $3`,
		pq.Array(addresses), HostStatusUp, since)
	if err != nil {
		return nil, sanitizeDBError("list hosts changed since a sweep", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var address string
		if err := rows.Scan(&address); err != nil {
			return nil, sanitizeDBError("scan host changed since a sweep", err)
		}
		held = append(held, address)
	}
	if err := rows.Err(); err != nil {
		return nil, sanitizeDBError("list hosts changed since a sweep", err)
	}
	return held, nil
}

// GetByIP retrieves a host by IP address.
func (r *HostRepository) GetByIP(ctx context.Context, ip IPAddr) (*Host, error) {
	var host Host
	const query = `
		SELECT id, ip_address, hostname, hostname_source, custom_name, mac_address, mac_source, vendor,
			os_family, os_name, os_version, os_confidence, os_detected_at, os_method, os_details, os_source,
			discovery_method, discovery_count, ignore_scanning, exclude_scheduled_scans,
			first_seen, last_seen, last_observed_at, last_unobserved_seen_at, last_port_scan_at, last_port_scan_ports,
			status, status_changed_at, previous_status, timeout_count, last_timeout_at,
			response_time_ms, response_time_min_ms, response_time_max_ms, response_time_avg_ms,
			response_time_count, response_time_sum_ms, tags, notes, knowledge_score, ip_vacated, is_vip, vip_reason,
			mdns_name, mdns_model, mdns_osxvers, hardware_override,
			device_type, device_type_source, device_type_confidence, device_type_evidence
		FROM hosts
		WHERE ip_address = $1 AND NOT ip_vacated`

	if err := r.db.GetContext(ctx, &host, query, ip); err != nil {
		return nil, sanitizeDBError("get host", err)
	}

	return &host, nil
}

// HostFilters represents filters for listing hosts.
type HostFilters struct {
	AddressesOnly bool // scan targets and exclusions are never grouped
	// Apply batch exclusions before pagination so skipped hosts don't consume the query limit.
	ScheduledScan bool
	FillGaps      bool // also include hosts due for OS detection or without a certain device type
	ExcludeSlow   bool
	SlowScanID    *uuid.UUID
	SlowTargets   []string // Restrict the list to slow hosts among these targets.
	Status        string
	OSFamily      string
	Product       string // shown catalog product, on the host or any endpoint
	Network       string
	Search        string // searches ip_address and hostname
	SortBy        string // column to sort by: see validHostSortColumns
	SortOrder     string // asc or desc
	Vendor        string // filter by vendor name (partial match)
	// NameRankOrder is the order of name sources that SortHostsByDisplayName
	// resolves names with. Name the hosts listed with the same one.
	NameRankOrder []string
	// ExcludeVacated leaves out hosts whose last known address another host
	// has taken over, so the list can serve as scan targets.
	ExcludeVacated bool
	// IgnoreScanning selects paused (true) or active (false) hosts. Nil includes both.
	IgnoreScanning *bool
	PendingMAC     *bool
	// ExcludeIDs leaves out these hosts.
	ExcludeIDs []uuid.UUID
	// DeviceType filters by device type; "unknown" also matches unclassified hosts.
	DeviceType string
	// DeviceTypeSource filters by where the device type came from:
	// DeviceTypeSourceInferred, DeviceTypeSourceConfirmed, DeviceTypeSourceManual or
	// DeviceTypeSourceUnclassified (never classified).
	DeviceTypeSource string
	// MaxConfidence, when set, keeps inferred hosts whose device type
	// confidence is at most this value (0-100); manual and unclassified
	// hosts have no confidence and are left out.
	MaxConfidence *int
	Expr          *FilterExpr // structured JSON filter expression (optional)
}

const (
	sortColHostID              = "id"
	sortColIPAddress           = "ip_address"
	sortColOpenPorts           = "open_ports"
	sortColScanDuration        = "scan_duration_ms"
	sortColScanRate            = "scan_ms_per_port"
	sortColResponseTimeAvgMS   = "response_time_avg_ms"
	filterColResponseTimeAvgMS = "h.response_time_avg_ms"
	sortColIgnoreScanning      = "ignore_scanning"
	sortColDeviceTypeConf      = "device_type_confidence"
	sortColLastPortScan        = "last_port_scan"
)

// HostFilters.DeviceTypeSource values.
const (
	DeviceTypeSourceInferred     = string(devicetype.SourceInferred)
	DeviceTypeSourceManual       = string(devicetype.SourceManual)
	DeviceTypeSourceConfirmed    = string(devicetype.SourceConfirmed)
	DeviceTypeSourceUnclassified = "unclassified"
)

// appendWhere adds fragment to a WHERE clause built so far.
func appendWhere(whereClause, fragment string) string {
	if whereClause == "" {
		return "WHERE " + fragment
	}
	return whereClause + " AND " + fragment
}

// appendDeviceTypeFilters adds the device type source and confidence
// filters, numbering placeholders after args.
func appendDeviceTypeFilters(
	filters *HostFilters, whereClause string, args []interface{},
) (newWhere string, newArgs []interface{}) {
	switch filters.DeviceTypeSource {
	case DeviceTypeSourceUnclassified:
		whereClause = appendWhere(whereClause, "h.device_type_source IS NULL")
	case DeviceTypeSourceInferred, DeviceTypeSourceConfirmed, DeviceTypeSourceManual:
		args = append(args, filters.DeviceTypeSource)
		whereClause = appendWhere(whereClause, fmt.Sprintf("h.device_type_source = $%d", len(args)))
	}
	if filters.MaxConfidence != nil {
		args = append(args, *filters.MaxConfidence)
		whereClause = appendWhere(whereClause, fmt.Sprintf(
			"h.device_type_source = 'inferred' AND COALESCE(h.device_type_confidence, 0) <= $%d", len(args)))
	}
	return whereClause, args
}

// validHostSortColumns is the allowlist of columns that may be used in ORDER BY.
var validHostSortColumns = map[string]string{
	sortColHostID:             "h.id",
	sortColIPAddress:          "h.ip_address",
	filterFieldHostname:       filterColHostname,
	filterFieldOSFamily:       filterColOSFamily,
	filterFieldStatus:         filterColStatus,
	filterFieldLastSeen:       filterColLastSeen,
	filterFieldFirstSeen:      filterColFirstSeen,
	filterFieldVendor:         filterColVendor,
	filterFieldDeviceType:     filterColDeviceType,
	sortColDeviceTypeConf:     "h.device_type_confidence",
	filterFieldKnowledgeScore: "h.knowledge_score",
	sortColLastPortScan:       "h.last_port_scan_at",
	// The page selector supplies the expressions for the aggregate sort keys.
	// They return NULL for unscanned hosts, so NULLS LAST puts them at the end.
	sortColOpenPorts:          sortColOpenPorts,
	filterFieldScanCount:      filterFieldScanCount,
	filterFieldResponseTimeMS: filterColResponseTimeMS,
	sortColResponseTimeAvgMS:  filterColResponseTimeAvgMS,
	sortColScanDuration:       "timing.duration_ms",
	sortColScanRate:           "timing.ms_per_port",
}

// ValidHostSortColumn accepts the default (empty) and display_name, which uses a separate query.
func ValidHostSortColumn(column string) bool {
	_, ok := validHostSortColumns[column]
	return ok || column == "" || column == SortHostsByDisplayName
}

func hostPageOrder(sortBy, sortOrder string) string {
	direction := sortOrderDESC
	if strings.EqualFold(sortOrder, sortOrderASC) {
		direction = sortOrderASC
	}
	nulls := "LAST"
	// A host never port-scanned was scanned longer ago than any other.
	if sortBy == sortColLastPortScan && direction == sortOrderASC {
		nulls = "FIRST"
	}
	clause := " ORDER BY sort_value " + direction + " NULLS " + nulls
	if sortBy != sortColHostID {
		// Use the unique host ID to break ties in non-unique sort columns.
		clause += ", h.id"
	}
	return clause
}

var listHostOpenPortsSQL = `(SELECT COUNT(*) FILTER (WHERE cps.state = 'open') FROM ` + currentPortScans + ` cps
	WHERE cps.host_id = h.id HAVING COUNT(*) > 0)`

const listHostScanCountSQL = `(SELECT COUNT(DISTINCT sj.id) FILTER (WHERE sj.status = 'completed')
	FROM port_observations ps LEFT JOIN scan_jobs sj ON sj.id = ps.job_id
	WHERE ps.host_id = h.id HAVING COUNT(*) > 0)`

const listHostTimingJoin = " LEFT JOIN latest_host_scan_timing timing ON timing.host_id = h.id"

// hostListAggSQL supplies the aggregate column expressions in listHostsSelect.
// listHostPageSQL and listAddressRows compute them in batched CTEs over the
// selected page; listHostsBaseQuery keeps the correlated form for reference tests.
type hostListAggSQL struct {
	openPorts        string
	totalPorts       string
	scanCount        string
	openPortKeys     string
	pendingConflicts string
}

// listHostsSelect loads the fields shared by the list queries.
func listHostsSelect(agg hostListAggSQL) string {
	return `
		SELECT
			h.id,
			h.ip_address,
			h.hostname,
			h.mac_address,
			h.vendor,
			h.os_family,
			h.os_name,
			h.os_version,
			h.os_confidence,
			h.os_detected_at,
			h.os_method,
			h.os_details,
			h.discovery_method,
			h.response_time_ms,
			h.response_time_min_ms,
			h.response_time_max_ms,
			h.response_time_avg_ms,
			h.ignore_scanning, h.exclude_scheduled_scans, h.ip_vacated, h.is_vip, h.vip_reason,
			h.first_seen,
			h.last_seen,
			h.status,
			h.status_changed_at,
			h.previous_status,
			h.timeout_count,
			h.tags,
			h.knowledge_score,
			h.last_port_scan_at, h.last_port_scan_ports,
			` + agg.openPorts + ` AS open_ports,
			` + agg.totalPorts + ` AS total_ports_scanned,
			` + agg.scanCount + ` AS scan_count,
			h.mdns_name, h.mdns_model, h.mdns_osxvers,
			h.custom_name,
			h.hostname_source,
			h.notes,
			h.device_type,
			h.device_type_source,
			h.device_type_confidence,
			h.hardware_override,
			` + sharedMACSQL + ` AS shared_mac,
			` + agg.openPortKeys + ` AS open_port_keys,
			h.os_source,
			timing.duration_ms AS scan_duration_ms, timing.port_count, COALESCE(timing.slow, false),
			h.vip_origin, h.kubernetes_role,
			` + agg.pendingConflicts + ` AS pending_mac_conflicts
	`
}

func listHostsBaseQuery(since, until string) string {
	return listHostsSelect(hostListAggSQL{
		openPorts:        listHostOpenPortsSQL,
		totalPorts:       `(SELECT COUNT(*) FROM ` + currentPortScans + ` cps WHERE cps.host_id = h.id)`,
		scanCount:        listHostScanCountSQL,
		openPortKeys:     openPortKeysSQL(since, until),
		pendingConflicts: `(SELECT COUNT(*) FROM host_mac_conflicts c WHERE c.host_id = h.id)`,
	}) + " FROM hosts h" + listHostTimingJoin
}

// hostPageEnrichment builds CTEs that aggregate ports, scans, open-port keys,
// and MAC conflicts once for every host in host_page instead of per row.
func hostPageEnrichment(since, until string, includeOpenPorts, includeScanCount bool) (ctes, joins string) {
	openExpr := ""
	if includeOpenPorts {
		openExpr = ", COUNT(*) FILTER (WHERE state = 'open') AS open_ports"
	}
	parts := []string{
		`page_ports AS (
			SELECT host_id, COUNT(*) AS total_ports_scanned` + openExpr + `
			FROM ` + selectedPortsSQL("SELECT id FROM host_page") + ` cps
			GROUP BY host_id
		)`,
		`page_open_keys AS (
			SELECT cp.host_id,
			       array_agg(cp.port::text || '/' || cp.transport ORDER BY cp.port, cp.transport) AS open_port_keys
			FROM current_ports cp
			WHERE cp.host_id IN (SELECT id FROM host_page) AND cp.state = 'open'
			  AND cp.observed_at > ` + since + ` AND cp.observed_at <= ` + until + `
			GROUP BY cp.host_id
		)`,
		`page_conflicts AS (
			SELECT c.host_id, COUNT(*) AS pending_mac_conflicts
			FROM host_mac_conflicts c
			WHERE c.host_id IN (SELECT id FROM host_page)
			GROUP BY c.host_id
		)`,
	}
	joins = `
	LEFT JOIN page_ports pp ON pp.host_id = h.id
	LEFT JOIN page_open_keys pk ON pk.host_id = h.id
	LEFT JOIN page_conflicts pc ON pc.host_id = h.id`
	if includeScanCount {
		parts = append(parts, `page_scans AS (
			SELECT ps.host_id,
			       COUNT(DISTINCT sj.id) FILTER (WHERE sj.status = 'completed') AS scan_count
			FROM port_observations ps
			LEFT JOIN scan_jobs sj ON sj.id = ps.job_id
			WHERE ps.host_id IN (SELECT id FROM host_page)
			GROUP BY ps.host_id
		)`)
		joins += "\n\tLEFT JOIN page_scans psc ON psc.host_id = h.id"
	}
	return strings.Join(parts, ",\n\t"), joins
}

// hostPageSort selects the sort key from the allowlist. Aggregate sorts
// pre-aggregate once in a CTE instead of running a correlated subquery per host.
func hostPageSort(sortBy string, devices deviceSQL) (cte, column, join string) {
	switch sortBy {
	case sortColOpenPorts:
		cte = `sort_open_ports AS (
			SELECT host_id, COUNT(*) FILTER (WHERE state = 'open') AS open_ports
			FROM ` + currentPortScans + ` cps
			GROUP BY host_id
		)`
		return cte, devices.field("h.id", "Open", "bigint", "sp.open_ports"),
			" LEFT JOIN sort_open_ports sp ON sp.host_id = h.id"
	case filterFieldScanCount:
		cte = `sort_scan_counts AS (
			SELECT ps.host_id, COUNT(DISTINCT sj.id) FILTER (WHERE sj.status = 'completed') AS scan_count
			FROM port_observations ps
			LEFT JOIN scan_jobs sj ON sj.id = ps.job_id
			GROUP BY ps.host_id
		)`
		return cte, devices.field("h.id", "Scans", "bigint", "sc.scan_count"),
			" LEFT JOIN sort_scan_counts sc ON sc.host_id = h.id"
	case sortColScanDuration, sortColScanRate:
		return "", devices.sort(validHostSortColumns[sortBy]), listHostTimingJoin
	default:
		column, ok := validHostSortColumns[sortBy]
		if !ok {
			column = filterColLastSeen
		}
		return "", devices.sort(column), ""
	}
}

// listHostPageSQL applies pagination to the IDs and the sort key before loading
// the host rows. The final sort preserves the page order through the joins.
func listHostPageSQL(where, sortBy, sortOrder, since, until, limit, offset, family string, devices deviceSQL) string {
	sortCTE, column, join := hostPageSort(sortBy, devices)
	if sortBy == filterFieldOSFamily {
		column = family
	}
	order := hostPageOrder(sortBy, sortOrder)
	agg := hostListAggSQL{
		openPorts:        "pp.open_ports",
		totalPorts:       "COALESCE(pp.total_ports_scanned, 0)",
		scanCount:        "psc.scan_count",
		openPortKeys:     "pk.open_port_keys",
		pendingConflicts: "COALESCE(pc.pending_mac_conflicts, 0)",
	}
	needOpenPorts, needScanCount := true, true
	switch sortBy {
	case sortColOpenPorts:
		agg.openPorts = "page.sort_value"
		needOpenPorts = false
	case filterFieldScanCount:
		agg.scanCount = "page.sort_value"
		needScanCount = false
	}
	page := "SELECT h.id, " + column + " AS sort_value FROM hosts h" + join + " " + where
	if devices != "" && where == devices.representatives() {
		page = "SELECT h.id, MAX(h.last_seen) AS sort_value FROM (SELECT " + devices.id("h.id") +
			" AS id,h.last_seen FROM hosts h) h GROUP BY h.id"
	}
	const pageCTECapacity = 3
	ctes := make([]string, 0, pageCTECapacity)
	if sortCTE != "" {
		ctes = append(ctes, sortCTE)
	}
	ctes = append(ctes, "host_page AS MATERIALIZED ("+page+order+
		" LIMIT "+limit+" OFFSET "+offset+"\n\t)")
	enrichCTEs, enrichJoins := hostPageEnrichment(since, until, needOpenPorts, needScanCount)
	ctes = append(ctes, enrichCTEs)
	return "WITH " + strings.Join(ctes, ",\n\t") + listHostsSelect(agg) + `
	FROM host_page page JOIN hosts h ON h.id = page.id` + enrichJoins + `
	LEFT JOIN LATERAL (
		SELECT duration_ms, port_count, slow FROM latest_host_scan_timing WHERE host_id = page.id LIMIT 1
	) timing ON true` + order
}

// ListHosts retrieves hosts with filtering and pagination.
func (r *HostRepository) ListHosts(
	ctx context.Context, filters *HostFilters, offset, limit int,
) ([]*Host, int64, error) {
	whereClause, args, none, err := r.hostConditions(ctx, filters)
	if err != nil {
		return nil, 0, err
	}
	if none {
		return make([]*Host, 0), 0, nil
	}

	window, params := r.db.evidenceWindow(InventoryTime(ctx)), &sqlArgs{values: args}
	devices, whereClause, err := r.db.listDevices(ctx, params, whereClause, filters)
	if err != nil {
		return nil, 0, err
	}
	args = params.values
	var systems osProjection
	family := filterColOSFamily
	filterOS := needsOS(whereClause)
	if filterOS || filters.SortBy == filterFieldOSFamily {
		systems, err = r.db.inventorySystems(ctx, window, nil)
		if err != nil {
			return nil, 0, err
		}
		whereClause, family, err = systems.bindInventory(whereClause, params)
		if err != nil {
			return nil, 0, err
		}
		if filterOS {
			args = params.values
		}
	}
	total, err := r.getHostCount(ctx, whereClause, args, devices)
	if err != nil {
		return nil, 0, err
	}
	fullQuery := listHostPageSQL(whereClause, filters.SortBy, filters.SortOrder,
		params.add(window.since), params.add(window.until), params.add(limit), params.add(offset), family, devices)

	return r.readHostPage(ctx, fullQuery, params, window, systems, total, filters.AddressesOnly)
}

func (r *HostRepository) readHostPage(ctx context.Context, fullQuery string, params *sqlArgs,
	window evidenceWindow, systems osProjection, total int64, addressesOnly bool) ([]*Host, int64, error) {
	rows, err := r.db.QueryContext(ctx, fullQuery, params.values...)
	if err != nil {
		return nil, 0, sanitizeDBError("execute hosts query", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			slog.Warn("failed to close rows", "error", err)
		}
	}()

	hosts, err := r.scanHostRows(rows)
	if err != nil {
		return nil, 0, err
	}
	if v := r.db.inventory(ctx); v != nil && !addressesOnly {
		if err := v.pageDevices(ctx, hosts); err != nil {
			return nil, 0, err
		}
	}
	if err := r.db.projectPage(ctx, hosts, window, systems); err != nil {
		return nil, 0, err
	}
	if err := attachNames(ctx, r.db, hosts); err != nil {
		return nil, 0, err
	}

	if v := r.db.inventory(ctx); v != nil && !addressesOnly {
		v.devices.apply(hosts)
	}
	return hosts, total, nil
}

// CreateHost creates a new host record.
func (r *HostRepository) CreateHost(ctx context.Context, input CreateHostInput) (*Host, error) {
	if input.IPAddress == "" {
		return nil, fmt.Errorf("ip_address is required")
	}
	tags := NormalizeHostTags(input.Tags)
	if err := checkHostTagLimits(nil, tags, false); err != nil {
		return nil, err
	}

	pin, err := input.osPin()
	if err != nil {
		return nil, err
	}

	hostID := uuid.New()
	now := time.Now().UTC()

	// Start with required columns.
	columns := []string{"id", sortColIPAddress, filterFieldFirstSeen, filterFieldLastSeen, sortColIgnoreScanning}
	placeholders := []string{"$1", "$2", "$3", "$4", "$5"}
	args := []interface{}{hostID, input.IPAddress, now, now, input.IgnoreScanning}
	argIndex := 6

	// Add optional string fields only when non-empty.
	addStr := func(col, val string) {
		if val != "" {
			columns = append(columns, col)
			placeholders = append(placeholders, fmt.Sprintf("$%d", argIndex))
			args = append(args, val)
			argIndex++
		}
	}

	addStr(filterFieldHostname, input.Hostname)
	// A hostname a user enters stays when DNS enrichment and scans find another.
	if input.Hostname != "" {
		addStr("hostname_source", HostnameSourceManual)
	}
	addStr(filterFieldVendor, input.Vendor)
	addStr(filterFieldOSFamily, input.OSFamily)
	addStr("os_name", input.OSName)
	addStr("os_version", input.OSVersion)
	// An OS a user enters is a manual override, which scans keep.
	if pin != nil {
		addStr("os_source", osSourceManual)
	}
	addStr(filterFieldStatus, input.Status)

	// Always include tags (defaults to empty array if nil/empty).
	columns = append(columns, "tags")
	placeholders = append(placeholders, fmt.Sprintf("$%d", argIndex))
	args = append(args, pq.Array(tags))
	argIndex++

	query := fmt.Sprintf( // nosemgrep: go.lang.security.audit.database.string-formatted-query.string-formatted-query
		"INSERT INTO hosts (%s) VALUES (%s)",
		strings.Join(columns, ", "),
		strings.Join(placeholders, ", "))

	if err := r.insertHost(ctx, hostID, pin, query, args); err != nil {
		// Check for PostgreSQL constraint violations.
		if pqErr := pq.As(err, pqerror.UniqueViolation); pqErr != nil {
			if pqErr.Constraint == "unique_ip_address" || pqErr.Constraint == "idx_hosts_current_ip" {
				return nil, errors.ErrConflictWithReason("host",
					fmt.Sprintf("IP address %s already exists", input.IPAddress))
			}
		}
		return nil, sanitizeDBError("create host", err)
	}

	if pin != nil {
		r.reclassifyAfterEdit(ctx, hostID)
	}
	return r.hostAfterEdit(ctx, hostID)
}

// insertHost stores a new host together with the decision for its OS, if there is one.
func (r *HostRepository) insertHost(
	ctx context.Context, id uuid.UUID, pin *identity.CheckedOSPin, query string, args []any,
) error {
	if pin == nil {
		_, err := r.db.ExecContext(ctx, query, args...)
		return err
	}
	tx, err := r.db.BeginTx(ctx)
	if err != nil {
		return err
	}
	defer rollbackTx(tx)
	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return err
	}
	if _, err := recordOSPin(ctx, tx, id, *pin); err != nil {
		return err
	}
	return tx.Commit()
}

// fetchHostPorts retrieves the latest known state for each (port, protocol) pair
// on the given host (see hostPortsSQL), and populates host.Ports, host.OpenPorts and
// host.ObservedPorts.
func (r *HostRepository) fetchHostPorts(ctx context.Context, hostID uuid.UUID, host *Host) error {
	portsQuery := `
		SELECT port, protocol, state, COALESCE(
			CASE WHEN state = 'open' THEN ` +
		kubernetesService("hosts", "protocol", "port", recognizedService("hosts", "cps")) + ` END,
			CASE WHEN identifies THEN service_name END, ''), cps.last_seen
		FROM ` + hostPortsSQL("service_name", "service_product") + ` cps JOIN hosts ON hosts.id = cps.host_id
		WHERE host_id = $1
		ORDER BY port, protocol`

	portRows, err := r.db.QueryContext(ctx, portsQuery, hostID)
	if err != nil {
		return sanitizeDBError("query host ports", err)
	}
	defer func() {
		if closeErr := portRows.Close(); closeErr != nil {
			slog.Warn("failed to close rows", "error", closeErr)
		}
	}()

	for portRows.Next() {
		var pi PortInfo
		var seen sql.NullTime
		if err := portRows.Scan(&pi.Port, &pi.Protocol, &pi.State, &pi.Service, &seen); err != nil {
			return fmt.Errorf("failed to scan port row: %w", err)
		}
		pi.LastSeen = seen.Time
		host.ObservedPorts++
		if pi.State == PortStateOpen {
			host.OpenPorts++
		}
		host.Ports = append(host.Ports, pi)
	}
	if err := portRows.Err(); err != nil {
		return fmt.Errorf("failed to iterate port rows: %w", err)
	}

	return nil
}

// fetchHostScanCount queries the number of completed scan jobs that produced
// results for the given host and stores the count in host.ScanCount.
// Failures are non-fatal and are logged rather than returned.
func (r *HostRepository) fetchHostScanCount(ctx context.Context, hostID uuid.UUID, host *Host) {
	scanCountQuery := `
    SELECT COUNT(DISTINCT sj.id)
    FROM scan_jobs sj
    JOIN port_scans ps ON ps.job_id = sj.id
    WHERE ps.host_id = $1
      AND sj.status = 'completed'
`
	if err := r.db.QueryRowContext(ctx, scanCountQuery, hostID).Scan(&host.ScanCount); err != nil {
		// non-fatal — log and continue
		slog.Warn("failed to query scan count for host", "host_id", hostID, "error", err)
	}
}

// openPortKeysSQL selects Host.OpenPortKeys of the hosts row h, in the evidenceWindow
// that the two placeholders have.
func openPortKeysSQL(since, until string) string {
	return `(SELECT array_agg(cp.port::text || '/' || cp.transport ORDER BY cp.port, cp.transport)
				FROM current_ports cp WHERE cp.host_id = h.id AND cp.state = 'open'
				AND cp.observed_at > ` + since + ` AND cp.observed_at <= ` + until + `)`
}

// getHostQuery selects one host row; columns match hostScanVars in GetHost. $2 and $3
// are the evidenceWindow.
var getHostQuery = `
		SELECT
			h.id,
			h.ip_address,
			h.hostname,
			h.mac_address,
			h.vendor,
			h.os_family,
			h.os_name,
			h.os_version,
			h.os_confidence,
			h.os_detected_at,
			h.os_method,
			h.os_details,
			h.discovery_method,
			h.response_time_ms,
			h.response_time_min_ms,
			h.response_time_max_ms,
			h.response_time_avg_ms,
			h.ignore_scanning, h.exclude_scheduled_scans, h.ip_vacated, h.is_vip, h.vip_reason,
			h.first_seen,
			h.last_seen,
			h.status,
			h.status_changed_at,
			h.previous_status,
			h.timeout_count,
			h.tags,
			h.knowledge_score,
			h.last_port_scan_at, h.last_port_scan_ports,
			h.mdns_name, h.mdns_model, h.mdns_osxvers,
			h.custom_name,
			h.hostname_source,
			h.notes,
			h.device_type,
			h.device_type_source,
			h.device_type_confidence,
			h.hardware_override,
			` + sharedMACSQL + ` AS shared_mac,
			` + openPortKeysSQL("$2", "$3") + ` AS open_port_keys,
			h.device_type_evidence,
			` + vipHintSQL + ` AS vip_hint,
			h.os_source,
			h.mac_source,
			timing.duration_ms AS scan_duration_ms, timing.port_count, COALESCE(timing.slow, false),
			h.vip_origin, h.kubernetes_role
		FROM hosts h
		LEFT JOIN latest_host_scan_timing timing ON timing.host_id = h.id
		WHERE h.id = $1
	`

// GetHost retrieves a host by ID.
// hostScanVars holds the nullable scan variables for a single hosts row.
// Grouping them in a struct keeps GetHost under the funlen limit and allows
// the field-assignment logic to live in the applyHostScanVars helper.
type hostScanVars struct {
	ipAddress                             string
	hostname, macAddressStr, vendor       *string
	osFamily, osName, osVersion, osMethod *string
	osConfidence                          *int
	responseTimeMS                        *int
	responseTimeMinMS, responseTimeMaxMS  *int
	responseTimeAvgMS                     *int
	osDetectedAt, statusChangedAt         *time.Time
	osDetails                             JSONB
	discoveryMethod                       *string
	ignoreScanning                        *bool
	previousStatus                        *string
	timeoutCount                          int
	customName                            *string
	hostnameSource                        *string
	notes                                 *string
	deviceType, deviceTypeSource          *string
	deviceTypeConfidence                  *int
	deviceTypeEvidence                    JSONB
	osSource                              *string
	macSource                             *string
}

// applyHostScanVars copies the scanned nullable fields from vars into host,
// calling the appropriate helper for each type.
func applyHostScanVars(host *Host, vars hostScanVars) {
	assignStringPtr(&host.Hostname, vars.hostname)
	assignMACAddress(&host.MACAddress, vars.macAddressStr)
	assignStringPtr(&host.Vendor, vars.vendor)
	assignStringPtr(&host.OSFamily, vars.osFamily)
	assignStringPtr(&host.OSName, vars.osName)
	assignStringPtr(&host.OSVersion, vars.osVersion)
	assignIntPtr(&host.OSConfidence, vars.osConfidence)
	host.OSDetectedAt = vars.osDetectedAt
	assignStringPtr(&host.OSMethod, vars.osMethod)
	host.OSDetails = vars.osDetails
	assignStringPtr(&host.DiscoveryMethod, vars.discoveryMethod)
	assignIntPtr(&host.ResponseTimeMS, vars.responseTimeMS)
	assignIntPtr(&host.ResponseTimeMinMS, vars.responseTimeMinMS)
	assignIntPtr(&host.ResponseTimeMaxMS, vars.responseTimeMaxMS)
	assignIntPtr(&host.ResponseTimeAvgMS, vars.responseTimeAvgMS)
	assignBoolFromPtr(&host.IgnoreScanning, vars.ignoreScanning)
	host.StatusChangedAt = vars.statusChangedAt
	assignStringPtr(&host.PreviousStatus, vars.previousStatus)
	host.TimeoutCount = vars.timeoutCount
	assignStringPtr(&host.CustomName, vars.customName)
	assignStringPtr(&host.HostnameSource, vars.hostnameSource)
	assignStringPtr(&host.Notes, vars.notes)
	assignStringPtr(&host.DeviceType, vars.deviceType)
	assignStringPtr(&host.DeviceTypeSource, vars.deviceTypeSource)
	assignIntPtr(&host.DeviceTypeConfidence, vars.deviceTypeConfidence)
	host.DeviceTypeEvidence = vars.deviceTypeEvidence
	assignStringPtr(&host.OSSource, vars.osSource)
	assignStringPtr(&host.MACSource, vars.macSource)
}

func (r *HostRepository) GetHost(ctx context.Context, id uuid.UUID) (*Host, error) {
	query := getHostQuery

	host := &Host{}
	var vars hostScanVars

	window := r.db.evidenceWindow(InventoryTime(ctx))
	err := r.db.QueryRowContext(ctx, query, id, window.since, window.until).Scan(
		&host.ID,
		&vars.ipAddress,
		&vars.hostname,
		&vars.macAddressStr,
		&vars.vendor,
		&vars.osFamily,
		&vars.osName,
		&vars.osVersion,
		&vars.osConfidence,
		&vars.osDetectedAt,
		&vars.osMethod,
		&vars.osDetails,
		&vars.discoveryMethod,
		&vars.responseTimeMS,
		&vars.responseTimeMinMS,
		&vars.responseTimeMaxMS,
		&vars.responseTimeAvgMS,
		&vars.ignoreScanning, &host.ExcludeScheduledScans, &host.IPVacated, &host.IsVIP, &host.VIPReason,
		&host.FirstSeen,
		&host.LastSeen,
		&host.Status,
		&vars.statusChangedAt,
		&vars.previousStatus,
		&vars.timeoutCount,
		&host.Tags,
		&host.KnowledgeScore,
		&host.LastPortScanAt, &host.LastPortScanPorts,
		&host.MDNSName, &host.MDNSModel, &host.MDNSOSXVersion,
		&vars.customName,
		&vars.hostnameSource,
		&vars.notes,
		&vars.deviceType,
		&vars.deviceTypeSource,
		&vars.deviceTypeConfidence,
		&host.HardwareOverride,
		&host.SharedMAC,
		pq.Array(&host.OpenPortKeys),
		&vars.deviceTypeEvidence,
		&host.VIPHint,
		&vars.osSource,
		&vars.macSource,
		&host.ScanDurationMs, &host.ScanPortCount, &host.SlowScan,
		&host.VIPOrigin, &host.KubernetesRole,
	)
	if err != nil {
		if stderrors.Is(err, sql.ErrNoRows) {
			return nil, errors.ErrNotFoundWithID("host", id.String())
		}
		return nil, sanitizeDBError("get host", err)
	}

	// Convert IP address and apply nullable fields via helper.
	host.IPAddress = IPAddr{IP: net.ParseIP(vars.ipAddress)}
	applyHostScanVars(host, vars)
	if !host.IsVIP && !host.IPVacated && host.MACAddress != nil {
		if protocol := macidentity.VirtualRouterProtocol(host.MACAddress.HardwareAddr); protocol != "" {
			host.VIPHint = "Virtual MAC prefix (" + protocol + ")"
		}
	}

	if err := r.fetchHostPorts(ctx, id, host); err != nil {
		return nil, err
	}

	r.fetchHostScanCount(ctx, id, host)

	groups, err := r.GetHostGroups(ctx, id)
	if err == nil {
		host.Groups = groups
	}

	if err := r.db.projectPage(ctx, []*Host{host}, window, nil); err != nil {
		return nil, err
	}
	return host, nil
}

// UpdateHost updates an existing host.
func (r *HostRepository) UpdateHost(ctx context.Context, id uuid.UUID, input UpdateHostInput) (*Host, error) {
	pin, err := input.OS.pin()
	if err != nil {
		return nil, err
	}
	tx, err := r.db.BeginTx(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer rollbackTx(tx)

	// Serialize VIP transitions with discovery and other edits.
	var wasVIP bool
	err = tx.QueryRowContext(ctx, "SELECT is_vip FROM hosts WHERE id = $1 FOR UPDATE", id).Scan(&wasVIP)
	if stderrors.Is(err, sql.ErrNoRows) {
		return nil, errors.ErrNotFoundWithID("host", id.String())
	}
	if err != nil {
		return nil, sanitizeDBError("lock host for update", err)
	}
	if err := checkHostUpdate(ctx, tx.Tx, id, input); err != nil {
		return nil, err
	}

	if err := updateHostFields(ctx, tx.Tx, id, input); err != nil {
		return nil, err
	}
	if pin != nil {
		if err := input.OS.apply(ctx, tx, []uuid.UUID{id}); err != nil {
			return nil, err
		}
		if _, err := recordOSPin(ctx, tx, id, *pin); err != nil {
			return nil, err
		}
	}

	if err := updateVIPConflicts(ctx, tx.Tx, id, input.IsVIP, wasVIP); err != nil {
		return nil, err
	}

	// Commit transaction.
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("failed to commit transaction: %w", err)
	}

	if pin != nil || input.HardwareOverride != nil || input.IsVIP != nil {
		r.reclassifyAfterEdit(ctx, id)
	}
	return r.hostAfterEdit(ctx, id)
}

func updateVIPConflicts(ctx context.Context, tx *sql.Tx, id uuid.UUID, vip *bool, wasVIP bool) error {
	switch {
	case vip != nil && *vip:
		if _, err := tx.ExecContext(ctx, `DELETE FROM host_mac_conflicts WHERE host_id = $1`, id); err != nil {
			return sanitizeDBError("clear VIP MAC conflicts", err)
		}
	case vip != nil && wasVIP:
		// Only the current MAC can identify the host once the address stops floating.
		const pruneMACs = `DELETE FROM host_known_macs m USING hosts h
			WHERE m.host_id = h.id AND h.id = $1 AND m.mac_address IS DISTINCT FROM h.mac_address`
		if _, err := tx.ExecContext(ctx, pruneMACs, id); err != nil {
			return sanitizeDBError("clear former VIP MACs", err)
		}
	}

	return nil
}

func updateHostFields(ctx context.Context, tx *sql.Tx, id uuid.UUID, input UpdateHostInput) error {
	// Build dynamic SET clause from non-nil pointer fields.
	setParts, args := buildHostUpdateSet(input)
	argIndex := len(args) + 1

	// If no fields to update, return error.
	if len(setParts) == 0 {
		if input.OS != nil {
			return nil
		}
		return fmt.Errorf("no valid fields to update")
	}

	// last_seen is left alone: an edit by a user is not an observation of the
	// host, and bumping it would make a long-gone host look freshly seen.

	// Build and execute update query safely.
	var queryBuilder strings.Builder
	queryBuilder.WriteString("UPDATE hosts SET ")
	queryBuilder.WriteString(strings.Join(setParts, ", "))
	queryBuilder.WriteString(" WHERE id = $")
	queryBuilder.WriteString(strconv.Itoa(argIndex))
	updateQuery := queryBuilder.String()

	args = append(args, id)

	_, err := tx.ExecContext(ctx, updateQuery, args...)
	if err != nil {
		return sanitizeDBError("update host", err)
	}

	return nil
}

// checkHostUpdate checks input against what is stored for the host, whose row
// the caller has locked.
func checkHostUpdate(ctx context.Context, tx *sql.Tx, id uuid.UUID, input UpdateHostInput) error {
	if input.ExpectedNotes != nil {
		if err := checkExpectedNotes(ctx, tx, id, *input.ExpectedNotes); err != nil {
			return err
		}
	}
	if input.Tags != nil {
		return lockAndCheckHostTags(ctx, tx, []uuid.UUID{id}, NormalizeHostTags(*input.Tags), false)
	}
	return nil
}

// checkExpectedNotes returns a conflict unless the host's notes are expected.
// The caller holds the row lock, so they stay that way until it commits.
func checkExpectedNotes(ctx context.Context, tx *sql.Tx, id uuid.UUID, expected string) error {
	var stored string
	err := tx.QueryRowContext(ctx, "SELECT COALESCE(notes, '') FROM hosts WHERE id = $1", id).Scan(&stored)
	if err != nil {
		return sanitizeDBError("read host notes", err)
	}
	if stored != expected {
		return errors.ErrConflictWithReason("host", "its notes have changed since they were read")
	}
	return nil
}

// appendedNotesSQL is a host's notes with $2 added on a new line.
const appendedNotesSQL = `COALESCE(notes, '') ||
	CASE WHEN COALESCE(notes, '') = '' OR right(notes, 1) = E'\n' THEN '' ELSE E'\n' END || $2::text`

// appendHostNotesSQL appends to host $1's notes, unless they would be longer
// than $3 characters. One statement, so that an append that waited for another
// writer adds to what that one stored.
const appendHostNotesSQL = `UPDATE hosts SET notes = ` + appendedNotesSQL + `
	WHERE id = $1 AND char_length(` + appendedNotesSQL + `) <= $3`

// AppendNotes adds text on a new line after a host's notes. Notes that would
// be longer than MaxHostNotesLength are a validation error and stay as they are.
func (r *HostRepository) AppendNotes(ctx context.Context, id uuid.UUID, text string) (*Host, error) {
	res, err := r.db.ExecContext(ctx, appendHostNotesSQL, id, text, MaxHostNotesLength)
	if err != nil {
		return nil, sanitizeDBError("append host notes", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("append host notes: rows affected: %w", err)
	}
	host, err := r.hostAfterEdit(ctx, id)
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, errors.NewScanError(errors.CodeValidation, fmt.Sprintf(
			"the notes would be too long (max %d characters); nothing was added", MaxHostNotesLength))
	}
	return host, nil
}

// buildHostUpdateSet returns the SET clause fragments and positional args for
// the non-nil fields of input. Placeholders are numbered from $1.
func buildHostUpdateSet(input UpdateHostInput) (setParts []string, args []interface{}) {
	addArg := func(col string, val interface{}) {
		args = append(args, val)
		setParts = append(setParts, fmt.Sprintf("%s = $%d", col, len(args)))
	}
	addStr := func(col string, val *string) {
		if val != nil {
			addArg(col, *val)
		}
	}

	// An empty string clears a nullable text column; store NULL like a host
	// that never had a value.
	addClearableStr := func(col string, val *string) {
		if val != nil && *val == "" {
			setParts = append(setParts, col+" = NULL")
		} else {
			addStr(col, val)
		}
	}

	addClearableStr(filterFieldHostname, input.Hostname)
	// A hostname a user saves stays when DNS enrichment and scans find another.
	if input.Hostname != nil {
		source := HostnameSourceManual
		if *input.Hostname == "" {
			source = ""
		}
		addClearableStr("hostname_source", &source)
	}
	addClearableStr("notes", input.Notes)
	addClearableStr("hardware_override", input.HardwareOverride)
	addClearableStr("vip_reason", input.VIPReason)
	if input.IsVIP != nil {
		addArg("is_vip", *input.IsVIP)
		addArg("vip_origin", input.vipOrigin())
		if !*input.IsVIP {
			setParts = append(setParts, "kubernetes_role = ''", "kubernetes_group = ''", "kubernetes_seen_at = NULL",
				"kubernetes_platform = ''")
			if input.VIPReason == nil {
				setParts = append(setParts, "vip_reason = NULL")
			}
		}
	}
	addStr(filterFieldVendor, input.Vendor)
	addStr(filterFieldStatus, input.Status)

	if input.IgnoreScanning != nil {
		addArg(sortColIgnoreScanning, *input.IgnoreScanning)
	}
	if input.ExcludeScheduledScans != nil {
		addArg("exclude_scheduled_scans", *input.ExcludeScheduledScans)
	}
	if input.Tags != nil {
		addArg("tags", pq.Array(NormalizeHostTags(*input.Tags)))
	}
	return setParts, args
}

// UpdateCustomName sets or clears the user-defined display-name override
// for a host. Pass nil to clear. Returns ErrNotFound when the host does
// not exist. Unlike UpdateHost this is a single-column, single-purpose
// update: it never touches last_seen (this is a user edit, not an
// observation) and bypasses the dynamic SET-clause builder entirely.
func (r *HostRepository) UpdateCustomName(ctx context.Context, id uuid.UUID, name *string) (*Host, error) {
	var sv sql.NullString
	if name != nil {
		sv = sql.NullString{String: *name, Valid: true}
	}

	result, err := r.db.ExecContext(ctx,
		`UPDATE hosts SET custom_name = $1 WHERE id = $2`,
		sv, id)
	if err != nil {
		return nil, sanitizeDBError("update host custom_name", err)
	}

	rows, rErr := result.RowsAffected()
	if rErr != nil {
		return nil, fmt.Errorf("custom_name update: rows affected: %w", rErr)
	}
	if rows == 0 {
		return nil, errors.ErrNotFoundWithID("host", id.String())
	}

	return r.hostAfterEdit(ctx, id)
}

// DeleteHost deletes a host by ID.
func (r *HostRepository) DeleteHost(ctx context.Context, id uuid.UUID) error {
	// Start a transaction.
	tx, err := r.db.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer rollbackTx(tx)

	// Check if the host exists.
	var exists bool
	err = tx.QueryRowContext(ctx,
		"SELECT EXISTS(SELECT 1 FROM hosts WHERE id = $1)", id).Scan(&exists)
	if err != nil {
		return sanitizeDBError("check host existence", err)
	}
	if !exists {
		return errors.ErrNotFoundWithID("host", id.String())
	}

	// Delete the host (CASCADE will handle related port_scans, services, etc.).
	_, err = tx.ExecContext(ctx, "DELETE FROM hosts WHERE id = $1", id)
	if err != nil {
		return sanitizeDBError("delete host", err)
	}

	// Commit transaction.
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}

	return nil
}

// BulkDeleteHosts deletes multiple hosts by ID in a single transaction.
// It returns the count of hosts actually deleted (IDs that did not exist are silently skipped).
// Returns an error only for genuine database failures.
func (r *HostRepository) BulkDeleteHosts(ctx context.Context, ids []uuid.UUID) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}

	// pq.Array lets us pass a Go slice as a Postgres ARRAY parameter.
	result, err := r.db.ExecContext(ctx,
		`DELETE FROM hosts WHERE id IN (SELECT id FROM hosts WHERE id = ANY($1::uuid[]) ORDER BY id FOR UPDATE)`,
		pq.Array(ids),
	)
	if err != nil {
		return 0, sanitizeDBError("bulk delete hosts", err)
	}

	n, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("rows affected: %w", err)
	}

	return n, nil
}

// hostScansFromWhere is the FROM and WHERE shared by GetHostScans and
// getHostScansCount: the scan jobs that included host $1. A job included the
// host when either
//
//   - it stored port results for the host, or
//   - the host's IP is targeted and wasn't excluded, so a scan that found it down is
//     still part of its history. Targets are the job's scan_targets list,
//     which createScanJob and the scheduler's per-host jobs always store. A
//     job made by CreateScan before that (execution_details set, no list)
//     falls back to its network's CIDR. Scheduler jobs from before they
//     stored their details leave execution_details NULL and point
//     network_id at the containing network of whatever they scanned, which
//     may be a different host, so only their port results count.
//
// Targets were validated by the API as an IP, a CIDR or a hostname, and a
// hostname never contains "/" or ":". So a target with either is a CIDR or
// an IPv6 address and is safe to cast and compare as inet, which also
// matches non-canonical IPv6 spellings. Any other target is an IPv4 address,
// compared as text with the host's canonical address, or a hostname, which
// never matches: casting it would fail the whole query, and a scan of a
// hostname shows up only through its port results.
const hostScansFromWhere = `
		FROM scan_jobs sj
		CROSS JOIN (SELECT ip_address FROM hosts WHERE id = $1) h
		LEFT JOIN host_scan_timings t0 ON t0.host_id = $1 AND t0.job_id = sj.id
		LEFT JOIN networks n ON sj.network_id = n.id
		LEFT JOIN scan_profiles sp ON sj.profile_id = sp.id
		WHERE t0.job_id IS NOT NULL OR EXISTS (
			SELECT 1 FROM port_scans ps WHERE ps.job_id = sj.id AND ps.host_id = $1
		)
		OR (
			` + scanTargetsHostSQL + `
		)`

// scanTargetsHostSQL matches the actual targets, including subnet scans and exclusions.
const scanTargetsHostSQL = `NOT COALESCE((sj.execution_details->'run_options'->'excluded_ips')
                @> jsonb_build_array(host(h.ip_address)), false)
			AND (
				EXISTS (
					SELECT 1
					FROM jsonb_array_elements_text(
						CASE WHEN jsonb_typeof(sj.execution_details->'scan_targets') = 'array'
							THEN sj.execution_details->'scan_targets'
							ELSE '[]'::jsonb
						END
					) AS t(target)
					WHERE CASE WHEN t.target ~ '[/:]'
						THEN t.target::inet >>= h.ip_address
						ELSE t.target = host(h.ip_address)
					END
				)
				OR (
					sj.execution_details IS NOT NULL
					AND sj.execution_details->'scan_targets' IS NULL
					AND n.cidr >>= h.ip_address
				)
			)`

const hostScansCountSQL = `SELECT COUNT(*)` + hostScansFromWhere

// getHostScansCount gets total count of scans that included a specific host.
func (r *HostRepository) getHostScansCount(ctx context.Context, hostID uuid.UUID) (int64, error) {
	var total int64
	err := r.db.QueryRowContext(ctx, hostScansCountSQL, hostID).Scan(&total)
	if err != nil {
		return 0, sanitizeDBError("get host scans count", err)
	}
	return total, nil
}

// GetHostScans retrieves the scans that included a specific host, newest
// first, with pagination. See hostScansFromWhere for what "included" means.
func (r *HostRepository) GetHostScans(
	ctx context.Context, hostID uuid.UUID, offset, limit int,
) ([]*Scan, int64, error) {
	// Get total count.
	total, err := r.getHostScansCount(ctx, hostID)
	if err != nil {
		return nil, 0, err
	}

	// Get the actual scans with pagination.
	// Append the selected host’s measurement to the shared list columns.
	query := `
		SELECT
			sj.id,
			COALESCE(sj.execution_details->>'name', n.name, '')           AS name,
			COALESCE(sj.execution_details->>'description', n.description) AS description,
			n.cidr::text                                                   AS network_cidr,
			COALESCE(sj.execution_details->>'scan_type', sp.scan_type, n.scan_type, '') AS scan_type,
			COALESCE(sj.execution_details->>'ports', n.scan_ports, '')    AS ports,
			sj.profile_id,
			sj.status,
			sj.created_at,
			sj.started_at,
			sj.completed_at,
			sj.error_message,
			sj.execution_details::text                                     AS execution_details,` +
		scanOriginResultColumns + `,
			t0.duration_ms, t0.port_count` +
		hostScansFromWhere + `
		ORDER BY sj.created_at DESC, sj.id
		OFFSET $2 LIMIT $3
	`

	rows, err := r.db.QueryContext(ctx, query, hostID, offset, limit)
	if err != nil {
		return nil, 0, sanitizeDBError("get host scans", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			slog.Warn("error closing rows", "error", err)
		}
	}()

	scans := make([]*Scan, 0)
	for rows.Next() {
		var duration, ports *int
		scan, err := processScanRow(rows, &duration, &ports)
		if err != nil {
			return nil, 0, err
		}
		scan.HostDurationMs, scan.HostPortCount = duration, ports
		scans = append(scans, scan)
	}

	if err = rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("failed to iterate host scan rows: %w", err)
	}

	return scans, total, nil
}

// assignStringPtr assigns a nullable string pointer to a target string pointer.
func assignStringPtr(target **string, source *string) {
	if source != nil && *source != "" {
		*target = source
	}
}

// assignMACAddress assigns a nullable MAC address string to a target MACAddr.
func assignMACAddress(target **MACAddr, source *string) {
	if source != nil && *source != "" {
		if mac, err := net.ParseMAC(*source); err == nil {
			macAddr := MACAddr{HardwareAddr: mac}
			*target = &macAddr
		}
	}
}

// assignIntPtr assigns a nullable int pointer to a target int pointer.
func assignIntPtr(target **int, source *int) {
	if source != nil {
		*target = source
	}
}

// assignBoolFromPtr assigns a nullable bool pointer to a target bool.
func assignBoolFromPtr(target, source *bool) {
	if source != nil {
		*target = *source
	}
}

// osGroupName accepts firmware aliases as well as older family spellings.
func osGroupName(value string) string {
	if name := identity.FirmwareName(identity.Target{Label: value}); name != "" {
		return name
	}
	return osfamily.Canonical(value)
}

func osFamilyCondition(value string) filterCondition {
	if strings.EqualFold(strings.TrimSpace(value), OSFamilyUnknown) {
		return filterCondition{filterColOSFamilyOrUnknown, OSFamilyUnknown}
	}
	return filterCondition{filterColOSFamily, osGroupName(value)}
}

func hostEqualityConditions(filters *HostFilters) []filterCondition {
	var conditions []filterCondition

	if filters.Status != "" {
		conditions = append(conditions, filterCondition{filterColStatus, filters.Status})
	}
	if filters.OSFamily != "" {
		conditions = append(conditions, osFamilyCondition(filters.OSFamily))
	}
	if filters.DeviceType != "" {
		conditions = append(conditions, filterCondition{filterColDeviceType, filters.DeviceType})
	}
	if filters.ScheduledScan {
		conditions = append(conditions, filterCondition{"h.exclude_scheduled_scans", false})
	}
	if filters.ExcludeSlow {
		const slow = "EXISTS (SELECT FROM latest_host_scan_timing t WHERE t.host_id = h.id AND t.slow)"
		conditions = append(conditions, filterCondition{slow, false})
	}
	if filters.ExcludeVacated {
		conditions = append(conditions, filterCondition{"h.ip_vacated", false})
	}
	if filters.PendingMAC != nil {
		conditions = append(conditions, filterCondition{
			"EXISTS (SELECT FROM host_mac_conflicts c WHERE c.host_id = h.id)", *filters.PendingMAC,
		})
	}
	if filters.IgnoreScanning != nil {
		// The column is nullable. Host responses report NULL as false.
		conditions = append(conditions, filterCondition{"COALESCE(h.ignore_scanning, false)", *filters.IgnoreScanning})
	}
	return conditions
}

// buildHostFilters creates WHERE clause and args for host filtering.
func buildHostFilters(filters *HostFilters) (whereClause string, args []interface{}) {
	return filterScope(false).build(filters)
}

func (devices filterScope) build(filters *HostFilters) (whereClause string, args []any) {
	for _, condition := range hostEqualityConditions(filters) {
		part, value := devices.equality(condition, len(args)+1)
		args = append(args, value)
		whereClause = appendWhere(whereClause, part)
	}
	expr := filters.Expr

	if filters.Network != "" {
		args = append(args, filters.Network)
		whereClause = appendWhere(whereClause, devices.member(fmt.Sprintf("h.ip_address <<= $%d", len(args))))
		if !devices {
			network := fmt.Sprintf("SELECT id FROM hosts WHERE ip_address <<= $%d", len(args))
			expr = expr.edited(func(c *FilterExpr) { c.among = network })
		}
	}
	if len(filters.ExcludeIDs) > 0 {
		args = append(args, pq.Array(filters.ExcludeIDs))
		exclude := fmt.Sprintf("h.id <> ALL($%d::uuid[])", len(args))
		if devices {
			exclude = "NOT (" + devices.member(fmt.Sprintf("h.id = ANY($%d::uuid[])", len(args))) + ")"
		}
		whereClause = appendWhere(whereClause, exclude)
	}

	// Search is an ILIKE across the address and every name the host can be
	// shown under (see hostSearchCondition). It cannot be represented as a
	// simple equality filterCondition, so we append it manually after the
	// standard conditions have been built.
	if filters.Search != "" {
		args = append(args, containsPattern(filters.Search))
		whereClause = appendWhere(whereClause, devices.member(hostSearchCondition(len(args))))
	}

	if filters.Vendor != "" {
		paramIdx := len(args) + 1
		pattern := containsPattern(filters.Vendor)
		whereClause = appendWhere(whereClause, devices.member(fmt.Sprintf("h.vendor ILIKE $%d", paramIdx)))
		args = append(args, pattern)
	}

	whereClause, args = appendDeviceTypeFilters(filters, whereClause, args)

	// Apply structured filter expression if present.
	if expr != nil {
		startIdx := len(args) + 1
		exprSQL, exprArgs, err := devices.translate(expr, startIdx)
		if err == nil && exprSQL != "" {
			if whereClause == "" {
				whereClause = "WHERE (" + exprSQL + ")"
			} else {
				whereClause += " AND (" + exprSQL + ")"
			}
			args = append(args, exprArgs...)
		}
	}

	return whereClause, args
}

// unicodeSpace is every character strings.TrimSpace removes. BTRIM alone
// removes only the plain space.
const unicodeSpace = "\t\n\v\f\r \u0085\u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007" +
	"\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000"

// hostSearchCondition matches a host whose address contains the pattern in
// placeholder $n, or that has a name matching hostNameSearchCondition. The
// address is compared without its netmask, so "32" does not match every host.
func hostSearchCondition(n int) string {
	return fmt.Sprintf("(host(h.ip_address) ILIKE $%d OR %s)", n, hostNameSearchCondition(n))
}

// hostNameSearchCondition matches a host by any name it can be shown under:
// custom name, stored hostname, mDNS name, SNMP name, PTR names, DNS zone names
// for the address the host holds now, and the certificate names DNS resolves to
// the host. These are OR terms, for the caller to put in parentheses.
//
// Bulk changes select hosts by it, so it compares names as
// services.ResolveDisplayName shows them: trimmed, an mDNS name without
// .local, and no mDNS or SNMP name that is never shown. PTR and certificate
// names match even when the display passes over them as generated.
//
// The first test of the mDNS and of the certificate term only saves time: it
// passes every match, and spares most rows the exact test after it.
func hostNameSearchCondition(n int) string {
	return fmt.Sprintf(`h.hostname ILIKE $%[1]d
		OR BTRIM(h.custom_name, '%[2]s') ILIKE $%[1]d
		OR (h.mdns_name ILIKE $%[1]d AND BTRIM(h.mdns_name, '%[2]s') ILIKE '%%.local'
			AND REGEXP_REPLACE(BTRIM(h.mdns_name, '%[2]s'), '^([^.]+)[.]local$', '\1', 'i') ILIKE $%[1]d)
		OR EXISTS (SELECT 1 FROM host_snmp_data s
			WHERE s.host_id = h.id AND BTRIM(s.sys_name, '%[2]s') ILIKE $%[1]d
			  AND BTRIM(s.sys_name, '%[2]s') COLLATE "C" ~ '^[ -~]{1,253}$')
		OR EXISTS (SELECT 1 FROM host_dns_records p
			WHERE p.host_id = h.id AND p.record_type = 'PTR' AND BTRIM(p.value, '%[2]s') ILIKE $%[1]d)
		OR EXISTS (SELECT 1 FROM certificates c
			WHERE c.host_id = h.id AND ARRAY_TO_STRING(c.dns_names, ' ') ILIKE $%[1]d
			  AND EXISTS (SELECT 1 FROM unnest(c.dns_names) AS cn(name) WHERE cn.name ILIKE $%[1]d))
		OR EXISTS (SELECT 1 FROM dns_zone_records r JOIN dns_zones z ON z.id = r.zone_id
			WHERE r.fqdn ILIKE $%[1]d AND `+dnsZoneRecordOwner+`)`, n, unicodeSpace)
}

// getHostCount counts matching host rows. The filters that read other tables
// do so in subqueries, so every matching host contributes exactly one row.
func (r *HostRepository) getHostCount(
	ctx context.Context, whereClause string, args []any, devices deviceSQL,
) (int64, error) {
	// The default page binds only nonrepresentatives. All devices match,
	// so we can count the additional addresses directly from membership.
	var total, additional int64
	columns := []any{&total}
	extra := ""
	all := devices != "" && whereClause == devices.representatives()
	if devices != "" && !all {
		columns = append(columns, &additional)
		extra = ", COALESCE(SUM(" + devices.field("h.id", "Size", "int", "1") + "-1),0)"
	}
	// Both aggregates use the same allowlisted conditions and bound values.
	// nosemgrep: go.lang.security.audit.database.string-formatted-query.string-formatted-query
	countQuery := "SELECT COUNT(*)" + extra + " FROM hosts h " + whereClause
	err := r.db.QueryRowContext(ctx, countQuery, args...).Scan(columns...)
	if err != nil {
		return 0, sanitizeDBError("get host count", err)
	}
	if v := r.db.inventory(ctx); v != nil {
		if all {
			for id, members := range v.groups {
				if id != members[0] {
					additional++
				}
			}
		}
		v.extraAddresses = additional
	}
	return total, nil
}

// scanSingleHostRow reads one row from the list-hosts query into a Host.
// Extracted from scanHostRows so the loop stays under the funlen limit.
func scanSingleHostRow(rows *sql.Rows) (*Host, error) {
	host := &Host{}
	var ipAddress string
	var vars hostScanVars
	var openPorts sql.NullInt64
	var totalPortsScanned int64
	var scanCount sql.NullInt64

	err := rows.Scan(
		&host.ID,
		&ipAddress,
		&vars.hostname,
		&vars.macAddressStr,
		&vars.vendor,
		&vars.osFamily,
		&vars.osName,
		&vars.osVersion,
		&vars.osConfidence,
		&vars.osDetectedAt,
		&vars.osMethod,
		&vars.osDetails,
		&vars.discoveryMethod,
		&vars.responseTimeMS,
		&vars.responseTimeMinMS,
		&vars.responseTimeMaxMS,
		&vars.responseTimeAvgMS,
		&vars.ignoreScanning, &host.ExcludeScheduledScans, &host.IPVacated, &host.IsVIP, &host.VIPReason,
		&host.FirstSeen,
		&host.LastSeen,
		&host.Status,
		&vars.statusChangedAt,
		&vars.previousStatus,
		&vars.timeoutCount,
		&host.Tags,
		&host.KnowledgeScore,
		&host.LastPortScanAt, &host.LastPortScanPorts,
		&openPorts,
		&totalPortsScanned,
		&scanCount,
		&host.MDNSName, &host.MDNSModel, &host.MDNSOSXVersion,
		&vars.customName,
		&vars.hostnameSource,
		&vars.notes,
		&vars.deviceType,
		&vars.deviceTypeSource,
		&vars.deviceTypeConfidence,
		&host.HardwareOverride,
		&host.SharedMAC,
		pq.Array(&host.OpenPortKeys),
		&vars.osSource,
		&host.ScanDurationMs, &host.ScanPortCount, &host.SlowScan,
		&host.VIPOrigin, &host.KubernetesRole,
		&host.PendingMACConflicts,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to scan host row: %w", err)
	}

	host.IPAddress = IPAddr{IP: net.ParseIP(ipAddress)}
	applyHostScanVars(host, vars)

	// Aggregated port counts are list-specific; when NULL (host has never
	// been scanned) leave the zero value so the frontend renders "—".
	if openPorts.Valid {
		host.OpenPorts = int(openPorts.Int64)
		host.ObservedPorts = int(totalPortsScanned)
	}
	if scanCount.Valid {
		host.ScanCount = int(scanCount.Int64)
	}
	return host, nil
}

// scanHostRows processes query result rows into Host structs.
func (r *HostRepository) scanHostRows(rows *sql.Rows) ([]*Host, error) {
	var hosts []*Host
	for rows.Next() {
		host, err := scanSingleHostRow(rows)
		if err != nil {
			return nil, err
		}
		hosts = append(hosts, host)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to iterate host rows: %w", err)
	}

	return hosts, nil
}

// GetAllTags returns a deduplicated, sorted list of all tags in use across all hosts.
func (r *HostRepository) GetAllTags(ctx context.Context) ([]string, error) {
	const query = `
		SELECT DISTINCT unnest(tags) AS tag FROM hosts WHERE tags != '{}'
        UNION SELECT 'slow-scan' WHERE EXISTS (SELECT FROM latest_host_scan_timing WHERE slow)
		ORDER BY tag
	`
	rows, err := r.db.QueryContext(ctx, query)
	if err != nil {
		return nil, sanitizeDBError("get all tags", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			slog.Warn("failed to close rows", "error", closeErr)
		}
	}()

	var tags []string
	for rows.Next() {
		var tag string
		if err := rows.Scan(&tag); err != nil {
			return nil, fmt.Errorf("scan tag: %w", err)
		}
		tags = append(tags, tag)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate tags: %w", err)
	}
	return tags, nil
}

// UpdateHostTags replaces the tags on a host with the provided list.
func (r *HostRepository) UpdateHostTags(ctx context.Context, id uuid.UUID, tags []string) error {
	n, err := r.writeHostTags(ctx, "update host tags", []uuid.UUID{id}, tags, false)
	if err != nil {
		return err
	}
	if n == 0 {
		return errors.ErrNotFoundWithID("host", id.String())
	}
	return nil
}

// AddHostTags appends tags to a host's tag list, deduplicating the result.
func (r *HostRepository) AddHostTags(ctx context.Context, id uuid.UUID, tags []string) error {
	n, err := r.writeHostTags(ctx, "add host tags", []uuid.UUID{id}, tags, true)
	if err != nil {
		return err
	}
	if n == 0 {
		return errors.ErrNotFoundWithID("host", id.String())
	}
	return nil
}

// RemoveHostTags removes the given tags from a host's tag list.
func (r *HostRepository) RemoveHostTags(ctx context.Context, id uuid.UUID, tags []string) error {
	const query = `
		UPDATE hosts
		SET tags = array(SELECT unnest(tags) EXCEPT ALL SELECT unnest($1::text[]))
		WHERE id = $2
	`
	result, err := r.db.ExecContext(ctx, query, pq.Array(NormalizeHostTags(tags)), id)
	if err != nil {
		return sanitizeDBError("remove host tags", err)
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		return errors.ErrNotFoundWithID("host", id.String())
	}
	return nil
}

// BulkUpdateTags applies a tag operation to all the hosts or, on an error, to
// none. action must be "add", "remove", or "set".
func (r *HostRepository) BulkUpdateTags(
	ctx context.Context, ids []uuid.UUID, tags []string, action string,
) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	const operation = "bulk update tags"
	switch action {
	case "set":
		return r.writeHostTags(ctx, operation, ids, tags, false)
	case "add":
		return r.writeHostTags(ctx, operation, ids, tags, true)
	case "remove":
		const query = `UPDATE hosts
			SET tags = array(SELECT unnest(tags) EXCEPT ALL SELECT unnest($1::text[]))
			WHERE id IN (
				SELECT id FROM hosts WHERE id = ANY($2::uuid[]) ORDER BY id FOR NO KEY UPDATE
			)`
		result, err := r.db.ExecContext(ctx, query, pq.Array(NormalizeHostTags(tags)), pq.Array(ids))
		if err != nil {
			return 0, sanitizeDBError(operation, err)
		}
		return rowsAffected(result, operation)
	default:
		return 0, fmt.Errorf("unknown bulk tag action %q: must be add, remove, or set", action)
	}
}

// GetHostGroups returns the group summaries for all groups the host belongs to.
func (r *HostRepository) GetHostGroups(ctx context.Context, hostID uuid.UUID) ([]HostGroupSummary, error) {
	const query = `
		SELECT hg.id, hg.name, COALESCE(hg.color, '') AS color
		FROM host_groups hg
		JOIN host_group_members hgm ON hg.id = hgm.group_id
		WHERE hgm.host_id = $1
		ORDER BY hg.name
	`
	rows, err := r.db.QueryContext(ctx, query, hostID)
	if err != nil {
		return nil, sanitizeDBError("get host groups", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			slog.Warn("failed to close rows", "error", closeErr)
		}
	}()

	groups := []HostGroupSummary{}
	for rows.Next() {
		var g HostGroupSummary
		if err := rows.Scan(&g.ID, &g.Name, &g.Color); err != nil {
			return nil, fmt.Errorf("scan host group: %w", err)
		}
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate host groups: %w", err)
	}
	return groups, nil
}

// GetHostNetworks returns every registered network whose CIDR contains the
// host's IP address, ordered by longest prefix first. Backed by the
// host_network_memberships view. Returns an empty slice (never nil) when
// the host belongs to no registered network so JSON encodes as [] not null.
func (r *HostRepository) GetHostNetworks(ctx context.Context, hostID uuid.UUID) ([]*Network, error) {
	const query = `
		SELECT n.id, n.name, n.cidr, n.description, n.discovery_method,
		       n.is_active, n.scan_enabled, n.scan_interval_seconds,
		       n.scan_ports, n.scan_type,
		       n.last_discovery, n.last_scan,
		       n.host_count, n.active_host_count,
		       n.created_at, n.updated_at, n.created_by, n.modified_by
		FROM host_network_memberships m
		JOIN networks n ON n.id = m.network_id
		WHERE m.host_id = $1
		ORDER BY m.mask_len DESC
	`
	rows, err := r.db.QueryContext(ctx, query, hostID)
	if err != nil {
		return nil, sanitizeDBError("get host networks", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			slog.Warn("failed to close rows", "error", closeErr)
		}
	}()

	networks := make([]*Network, 0)
	for rows.Next() {
		n := &Network{}
		if err := rows.Scan(
			&n.ID, &n.Name, &n.CIDR, &n.Description, &n.DiscoveryMethod,
			&n.IsActive, &n.ScanEnabled, &n.ScanIntervalSeconds,
			&n.ScanPorts, &n.ScanType,
			&n.LastDiscovery, &n.LastScan,
			&n.HostCount, &n.ActiveHostCount,
			&n.CreatedAt, &n.UpdatedAt, &n.CreatedBy, &n.ModifiedBy,
		); err != nil {
			return nil, fmt.Errorf("scan network row: %w", err)
		}
		networks = append(networks, n)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate network rows: %w", err)
	}
	return networks, r.db.networkCounts(ctx, networks)
}

// Embedded hosts and shared addresses have four applicable facts, each
// worth a quarter of the score. A suggested family never earns OS points.
func knowledgeWeights(a identity.EstablishedOS) (osPoints, factWeight int) {
	const withOS, withoutOS = 100 / 5, 100 / 4
	if a.Applicability == identity.OSEmbedded || a.Applicability == "" {
		return 0, withoutOS
	}
	if a.Known {
		return withOS, withOS
	}
	return 0, withOS
}

// RecalculateKnowledgeScore scores open ports, named services, freshness,
// enrichment and, where applicable, the OS.
func (r *HostRepository) RecalculateKnowledgeScore(ctx context.Context, hostID uuid.UUID) error {
	return r.recalculateScores(ctx, []uuid.UUID{hostID})
}

// A committed edit still stands if refreshing the derived score fails.
func (r *HostRepository) scoreAfterEdit(ctx context.Context, ids []uuid.UUID) {
	if err := r.recalculateScores(ctx, ids); err != nil {
		slog.WarnContext(ctx, "knowledge score refresh after edit failed", "hosts", len(ids), "error", err)
	}
}

// Resolve a bulk edit at one time and update the affected hosts together.
func (r *HostRepository) recalculateScores(ctx context.Context, ids []uuid.UUID) error {
	systems, err := r.db.loadSystems(ctx, r.db.evidenceWindow(time.Now()), ids, true)
	if err != nil {
		return err
	}
	osPoints, factWeight := make([]int, len(ids)), make([]int, len(ids))
	for i, id := range ids {
		osPoints[i], factWeight[i] = knowledgeWeights(systems[id].EstablishedOS)
	}
	// hostHasOpenPortSQL is fixed text. IDs and weights are bound parameters.
	// nosemgrep: go.lang.security.audit.database.string-formatted-query.string-formatted-query
	query := `
		UPDATE hosts h
		SET knowledge_score = weights.os_points + weights.fact_weight * (
			CASE WHEN ` + hostHasOpenPortSQL + ` THEN 1 ELSE 0 END +
			CASE WHEN EXISTS(
				SELECT 1 FROM port_banners pb
				WHERE pb.host_id = h.id AND pb.service IS NOT NULL AND NOT pb.service_guessed
			) THEN 1 ELSE 0 END +
			CASE WHEN h.last_seen > NOW() - INTERVAL '7 days' THEN 1 ELSE 0 END +
			CASE WHEN (
				EXISTS(SELECT 1 FROM port_banners pb2 WHERE pb2.host_id = h.id) OR
				EXISTS(SELECT 1 FROM host_snmp_data sd WHERE sd.host_id = h.id)
			) THEN 1 ELSE 0 END
		)
		FROM unnest($1::uuid[], $2::int[], $3::int[]) AS weights(id, os_points, fact_weight)
		WHERE h.id = weights.id AND h.id IN (` + orderedHostIDsForUpdateSQL + `)
	`
	_, err = r.db.ExecContext(ctx, query, pq.Array(ids), pq.Array(osPoints), pq.Array(factWeight))
	if err != nil {
		return sanitizeDBError("recalculate knowledge score", err)
	}
	return nil
}

// CanProbeHost checks current ownership and applicable exclusions in the
// same snapshot, after the plugin has waited for its slot. An empty snapshot
// denies the exchange. The writer checks the returned snapshot for address
// changes that happened while the request was in flight.
func (r *HostRepository) CanProbeHost(ctx context.Context, id uuid.UUID, address, mac string) (string, error) {
	const query = `SELECT pg_current_snapshot()::text FROM hosts
		WHERE id = $1 AND ip_address = $2::inet AND status = $4
		  AND NOT ip_vacated AND ignore_scanning IS NOT TRUE
		  AND (mac_address IS NULL OR mac_address = NULLIF($3, '')::macaddr)
		  AND (` + noMACConflictSQL + `)
		  AND NOT EXISTS (
			SELECT 1 FROM network_exclusions e
			LEFT JOIN networks n ON n.id = e.network_id
			WHERE e.enabled AND e.excluded_cidr >>= $2::inet
			  AND (e.network_id IS NULL OR n.cidr >>= $2::inet)
		  )`
	var snapshot string
	err := r.db.GetContext(ctx, &snapshot, query, id, address, mac, HostStatusUp)
	if stderrors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", sanitizeDBError("check host probe policy", err)
	}
	return snapshot, nil
}

// CurrentHostAddresses returns the addresses still held by selected hosts.
// Missing, gone and vacated hosts have no current address.
func (r *HostRepository) CurrentHostAddresses(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]net.IP, error) {
	var rows []struct {
		ID uuid.UUID `db:"id"`
		IP IPAddr    `db:"ip_address"`
	}
	err := r.db.SelectContext(ctx, &rows, `SELECT id, ip_address FROM hosts
		WHERE id = ANY($1::uuid[]) AND NOT ip_vacated AND status <> $2`, pq.Array(ids), HostStatusGone)
	if err != nil {
		return nil, fmt.Errorf("read current host addresses: %w", err)
	}
	addresses := make(map[uuid.UUID]net.IP, len(rows))
	for _, row := range rows {
		addresses[row.ID] = row.IP.IP
	}
	return addresses, nil
}

func (r *HostRepository) hostAfterEdit(ctx context.Context, id uuid.UUID) (*Host, error) {
	if err := StartInventory(ctx); err != nil {
		return nil, err
	}
	return r.GetHost(ctx, id)
}
