package db

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
)

// SightingOutcome summarizes side effects of RecordDiscoveredHost so the sweep
// loop can reconcile sweep-order dependencies without losing replacement hosts
// or emitting spurious mid-sweep status transitions.
type SightingOutcome struct {
	// Created is true when a brand-new host row was inserted (false for
	// existing host updates, DHCP moves, and MAC conflicts).
	Created bool
	// VacatedHostID is non-nil when an incumbent was marked ip_vacated = true
	// so a moving host could claim its IP; MarkVacatedHostsGone runs after the
	// full sweep so A↔B swaps never emit spurious gone events.
	VacatedHostID uuid.UUID
	// MovedFromIP is set when an existing host moved away from an old IP.
	MovedFromIP string
	// RecordedConflict is true when an unknown/ineligible MAC collided with an
	// occupied IP. If the incumbent later moves away in the same sweep
	// (MovedFromIP == this sighting's IP), the caller replays the sighting once
	// so the replacement host is created in the same sweep.
	RecordedConflict bool
}

// RecordDiscoveredHost persists one host sighting from a discovery sweep while
// tracking DHCP IP moves, IP swaps, IP history, known MACs, and unknown MAC
// conflicts.
//
//   - sweepCIDR is the discovered subnet CIDR (empty when unknown).
//   - ambiguousIPs lists IPs that answered in this sweep without a MAC (so an
//     existing host at one of those IPs might still hold it and must not be
//     moved away automatically). IPs that answered with a different MAC are
//     excluded so A↔B DHCP swaps succeed in a single sweep.
//   - allowMACMove must be true only when h.MACAddress is a unique, globally
//     administered, non-virtual-router MAC seen on a single IP in this sweep.
func (r *DiscoveryRepository) RecordDiscoveredHost(
	ctx context.Context,
	h *DiscoveredHost,
	sweepCIDR string,
	ambiguousIPs []string,
	allowMACMove bool,
) (SightingOutcome, error) {
	tx, err := r.db.BeginTx(ctx)
	if err != nil {
		return SightingOutcome{}, sanitizeDBError("begin record discovered host", err)
	}
	defer rollbackTx(tx)

	incomingMAC := strings.ToLower(strings.TrimSpace(h.MACAddress))
	// Lock the incumbent at h.IPAddress first, then any movable host by MAC.
	// Concurrent MergeHosts locks rows by ascending UUID; PostgreSQL detects
	// any rare deadlock and aborts cleanly.
	incumbent, found, err := lockCurrentHostAtIP(ctx, tx, h.IPAddress)
	if err != nil {
		return SightingOutcome{}, err
	}

	var outcome SightingOutcome
	if found {
		outcome, err = r.recordSightingAtOccupiedIP(
			ctx, tx, incumbent, h, incomingMAC, sweepCIDR, ambiguousIPs, allowMACMove)
	} else {
		outcome, err = r.recordSightingAtFreeIP(ctx, tx, h, incomingMAC, sweepCIDR, ambiguousIPs, allowMACMove)
	}
	if err != nil {
		return SightingOutcome{}, err
	}

	if err := tx.Commit(); err != nil {
		return SightingOutcome{}, sanitizeDBError("commit record discovered host", err)
	}
	return outcome, nil
}

// MarkVacatedHostsGone sets status = 'gone' on any host from hostIDs that
// remains ip_vacated = true after a discovery sweep completes. Hosts that
// moved onto another IP later in the same sweep (e.g. A↔B DHCP swaps) have
// ip_vacated = false and are left untouched.
func (r *DiscoveryRepository) MarkVacatedHostsGone(ctx context.Context, hostIDs []uuid.UUID) error {
	if len(hostIDs) == 0 {
		return nil
	}
	const q = `
		UPDATE hosts
		SET status = $1
		WHERE id = ANY($2::uuid[])
		  AND ip_vacated
		  AND status IS DISTINCT FROM $1`
	if _, err := r.db.ExecContext(ctx, q, HostStatusGone, pq.Array(hostIDs)); err != nil {
		return sanitizeDBError("mark vacated hosts gone", err)
	}
	return nil
}

type occupiedHost struct {
	id    uuid.UUID
	mac   sql.NullString
	isVIP bool
}

func lockCurrentHostAtIP(ctx context.Context, tx *sqlx.Tx, ip string) (occupiedHost, bool, error) {
	var row occupiedHost
	const q = `SELECT id, mac_address::text, is_vip FROM hosts
		WHERE ip_address = $1::inet AND NOT ip_vacated FOR UPDATE`
	err := tx.QueryRowContext(ctx, q, ip).Scan(&row.id, &row.mac, &row.isVIP)
	if errors.Is(err, sql.ErrNoRows) {
		return occupiedHost{}, false, nil
	}
	if err != nil {
		return occupiedHost{}, false, sanitizeDBError("lock current host at ip", err)
	}
	return row, true, nil
}

