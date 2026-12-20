package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"net"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
)

// Only the local engine has the full result set before the first write.
// A standalone report has no way to rule out a second reply in this run.
type localSweep struct {
	cidr      string
	excluded  ExclusionList
	addresses map[string]int
	macs      map[string]int
	reports   map[string][sha256.Size]byte
}

// WithLocalSweep returns a repository scoped to one complete local run.
// Count all replies, even ones that may later fail to save. Bind eligibility
// to the exact normalized report so a different run cannot reuse the batch.
func (r *DiscoveryRepository) WithLocalSweep(
	cidr string, excluded ExclusionList, reports []DiscoveredHost,
) *DiscoveryRepository {
	b := &localSweep{cidr: cidr, excluded: excluded, addresses: make(map[string]int), macs: make(map[string]int),
		reports: make(map[string][sha256.Size]byte)}
	for i := range reports {
		h := reports[i]
		if h.RunID != reports[0].RunID || h.normalizeLocal() != nil {
			return NewDiscoveryRepository(r.db)
		}
		b.addresses[h.IPAddress]++
		if h.MACAddress != "" {
			b.macs[h.MACAddress]++
			b.reports[h.IPAddress] = h.localDigest()
		}
	}
	return &DiscoveryRepository{db: r.db, sweep: b}
}

func (run localDiscoveryRun) canMatch(h DiscoveredHost) bool {
	// The local XML timestamp has second precision. Accept the start
	// second, but never round an earlier subsecond timestamp up.
	beforeStart := h.ObservedAt.Before(run.start) && !h.ObservedAt.Equal(run.start.Truncate(time.Second))
	b := run.sweep
	if b == nil || run.source.networkID == nil || b.cidr != run.source.cidr ||
		h.DiscoveryResponse != DiscoveryResponseARP || beforeStart ||
		b.addresses[h.IPAddress] != 1 || b.macs[h.MACAddress] != 1 ||
		b.reports[h.IPAddress] != h.localDigest() || b.excluded.Contains(net.ParseIP(h.IPAddress)) {
		return false
	}
	// Private interfaces and virtual gateway addresses can move independently
	// of a device. Only normalized individual Ethernet addresses reach here.
	const localBit = 2
	mac, err := net.ParseMAC(h.MACAddress)
	if err != nil || mac[0]&localBit != 0 {
		return false
	}
	for _, prefix := range []string{
		"00:00:5e:00:01:", "00:00:5e:00:02:", // VRRP
		"00:00:0c:07:ac:", "00:00:0c:9f:f", "00:05:73:a0:0", // HSRP
		"00:07:b4:00:", "00:07:b4:01:", "00:07:b4:02:", "00:07:b4:03:", // GLBP
	} {
		if strings.HasPrefix(h.MACAddress, prefix) {
			return false
		}
	}
	return true
}

type deviceMove struct {
	device, assignment, run uuid.UUID
}

// Discovery's tentative insert already holds the network count lock. A
// competing owner update may need it, so never wait on its host or MAC.
// A busy claim leaves the new address unassigned.
func (run localDiscoveryRun) match(
	ctx context.Context, tx *sqlx.Tx, h DiscoveredHost, id uuid.UUID,
) (*deviceMove, error) {
	if !run.canMatch(h) {
		return nil, nil
	}
	const lock = `SELECT h.id,host(h.ip_address),d.id,
        pg_try_advisory_xact_lock(hashtext('scanorama:device-mac'),hashtext($1::macaddr::text))
        FROM device_known_macs m JOIN devices d ON d.id=m.device_id
        JOIN hosts h ON h.device_id=d.id AND h.mac_address=m.mac_address
        WHERE m.mac_address=$1 AND h.retired_at IS NULL
        LIMIT 1 FOR KEY SHARE OF d SKIP LOCKED FOR NO KEY UPDATE OF h,m SKIP LOCKED`
	var source uuid.UUID
	var ip string
	var claimed bool
	var move deviceMove
	err := tx.QueryRowContext(ctx, lock, h.MACAddress).Scan(&source, &ip, &move.device, &claimed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, sanitizeDBError("lock prior device assignment", err)
	}
	if !claimed || run.sweep.addresses[ip] != 0 || run.sweep.excluded.Contains(net.ParseIP(ip)) {
		return nil, nil
	}
	// Read again under the locks. Only the unique prior owner can supply
	// evidence. A match never closes or changes that owner's address.
	err = tx.QueryRowContext(ctx, moveEvidenceSQL, source, move.device, h.MACAddress, id, h.IPAddress,
		run.source.networkID, run.source.cidr, run.start, h.ObservedAt, h.RunID).Scan(&move.assignment, &move.run)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, sanitizeDBError("check device move evidence", err)
	}
	return &move, nil
}

func (run localDiscoveryRun) recordCreation(
	ctx context.Context, tx *sqlx.Tx, h DiscoveredHost, report MACEnrichmentReport,
) error {
	move, err := run.match(ctx, tx, h, report.HostID)
	if err != nil {
		return err
	}
	if move == nil {
		return report.saveDiscoverySighting(ctx, tx, run.source, nil, true, nil)
	}
	var assignment uuid.UUID
	const link = "UPDATE hosts SET device_id=$1 WHERE id=$2 AND device_id IS NULL AND retired_at IS NULL"
	if _, err = tx.ExecContext(ctx, link, move.device, report.HostID); err != nil {
		return sanitizeDBError("link new address", err)
	}
	const current = "SELECT id FROM device_address_assignments WHERE host_id=$1 AND device_id=$2 AND ended_at IS NULL"
	if err = tx.QueryRowContext(ctx, current, report.HostID, move.device).Scan(&assignment); err != nil {
		return sanitizeDBError("read new device assignment", err)
	}
	if err := report.recordOwnedMAC(ctx, tx, &move.device); err != nil {
		return err
	}
	if err := report.saveDiscoverySighting(ctx, tx, run.source, &move.device, true, nil); err != nil {
		return err
	}
	const save = `INSERT INTO device_assignment_evidence
        (assignment_id,prior_assignment_id,run_id,prior_run_id,reason)
        VALUES ($1,$2,$3,$4,'discovery_mac_match')`
	_, err = tx.ExecContext(ctx, save, assignment, move.assignment, h.RunID, move.run)
	return sanitizeDBError("record device move evidence", err)
}
