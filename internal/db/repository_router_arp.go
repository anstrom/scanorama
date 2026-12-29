package db

import (
	"context"
	"database/sql"
	stderrors "errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
)

// GatewayNetwork is an active network with a configured gateway, the input to
// router ARP enrichment.
type GatewayNetwork struct {
	ID        uuid.UUID
	CIDR      string
	GatewayIP string
}

// RouterARPCandidate is a host a gateway's ARP table may supply a MAC for: it
// has no MAC yet, or its MAC came from a router before.
type RouterARPCandidate struct {
	ID  uuid.UUID
	IP  string
	MAC string // empty when the host has none
	// EndableConflict: a MAC conflict is pending that ends when the gateway
	// reports MAC (see routerEndsConflictSQL).
	EndableConflict bool
}

// routerEndsConflictSQL holds for a host_mac_conflicts row that ends when a
// gateway reports one of the host's own MACs; $2 is MACSourceRouterARP. A
// gateway is read right after a discovery sweep and can still list the host's
// old entry when the sweep has just seen another device at the address. So a
// conflict seen locally ends this way only once no sweep has confirmed it for
// longer than ARP tables keep entries (hours).
const routerEndsConflictSQL = `(mac_source = $2 OR last_seen < NOW() - INTERVAL '24 hours')`

// ListGatewayNetworks returns the active networks with a gateway whose CIDR
// overlaps cidr, or every such network when cidr is empty.
func (r *NetworkRepository) ListGatewayNetworks(ctx context.Context, cidr string) ([]GatewayNetwork, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, cidr::text, host(gateway_ip)
		FROM networks
		WHERE is_active AND gateway_ip IS NOT NULL
		  AND ($1 = '' OR cidr && NULLIF($1, '')::cidr)
		ORDER BY name`, cidr)
	if err != nil {
		return nil, sanitizeDBError("list gateway networks", err)
	}
	defer closeRows(rows)

	out := make([]GatewayNetwork, 0)
	for rows.Next() {
		var n GatewayNetwork
		if err := rows.Scan(&n.ID, &n.CIDR, &n.GatewayIP); err != nil {
			return nil, fmt.Errorf("scan gateway network: %w", err)
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate gateway networks: %w", err)
	}
	return out, nil
}

// ListRouterARPCandidates returns the current hosts inside cidr whose MAC a
// gateway's ARP table may fill: those with no MAC, and those whose MAC came
// from a router. A MAC seen locally is never a candidate.
func (r *HostRepository) ListRouterARPCandidates(ctx context.Context, cidr string) ([]RouterARPCandidate, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, host(ip_address), COALESCE(mac_address::text, ''),
		       EXISTS(SELECT 1 FROM host_mac_conflicts WHERE host_id = hosts.id AND `+routerEndsConflictSQL+`)
		FROM hosts
		WHERE ip_address <<= $1::cidr AND NOT ip_vacated
		  AND (mac_address IS NULL OR mac_source = $2)`, cidr, MACSourceRouterARP)
	if err != nil {
		return nil, sanitizeDBError("list router arp candidates", err)
	}
	defer closeRows(rows)

	out := make([]RouterARPCandidate, 0)
	for rows.Next() {
		var c RouterARPCandidate
		if err := rows.Scan(&c.ID, &c.IP, &c.MAC, &c.EndableConflict); err != nil {
			return nil, fmt.Errorf("scan router arp candidate: %w", err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate router arp candidates: %w", err)
	}
	return out, nil
}

// RouterARPOutcome says what SetRouterARPMAC did with a MAC from a gateway.
type RouterARPOutcome int

const (
	// RouterARPUnchanged: the host has that MAC already, a locally seen MAC,
	// or no longer holds the address the MAC was read for.
	RouterARPUnchanged RouterARPOutcome = iota
	// RouterARPStored: the MAC became the host's MAC.
	RouterARPStored
	// RouterARPConflict: the host has a different router MAC, so the new one
	// was recorded as a MAC conflict for review, as local discovery does.
	RouterARPConflict
)

// SetRouterARPMAC applies mac, read from a gateway's ARP table for ip, to the
// host hostID. A local MAC takes precedence and a host that left ip is skipped.
// A changed router MAC must already be known or it is recorded as a conflict.
// A VIP can switch freely between backing nodes and never learns their MACs
// as its own. Replacing a MAC also clears its vendor if the new one is unknown.
//
// Reporting one of the host's own MACs, current or known, ends its pending
// conflicts, except those a recent sweep saw (see routerEndsConflictSQL).
func (r *HostRepository) SetRouterARPMAC(
	ctx context.Context, hostID uuid.UUID, ip, mac, vendor string,
) (RouterARPOutcome, error) {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return RouterARPUnchanged, sanitizeDBError("begin router arp update", err)
	}
	defer rollbackTx(tx)

	var current, source string
	var known, isVIP bool
	err = tx.QueryRowContext(ctx, `
		SELECT COALESCE(h.mac_address::text, ''), COALESCE(h.mac_source, ''),
		       EXISTS(SELECT 1 FROM host_known_macs m WHERE m.host_id = h.id AND m.mac_address = $3::macaddr),
		       h.is_vip
		FROM hosts h
		WHERE h.id = $1 AND h.ip_address = $2::inet AND NOT h.ip_vacated
		FOR UPDATE OF h`, hostID, ip, mac).Scan(&current, &source, &known, &isVIP)
	if stderrors.Is(err, sql.ErrNoRows) {
		return RouterARPUnchanged, nil
	}
	if err != nil {
		return RouterARPUnchanged, sanitizeDBError("lock host for router arp", err)
	}

	outcome := routerARPOutcome(current, source, mac, known || isVIP)
	hostIsBack := !isVIP && (outcome == RouterARPStored || known || strings.EqualFold(current, mac))
	switch {
	case outcome == RouterARPStored:
		err = storeRouterARPMAC(ctx, tx, hostID, mac, vendor, isVIP)
	case outcome == RouterARPConflict:
		err = recordRouterARPConflict(ctx, tx, hostID, mac, vendor)
	case !hostIsBack:
		return RouterARPUnchanged, nil
	}
	if err == nil && hostIsBack {
		err = clearRouterARPConflicts(ctx, tx, hostID)
	}
	if err != nil {
		return RouterARPUnchanged, err
	}
	if err := tx.Commit(); err != nil {
		return RouterARPUnchanged, sanitizeDBError("commit router arp update", err)
	}
	return outcome, nil
}