func (r *DiscoveryRepository) recordSightingAtOccupiedIP(
	ctx context.Context,
	tx *sqlx.Tx,
	incumbent occupiedHost,
	h *DiscoveredHost,
	incomingMAC, sweepCIDR string,
	ambiguousIPs []string,
	allowMACMove bool,
) (SightingOutcome, error) {
	sameHost, err := isSameHostMAC(ctx, tx, incumbent, incomingMAC)
	if err != nil {
		return SightingOutcome{}, err
	}
	if sameHost {
		return SightingOutcome{}, updateOccupiedHostSighting(ctx, tx, incumbent, h, incomingMAC)
	}

	// Different MAC at an occupied IP. If the MAC uniquely identifies another
	// known host whose previous IP is vacated or eligible in this sweep, vacate
	// the incumbent and move the known host onto this IP (handles DHCP swaps).
	if allowMACMove {
		moverOldIP, swapped, err := trySwapHostAtOccupiedIP(
			ctx, tx, incumbent.id, h, incomingMAC, sweepCIDR, ambiguousIPs)
		if err != nil {
			return SightingOutcome{}, err
		}
		if swapped {
			return SightingOutcome{
				VacatedHostID: incumbent.id,
				MovedFromIP:   moverOldIP,
			}, nil
		}
	}

	// Unknown or ineligible conflicting MAC: keep incumbent untouched and record conflict.
	const upsertConflict = `
		INSERT INTO host_mac_conflicts (host_id, reported_mac, vendor, mac_source, first_seen, last_seen)
		VALUES ($1, $2::macaddr, NULLIF($3, ''), $4, NOW(), NOW())
		ON CONFLICT (host_id, reported_mac) DO UPDATE SET
			last_seen  = NOW(),
			vendor     = COALESCE(NULLIF(EXCLUDED.vendor, ''), host_mac_conflicts.vendor),
			-- A MAC seen locally is local, whoever reported it first.
			mac_source = EXCLUDED.mac_source`
	if _, err := tx.ExecContext(ctx, upsertConflict, incumbent.id, incomingMAC, h.Vendor, MACSourceARP); err != nil {
		return SightingOutcome{}, sanitizeDBError("record host mac conflict", err)
	}
	return SightingOutcome{RecordedConflict: true}, nil
}

func trySwapHostAtOccupiedIP(
	ctx context.Context,
	tx *sqlx.Tx,
	incumbentID uuid.UUID,
	h *DiscoveredHost,
	incomingMAC, sweepCIDR string,
	ambiguousIPs []string,
) (moverOldIP string, swapped bool, err error) {
	moverID, oldIP, ok, err := findUniqueMovableHostByMAC(
		ctx, tx, incomingMAC, incumbentID, sweepCIDR, ambiguousIPs)
	if err != nil || !ok {
		return "", false, err
	}
	if err := vacateHostForReuse(ctx, tx, incumbentID); err != nil {
		return "", false, err
	}
	if err := moveHostToIP(ctx, tx, moverID, oldIP, h, incomingMAC); err != nil {
		return "", false, err
	}
	slog.Info("host moved onto reused IP via MAC match",
		"host_id", moverID, "old_ip", oldIP, "new_ip", h.IPAddress,
		"vacated_host_id", incumbentID, "mac", incomingMAC)
	return oldIP, true, nil
}

func (r *DiscoveryRepository) recordSightingAtFreeIP(
	ctx context.Context,
	tx *sqlx.Tx,
	h *DiscoveredHost,
	incomingMAC, sweepCIDR string,
	ambiguousIPs []string,
	allowMACMove bool,
) (SightingOutcome, error) {
	if allowMACMove && incomingMAC != "" {
		moverID, moverOldIP, ok, err := findUniqueMovableHostByMAC(
			ctx, tx, incomingMAC, uuid.Nil, sweepCIDR, ambiguousIPs)
		if err != nil {
			return SightingOutcome{}, err
		}
		if ok {
			if err := moveHostToIP(ctx, tx, moverID, moverOldIP, h, incomingMAC); err != nil {
				return SightingOutcome{}, err
			}
			slog.Info("host moved to new IP via MAC match",
				"host_id", moverID, "old_ip", moverOldIP, "new_ip", h.IPAddress, "mac", incomingMAC)
			return SightingOutcome{MovedFromIP: moverOldIP}, nil
		}
	}

	var id uuid.UUID
	const insertQuery = `
		INSERT INTO hosts (ip_address, status, discovery_method, first_seen, last_seen, discovery_count,
		                   vendor, mac_address, mac_source,
		                   response_time_ms, response_time_min_ms, response_time_max_ms, response_time_avg_ms)
		VALUES ($1, $2, $3, NOW(), NOW(), 1, $4, $5::macaddr,
		        CASE WHEN $5::macaddr IS NOT NULL THEN 'arp' END, $6, $6, $6, $6)
		RETURNING id`
	if err := tx.QueryRowContext(ctx, insertQuery, h.args()...).Scan(&id); err != nil {
		return SightingOutcome{}, sanitizeDBError("insert discovered host", err)
	}
	if err := upsertHostIPHistory(ctx, tx, id, h.IPAddress, true); err != nil {
		return SightingOutcome{}, err
	}
	if incomingMAC != "" {
		if err := upsertHostKnownMAC(ctx, tx, id, incomingMAC); err != nil {
			return SightingOutcome{}, err
		}
	}
	return SightingOutcome{Created: true}, nil
}

