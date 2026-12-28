package db

import (
	"context"
	"database/sql"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"net"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"

	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/macidentity"
	"github.com/anstrom/scanorama/internal/oui"
)

// GetHostIPHistory returns all IPs observed for a host, current first then newest.
func (r *HostRepository) GetHostIPHistory(
	ctx context.Context, hostID uuid.UUID,
) ([]HostIPHistoryEntry, error) {
	if err := r.ensureHostExists(ctx, hostID); err != nil {
		return nil, err
	}

	const query = `
		SELECT id, host_id, host(ip_address) AS ip_address, first_seen, last_seen, is_current
		FROM host_ip_history
		WHERE host_id = $1
		ORDER BY is_current DESC, last_seen DESC, id DESC`

	entries := make([]HostIPHistoryEntry, 0)
	if err := r.db.SelectContext(ctx, &entries, query, hostID); err != nil {
		return nil, sanitizeDBError("get host ip history", err)
	}
	return entries, nil
}

// GetHostMACConflicts returns all unresolved MAC conflicts recorded for a host.
func (r *HostRepository) GetHostMACConflicts(
	ctx context.Context, hostID uuid.UUID,
) ([]HostMACConflict, error) {
	if err := r.ensureHostExists(ctx, hostID); err != nil {
		return nil, err
	}

	const query = `
		SELECT host_id, reported_mac::text AS reported_mac, vendor, first_seen, last_seen
		FROM host_mac_conflicts
		WHERE host_id = $1
		ORDER BY last_seen DESC, reported_mac`

	conflicts := make([]HostMACConflict, 0)
	if err := r.db.SelectContext(ctx, &conflicts, query, hostID); err != nil {
		return nil, sanitizeDBError("get host mac conflicts", err)
	}
	return conflicts, nil
}

