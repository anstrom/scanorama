package db

import (
	"context"

	"github.com/google/uuid"
	"github.com/lib/pq"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

// apply writes the checked merge. Host link changes end and start
// assignments through the assignment trigger. Observations, ended
// assignments, retired hosts and dismissed suggestions keep the source ID.
// The merge edge comes last: its trigger requires a source without current
// addresses or pending suggestions.
func (m *deviceMerge) apply(ctx context.Context, actor DecisionActor) error {
	if err := m.updateTarget(ctx); err != nil {
		return err
	}
	started, err := m.moveAddresses(ctx)
	if err != nil {
		return err
	}
	if err := m.moveKnownRecords(ctx); err != nil {
		return err
	}
	if err := m.clearSuggestions(ctx); err != nil {
		return err
	}
	correction, err := m.record(ctx, actor, started)
	if err != nil {
		return err
	}
	const edge = `INSERT INTO device_merges (source_device_id, target_device_id, correction_id) VALUES ($1, $2, $3)`
	_, err = m.tx.ExecContext(ctx, edge, m.source, m.target, correction)
	return sanitizeDBError("record device merge", err)
}

// The target keeps its name. Result already holds every target value.
func (m *deviceMerge) updateTarget(ctx context.Context) error {
	r := m.state.Result
	const update = `UPDATE devices SET notes=$2, tags=$3::text[],
		manual_device_type=$4, manual_device_type_reason=$5,
		manual_os_family=$6, manual_os_name=$7, manual_os_version=$8, manual_os_reason=$9,
		updated_at=NOW()
		WHERE id=$1`
	_, err := m.tx.ExecContext(ctx, update, m.target, r.Notes, pq.Array(r.Tags),
		r.ManualDeviceType, r.ManualDeviceTypeReason,
		r.ManualOSFamily, r.ManualOSName, r.ManualOSVersion, r.ManualOSReason)
	return sanitizeDBError("update merged device settings", err)
}

// moveAddresses relinks the locked current hosts and returns the assignment
// each one started, by host.
func (m *deviceMerge) moveAddresses(ctx context.Context) (map[uuid.UUID]uuid.UUID, error) {
	started := make(map[uuid.UUID]uuid.UUID, len(m.state.Addresses))
	if len(m.state.Addresses) == 0 {
		return started, nil
	}
	const link = `UPDATE hosts SET device_id=$1 WHERE device_id=$2 AND retired_at IS NULL`
	res, err := m.tx.ExecContext(ctx, link, m.target, m.source)
	if err != nil {
		return nil, sanitizeDBError("move merged addresses", err)
	}
	if n, err := res.RowsAffected(); err != nil || n != int64(len(m.state.Addresses)) {
		return nil, apierrors.ErrConflictWithReason(mergeResource, "addresses changed, review again")
	}
	hosts := make([]uuid.UUID, len(m.state.Addresses))
	for i, a := range m.state.Addresses {
		hosts[i] = a.HostID
	}
	const current = `SELECT host_id, id FROM device_address_assignments
		WHERE host_id = ANY($1::uuid[]) AND device_id=$2 AND ended_at IS NULL`
	rows, err := m.tx.QueryContext(ctx, current, pqUUIDs(hosts), m.target)
	if err != nil {
		return nil, sanitizeDBError("read merged assignments", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var host, assignment uuid.UUID
		if err := rows.Scan(&host, &assignment); err != nil {
			return nil, sanitizeDBError("read merged assignment", err)
		}
		started[host] = assignment
	}
	if err := rows.Err(); err != nil {
		return nil, sanitizeDBError("read merged assignments", err)
	}
	if len(started) != len(hosts) {
		return nil, apierrors.ErrConflictWithReason(mergeResource, "address assignment is missing, review again")
	}
	return started, nil
}

// Known MACs and names move under the MAC claims and device locks, keeping
// first and last seen. Each is unique, so the target cannot already hold one.
func (m *deviceMerge) moveKnownRecords(ctx context.Context) error {
	const macs = `UPDATE device_known_macs SET device_id=$1 WHERE device_id=$2`
	if _, err := m.tx.ExecContext(ctx, macs, m.target, m.source); err != nil {
		return sanitizeDBError("move merged MACs", err)
	}
	const names = `UPDATE device_known_names SET device_id=$1 WHERE device_id=$2`
	_, err := m.tx.ExecContext(ctx, names, m.target, m.source)
	return sanitizeDBError("move merged names", err)
}

// Pending suggestions for the source, and those proposing the target for a
// moved address, are settled by the merge. Dismissals stay as recorded.
func (m *deviceMerge) clearSuggestions(ctx context.Context) error {
	hosts := make([]uuid.UUID, len(m.state.Addresses))
	for i, a := range m.state.Addresses {
		hosts[i] = a.HostID
	}
	const pending = `DELETE FROM device_suggestions WHERE dismissed IS NOT TRUE
		AND (device_id=$1 OR (device_id=$2 AND host_id = ANY($3::uuid[])))`
	_, err := m.tx.ExecContext(ctx, pending, m.source, m.target, pqUUIDs(hosts))
	return sanitizeDBError("clear merged suggestions", err)
}

// record writes the correction and one row per moved address, ending the
// reviewed assignment and starting the target's.
func (m *deviceMerge) record(
	ctx context.Context, actor DecisionActor, started map[uuid.UUID]uuid.UUID,
) (uuid.UUID, error) {
	const insert = `INSERT INTO device_corrections
		(action, source_device_id, target_device_id, source_name, target_name, reason, basis_version,
		 actor_kind, api_key_id, oidc_issuer, oidc_subject)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NULLIF($9,'')::uuid, NULLIF($10,''), NULLIF($11,''))
		RETURNING id`
	var id uuid.UUID
	err := m.tx.QueryRowContext(ctx, insert, correctionMerge, m.source, m.target,
		m.state.Source.Name, m.state.Target.Name, m.change.Reason, m.change.EvidenceVersion,
		actor.Kind, actor.APIKeyID, actor.OIDCIssuer, actor.OIDCSubject).Scan(&id)
	if err != nil {
		return uuid.Nil, sanitizeDBError("record device merge correction", err)
	}
	const host = `INSERT INTO device_correction_hosts
		(correction_id, host_id, ip_address, ended_assignment_id, started_assignment_id)
		VALUES ($1, $2, $3::inet, $4, $5)`
	for _, a := range m.state.Addresses {
		_, err := m.tx.ExecContext(ctx, host, id, a.HostID, a.IPAddress, *a.AssignmentID, started[a.HostID])
		if err != nil {
			return uuid.Nil, sanitizeDBError("record merged address", err)
		}
	}
	return id, nil
}