func isSameHostMAC(ctx context.Context, tx *sqlx.Tx, incumbent occupiedHost, incomingMAC string) (bool, error) {
	if incumbent.isVIP || incomingMAC == "" || !incumbent.mac.Valid || incumbent.mac.String == "" {
		return true, nil
	}
	if strings.EqualFold(incumbent.mac.String, incomingMAC) {
		return true, nil
	}
	var known bool
	const q = `SELECT EXISTS(SELECT 1 FROM host_known_macs WHERE host_id = $1 AND mac_address = $2::macaddr)`
	if err := tx.QueryRowContext(ctx, q, incumbent.id, incomingMAC).Scan(&known); err != nil {
		return false, sanitizeDBError("check host known mac", err)
	}
	return known, nil
}

func updateOccupiedHostSighting(
	ctx context.Context, tx *sqlx.Tx, incumbent occupiedHost, h *DiscoveredHost, incomingMAC string,
) error {
	const updateQuery = `
		UPDATE hosts SET
			status = $2,
			discovery_method = $3,
			last_seen = NOW(),
			discovery_count = COALESCE(discovery_count, 0) + 1,
			vendor = CASE WHEN is_vip AND $5::macaddr IS NOT NULL AND $5::macaddr IS DISTINCT FROM mac_address
				THEN $4 ELSE COALESCE($4, vendor) END,
			mac_address = COALESCE($5::macaddr, mac_address),
			mac_source = CASE WHEN $5::macaddr IS NOT NULL THEN 'arp' ELSE mac_source END,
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
				ELSE response_time_avg_ms END
		WHERE id = $1`
	args := h.args()
	args[0] = incumbent.id
	if _, err := tx.ExecContext(ctx, updateQuery, args...); err != nil {
		return sanitizeDBError("update discovered host", err)
	}
	if err := upsertHostIPHistory(ctx, tx, incumbent.id, h.IPAddress, true); err != nil {
		return err
	}
	// A VIP's current MAC identifies its backing node, not the floating address.
	if !incumbent.isVIP && incomingMAC != "" {
		if err := upsertHostKnownMAC(ctx, tx, incumbent.id, incomingMAC); err != nil {
			return err
		}
		// The host itself answered, so another MAC reported here earlier no
		// longer puts in doubt who holds the address.
		return clearHostMACConflicts(ctx, tx, incumbent.id)
	}
	return nil
}