// routerARPOutcome decides what a router MAC does to a host whose stored MAC
// is current (empty for none), learned from source.
func routerARPOutcome(current, source, mac string, knownOrVIP bool) RouterARPOutcome {
	switch {
	case current == "":
		return RouterARPStored
	case source != MACSourceRouterARP, strings.EqualFold(current, mac):
		return RouterARPUnchanged
	case knownOrVIP:
		return RouterARPStored
	default:
		return RouterARPConflict
	}
}

// storeRouterARPMAC makes mac the host's MAC and, unless the host is a VIP,
// records it as known.
func storeRouterARPMAC(
	ctx context.Context, tx *sqlx.Tx, hostID uuid.UUID, mac, vendor string, isVIP bool,
) error {
	if _, err := tx.ExecContext(ctx, `
		UPDATE hosts SET
			vendor = CASE
				WHEN $3 <> '' THEN $3
				WHEN mac_address = $2::macaddr THEN vendor
				ELSE NULL
			END,
			mac_address = $2::macaddr,
			mac_source  = $4
		WHERE id = $1`, hostID, mac, vendor, MACSourceRouterARP); err != nil {
		return sanitizeDBError("set router arp mac", err)
	}
	if isVIP {
		return nil
	}
	return upsertHostKnownMAC(ctx, tx, hostID, mac)
}

// clearRouterARPConflicts deletes the pending MAC conflicts of a host that end
// when a gateway reports the host's own MAC.
func clearRouterARPConflicts(ctx context.Context, tx *sqlx.Tx, hostID uuid.UUID) error {
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM host_mac_conflicts WHERE host_id = $1 AND `+routerEndsConflictSQL,
		hostID, MACSourceRouterARP); err != nil {
		return sanitizeDBError("clear router arp mac conflicts", err)
	}
	return nil
}

// recordRouterARPConflict records mac, read from a gateway, as a MAC conflict
// on hostID with mac_source arp_router. A conflict on that MAC already
// recorded keeps its source: one seen locally stays local.
func recordRouterARPConflict(ctx context.Context, tx *sqlx.Tx, hostID uuid.UUID, mac, vendor string) error {
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO host_mac_conflicts (host_id, reported_mac, vendor, mac_source, first_seen, last_seen)
		VALUES ($1, $2::macaddr, NULLIF($3, ''), $4, NOW(), NOW())
		ON CONFLICT (host_id, reported_mac) DO UPDATE SET
			last_seen = NOW(),
			vendor    = COALESCE(NULLIF(EXCLUDED.vendor, ''), host_mac_conflicts.vendor)`,
		hostID, mac, vendor, MACSourceRouterARP); err != nil {
		return sanitizeDBError("record router arp mac conflict", err)
	}
	return nil
}
