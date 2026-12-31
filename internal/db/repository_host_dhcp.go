package db

import (
	"context"
	"database/sql"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"net"
	"strings"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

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

	result, err := resolveMACConflictTx(ctx, tx, hostID, mac, action)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, sanitizeDBError("commit mac conflict resolution", err)
	}
	return result, nil
}

func resolveMACConflictTx(
	ctx context.Context, tx *sqlx.Tx, hostID uuid.UUID, mac, action string,
) (*ResolveMACConflictResult, error) {
	var ipStr string
	var vacated bool
	var oldMAC sql.NullString
	const lockHost = `
		SELECT host(ip_address), ip_vacated, mac_address::text
		FROM hosts
		WHERE id = $1
		FOR UPDATE`
	err := tx.QueryRowContext(ctx, lockHost, hostID).Scan(&ipStr, &vacated, &oldMAC)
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
	var discovered bool
	const lockConflict = `
		SELECT vendor, COALESCE(mac_source, $3),
		       COALESCE(discovered, COALESCE(mac_source, $3) = $3)
		FROM host_mac_conflicts
		WHERE host_id = $1 AND reported_mac = $2::macaddr
		FOR UPDATE`
	err = tx.QueryRowContext(ctx, lockConflict, hostID, mac, MACSourceARP).Scan(&conflictVendor, &source, &discovered)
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

	reported := reportedMAC{mac: mac, vendor: vendor, source: source, discovered: discovered}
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

	return result, nil
}

// reportedMAC is the MAC of a conflict being resolved: its vendor, empty when
// unknown, and its mac_source, who reported it.
type reportedMAC struct {
	mac, vendor, source string
	discovered          bool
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
		        WHEN mac_address = $2::macaddr THEN vendor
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
	// Count discovery observations independently of the MAC source.
	const createNew = `
		INSERT INTO hosts (ip_address, mac_address, mac_source, vendor, status, first_seen, last_seen, discovery_count)
		VALUES ($1::inet, $2::macaddr, $5::text, NULLIF($3, ''), $4, NOW(), NOW(),
		        CASE WHEN $6::boolean THEN 1 ELSE 0 END)
		RETURNING id`
	err = tx.QueryRowContext(ctx, createNew,
		ipStr, mac, reported.vendor, HostStatusUp, reported.source, reported.discovered).Scan(&newHostID)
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
