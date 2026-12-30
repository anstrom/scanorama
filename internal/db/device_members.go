package db

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

const deviceEligible = `NOT h.is_vip AND NOT h.ip_vacated
 AND h.kubernetes_role NOT IN ('cluster_address','service_address')
 AND COALESCE(h.device_type,'') NOT IN ('cluster_address','service_address')`

// Decisions belong to a host. Ownership periods qualify only observations.
// Each reply describes a set, including when its reporter is separated.
var deviceEdgesSQL = `
WITH decisions AS MATERIALIZED (
 SELECT m.host_id,m.device_id FROM device_members m JOIN hosts h ON h.id=m.host_id
 WHERE ` + deviceEligible + `
), pairs AS MATERIALIZED (` + interfacePairsSQL + `),
participants AS (
 SELECT reporter_id,peer_id AS id FROM pairs
 UNION SELECT reporter_id,reporter_id FROM pairs
)
SELECT host_id, first_value(host_id) OVER (PARTITION BY device_id ORDER BY host_id)
FROM decisions WHERE device_id IS NOT NULL
UNION ALL
SELECT id,first_value(id) OVER (PARTITION BY reporter_id ORDER BY id) FROM participants
WHERE NOT EXISTS (SELECT 1 FROM decisions WHERE device_id IS NULL AND host_id=id)`

type deviceGroups map[uuid.UUID][]uuid.UUID

