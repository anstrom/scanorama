package db

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

// MergeHosts merges sourceID into targetID in one transaction and deletes
// sourceID. The rules are those of planMerge (host_merge_policy.go), applied to
// the two records as they are once both are locked. The locks last until the
// commit, so nothing the plan was made from changes before it is carried out.
//
// Lock order:
//
//  1. The two hosts, in ascending order of their ID, in one statement and before
//     anything else. A sighting by discovery (lockSightingHosts), changes of
//     group members and adding or setting tags lock the hosts they need in the
//     same order, so they wait for a merge or it waits for them. Who waited
//     looks again at what the other one committed.
//  2. The rows about the two hosts. A transaction that locks such a row and
//     then a host, if only through a foreign key, is out of order.
//  3. The rows that triggers on hosts keep for other hosts too: an address in
//     scan_address_changes, only when a host takes it or gives it up, and then
//     the host counts of the networks around the address.
//
// Only step 1 rules out a deadlock, and only between transactions that keep to
// it. Statements that update many hosts at once, such as MarkVacatedHostsGone,
// lock them in the order they find them. Step 3 is an order within a statement,
// not across a transaction. A merge changes the two hosts in turn, so it can lock
// an address for one while it holds networks for the other, and write MAC
// conflicts, which are of step 2, in between. Two merges that move hosts between
// the same two networks in opposite directions can therefore deadlock.
// PostgreSQL then ends one of the two, which leaves its hosts as they were.
func (r *HostRepository) MergeHosts(
	ctx context.Context, targetID, sourceID uuid.UUID,
) (*MergeHostResult, error) {
	if targetID == sourceID {
		return nil, apierrors.NewScanError(apierrors.CodeValidation, "cannot merge a host into itself")
	}

	tx, err := r.db.BeginTx(ctx)
	if err != nil {
		return nil, sanitizeDBError("begin merge hosts", err)
	}
	defer rollbackTx(tx)

	target, source, err := lockMergePair(ctx, tx, targetID, sourceID)
	if err != nil {
		return nil, err
	}

	// Before moving history or changing either host.
	plan, err := planMerge(target, source)
	if err != nil {
		return nil, err
	}

	if err := mergeHostDecisions(ctx, tx, target, source, &plan); err != nil {
		return nil, err
	}
	if err := mergeHostHistoryAndMACs(ctx, tx, target, source, plan.address); err != nil {
		return nil, err
	}
	if err := mergeHostChildTables(ctx, tx, targetID, sourceID); err != nil {
		return nil, err
	}
	if err := mergeHostIdentity(ctx, tx, target, source, plan.address); err != nil {
		return nil, err
	}
	if err := mergeHostFields(ctx, tx, target, source, plan); err != nil {
		return nil, err
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM hosts WHERE id = $1`, sourceID); err != nil {
		return nil, sanitizeDBError("delete merged source host", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, sanitizeDBError("commit merge hosts", err)
	}
	return &MergeHostResult{
		TargetHostID: targetID,
		SourceHostID: sourceID,
	}, nil
}

func lockMergePair(
	ctx context.Context, tx *sqlx.Tx, targetID, sourceID uuid.UUID,
) (target, source *mergeRecord, err error) {
	low, high := orderedUUIDs(targetID, sourceID)
	var records []mergeRecord
	if err := tx.SelectContext(ctx, &records, mergeRecordSQL+` ORDER BY id FOR UPDATE`, low, high); err != nil {
		return nil, nil, sanitizeDBError("lock hosts for merge", err)
	}
	for i := range records {
		switch records[i].ID {
		case targetID:
			target = &records[i]
		case sourceID:
			source = &records[i]
		}
	}
	if target == nil {
		return nil, nil, apierrors.ErrNotFoundWithID("host", targetID.String())
	}
	if source == nil {
		return nil, nil, apierrors.ErrNotFoundWithID("host", sourceID.String())
	}
	return target, source, nil
}

func mergeHostDecisions(
	ctx context.Context, tx *sqlx.Tx, target, source *mergeRecord, plan *mergePlan,
) error {
	if err := moveDecisions(ctx, tx, target.ID, source.ID); err != nil {
		return err
	}
	if target.HasProductAnswer || source.HasProductAnswer {
		// A single legacy confirmation cannot represent a dispute. Only use
		// the old fallback for hosts without a live hardware answer.
		const answered = `SELECT EXISTS (
			SELECT FROM identity_live_decisions l JOIN identity_decisions d ON d.id = l.decision_id
			WHERE l.host_id = $1 AND d.kind = 'hardware' AND d.action <> 'reject')`
		var replaced bool
		if err := tx.GetContext(ctx, &replaced, answered, target.ID); err != nil {
			return sanitizeDBError("check merged hardware decisions", err)
		}
		if replaced {
			plan.fields.product = mergeNeither
		}
	}
	return nil
}

func mergeHostHistoryAndMACs(
	ctx context.Context, tx *sqlx.Tx, target, source *mergeRecord, plan mergeAddressPlan,
) error {
	// Fold the source's history onto the target first. Only an address that
	// neither host has a row for then gets one, with the time of the merge:
	// that time must not replace what a sweep recorded for the other host at
	// an address the two share.
	const copyIPHistory = `
		INSERT INTO host_ip_history (host_id, ip_address, first_seen, last_seen, is_current)
		SELECT $1, ip_address, first_seen, last_seen, FALSE
		FROM host_ip_history
		WHERE host_id = $2
		ON CONFLICT (host_id, ip_address) DO UPDATE SET
			first_seen = LEAST(host_ip_history.first_seen, EXCLUDED.first_seen),
			last_seen  = GREATEST(host_ip_history.last_seen, EXCLUDED.last_seen)`
	if _, err := tx.ExecContext(ctx, copyIPHistory, target.ID, source.ID); err != nil {
		return sanitizeDBError("merge host ip history", err)
	}
	if err := ensureHostIPHistory(ctx, tx, target.ID, target.IP, !target.IPVacated); err != nil {
		return err
	}
	if err := ensureHostIPHistory(ctx, tx, target.ID, source.IP, false); err != nil {
		return err
	}

	// Before the source's MACs are copied, which may include some of these.
	if plan.forgetTargetMACs {
		if _, err := tx.ExecContext(ctx, `DELETE FROM host_known_macs WHERE host_id = $1`, target.ID); err != nil {
			return sanitizeDBError("clear former VIP MACs", err)
		}
	}

	if source.hasMAC() {
		if err := upsertHostKnownMAC(ctx, tx, target.ID, source.MAC.String); err != nil {
			return err
		}
	}
	const copyMACs = `
		INSERT INTO host_known_macs (host_id, mac_address, first_seen, last_seen)
		SELECT $1, mac_address, first_seen, last_seen
		FROM host_known_macs
		WHERE host_id = $2
		ON CONFLICT (host_id, mac_address) DO UPDATE SET
			first_seen = LEAST(host_known_macs.first_seen, EXCLUDED.first_seen),
			last_seen  = GREATEST(host_known_macs.last_seen, EXCLUDED.last_seen)`
	if _, err := tx.ExecContext(ctx, copyMACs, target.ID, source.ID); err != nil {
		return sanitizeDBError("merge host known macs", err)
	}
	return nil
}

// mergeHostChildTables moves the rows about source to target. Where a table can
// hold only one row for a key, such as a port, and both have one, target's stays
// and source's is deleted with it. That is so even when target takes source's
// address and its own row is about the address it leaves (#2160).
//
// What is retained of expired scans is combined instead, whichever host it is
// from (mergeRetainedStatements): the latest state of each port, the first scan
// and the latest timing.
func mergeHostChildTables(ctx context.Context, tx *sqlx.Tx, targetID, sourceID uuid.UUID) error {
	statements := []struct {
		name  string
		query string
	}{
		{
			name: "merge port scans",
			query: `UPDATE port_scans s SET host_id = $1
				WHERE s.host_id = $2 AND NOT EXISTS (
					SELECT 1 FROM port_scans t
					WHERE t.host_id = $1 AND t.job_id = s.job_id
					  AND t.port = s.port AND t.protocol = s.protocol
				)`,
		},
		{
			name: "merge certificates",
			query: `UPDATE certificates s SET host_id = $1
				WHERE s.host_id = $2 AND NOT EXISTS (
					SELECT 1 FROM certificates t WHERE t.host_id = $1 AND t.port = s.port
				)`,
		},
		{
			name: "merge port banners",
			query: `UPDATE port_banners s SET host_id = $1
				WHERE s.host_id = $2 AND NOT EXISTS (
					SELECT 1 FROM port_banners t
					WHERE t.host_id = $1 AND t.port = s.port AND t.protocol = s.protocol
				)`,
		},
		{
			name: "merge snmp data",
			query: `UPDATE host_snmp_data SET host_id = $1
				WHERE host_id = $2 AND NOT EXISTS (
					SELECT 1 FROM host_snmp_data WHERE host_id = $1
				)`,
		},
		{
			name: "merge scan timings",
			query: `UPDATE host_scan_timings s SET host_id = $1
				WHERE s.host_id = $2 AND NOT EXISTS (
					SELECT 1 FROM host_scan_timings t WHERE t.host_id = $1 AND t.job_id = s.job_id
				)`,
		},
		{
			name: "merge group memberships",
			query: `INSERT INTO host_group_members (group_id, host_id)
				SELECT group_id, $1 FROM host_group_members WHERE host_id = $2
				ON CONFLICT DO NOTHING`,
		},
		{name: "merge dns records", query: `UPDATE host_dns_records SET host_id = $1 WHERE host_id = $2`},
		{name: "merge host history", query: `UPDATE host_history SET host_id = $1 WHERE host_id = $2`},
		{name: "merge status events", query: `UPDATE host_status_events SET host_id = $1 WHERE host_id = $2`},
		{name: "merge timeout events", query: `UPDATE host_timeout_events SET host_id = $1 WHERE host_id = $2`},
		{name: "merge alert rules", query: `UPDATE alert_rules SET host_id = $1 WHERE host_id = $2`},
	}
	// Source's host_dismissed_duplicates rows cascade-delete with the source host,
	// and so do its MAC conflicts unless target takes its address.

	for _, stmt := range statements {
		if _, err := tx.ExecContext(ctx, stmt.query, targetID, sourceID); err != nil {
			return sanitizeDBError(stmt.name, err)
		}
	}
	for _, stmt := range mergeRetainedStatements {
		if _, err := tx.ExecContext(ctx, stmt.query, targetID, sourceID); err != nil {
			return sanitizeDBError(stmt.name, err)
		}
	}
	return nil
}

// mergedResponseTimesSQL is the part of the merge that combines the response
// times of the target t and the source s. The latest one is that of the host
// seen last, if it has one. The average is the mean of all counted ones; when
// neither host has any, both averages are from before they were counted, and the
// target keeps its own or takes the source's. LEAST and GREATEST ignore NULL.
const mergedResponseTimesSQL = `response_time_ms = CASE WHEN s.last_seen > t.last_seen
				THEN COALESCE(s.response_time_ms, t.response_time_ms)
				ELSE COALESCE(t.response_time_ms, s.response_time_ms) END,
			response_time_min_ms = LEAST(t.response_time_min_ms, s.response_time_min_ms),
			response_time_max_ms = GREATEST(t.response_time_max_ms, s.response_time_max_ms),
			response_time_count  = t.response_time_count + s.response_time_count,
			response_time_sum_ms = t.response_time_sum_ms + s.response_time_sum_ms,
			response_time_avg_ms = CASE WHEN t.response_time_count + s.response_time_count > 0
				THEN ROUND((t.response_time_sum_ms + s.response_time_sum_ms)::numeric
					/ (t.response_time_count + s.response_time_count))
				ELSE COALESCE(t.response_time_avg_ms, s.response_time_avg_ms) END`

// mergedPortScanSQL is the part of the merge that keeps the later port scan of
// the target t and the source s. GREATEST ignores NULL.
const mergedPortScanSQL = `last_port_scan_ports = CASE
				WHEN t.last_port_scan_at IS NULL OR s.last_port_scan_at > t.last_port_scan_at
				THEN s.last_port_scan_ports ELSE t.last_port_scan_ports END,
			last_port_scan_at = GREATEST(t.last_port_scan_at, s.last_port_scan_at)`

// mergeColumns are the columns that one record supplies whole, with the decision
// that says which. The columns of an entry belong together: they are never mixed.
var mergeColumns = []struct {
	from    func(*mergePlan) mergeSide
	columns []string
}{
	{func(p *mergePlan) mergeSide { return p.address.from },
		[]string{"ip_address", "status", "is_vip", "vip_reason", "timeout_count", "last_timeout_at"}},
	{func(p *mergePlan) mergeSide { return p.address.mac }, []string{"mac_address", "mac_source"}},
	{func(p *mergePlan) mergeSide { return p.address.vendor }, []string{"vendor"}},
	{func(p *mergePlan) mergeSide { return p.fields.hostname }, []string{"hostname", "hostname_source"}},
	{func(p *mergePlan) mergeSide { return p.fields.customName }, []string{"custom_name"}},
	{func(p *mergePlan) mergeSide { return p.fields.mdnsName }, []string{"mdns_name"}},
	{func(p *mergePlan) mergeSide { return p.fields.mdnsModel }, []string{"mdns_model"}},
	{func(p *mergePlan) mergeSide { return p.fields.mdnsOSXVersion }, []string{"mdns_osxvers"}},
	{func(p *mergePlan) mergeSide { return p.fields.os },
		[]string{"os_family", "os_name", "os_version", "os_confidence", "os_detected_at", "os_method",
			"os_details", "os_source"}},
	{func(p *mergePlan) mergeSide { return p.fields.hardware }, []string{"hardware_override"}},
	{func(p *mergePlan) mergeSide { return p.fields.deviceType },
		[]string{"device_type", "device_type_source", "device_type_confidence", "device_type_evidence"}},
	{func(p *mergePlan) mergeSide { return p.fields.product },
		[]string{"product_confirmation_status", "product_confirmation_id", "product_confirmation_model",
			"product_confirmation_reason", "product_confirmed_at"}},
}

// mergeHostSQL stores the merged host. It takes the target $1, the source $2,
// the tags $3, whether the target takes the source's address $4, and then a
// mergeSide for each entry of mergeColumns.
//
// Values that both records add to are combined here rather than in Go. Most are
// sums, extremes and a concatenation. The ports of the last scan and the latest
// response time are choices, but they follow a time that is combined next to
// them. PostgreSQL computes all of them on the stored values: microseconds, NULLs
// and numeric rounding stay exact, and no copy of them has to agree with other
// statements that maintain the same columns. For the same reason the rows of
// other tables move in set statements: which ones collide is up to their unique
// keys.
var mergeHostSQL = func() string {
	const combined = `
		UPDATE hosts t SET
			ip_vacated  = t.ip_vacated AND NOT $4::boolean,
			` + mergedPortScanSQL + `,
			ignore_scanning         = (t.ignore_scanning OR s.ignore_scanning),
			exclude_scheduled_scans = (t.exclude_scheduled_scans OR s.exclude_scheduled_scans),
			notes       = CASE
				WHEN COALESCE(t.notes, '') = '' THEN s.notes
				WHEN COALESCE(s.notes, '') = '' OR t.notes = s.notes THEN t.notes
				ELSE t.notes || E'\n\n' || s.notes
			END,
			tags = $3,
			first_seen      = LEAST(t.first_seen, s.first_seen),
			last_seen       = GREATEST(t.last_seen, s.last_seen),
			` + mergedObservationSQL + `,
			discovery_count = COALESCE(t.discovery_count, 0) + COALESCE(s.discovery_count, 0),
			` + mergedResponseTimesSQL
	const firstSide = 5 // the parameter of the first entry
	var query strings.Builder
	query.WriteString(combined)
	for i, group := range mergeColumns {
		for _, column := range group.columns {
			fmt.Fprintf(&query, `,
			%[1]s = CASE $%[2]d::text WHEN '%[3]s' THEN s.%[1]s WHEN '%[4]s' THEN t.%[1]s END`,
				column, firstSide+i, mergeSource, mergeTarget)
		}
	}
	query.WriteString(`
		FROM hosts s
		WHERE t.id = $1 AND s.id = $2`)
	return query.String()
}()

// mergeHostFields stores the merged host. The status trigger records any
// transition on it.
func mergeHostFields(
	ctx context.Context, tx *sqlx.Tx, target, source *mergeRecord, plan mergePlan,
) error {
	adopts := plan.address.adoptsSource()
	if adopts {
		// Two hosts cannot hold one address, not even within a statement.
		if _, err := tx.ExecContext(ctx, `UPDATE hosts SET ip_vacated = TRUE WHERE id = $1`, source.ID); err != nil {
			return sanitizeDBError("vacate source before ip transfer", err)
		}
	}
	args := []any{target.ID, source.ID, pq.Array(plan.tags), adopts}
	for _, group := range mergeColumns {
		args = append(args, group.from(&plan))
	}
	if _, err := tx.ExecContext(ctx, mergeHostSQL, args...); err != nil {
		return sanitizeDBError("merge host metadata", err)
	}
	return updateMergedAddresses(ctx, tx, target, source, adopts)
}

// updateMergedAddresses marks an address taken over from source as target's
// current one, with the MAC conflicts at it. Otherwise it drops target's
// conflict over the MAC address source had.
func updateMergedAddresses(
	ctx context.Context, tx *sqlx.Tx, target, source *mergeRecord, adoptSourceIP bool,
) error {
	if adoptSourceIP {
		if _, err := tx.ExecContext(ctx,
			`UPDATE host_ip_history SET is_current = (ip_address = $2::inet) WHERE host_id = $1`,
			target.ID, source.IP,
		); err != nil {
			return sanitizeDBError("mark adopted ip current", err)
		}
		return replaceMergedMACConflicts(ctx, tx, target.ID, source.ID)
	}

	if source.hasMAC() {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM host_mac_conflicts WHERE host_id = $1 AND reported_mac = $2::macaddr`,
			target.ID, source.MAC.String,
		); err != nil {
			return sanitizeDBError("clear resolved conflict on merge", err)
		}
	}
	return nil
}

