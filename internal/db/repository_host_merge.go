package db

import (
	"context"
	"database/sql"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

// MergeHosts merges sourceID into targetID in one transaction and deletes sourceID.
// Rows are locked in ascending UUID order, the order discovery locks the hosts of
// a sighting in, so the two do not deadlock over the pair.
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

	// Validate the exact union we will store while both rows are locked,
	// before moving history or changing either host.
	tags := NormalizeHostTags(slices.Concat(target.tags, source.tags))
	if err := checkHostTagLimits(nil, tags, false); err != nil {
		return nil, err
	}
	slices.Sort(tags)

	if err := mergeHostHistoryAndMACs(ctx, tx, target, source); err != nil {
		return nil, err
	}
	if err := mergeHostChildTables(ctx, tx, targetID, sourceID); err != nil {
		return nil, err
	}
	if err := mergeHostIdentity(ctx, tx, target, source); err != nil {
		return nil, err
	}
	if err := mergeHostScalarFields(ctx, tx, target, source, tags); err != nil {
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

type mergeHostRow struct {
	tags      pq.StringArray
	id        uuid.UUID
	ip        string
	ipVacated bool
	mac       sql.NullString
	status    string
	lastSeen  sql.NullTime
	isVIP     bool
}

// Keep the target's address unless it was vacated or a newer live record
// supersedes one that is not up. Ties and missing times do not establish recency.
func (target mergeHostRow) shouldAdoptIP(source mergeHostRow) bool {
	if source.ipVacated {
		return false
	}
	if target.ipVacated {
		return true
	}
	return target.status != HostStatusUp && source.status == HostStatusUp &&
		target.lastSeen.Valid && source.lastSeen.Valid && source.lastSeen.Time.After(target.lastSeen.Time)
}

// stopsFloating reports whether the merge moves target from a floating address
// to an ordinary one. Its MACs then name former backing nodes, not the host.
func (target mergeHostRow) stopsFloating(source mergeHostRow) bool {
	return target.isVIP && !source.isVIP && target.shouldAdoptIP(source)
}

func lockMergePair(
	ctx context.Context, tx *sqlx.Tx, targetID, sourceID uuid.UUID,
) (target, source mergeHostRow, err error) {
	low, high := orderedUUIDs(targetID, sourceID)
	const query = `
		SELECT id, host(ip_address), ip_vacated, mac_address::text, status, last_seen, is_vip, tags
		FROM hosts
		WHERE id IN ($1, $2)
		ORDER BY id
		FOR UPDATE`
	rows, err := tx.QueryContext(ctx, query, low, high)
	if err != nil {
		return target, source, sanitizeDBError("lock hosts for merge", err)
	}
	defer closeRows(rows)

	var foundTarget, foundSource bool
	for rows.Next() {
		var row mergeHostRow
		if err := rows.Scan(
			&row.id, &row.ip, &row.ipVacated, &row.mac, &row.status, &row.lastSeen, &row.isVIP, &row.tags,
		); err != nil {
			return target, source, fmt.Errorf("scan merge host: %w", err)
		}
		switch row.id {
		case targetID:
			target = row
			foundTarget = true
		case sourceID:
			source = row
			foundSource = true
		}
	}
	if err := rows.Err(); err != nil {
		return target, source, fmt.Errorf("iterate merge hosts: %w", err)
	}
	if !foundTarget {
		return target, source, apierrors.ErrNotFoundWithID("host", targetID.String())
	}
	if !foundSource {
		return target, source, apierrors.ErrNotFoundWithID("host", sourceID.String())
	}
	return target, source, nil
}

func mergeHostHistoryAndMACs(
	ctx context.Context, tx *sqlx.Tx, target, source mergeHostRow,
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
	if _, err := tx.ExecContext(ctx, copyIPHistory, target.id, source.id); err != nil {
		return sanitizeDBError("merge host ip history", err)
	}
	if err := ensureHostIPHistory(ctx, tx, target.id, target.ip, !target.ipVacated); err != nil {
		return err
	}
	if err := ensureHostIPHistory(ctx, tx, target.id, source.ip, false); err != nil {
		return err
	}

	// Before the source's MACs are copied, which may include some of these.
	if target.stopsFloating(source) {
		if _, err := tx.ExecContext(ctx, `DELETE FROM host_known_macs WHERE host_id = $1`, target.id); err != nil {
			return sanitizeDBError("clear former VIP MACs", err)
		}
	}

	if source.mac.Valid && source.mac.String != "" {
		if err := upsertHostKnownMAC(ctx, tx, target.id, source.mac.String); err != nil {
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
	if _, err := tx.ExecContext(ctx, copyMACs, target.id, source.id); err != nil {
		return sanitizeDBError("merge host known macs", err)
	}
	return nil
}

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

// mergedNamesSQL is the part of the merge that picks the hostname, together with
// its source, and the custom name of the target t or the source s. What neither
// host has becomes NULL. $5 is visibleNamePattern: a name it does not match
// counts as none.
const mergedNamesSQL = `hostname = CASE WHEN s.hostname_wins THEN s.hostname
				WHEN s.target_named THEN t.hostname END,
			hostname_source = CASE WHEN s.hostname_wins THEN s.hostname_source
				WHEN s.target_named THEN t.hostname_source END,
			custom_name = CASE WHEN t.custom_name ~ $5 THEN t.custom_name
				WHEN s.custom_name ~ $5 THEN s.custom_name END`

// releaseAdoptedAddress says whether target takes source's address, and if so
// releases it from source to satisfy the unique index. The floating flag belongs
// to the address: where either host has it, source's MAC also replaces target's.
func releaseAdoptedAddress(
	ctx context.Context, tx *sqlx.Tx, target, source mergeHostRow,
) (adoptIP, adoptMAC bool, err error) {
	if !target.shouldAdoptIP(source) {
		return false, false, nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE hosts SET ip_vacated = TRUE WHERE id = $1`, source.id); err != nil {
		return false, false, sanitizeDBError("vacate source before ip transfer", err)
	}
	return true, target.isVIP || source.isVIP, nil
}

// The status trigger records any transition on the kept host.
func mergeHostScalarFields(
	ctx context.Context, tx *sqlx.Tx, target, source mergeHostRow, tags []string,
) error {
	adoptSourceIP, adoptSourceMAC, err := releaseAdoptedAddress(ctx, tx, target, source)
	if err != nil {
		return err
	}

	const mergeRow = `
		UPDATE hosts t SET
			ip_address  = CASE WHEN $3 THEN s.ip_address ELSE t.ip_address END,
			ip_vacated  = CASE WHEN $3 THEN FALSE ELSE t.ip_vacated END,
			status      = CASE WHEN $3 THEN s.status ELSE t.status END,
			is_vip      = CASE WHEN $3 THEN s.is_vip ELSE t.is_vip END,
			vip_reason  = CASE WHEN $3 THEN s.vip_reason ELSE t.vip_reason END,
			timeout_count   = CASE WHEN $3 THEN s.timeout_count ELSE t.timeout_count END,
			last_timeout_at = CASE WHEN $3 THEN s.last_timeout_at ELSE t.last_timeout_at END,
			` + mergedNamesSQL + `, ` + mergedPortScanSQL + `,
			mdns_name   = COALESCE(NULLIF(t.mdns_name, ''), s.mdns_name),
			mdns_model = COALESCE(NULLIF(t.mdns_model, ''), s.mdns_model),
			mdns_osxvers = COALESCE(NULLIF(t.mdns_osxvers, ''), s.mdns_osxvers),
			mac_address = CASE WHEN $4 THEN s.mac_address ELSE COALESCE(t.mac_address, s.mac_address) END,
			mac_source  = CASE WHEN NOT $4 AND t.mac_address IS NOT NULL THEN t.mac_source ELSE s.mac_source END,
			vendor      = CASE WHEN $4 THEN s.vendor ELSE COALESCE(NULLIF(t.vendor, ''), s.vendor) END,
			device_id   = COALESCE(t.device_id, s.device_id),
			ignore_scanning         = (t.ignore_scanning OR s.ignore_scanning),
			exclude_scheduled_scans = (t.exclude_scheduled_scans OR s.exclude_scheduled_scans),
			notes       = CASE
				WHEN COALESCE(t.notes, '') = '' THEN s.notes
				WHEN COALESCE(s.notes, '') = '' OR t.notes = s.notes THEN t.notes
				ELSE t.notes || E'\n\n' || s.notes
			END,
			tags = $6,
			first_seen      = LEAST(t.first_seen, s.first_seen),
			last_seen       = GREATEST(t.last_seen, s.last_seen),
			` + mergedObservationSQL + `,
			discovery_count = COALESCE(t.discovery_count, 0) + COALESCE(s.discovery_count, 0),
			` + mergedResponseTimesSQL + `,
			-- The OS and the device type each move as a whole.
			os_family       = CASE WHEN s.os_wins THEN s.os_family ELSE t.os_family END,
			os_name         = CASE WHEN s.os_wins THEN s.os_name ELSE t.os_name END,
			os_version      = CASE WHEN s.os_wins THEN s.os_version ELSE t.os_version END,
			os_confidence   = CASE WHEN s.os_wins THEN s.os_confidence ELSE t.os_confidence END,
			os_detected_at  = CASE WHEN s.os_wins THEN s.os_detected_at ELSE t.os_detected_at END,
			os_method       = CASE WHEN s.os_wins THEN s.os_method ELSE t.os_method END,
			os_details      = CASE WHEN s.os_wins THEN s.os_details ELSE t.os_details END,
			os_source       = CASE WHEN s.os_wins THEN s.os_source ELSE t.os_source END,
			hardware_override = COALESCE(t.hardware_override, s.hardware_override),
			device_type = CASE WHEN s.type_wins THEN s.device_type ELSE t.device_type END,
			device_type_source = CASE WHEN s.type_wins THEN s.device_type_source ELSE t.device_type_source END,
			device_type_confidence = CASE WHEN s.type_wins
				THEN s.device_type_confidence ELSE t.device_type_confidence END,
			device_type_evidence = CASE WHEN s.type_wins THEN s.device_type_evidence ELSE t.device_type_evidence END,
			-- The user's product answer moves as a whole, and the target's wins.
			product_confirmation_status = COALESCE(t.product_confirmation_status, s.product_confirmation_status),
			product_confirmation_id = CASE WHEN t.product_confirmation_status IS NULL
				THEN s.product_confirmation_id ELSE t.product_confirmation_id END,
			product_confirmation_model = CASE WHEN t.product_confirmation_status IS NULL
				THEN s.product_confirmation_model ELSE t.product_confirmation_model END,
			product_confirmation_reason = CASE WHEN t.product_confirmation_status IS NULL
				THEN s.product_confirmation_reason ELSE t.product_confirmation_reason END,
			product_confirmed_at = CASE WHEN t.product_confirmation_status IS NULL
				THEN s.product_confirmed_at ELSE t.product_confirmed_at END
		FROM (
			-- The source's value wins when only the source's was set or confirmed
			-- by a user, or when neither was and the source's says more. On a tie
			-- the target keeps its own.
			WITH known AS (
				SELECT id,
					COALESCE(hostname ~ $5, FALSE) AS named,
					COALESCE(hostname_source = 'manual', FALSE) AS name_by_user,
					COALESCE(os_source IN ('manual', 'confirmed'), FALSE) AS os_by_user,
					COALESCE(device_type_source IN ('manual', 'confirmed'), FALSE) AS type_by_user,
					-- nmap can match a name without a class, which gives no family.
					CASE WHEN os_family <> '' THEN 4
						WHEN os_name <> '' THEN 3
						WHEN os_version <> '' THEN 2
						WHEN os_details NOT IN ('{}', '[]', 'null') THEN 1
						ELSE 0 END AS os_rank,
					CASE WHEN device_type NOT IN ('', 'unknown') THEN 3
						WHEN device_type = 'unknown'
							AND device_type_evidence NOT IN ('[]', '{}', 'null') THEN 2
						WHEN device_type = 'unknown' THEN 1
						ELSE 0 END AS type_rank
				FROM hosts WHERE id IN ($1, $2)
			)
			SELECT src.*,
				dk.named AS target_named,
				sk.named AND (NOT dk.named OR (sk.name_by_user AND NOT dk.name_by_user)) AS hostname_wins,
				NOT dk.os_by_user AND (sk.os_by_user OR sk.os_rank > dk.os_rank) AS os_wins,
				NOT dk.type_by_user AND (sk.type_by_user OR sk.type_rank > dk.type_rank) AS type_wins
			FROM hosts src JOIN known sk ON sk.id = src.id JOIN known dk ON dk.id = $1
			WHERE src.id = $2
		) s
		WHERE t.id = $1`
	args := []any{target.id, source.id, adoptSourceIP, adoptSourceMAC, visibleNamePattern, pq.Array(tags)}
	if _, err := tx.ExecContext(ctx, mergeRow, args...); err != nil {
		return sanitizeDBError("merge host metadata", err)
	}
	return updateMergedAddresses(ctx, tx, target, source, adoptSourceIP)
}

// updateMergedAddresses marks an address taken over from source as target's
// current one, with the MAC conflicts at it. Otherwise it drops target's
// conflict over the MAC address source had.
func updateMergedAddresses(
	ctx context.Context, tx *sqlx.Tx, target, source mergeHostRow, adoptSourceIP bool,
) error {
	if adoptSourceIP {
		if _, err := tx.ExecContext(ctx,
			`UPDATE host_ip_history SET is_current = (ip_address = $2::inet) WHERE host_id = $1`,
			target.id, source.ip,
		); err != nil {
			return sanitizeDBError("mark adopted ip current", err)
		}
		return replaceMergedMACConflicts(ctx, tx, target.id, source.id)
	}

	if source.mac.Valid && source.mac.String != "" {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM host_mac_conflicts WHERE host_id = $1 AND reported_mac = $2::macaddr`,
			target.id, source.mac.String,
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