// Build connected components once, independently of SQL row order. The
// lowest UUID identifies the list row, never the source of an answer.
func readDeviceGroups(ctx context.Context, tx *sqlx.Tx, window evidenceWindow) (deviceGroups, error) {
	rows, err := tx.QueryContext(ctx, deviceEdgesSQL, nil, window.since, window.until)
	if err != nil {
		return nil, sanitizeDBError("read device membership", err)
	}
	defer closeRows(rows)
	edges := make(map[uuid.UUID][]uuid.UUID)
	for rows.Next() {
		var a, b uuid.UUID
		if err := rows.Scan(&a, &b); err != nil {
			return nil, fmt.Errorf("scan device member: %w", err)
		}
		if a != b {
			edges[a] = append(edges[a], b)
			edges[b] = append(edges[b], a)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate device members: %w", err)
	}
	return components(edges), nil
}

func components(edges map[uuid.UUID][]uuid.UUID) deviceGroups {
	out := make(deviceGroups)
	for start := range edges {
		if _, ok := out[start]; ok {
			continue
		}
		members := []uuid.UUID{start}
		out[start] = nil
		for i := 0; i < len(members); i++ {
			for _, peer := range edges[members[i]] {
				if _, ok := out[peer]; !ok {
					members = append(members, peer)
					out[peer] = nil
				}
			}
		}
		slices.SortFunc(members, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
		for _, id := range members {
			out[id] = members
		}
	}
	return out
}

func (g deviceGroups) expand(ids []uuid.UUID) []uuid.UUID {
	seen := make(map[uuid.UUID]bool)
	var out []uuid.UUID
	for _, id := range ids {
		if seen[id] {
			continue
		}
		if members := g[id]; members != nil {
			out = append(out, members...)
			for _, member := range members {
				seen[member] = true
			}
		} else {
			out = append(out, id)
			seen[id] = true
		}
	}
	return out
}

// JoinHosts combines only explicit choices. Automatic edges can still expire.
func (r *HostRepository) JoinHosts(ctx context.Context, ids []uuid.UUID) error {
	const minimum = 2
	if len(deviceGroups(nil).expand(ids)) < minimum {
		return apierrors.NewScanError(apierrors.CodeValidation, "select at least two different hosts")
	}
	return r.changeDevice(ctx, ids, false, false)
}

// SeparateHost removes one address or separates every address on its device.
func (r *HostRepository) SeparateHost(ctx context.Context, id uuid.UUID, all bool) error {
	return r.changeDevice(ctx, []uuid.UUID{id}, true, all)
}

func (r *HostRepository) changeDevice(ctx context.Context, ids []uuid.UUID, separate, all bool) error {
	tx, err := r.db.BeginTx(ctx)
	if err != nil {
		return sanitizeDBError("begin device edit", err)
	}
	defer rollbackTx(tx)
	selected := ids
	if separate && all {
		groups, err := readDeviceGroups(ctx, tx, r.db.evidenceWindow(InventoryTime(ctx)))
		if err != nil {
			return err
		}
		selected = groups.expand(ids)
	}
	if err := lockDeviceHosts(ctx, tx, selected); err != nil {
		return err
	}
	if separate {
		groups, err := readDeviceGroups(ctx, tx, r.db.evidenceWindow(InventoryTime(ctx)))
		if err != nil {
			return err
		}
		if len(groups[ids[0]]) == 0 || (all && !slices.Equal(groups[ids[0]], selected)) {
			return apierrors.NewScanError(apierrors.CodeValidation, "device changed or already separate")
		}
	}
	if err := saveMembership(ctx, tx, selected, separate); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return sanitizeDBError("commit device edit", err)
	}
	return nil
}

// Lock host IDs first, just as merge and delete do. Serialize the short
// membership edit afterwards, without locking automatic peers.
func lockDeviceHosts(ctx context.Context, tx *sqlx.Tx, ids []uuid.UUID) error {
	var locked []uuid.UUID
	if err := tx.SelectContext(ctx, &locked,
		`SELECT id FROM hosts WHERE id=ANY($1::uuid[]) ORDER BY id FOR UPDATE`, pq.Array(ids)); err != nil {
		return sanitizeDBError("lock device hosts", err)
	}
	if len(locked) != len(ids) {
		return apierrors.NewScanError(apierrors.CodeNotFound, "host not found")
	}
	return lockMembership(ctx, tx)
}

func lockMembership(ctx context.Context, tx *sqlx.Tx) error {
	if _, err := tx.ExecContext(ctx,
		`SELECT pg_advisory_xact_lock('device_members'::regclass::oid::bigint)`); err != nil {
		return sanitizeDBError("lock device membership", err)
	}
	return nil
}

func saveMembership(ctx context.Context, tx *sqlx.Tx, ids []uuid.UUID, separate bool) error {
	var device *uuid.UUID
	if !separate {
		device = new(uuid.New())
		if _, err := tx.ExecContext(ctx, `UPDATE device_members SET device_id=$2
 WHERE device_id IN (SELECT device_id FROM device_members WHERE host_id=ANY($1::uuid[]))`,
			pq.Array(ids), device); err != nil {
			return sanitizeDBError("combine joined hosts", err)
		}
	}
	result, err := tx.ExecContext(ctx, `
 INSERT INTO device_members(host_id,device_id)
 SELECT h.id,$2::uuid FROM hosts h WHERE h.id=ANY($1::uuid[]) AND `+deviceEligible+`
 ON CONFLICT(host_id) DO UPDATE SET device_id=excluded.device_id,decided_at=excluded.decided_at`, pq.Array(ids), device)
	if err != nil {
		return sanitizeDBError("save device membership", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("count device members: %w", err)
	}
	if count != int64(len(ids)) {
		return apierrors.NewScanError(apierrors.CodeValidation, "select current, non-floating device addresses")
	}
	return nil
}

// Keep the survivor's explicit choice, including a separation. Only inherit
// a choice when the survivor has none. Two joins unite both manual groups.
func mergeDevice(ctx context.Context, tx *sqlx.Tx, target, source uuid.UUID) error {
	if err := lockMembership(ctx, tx); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `WITH choices AS MATERIALIZED (
 SELECT * FROM device_members WHERE host_id IN ($1,$2)
), winner AS (
 SELECT device_id,decided_at FROM choices ORDER BY (host_id=$1) DESC LIMIT 1
), peers AS (
 UPDATE device_members m SET device_id=w.device_id FROM winner w
 WHERE w.device_id IS NOT NULL AND m.host_id NOT IN ($1,$2)
 AND m.device_id IN (SELECT device_id FROM choices)
)
INSERT INTO device_members(host_id,device_id,decided_at)
SELECT $1, device_id,decided_at FROM winner
ON CONFLICT(host_id) DO UPDATE SET device_id=excluded.device_id,decided_at=excluded.decided_at`, target, source)
	if err != nil {
		return sanitizeDBError("merge device choices", err)
	}
	return nil
}