// replaceMergedMACConflicts gives target the MAC conflicts of source, whose
// address it has taken over: a conflict says who else answered at an address.
// Target's own are about the address it left. A MAC that the merged host has or
// has had is no longer in dispute. Call it after the MACs have been merged.
func replaceMergedMACConflicts(ctx context.Context, tx *sqlx.Tx, targetID, sourceID uuid.UUID) error {
	if err := clearHostMACConflicts(ctx, tx, targetID); err != nil {
		return err
	}
	const moveUnresolved = `
		INSERT INTO host_mac_conflicts (host_id, reported_mac, vendor, mac_source, first_seen, last_seen)
		SELECT $1, c.reported_mac, c.vendor, c.mac_source, c.first_seen, c.last_seen
		FROM host_mac_conflicts c
		WHERE c.host_id = $2
		  AND NOT EXISTS (SELECT 1 FROM hosts h WHERE h.id = $1 AND h.mac_address = c.reported_mac)
		  AND NOT EXISTS (SELECT 1 FROM host_known_macs m
		                  WHERE m.host_id = $1 AND m.mac_address = c.reported_mac)`
	if _, err := tx.ExecContext(ctx, moveUnresolved, targetID, sourceID); err != nil {
		return sanitizeDBError("move host mac conflicts", err)
	}
	return nil
}

// ensureHostIPHistory gives the host a merge keeps a history row for an
// address of one of the two records, and marks the row current when asked.
// Unlike upsertHostIPHistory it leaves the times of a row that exists alone:
// they say when the host was seen at the address, and a merge is not a
// sighting. It is called after the source's history is folded in, so only an
// address neither record has a row for gets one with the time of the merge.
func ensureHostIPHistory(
	ctx context.Context, q sqlx.ExtContext, hostID uuid.UUID, ipStr string, isCurrent bool,
) error {
	const query = `
		INSERT INTO host_ip_history (host_id, ip_address, first_seen, last_seen, is_current)
		VALUES ($1, $2::inet, NOW(), NOW(), $3)
		ON CONFLICT (host_id, ip_address) DO UPDATE SET
			is_current = CASE WHEN EXCLUDED.is_current THEN TRUE ELSE host_ip_history.is_current END`
	if _, err := q.ExecContext(ctx, query, hostID, ipStr, isCurrent); err != nil {
		return sanitizeDBError("ensure host ip history", err)
	}
	return nil
}