// clearHostMACConflicts deletes every pending MAC conflict of a host.
func clearHostMACConflicts(ctx context.Context, tx *sqlx.Tx, hostID uuid.UUID) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM host_mac_conflicts WHERE host_id = $1`, hostID); err != nil {
		return sanitizeDBError("clear host mac conflicts", err)
	}
	return nil
}

// findUniqueMovableHostByMAC returns a single existing host owning mac that is
// eligible to move onto a newly observed IP:
//   - excludes excludeHostID (when non-nil)
//   - skips infrastructure device types (router, switch, access_point, firewall)
//   - requires either ip_vacated = true OR (ip_address <<= sweepCIDR AND old IP
//     is not in ambiguousIPs)
//   - returns ok=false if 0 or >1 hosts match (never guesses when ambiguous)
func findUniqueMovableHostByMAC(
	ctx context.Context,
	tx *sqlx.Tx,
	mac string,
	excludeHostID uuid.UUID,
	sweepCIDR string,
	ambiguousIPs []string,
) (hostID uuid.UUID, oldIP string, ok bool, err error) {
	if ambiguousIPs == nil {
		ambiguousIPs = []string{}
	}
	const q = `
		SELECT h.id, host(h.ip_address)
		FROM hosts h
		WHERE NOT h.is_vip AND (h.mac_address = $1::macaddr
		       OR EXISTS (SELECT 1 FROM host_known_macs m WHERE m.host_id = h.id AND m.mac_address = $1::macaddr))
		  AND ($2::uuid = '00000000-0000-0000-0000-000000000000'::uuid OR h.id <> $2::uuid)
		  AND COALESCE(h.device_type, '') NOT IN ('router', 'switch', 'access_point', 'firewall')
		  AND (
		      h.ip_vacated
		      OR (
		          h.ip_address <<= NULLIF($3, '')::cidr
		          AND NOT (h.ip_address = ANY($4::inet[]))
		      )
		  )
		ORDER BY h.id
		LIMIT 2
		FOR UPDATE OF h`
	rows, err := tx.QueryContext(ctx, q, mac, excludeHostID, sweepCIDR, pq.Array(ambiguousIPs))
	if err != nil {
		return uuid.Nil, "", false, sanitizeDBError("find movable host by mac", err)
	}
	defer closeRows(rows)

	var matches []struct {
		id uuid.UUID
		ip string
	}
	for rows.Next() {
		var m struct {
			id uuid.UUID
			ip string
		}
		if err := rows.Scan(&m.id, &m.ip); err != nil {
			return uuid.Nil, "", false, sanitizeDBError("scan movable host", err)
		}
		matches = append(matches, m)
	}
	if err := rows.Err(); err != nil {
		return uuid.Nil, "", false, sanitizeDBError("iterate movable hosts", err)
	}
	if len(matches) != 1 {
		return uuid.Nil, "", false, nil
	}
	return matches[0].id, matches[0].ip, true, nil
}

func vacateHostForReuse(ctx context.Context, tx *sqlx.Tx, hostID uuid.UUID) error {
	// Keep status unchanged until the sweep finishes so an A↔B DHCP swap does
	// not emit spurious up -> gone -> up status events and alerts.
	const vacate = `UPDATE hosts SET ip_vacated = TRUE WHERE id = $1`
	if _, err := tx.ExecContext(ctx, vacate, hostID); err != nil {
		return sanitizeDBError("vacate host for reuse", err)
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE host_ip_history SET is_current = FALSE WHERE host_id = $1 AND is_current`, hostID,
	); err != nil {
		return sanitizeDBError("close vacated host ip history", err)
	}
	return nil
}

func moveHostToIP(
	ctx context.Context, tx *sqlx.Tx, hostID uuid.UUID, oldIP string, h *DiscoveredHost, incomingMAC string,
) error {
	if oldIP != "" {
		if err := upsertHostIPHistory(ctx, tx, hostID, oldIP, false); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE host_ip_history SET is_current = FALSE WHERE host_id = $1 AND is_current`, hostID,
	); err != nil {
		return sanitizeDBError("close old host ip history", err)
	}

	var vendor, mac, rtt any
	if h.Vendor != "" {
		vendor = h.Vendor
	}
	if incomingMAC != "" {
		mac = incomingMAC
	}
	if h.ResponseTimeMS > 0 {
		rtt = h.ResponseTimeMS
	}

	const moveQuery = `
		UPDATE hosts SET
			ip_address = $2::inet,
			ip_vacated = FALSE,
			status = $3,
			discovery_method = $4,
			last_seen = NOW(),
			discovery_count = COALESCE(discovery_count, 0) + 1,
			vendor = COALESCE($5, vendor),
			mac_address = COALESCE($6::macaddr, mac_address),
			mac_source = CASE WHEN $6::macaddr IS NOT NULL THEN 'arp' ELSE mac_source END,
			timeout_count = 0,
			response_time_ms = CASE WHEN $7::integer IS NOT NULL THEN $7::integer ELSE response_time_ms END,
			response_time_min_ms = CASE WHEN $7::integer IS NOT NULL
				THEN LEAST(COALESCE(response_time_min_ms, $7::integer), $7::integer)
				ELSE response_time_min_ms END,
			response_time_max_ms = CASE WHEN $7::integer IS NOT NULL
				THEN GREATEST(COALESCE(response_time_max_ms, $7::integer), $7::integer)
				ELSE response_time_max_ms END,
			response_time_avg_ms = CASE WHEN $7::integer IS NOT NULL
				THEN (COALESCE(response_time_avg_ms, 0) * COALESCE(discovery_count, 0) + $7::integer)
				     / (COALESCE(discovery_count, 0) + 1)
				ELSE response_time_avg_ms END
		WHERE id = $1`
	if _, err := tx.ExecContext(ctx, moveQuery, hostID, h.IPAddress, h.Status, h.Method, vendor, mac, rtt); err != nil {
		return sanitizeDBError("move host to new ip", err)
	}

	if err := upsertHostIPHistory(ctx, tx, hostID, h.IPAddress, true); err != nil {
		return err
	}
	if incomingMAC != "" {
		if err := upsertHostKnownMAC(ctx, tx, hostID, incomingMAC); err != nil {
			return err
		}
	}
	return clearHostMACConflicts(ctx, tx, hostID)
}
