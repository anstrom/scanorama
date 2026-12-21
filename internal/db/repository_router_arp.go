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
}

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
		SELECT id, host(ip_address), COALESCE(mac_address::text, '')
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
		if err := rows.Scan(&c.ID, &c.IP, &c.MAC); err != nil {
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
// host hostID. A host with no MAC, or whose router MAC is replaced by one it
// is already known to have, gets mac with vendor and mac_source arp_router,
// and mac joins its known MACs; vendor replaces the stored one when it is
// not empty, and otherwise a vendor that belonged to a different MAC is
// cleared. A different, unknown MAC is recorded as a MAC conflict and the
// host is left alone: the address may have gone to another device. A host
// with a locally seen MAC, or that has left ip, is never changed.
func (r *HostRepository) SetRouterARPMAC(
	ctx context.Context, hostID uuid.UUID, ip, mac, vendor string,
) (RouterARPOutcome, error) {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return RouterARPUnchanged, sanitizeDBError("begin router arp update", err)
	}
	defer rollbackTx(tx)

	var current, source string
	var known bool
	err = tx.QueryRowContext(ctx, `
		SELECT COALESCE(h.mac_address::text, ''), COALESCE(h.mac_source, ''),
		       EXISTS(SELECT 1 FROM host_known_macs m WHERE m.host_id = h.id AND m.mac_address = $3::macaddr)
		FROM hosts h
		WHERE h.id = $1 AND h.ip_address = $2::inet AND NOT h.ip_vacated
		FOR UPDATE OF h`, hostID, ip, mac).Scan(&current, &source, &known)
	if stderrors.Is(err, sql.ErrNoRows) {
		return RouterARPUnchanged, nil
	}
	if err != nil {
		return RouterARPUnchanged, sanitizeDBError("lock host for router arp", err)
	}

	outcome := routerARPOutcome(current, source, mac, known)
	switch outcome {
	case RouterARPStored:
		err = storeRouterARPMAC(ctx, tx, hostID, mac, vendor)
	case RouterARPConflict:
		err = recordRouterARPConflict(ctx, tx, hostID, mac, vendor)
	default:
		return RouterARPUnchanged, nil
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
func routerARPOutcome(current, source, mac string, known bool) RouterARPOutcome {
	switch {
	case current == "":
		return RouterARPStored
	case source != MACSourceRouterARP, strings.EqualFold(current, mac):
		return RouterARPUnchanged
	case known:
		return RouterARPStored
	default:
		return RouterARPConflict
	}
}

func storeRouterARPMAC(ctx context.Context, tx *sqlx.Tx, hostID uuid.UUID, mac, vendor string) error {
	if _, err := tx.ExecContext(ctx, `
		UPDATE hosts SET
			vendor = CASE
				WHEN $3 <> '' THEN $3
				WHEN mac_address IS NULL THEN vendor
				ELSE NULL
			END,
			mac_address = $2::macaddr,
			mac_source  = $4
		WHERE id = $1`, hostID, mac, vendor, MACSourceRouterARP); err != nil {
		return sanitizeDBError("set router arp mac", err)
	}
	return upsertHostKnownMAC(ctx, tx, hostID, mac)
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
