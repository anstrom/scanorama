package db

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
)

// SightingOutcome summarizes side effects of RecordDiscoveredHost so the sweep
// loop can reconcile sweep-order dependencies without losing replacement hosts
// or emitting spurious mid-sweep status transitions.
type SightingOutcome struct {
	// Skipped means newer host state prevented a write.
	Skipped bool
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
	if h.SweepStarted.IsZero() {
		// A single observation outside a sweep starts before any lock wait or retry.
		observation := *h
		observation.SweepStarted = time.Now()
		h = &observation
	}
	incomingMAC := strings.ToLower(strings.TrimSpace(h.MACAddress))
	const maxAttempts = 3
	for range maxAttempts {
		outcome, err := r.recordSighting(
			ctx, h, incomingMAC, sweepCIDR, ambiguousIPs, allowMACMove && incomingMAC != "")
		if !errors.Is(err, errSightingHostsChanged) {
			return outcome, err
		}
	}
	return SightingOutcome{}, sanitizeDBError("lock discovery hosts", errSightingHostsChanged)
}

var errSightingHostsChanged = errors.New("discovery hosts changed while waiting for locks")

func (r *DiscoveryRepository) recordSighting(
	ctx context.Context, h *DiscoveredHost, incomingMAC, sweepCIDR string, ambiguousIPs []string, allowMACMove bool,
) (SightingOutcome, error) {
	tx, err := r.db.BeginTx(ctx)
	if err != nil {
		return SightingOutcome{}, sanitizeDBError("begin record discovered host", err)
	}
	defer rollbackTx(tx)

	sighting, err := lockSightingHosts(ctx, tx, h.IPAddress, incomingMAC, sweepCIDR, ambiguousIPs, allowMACMove)
	if err != nil {
		return SightingOutcome{}, err
	}

	if incomingMAC != "" || h.Vendor != "" {
		stale, err := sighting.changedSince(ctx, tx, h.SweepStarted)
		if err != nil || stale {
			return SightingOutcome{Skipped: stale}, err
		}
	}
	var outcome SightingOutcome
	if sighting.incumbent != nil {
		outcome, err = recordSightingAtOccupiedIP(ctx, tx, sighting, h, incomingMAC)
	} else {
		outcome, err = recordSightingAtFreeIP(ctx, tx, h, incomingMAC, sighting.mover)
	}
	if err != nil {
		return SightingOutcome{}, err
	}

	// The write above holds the host lock and has run the ownership triggers.
	if h.observed() && incomingMAC != "" && !outcome.RecordedConflict {
		if err := h.recordAdapter(ctx, tx); err != nil {
			return SightingOutcome{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return SightingOutcome{}, sanitizeDBError("commit record discovered host", err)
	}
	return outcome, nil
}

func (h *DiscoveredHost) recordAdapter(ctx context.Context, tx *sqlx.Tx) error {
	const q = `SELECT record_adapter_sighting($1,$2,$3,$4,NULL)`
	if _, err := tx.ExecContext(ctx, q, h.IPAddress, h.MACAddress, h.Vendor, h.SweepStarted); err != nil {
		return sanitizeDBError("record discovered adapter", err)
	}
	return nil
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
		WHERE id IN (
			SELECT id FROM hosts
			WHERE id = ANY($2::uuid[]) AND ip_vacated AND status IS DISTINCT FROM $1
			ORDER BY id FOR NO KEY UPDATE
		)`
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

type sightingHosts struct {
	incumbent *occupiedHost
	sameHost  bool
	mover     *movableHost
}

func (s sightingHosts) ids() []uuid.UUID {
	var ids []uuid.UUID
	if s.incumbent != nil {
		ids = append(ids, s.incumbent.id)
	}
	if s.mover != nil {
		ids = append(ids, s.mover.ID)
	}
	return ids
}

// Check both locked participants in a fresh statement before the sweep
// itself starts a new period or resolves a conflict. A vacated host no
// longer owns its old address (the other half of a DHCP swap).
func (s sightingHosts) changedSince(ctx context.Context, tx *sqlx.Tx, start time.Time) (bool, error) {
	ids := s.ids()
	if len(ids) == 0 {
		return false, nil
	}
	const q = `SELECT EXISTS (
	    SELECT 1 FROM hosts h
	    JOIN address_periods p ON p.ip_address = h.ip_address
	    LEFT JOIN adapter_sightings a ON a.host_id = h.id AND a.address = h.ip_address AND a.period = p.period
	    WHERE h.id = ANY($1::uuid[]) AND NOT h.ip_vacated
	    AND (p.changed_at >= $2 OR a.observed_at > $2 OR EXISTS (
	        SELECT 1 FROM host_mac_conflicts c WHERE c.host_id = h.id AND c.last_seen > $2)))`
	var newer bool
	if err := tx.GetContext(ctx, &newer, q, pq.Array(ids), start); err != nil {
		return false, sanitizeDBError("check discovery ownership", err)
	}
	return newer, nil
}

// With moves disabled only the incumbent needs a lock. Otherwise first identify
// the possible pair without locking either row, then lock in the same UUID order
// as host merges and group membership changes.
func lockSightingHosts(
	ctx context.Context, tx *sqlx.Tx, ip, mac, sweepCIDR string, ambiguousIPs []string, allowMACMove bool,
) (sightingHosts, error) {
	before, err := lookupSightingHosts(ctx, tx, ip, mac, sweepCIDR, ambiguousIPs, allowMACMove)
	if err != nil || !allowMACMove {
		return before, err
	}
	if before.incumbent == nil {
		before.mover, err = findUniqueMovableHostByMAC(ctx, tx, mac, nil, sweepCIDR, ambiguousIPs)
		return before, err
	}

	ids := before.ids()
	const lock = `SELECT id FROM hosts WHERE id = ANY($1::uuid[]) ORDER BY id FOR UPDATE`
	var locked []uuid.UUID
	if err := tx.SelectContext(ctx, &locked, lock, pq.Array(ids)); err != nil {
		return sightingHosts{}, sanitizeDBError("lock discovery hosts", err)
	}

	// A fresh statement sees changes committed while we waited, including
	// known MACs and newly ambiguous matches. Never lock a replacement out
	// of order: roll back and start over with the new participants.
	after, err := lookupSightingHosts(ctx, tx, ip, mac, sweepCIDR, ambiguousIPs, allowMACMove)
	if err != nil {
		return sightingHosts{}, err
	}
	if after.incumbent == nil || !slices.Contains(locked, after.incumbent.id) ||
		(after.mover != nil && !slices.Contains(locked, after.mover.ID)) {
		return sightingHosts{}, errSightingHostsChanged
	}
	return after, nil
}

func lookupSightingHosts(
	ctx context.Context, tx *sqlx.Tx, ip, mac, sweepCIDR string, ambiguousIPs []string, allowMACMove bool,
) (sightingHosts, error) {
	var row occupiedHost
	q := `SELECT id, mac_address::text, is_vip FROM hosts
		WHERE ip_address = $1::inet AND NOT ip_vacated`
	if !allowMACMove {
		q += " FOR UPDATE"
	}
	err := tx.QueryRowContext(ctx, q, ip).Scan(&row.id, &row.mac, &row.isVIP)
	if errors.Is(err, sql.ErrNoRows) {
		return sightingHosts{}, nil
	}
	if err != nil {
		return sightingHosts{}, sanitizeDBError("find current host at ip", err)
	}
	same, err := isSameHostMAC(ctx, tx, row, mac)
	if err != nil || same || !allowMACMove {
		return sightingHosts{incumbent: &row, sameHost: same}, err
	}
	mover, err := findUniqueMovableHostByMAC(ctx, tx, mac, &row.id, sweepCIDR, ambiguousIPs)
	return sightingHosts{incumbent: &row, mover: mover}, err
}

func recordSightingAtOccupiedIP(
	ctx context.Context, tx *sqlx.Tx, sighting sightingHosts, h *DiscoveredHost, incomingMAC string,
) (SightingOutcome, error) {
	incumbent := *sighting.incumbent
	if sighting.sameHost {
		return SightingOutcome{}, updateOccupiedHostSighting(ctx, tx, incumbent, h, incomingMAC)
	}
	if mover := sighting.mover; mover != nil {
		if err := lockHostCountNetworks(ctx, tx, mover.IP, h.IPAddress); err != nil {
			return SightingOutcome{}, err
		}
		if err := vacateHostForReuse(ctx, tx, incumbent.id); err != nil {
			return SightingOutcome{}, err
		}
		if err := moveHostToIP(ctx, tx, mover.ID, mover.IP, h, incomingMAC); err != nil {
			return SightingOutcome{}, err
		}
		slog.Info("host moved onto reused IP via MAC match",
			"host_id", mover.ID, "old_ip", mover.IP, "new_ip", h.IPAddress,
			"vacated_host_id", incumbent.id, "mac", incomingMAC)
		return SightingOutcome{VacatedHostID: incumbent.id, MovedFromIP: mover.IP}, nil
	}

	// Unknown or ineligible conflicting MAC: keep incumbent untouched and record conflict.
	const upsertConflict = `
		INSERT INTO host_mac_conflicts (host_id, reported_mac, vendor, mac_source, discovered, first_seen, last_seen)
		VALUES ($1, $2::macaddr, NULLIF($3, ''), $4, true, $5, $5)
		ON CONFLICT (host_id, reported_mac) DO UPDATE SET
			last_seen  = EXCLUDED.last_seen,
			discovered = true,
			vendor     = COALESCE(NULLIF(EXCLUDED.vendor, ''), host_mac_conflicts.vendor),
			-- A MAC seen locally is local, whoever reported it first.
			mac_source = CASE WHEN host_mac_conflicts.mac_source = 'interface'
			                     THEN host_mac_conflicts.mac_source ELSE EXCLUDED.mac_source END`
	if _, err := tx.ExecContext(ctx, upsertConflict,
		incumbent.id, incomingMAC, h.Vendor, h.macSource(), h.SweepStarted); err != nil {
		return SightingOutcome{}, sanitizeDBError("record host mac conflict", err)
	}
	return SightingOutcome{RecordedConflict: true}, nil
}

func recordSightingAtFreeIP(
	ctx context.Context, tx *sqlx.Tx, h *DiscoveredHost, incomingMAC string, mover *movableHost,
) (SightingOutcome, error) {
	if mover != nil {
		if err := moveHostToIP(ctx, tx, mover.ID, mover.IP, h, incomingMAC); err != nil {
			return SightingOutcome{}, err
		}
		slog.Info("host moved to new IP via MAC match",
			"host_id", mover.ID, "old_ip", mover.IP, "new_ip", h.IPAddress, "mac", incomingMAC)
		return SightingOutcome{MovedFromIP: mover.IP}, nil
	}

	var id uuid.UUID
	const insertQuery = insertDiscoveredHostSQL + ` RETURNING id`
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
	const updateQuery = updateDiscoveredHostSQL + ` WHERE id = $1`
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

type movableHost struct {
	ID uuid.UUID
	IP string
}

// findUniqueMovableHostByMAC returns a single existing host owning mac that is
// eligible to move onto a newly observed IP:
//   - excludes excludeHostID (when non-nil)
//   - skips infrastructure device types (router, switch, access_point, firewall)
//   - requires either ip_vacated = true OR (ip_address <<= sweepCIDR AND old IP
//     is not in ambiguousIPs)
//   - returns nil if 0 or >1 hosts match (never guesses when ambiguous)
func findUniqueMovableHostByMAC(
	ctx context.Context,
	tx *sqlx.Tx,
	mac string,
	excludeHostID *uuid.UUID,
	sweepCIDR string,
	ambiguousIPs []string,
) (*movableHost, error) {
	if ambiguousIPs == nil {
		ambiguousIPs = []string{}
	}
	q := `
		SELECT h.id, host(h.ip_address) AS ip
		FROM hosts h
		WHERE NOT h.is_vip AND (h.mac_address = $1::macaddr
		       OR EXISTS (SELECT 1 FROM host_known_macs m WHERE m.host_id = h.id AND m.mac_address = $1::macaddr))
		  AND ($2::uuid IS NULL OR h.id <> $2::uuid)
		  AND COALESCE(h.device_type, '') NOT IN ('router', 'switch', 'access_point', 'firewall')
		  AND (
		      h.ip_vacated
		      OR (
		          h.ip_address <<= NULLIF($3, '')::cidr
		          AND NOT (h.ip_address = ANY($4::inet[]))
		      )
		  )
		ORDER BY h.id
		LIMIT 2`
	// A free IP has no incumbent. Lock candidates directly in ID order.
	if excludeHostID == nil {
		q += " FOR UPDATE OF h"
	}
	var matches []movableHost
	if err := tx.SelectContext(ctx, &matches, q, mac, excludeHostID, sweepCIDR, pq.Array(ambiguousIPs)); err != nil {
		return nil, sanitizeDBError("find movable host by mac", err)
	}
	if len(matches) != 1 {
		return nil, nil
	}
	return &matches[0], nil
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

	const moveQuery = `
		UPDATE hosts SET
			ip_address = $1::inet,
			ip_vacated = FALSE,
			status = $2,
			discovery_method = $3,
			last_seen = NOW(),
			discovery_count = COALESCE(discovery_count, 0) + 1,
			` + discoveredVendorSQL + `
			mac_address = COALESCE($5::macaddr, mac_address),
			mac_source = CASE WHEN $5::macaddr IS NOT NULL THEN $8::varchar ELSE mac_source END,
			timeout_count = 0,
			` + sightingObservedSQL + `,
			` + responseTimeStatsSQL + `
		WHERE id = $9`
	if _, err := tx.ExecContext(ctx, moveQuery, append(h.args(), hostID)...); err != nil {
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