// ResolveHostMACConflict resolves a pending MAC conflict for hostID.
//
//   - same_host: updates the host's MAC and vendor, records the MAC in
//     host_known_macs, and deletes the conflict row. A MAC with no known
//     vendor clears the vendor of the MAC it replaces.
//   - new_host: vacates the incumbent host (status='gone', ip_vacated=true),
//     creates a new host at that IP with the reported MAC/vendor, records its
//     initial IP/MAC history, and deletes the conflict row.
//
// Either way the host given the MAC takes the conflict's mac_source: who
// reported the MAC, not how the incumbent learned its own.
func (r *HostRepository) ResolveHostMACConflict(
	ctx context.Context, hostID uuid.UUID, rawMAC, action string,
) (*ResolveMACConflictResult, error) {
	mac, err := normalizeMACParam(rawMAC)
	if err != nil {
		return nil, err
	}
	if action != MACConflictActionSameHost && action != MACConflictActionNewHost {
		return nil, apierrors.NewScanError(
			apierrors.CodeValidation, "action must be 'same_host' or 'new_host'")
	}

	tx, err := r.db.BeginTx(ctx)
	if err != nil {
		return nil, sanitizeDBError("begin resolve mac conflict", err)
	}
	defer rollbackTx(tx)

	var ipStr string
	var vacated bool
	var oldMAC sql.NullString
	const lockHost = `
		SELECT host(ip_address), ip_vacated, mac_address::text
		FROM hosts
		WHERE id = $1
		FOR UPDATE`
	err = tx.QueryRowContext(ctx, lockHost, hostID).Scan(&ipStr, &vacated, &oldMAC)
	if stderrors.Is(err, sql.ErrNoRows) {
		return nil, apierrors.ErrNotFoundWithID("host", hostID.String())
	}
	if err != nil {
		return nil, sanitizeDBError("lock host for conflict resolution", err)
	}

	// The conflict's source says who reported the MAC, and so where the host
	// learned it once accepted. Conflicts from before sources were recorded
	// were all seen locally.
	var conflictVendor sql.NullString
	var source string
	const lockConflict = `
		SELECT vendor, COALESCE(mac_source, $3)
		FROM host_mac_conflicts
		WHERE host_id = $1 AND reported_mac = $2::macaddr
		FOR UPDATE`
	err = tx.QueryRowContext(ctx, lockConflict, hostID, mac, MACSourceARP).Scan(&conflictVendor, &source)
	if stderrors.Is(err, sql.ErrNoRows) {
		return nil, apierrors.NewScanError(apierrors.CodeNotFound, "MAC conflict not found")
	}
	if err != nil {
		return nil, sanitizeDBError("lock mac conflict", err)
	}

	vendor := strings.TrimSpace(conflictVendor.String)
	if vendor == "" {
		vendor = oui.VendorFor(mac)
	}

	reported := reportedMAC{mac: mac, vendor: vendor, source: source}
	var result *ResolveMACConflictResult
	if action == MACConflictActionSameHost {
		result, err = applySameHostResolution(ctx, tx, hostID, reported, oldMAC)
	} else {
		result, err = applyNewHostResolution(ctx, tx, hostID, ipStr, vacated, reported)
	}
	if err != nil {
		return nil, err
	}

	if _, err := tx.ExecContext(ctx,
		`DELETE FROM host_mac_conflicts WHERE host_id = $1 AND reported_mac = $2::macaddr`,
		hostID, mac,
	); err != nil {
		return nil, sanitizeDBError("delete resolved mac conflict", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, sanitizeDBError("commit mac conflict resolution", err)
	}
	return result, nil
}

// reportedMAC is the MAC of a conflict being resolved: its vendor, empty when
// unknown, and its mac_source, who reported it.
type reportedMAC struct {
	mac, vendor, source string
}

func applySameHostResolution(
	ctx context.Context, tx *sqlx.Tx, hostID uuid.UUID, reported reportedMAC, oldMAC sql.NullString,
) (*ResolveMACConflictResult, error) {
	mac := reported.mac
	if oldMAC.Valid && oldMAC.String != "" {
		if err := upsertHostKnownMAC(ctx, tx, hostID, oldMAC.String); err != nil {
			return nil, err
		}
	}
	const updateHost = `
		UPDATE hosts
		SET mac_address = $2::macaddr,
		    mac_source  = $4,
		    -- The old MAC's vendor does not name the new one.
		    vendor      = CASE
		        WHEN $3 <> '' THEN $3
		        WHEN mac_address IS NULL THEN vendor
		        ELSE NULL
		    END
		WHERE id = $1`
	if _, err := tx.ExecContext(ctx, updateHost, hostID, mac, reported.vendor, reported.source); err != nil {
		return nil, sanitizeDBError("update host mac from conflict", err)
	}
	if err := upsertHostKnownMAC(ctx, tx, hostID, mac); err != nil {
		return nil, err
	}
	return &ResolveMACConflictResult{
		Action: MACConflictActionSameHost,
		HostID: hostID,
	}, nil
}

func applyNewHostResolution(
	ctx context.Context, tx *sqlx.Tx, hostID uuid.UUID, ipStr string, vacated bool, reported reportedMAC,
) (*ResolveMACConflictResult, error) {
	mac := reported.mac
	if vacated {
		return nil, apierrors.ErrConflictWithReason("host", "host IP was already vacated")
	}

	// Refuse to create a duplicate host if another host already owns this MAC.
	var existingOwner uuid.UUID
	const findExistingOwner = `
		SELECT h.id
		FROM hosts h
		WHERE h.id <> $1 AND NOT h.is_vip
		  AND (h.mac_address = $2::macaddr
		       OR EXISTS (SELECT 1 FROM host_known_macs m WHERE m.host_id = h.id AND m.mac_address = $2::macaddr))
		ORDER BY h.id
		LIMIT 1`
	err := tx.QueryRowContext(ctx, findExistingOwner, hostID, mac).Scan(&existingOwner)
	if err == nil {
		return nil, apierrors.ErrConflictWithReason("host",
			fmt.Sprintf("MAC %s already belongs to host %s; inspect or merge that host instead", mac, existingOwner))
	}
	if !stderrors.Is(err, sql.ErrNoRows) {
		return nil, sanitizeDBError("check existing mac owner", err)
	}

	const vacateOld = `
		UPDATE hosts
		SET status = $2, ip_vacated = TRUE
		WHERE id = $1`
	if _, err := tx.ExecContext(ctx, vacateOld, hostID, HostStatusGone); err != nil {
		return nil, sanitizeDBError("vacate incumbent host", err)
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE host_ip_history SET is_current = FALSE WHERE host_id = $1 AND is_current`,
		hostID,
	); err != nil {
		return nil, sanitizeDBError("close incumbent ip history", err)
	}

	var newHostID uuid.UUID
	// The conflict is a sighting by discovery unless a router reported the MAC.
	const createNew = `
		INSERT INTO hosts (ip_address, mac_address, mac_source, vendor, status, first_seen, last_seen, discovery_count)
		VALUES ($1::inet, $2::macaddr, $5::text, NULLIF($3, ''), $4, NOW(), NOW(),
		        CASE WHEN $5::text = 'arp' THEN 1 ELSE 0 END)
		RETURNING id`
	err = tx.QueryRowContext(ctx, createNew, ipStr, mac, reported.vendor, HostStatusUp, reported.source).
		Scan(&newHostID)
	if err != nil {
		return nil, sanitizeDBError("create replacement host", err)
	}
	if err := upsertHostIPHistory(ctx, tx, newHostID, ipStr, true); err != nil {
		return nil, err
	}
	if err := upsertHostKnownMAC(ctx, tx, newHostID, mac); err != nil {
		return nil, err
	}

	return &ResolveMACConflictResult{
		Action:    MACConflictActionNewHost,
		HostID:    hostID,
		NewHostID: &newHostID,
	}, nil
}

// notVirtualRouterMACSQL holds for a column named mac that is not a first-hop
// redundancy MAC, which floats between devices. It is built from the prefixes
// macidentity.VirtualRouterProtocol recognizes, so the two cannot differ.
var notVirtualRouterMACSQL = func() string {
	prefixes := macidentity.VirtualRouterPrefixes()
	conditions := make([]string, 0, len(prefixes))
	for _, prefix := range prefixes {
		conditions = append(conditions, "mac::text NOT LIKE '"+prefix+"%'")
	}
	return strings.Join(conditions, " AND ")
}()

// hostDuplicateQuery lists the hosts that may be other records of the host $1.
// The case it exists for is a device that changed its address or its MAC: its
// old record stopped being seen when the new one appeared.
//
// Two hosts are a pair when they share a signal: a globally administered
// unicast non-FHRP MAC (current or former), a normalized mDNS/PTR name, an SSH
// host key fingerprint or a TLS certificate. A value that many hosts have is
// not a signal: a name counts when exactly one other host has it (factory
// default names), a MAC, key or certificate when at most two others have it
// (proxy-ARP, wildcard certificates, keys and certificates of an image or a
// product). Two others leave room for a device that changed twice. VIP pairs
// are excluded for every signal because VIPs also serve their backing nodes'
// TLS certificates and SSH keys, and so are pairs in host_dismissed_duplicates.
//
// A pair seen during the same period is two things that answered at once, so it
// is not listed, however many names, keys and certificates it shares: those can
// be copied. It is listed only when both hosts have the same MAC now and that
// MAC is a signal. A former MAC does not do that, as a dock or an adapter moves
// between machines, and a missing MAC changes nothing.
//
// A period runs from first_seen to the last time the host is known to have
// answered, and periods that only touch are not the same period. When that was
// is stored, not worked out from last_seen (see host_observation.go):
//
//   - A host whose observations account for everything recorded about it ends
//     at last_observed_at. A scan that stores its result a day late, a PTR
//     record that outlives the device and a merge do not move that time.
//   - A host with last_unobserved_seen_at set has been recorded as seen without
//     an observation behind it: every host from before these columns until it
//     is next observed, one a user added, one from a resolved MAC conflict. It
//     ends at last_seen, the widest it can have been present. When either host
//     of a pair is such a host, both are read that way: what is not known
//     about one cannot show that the two were never up together.
//
// The time a host was marked gone does not end a period. An observed host was
// not observed after it, and for the others it would end the period too early
// after a merge into a gone host (#1965).
//
// A record a scan created can have an end before its start: the host answered
// at the time the scan gives, and first_seen is when the result was stored. It
// is then in the same period as a host seen before that answer and after that
// first_seen, and as no other.
var hostDuplicateQuery = `
	WITH my_macs(mac) AS MATERIALIZED (
		SELECT mac FROM (
			SELECT mac_address AS mac FROM hosts WHERE id = $1 AND mac_address IS NOT NULL
			UNION
			SELECT mac_address AS mac FROM host_known_macs WHERE host_id = $1
		) raw_macs
		WHERE mac NOT IN ('00:00:00:00:00:00', 'ff:ff:ff:ff:ff:ff')
		  AND substr(mac::text, 2, 1) IN ('0', '4', '8', 'c')
		  AND ` + notVirtualRouterMACSQL + `
	),
	my_names(val) AS MATERIALIZED (
		SELECT val FROM (
			SELECT lower(rtrim(btrim(mdns_name), '.')) AS val FROM hosts
			WHERE id = $1 AND mdns_name IS NOT NULL
			UNION
			SELECT lower(rtrim(btrim(value), '.')) AS val FROM host_dns_records
			WHERE host_id = $1 AND record_type = 'PTR'
		) raw_names
		WHERE val NOT IN ('', 'localhost', 'unknown', 'localhost.localdomain')
		  AND val !~ '[[:space:]*:]|^[0-9.]+$'
	),
	my_ssh(val) AS MATERIALIZED (
		SELECT DISTINCT fp FROM (
			SELECT COALESCE(
				substring(token FROM '^(SHA256:[A-Za-z0-9+/]{43})=?$'),
				'MD5:' || substring(lower(token) FROM '^(?:md5:)?((?:[0-9a-f]{2}:){15}[0-9a-f]{2})$')
			) AS fp
			FROM (
				SELECT substring(btrim(ssh_key_fingerprint) FROM
					'^(?:[0-9]+[[:space:]]+)?([^[:space:]]+)(?:[[:space:]]+[(][A-Za-z0-9@._+-]+[)])?$') AS token
				FROM port_banners
				WHERE host_id = $1 AND ssh_key_fingerprint IS NOT NULL
			) t
		) parsed
		WHERE fp IS NOT NULL
	),
	-- Require the complete DNS SAN set. A shared service alias alone
	-- must not make different node certificates look identical.
	cert_ids(host_id, val) AS NOT MATERIALIZED (
		SELECT c.host_id, format('CN=%s%s; issuer=%s; %s..%s', btrim(c.subject_cn),
			CASE WHEN dns.names IS NOT NULL THEN '; SAN=' || dns.names ELSE '' END,
			btrim(c.issuer), c.not_before AT TIME ZONE 'UTC', c.not_after AT TIME ZONE 'UTC')
		FROM certificates c
		CROSS JOIN LATERAL (
			SELECT string_agg(DISTINCT name, ',' ORDER BY name) AS names,
				bool_or(name !~ '^[*][.]' AND name NOT IN ('localhost', 'unknown', 'localhost.localdomain')) AS concrete
			FROM (
				SELECT lower(rtrim(btrim(san), '.')) AS name FROM unnest(c.sans) AS san
			) normalized
			WHERE name ~ '^([*][.])?[a-z0-9_-]+([.][a-z0-9_-]+)*$' AND name !~ '^[0-9.]+$'
		) dns
		WHERE ((c.subject_cn ~ '[^[:space:]]' AND btrim(c.subject_cn) NOT LIKE '*%') OR dns.concrete)
		  AND c.issuer ~ '[^[:space:]]' AND c.not_before < c.not_after
	),
	my_certs(val) AS MATERIALIZED (
		SELECT DISTINCT val FROM cert_ids WHERE host_id = $1
	),
	raw_matches(host_id, kind, value) AS (
		SELECT h.id, 'mac', m.mac::text
		FROM my_macs m
		JOIN hosts h ON h.mac_address = m.mac
		WHERE h.id <> $1
		UNION
		SELECT km.host_id, 'mac', m.mac::text
		FROM my_macs m
		JOIN host_known_macs km ON km.mac_address = m.mac
		WHERE km.host_id <> $1
		UNION
		SELECT h.id, 'name', m.val
		FROM my_names m
		JOIN hosts h ON h.mdns_name IS NOT NULL AND lower(rtrim(btrim(h.mdns_name), '.')) = m.val
		WHERE h.id <> $1
		UNION
		SELECT r.host_id, 'name', m.val
		FROM my_names m
		JOIN host_dns_records r ON r.record_type = 'PTR' AND lower(rtrim(btrim(r.value), '.')) = m.val
		WHERE r.host_id <> $1
		UNION
		SELECT pb.host_id, 'ssh_key', m.val
		FROM my_ssh m
		JOIN port_banners pb ON pb.ssh_key_fingerprint IS NOT NULL
		  AND COALESCE(
			substring(
				substring(btrim(pb.ssh_key_fingerprint) FROM
					'^(?:[0-9]+[[:space:]]+)?([^[:space:]]+)(?:[[:space:]]+[(][A-Za-z0-9@._+-]+[)])?$')
				FROM '^(SHA256:[A-Za-z0-9+/]{43})=?$'),
			'MD5:' || substring(lower(
				substring(btrim(pb.ssh_key_fingerprint) FROM
					'^(?:[0-9]+[[:space:]]+)?([^[:space:]]+)(?:[[:space:]]+[(][A-Za-z0-9@._+-]+[)])?$'))
				FROM '^(?:md5:)?((?:[0-9a-f]{2}:){15}[0-9a-f]{2})$')
		  ) = m.val
		WHERE pb.host_id <> $1
		UNION
		SELECT c.host_id, 'certificate', m.val
		FROM my_certs m
		JOIN cert_ids c ON c.val = m.val
		WHERE c.host_id <> $1
	),
	filtered_matches AS (
		SELECT host_id, kind, value
		FROM (
			SELECT host_id, kind, value,
			       COUNT(*) OVER (PARTITION BY kind, value) AS match_count
			FROM raw_matches
			WHERE NOT EXISTS (SELECT 1 FROM hosts WHERE id IN ($1, raw_matches.host_id) AND is_vip)
		) counted
		WHERE match_count <= CASE kind WHEN 'name' THEN 1 ELSE 2 END
	),
	shared AS (
		SELECT host_id, kind, array_agg(DISTINCT value ORDER BY value) AS vals
		FROM filtered_matches
		GROUP BY host_id, kind
	),
	periods AS (
		SELECT h.id, h.mac_address, h.first_seen AS starts,
		       h.last_observed_at AS observed,
		       GREATEST(h.last_seen, h.last_unobserved_seen_at, h.last_observed_at) AS seen,
		       h.last_unobserved_seen_at IS NOT NULL AS unresolved
		FROM hosts h
		WHERE h.id IN (SELECT $1 UNION SELECT host_id FROM shared)
	),
	same_period AS (
		SELECT other.id AS host_id,
		       CASE WHEN other.mac_address = me.mac_address THEN me.mac_address::text END AS same_mac
		FROM periods me
		JOIN periods other ON other.id <> me.id
		  AND CASE WHEN me.unresolved OR other.unresolved
			THEN me.starts < other.seen AND other.starts < me.seen
			ELSE me.starts < other.observed AND other.starts < me.observed
		      END
		WHERE me.id = $1
	),
	grouped AS (
		SELECT s.host_id,
		       COUNT(*) AS signal_count,
		       json_agg(json_build_object('kind', s.kind, 'values', s.vals) ORDER BY s.kind) AS signals
		FROM shared s
		LEFT JOIN same_period p ON p.host_id = s.host_id
		WHERE NOT EXISTS (
			SELECT 1 FROM host_dismissed_duplicates d
			WHERE d.host_low = LEAST($1, s.host_id) AND d.host_high = GREATEST($1, s.host_id)
		)
		GROUP BY s.host_id
		HAVING bool_and(p.host_id IS NULL) OR bool_or(s.kind = 'mac' AND p.same_mac = ANY(s.vals))
	)
	SELECT h.id, host(h.ip_address), h.ip_vacated, h.hostname, h.custom_name,
	       h.mac_address::text, h.vendor, h.status, h.first_seen, h.last_seen, g.signals
	FROM grouped g
	JOIN hosts h ON h.id = g.host_id
	ORDER BY g.signal_count DESC, h.last_seen DESC, h.id
	LIMIT 25`

// GetHostDuplicates returns other hosts sharing strong identity signals with hostID.
func (r *HostRepository) GetHostDuplicates(
	ctx context.Context, hostID uuid.UUID,
) ([]HostDuplicateMatch, error) {
	if err := r.ensureHostExists(ctx, hostID); err != nil {
		return nil, err
	}

	rows, err := r.db.QueryContext(ctx, hostDuplicateQuery, hostID)
	if err != nil {
		return nil, sanitizeDBError("get host duplicates", err)
	}
	defer closeRows(rows)

	matches := make([]HostDuplicateMatch, 0)
	for rows.Next() {
		var m HostDuplicateMatch
		var signalsRaw []byte
		if err := rows.Scan(
			&m.HostID, &m.IPAddress, &m.IPVacated, &m.Hostname, &m.CustomName,
			&m.MACAddress, &m.Vendor, &m.Status, &m.FirstSeen, &m.LastSeen, &signalsRaw,
		); err != nil {
			return nil, fmt.Errorf("scan host duplicate: %w", err)
		}
		if err := json.Unmarshal(signalsRaw, &m.Signals); err != nil {
			return nil, fmt.Errorf("decode host duplicate signals: %w", err)
		}
		matches = append(matches, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate host duplicates: %w", err)
	}
	return matches, nil
}

// DismissHostDuplicate hides a duplicate suggestion for the pair (hostID, otherID).
func (r *HostRepository) DismissHostDuplicate(
	ctx context.Context, hostID, otherID uuid.UUID,
) error {
	if hostID == otherID {
		return apierrors.NewScanError(apierrors.CodeValidation, "cannot dismiss a host against itself")
	}
	if err := r.ensureHostExists(ctx, hostID); err != nil {
		return err
	}
	if err := r.ensureHostExists(ctx, otherID); err != nil {
		return err
	}

	low, high := orderedUUIDs(hostID, otherID)
	const query = `
		INSERT INTO host_dismissed_duplicates (host_low, host_high)
		VALUES ($1, $2)
		ON CONFLICT (host_low, host_high) DO NOTHING`
	if _, err := r.db.ExecContext(ctx, query, low, high); err != nil {
		return sanitizeDBError("dismiss host duplicate", err)
	}
	return nil
}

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

func (r *HostRepository) ensureHostExists(ctx context.Context, id uuid.UUID) error {
	var exists bool
	const q = `SELECT EXISTS(SELECT 1 FROM hosts WHERE id = $1)`
	if err := r.db.QueryRowContext(ctx, q, id).Scan(&exists); err != nil {
		return sanitizeDBError("check host existence", err)
	}
	if !exists {
		return apierrors.ErrNotFoundWithID("host", id.String())
	}
	return nil
}

func upsertHostIPHistory(
	ctx context.Context, q sqlx.ExtContext, hostID uuid.UUID, ipStr string, isCurrent bool,
) error {
	const query = `
		INSERT INTO host_ip_history (host_id, ip_address, first_seen, last_seen, is_current)
		VALUES ($1, $2::inet, NOW(), NOW(), $3)
		ON CONFLICT (host_id, ip_address) DO UPDATE SET
			last_seen  = NOW(),
			is_current = CASE WHEN EXCLUDED.is_current THEN TRUE ELSE host_ip_history.is_current END`
	if _, err := q.ExecContext(ctx, query, hostID, ipStr, isCurrent); err != nil {
		return sanitizeDBError("upsert host ip history", err)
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

func upsertHostKnownMAC(
	ctx context.Context, q sqlx.ExtContext, hostID uuid.UUID, mac string,
) error {
	const query = `
		INSERT INTO host_known_macs (host_id, mac_address, first_seen, last_seen)
		VALUES ($1, $2::macaddr, NOW(), NOW())
		ON CONFLICT (host_id, mac_address) DO UPDATE SET last_seen = NOW()`
	if _, err := q.ExecContext(ctx, query, hostID, mac); err != nil {
		return sanitizeDBError("upsert host known mac", err)
	}
	return nil
}

const macAddrByteLen = 6

func normalizeMACParam(raw string) (string, error) {
	hw, err := net.ParseMAC(strings.TrimSpace(raw))
	if err != nil || len(hw) != macAddrByteLen {
		return "", apierrors.NewScanError(apierrors.CodeValidation, fmt.Sprintf("invalid MAC address %q", raw))
	}
	return strings.ToLower(hw.String()), nil
}

func orderedUUIDs(a, b uuid.UUID) (low, high uuid.UUID) {
	if a.String() < b.String() {
		return a, b
	}
	return b, a
}
