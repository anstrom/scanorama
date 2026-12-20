package db

import (
	"context"
	"slices"
	"strings"

	"github.com/lib/pq"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

// Every MAC the merge may move or must check: the source's known MACs and
// those reported by its current addresses.
const mergeMACsSQL = `SELECT mac FROM (
		SELECT mac_address::text AS mac FROM device_known_macs WHERE device_id=$1
		UNION
		SELECT mac_address::text FROM hosts WHERE device_id=$1 AND retired_at IS NULL AND mac_address IS NOT NULL
	) m ORDER BY mac`

// prepare takes the remaining locks and checks the request against the
// locked state. Nothing is written yet.
func (m *deviceMerge) prepare(ctx context.Context) error {
	macs, err := m.lockMACs(ctx)
	if err != nil {
		return err
	}
	if err := m.lockHosts(ctx, macs); err != nil {
		return err
	}
	if m.state, err = loadDeviceMerge(ctx, m.tx, m.source, m.target); err != nil {
		return err
	}
	// A host can report a new MAC without touching the device rows. Every
	// MAC checked below must be one this merge holds.
	var current []string
	if err := m.tx.SelectContext(ctx, &current, mergeMACsSQL, m.source); err != nil {
		return sanitizeDBError("read merged MACs", err)
	}
	if !isSubset(current, macs) || m.state.EvidenceVersion != m.change.EvidenceVersion {
		return apierrors.ErrConflictWithReason(mergeResource, "devices changed, review again")
	}
	if len(m.state.Conflicts) > 0 {
		return apierrors.ErrConflictWithReason(mergeResource,
			"settings differ: "+strings.Join(m.state.Conflicts, ", "))
	}
	if err := m.checkAddresses(); err != nil {
		return err
	}
	if err := m.checkKeepSeparate(ctx); err != nil {
		return err
	}
	return m.checkMACs(ctx, current)
}

// MAC claims come after the device locks and before host locks, as in every
// other MAC writer. Take them one at a time in sorted order.
func (m *deviceMerge) lockMACs(ctx context.Context) ([]string, error) {
	var macs []string
	if err := m.tx.SelectContext(ctx, &macs, mergeMACsSQL, m.source); err != nil {
		return nil, sanitizeDBError("read merged MACs", err)
	}
	const claim = `SELECT ` + lockDeviceMAC + ` FROM (SELECT $1::macaddr::text AS mac) candidate`
	for _, mac := range macs {
		if _, err := m.tx.ExecContext(ctx, claim, mac); err != nil {
			return nil, sanitizeDBError("lock merged MAC", err)
		}
	}
	return macs, nil
}

// Lock both devices' current hosts and every current host sharing a claimed
// MAC, in ID order, as lockAddressOwners does for a single address.
func (m *deviceMerge) lockHosts(ctx context.Context, macs []string) error {
	const lock = `SELECT id FROM hosts
		WHERE retired_at IS NULL AND (device_id IN ($1,$3) OR mac_address = ANY($2::macaddr[]))
		ORDER BY id FOR NO KEY UPDATE`
	var locked []string
	if err := m.tx.SelectContext(ctx, &locked, lock, m.source, pq.Array(macs), m.target); err != nil {
		return sanitizeDBError("lock merged addresses", err)
	}
	return nil
}

func isSubset(items, of []string) bool {
	for _, item := range items {
		if !slices.Contains(of, item) {
			return false
		}
	}
	return true
}

// Each moving address needs a single-address IP and an open assignment to end.
func (m *deviceMerge) checkAddresses() error {
	for _, a := range m.state.Addresses {
		if a.StoredIP != "" {
			return apierrors.ErrConflictWithReason("host", "address prefix needs review")
		}
		if a.AssignmentID == nil {
			return apierrors.ErrConflictWithReason(mergeResource, "address assignment is missing, review again")
		}
	}
	return nil
}

// Respect an active Keep separate between the two sides. Each side is the
// device and every device merged into it, directly or not. Check dismissed
// suggestions, the latest suggestion decision for each host and device, and
// unsuperseded pair decisions by current address or by recorded owner.
const mergeKeepSeparateSQL = `WITH RECURSIVE side(device_id, s) AS (
		VALUES ($1::uuid, 0), ($2::uuid, 1)
		UNION
		SELECT m.source_device_id, side.s FROM device_merges m JOIN side ON m.target_device_id = side.device_id
	), cur AS (
		SELECT h.id AS host_id, side.s FROM hosts h JOIN side ON side.device_id = h.device_id
		WHERE h.retired_at IS NULL
	)
	SELECT EXISTS (
		SELECT 1 FROM cur JOIN device_suggestions ds ON ds.host_id = cur.host_id AND ds.dismissed
		JOIN side o ON o.device_id = ds.device_id AND o.s <> cur.s
	) OR EXISTS (
		SELECT 1 FROM cur
		JOIN LATERAL (
			SELECT DISTINCT ON (d.device_id) d.device_id, d.action FROM device_suggestion_decisions d
			WHERE d.host_id = cur.host_id ORDER BY d.device_id, d.decided_at DESC, d.suggestion_id DESC
		) latest ON latest.action = 'keep_separate'
		JOIN side o ON o.device_id = latest.device_id AND o.s <> cur.s
	) OR EXISTS (
		SELECT 1 FROM host_identity_decisions i
		JOIN cur a ON a.host_id = i.host_low JOIN cur b ON b.host_id = i.host_high
		WHERE i.action = 'keep_separate' AND i.superseded_at IS NULL AND a.s <> b.s
	) OR EXISTS (
		SELECT 1 FROM host_identity_decisions i
		JOIN side a ON a.device_id = i.device_low_before JOIN side b ON b.device_id = i.device_high_before
		WHERE i.action = 'keep_separate' AND i.superseded_at IS NULL AND a.s <> b.s
	)`

func (m *deviceMerge) checkKeepSeparate(ctx context.Context) error {
	var separate bool
	if err := m.tx.QueryRowContext(ctx, mergeKeepSeparateSQL, m.source, m.target).Scan(&separate); err != nil {
		return sanitizeDBError("check keep separate", err)
	}
	if separate {
		return apierrors.ErrConflictWithReason(mergeResource, "devices are kept separate")
	}
	return nil
}

// A MAC moves only when its owner is unambiguous: no device besides the two
// knows it, and no current address outside them reports it. That includes
// addresses with no device.
func (m *deviceMerge) checkMACs(ctx context.Context, macs []string) error {
	if len(macs) == 0 {
		return nil
	}
	const query = `SELECT EXISTS (SELECT 1 FROM unnest($3::text[]) AS c(mac) WHERE
		EXISTS (SELECT 1 FROM hosts WHERE mac_address = c.mac::macaddr AND retired_at IS NULL
			AND (device_id IS NULL OR device_id NOT IN ($1, $2)))
		OR EXISTS (SELECT 1 FROM device_known_macs WHERE mac_address = c.mac::macaddr
			AND device_id NOT IN ($1, $2)))`
	var shared bool
	if err := m.tx.QueryRowContext(ctx, query, m.source, m.target, pq.Array(macs)).Scan(&shared); err != nil {
		return sanitizeDBError("check merged MACs", err)
	}
	if shared {
		return apierrors.ErrConflictWithReason(mergeResource, "a MAC address is also used outside these devices")
	}
	return nil
}
