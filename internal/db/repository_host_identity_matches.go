package db

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

// HostIdentityEvidence contains shared values, or the selected host's values
// and the other host's values when the two sets have no value in common.
type HostIdentityEvidence struct {
	Kind        string   `json:"kind" enums:"mac,name,ssh_key,certificate_metadata"`
	Values      []string `json:"values"`
	OtherValues []string `json:"other_values,omitempty"`
}

// HostIdentityMatch compares stored evidence for two address records. A match
// alone cannot establish common ownership, even for a key or a MAC address.
type HostIdentityMatch struct {
	EvidenceVersion    string                 `json:"evidence_version"`
	SelectedIPAddress  string                 `json:"selected_ip_address"`
	SelectedDeviceID   *uuid.UUID             `json:"selected_device_id,omitempty"`
	SelectedDeviceName *string                `json:"selected_device_name,omitempty"`
	HostID             uuid.UUID              `json:"host_id"`
	IPAddress          string                 `json:"ip_address"`
	Hostname           *string                `json:"hostname,omitempty"`
	DeviceID           *uuid.UUID             `json:"device_id,omitempty"`
	DeviceName         *string                `json:"device_name,omitempty"`
	FirstSeen          *time.Time             `json:"first_seen,omitempty"`
	LastSeen           *time.Time             `json:"last_seen,omitempty"`
	Shared             []HostIdentityEvidence `json:"shared"`
	Differences        []HostIdentityEvidence `json:"differences"`
}

// User edits can leave hosts.hostname_source stale. Only independent mDNS
// and PTR records are name evidence. Strip SSH bit counts and key labels,
// preserving SHA256 case and normalizing legacy MD5 hex. Different fingerprints
// are inconclusive because a server can offer several host keys.
const identityFactsSQL = `
	observed_names(host_id, name) AS (
		SELECT id, mdns_name FROM hosts
		UNION ALL SELECT host_id, value FROM host_dns_records WHERE record_type = 'PTR'
	),
	ssh_tokens AS (
		SELECT host_id, substring(btrim(ssh_key_fingerprint) FROM
			'^(?:[0-9]+[[:space:]]+)?([^[:space:]]+)(?:[[:space:]]+[(][A-Za-z0-9@._+-]+[)])?$') AS token
		FROM port_banners WHERE ssh_key_fingerprint IS NOT NULL
	),
	facts(host_id, kind, value) AS NOT MATERIALIZED (
		SELECT id, 'mac', mac_address::text FROM hosts
		WHERE mac_address NOT IN ('00:00:00:00:00:00', 'ff:ff:ff:ff:ff:ff')
		UNION ALL
		SELECT host_id, 'name', normalized FROM (
			SELECT host_id, lower(rtrim(btrim(name), '.')) AS normalized FROM observed_names
		) names WHERE normalized NOT IN ('', 'localhost', 'unknown', 'localhost.localdomain')
			AND normalized !~ '[[:space:]*:]|^[0-9.]+$'
		UNION ALL
		SELECT host_id, 'ssh_key', COALESCE(
			substring(token FROM '^(SHA256:[A-Za-z0-9+/]{43})=?$'),
			'MD5:' || substring(lower(token) FROM '^(?:md5:)?((?:[0-9a-f]{2}:){15}[0-9a-f]{2})$')
		)
		FROM ssh_tokens
		UNION ALL
		SELECT host_id, 'certificate_metadata',
			format('CN %L, issuer %L, %s to %s UTC', btrim(subject_cn), btrim(issuer),
				not_before AT TIME ZONE 'UTC', not_after AT TIME ZONE 'UTC')
		FROM certificates
		WHERE subject_cn ~ '[^[:space:]]' AND issuer ~ '[^[:space:]]' AND not_before < not_after
	)`

// The only inventory-wide comparison is against the requested host. Count
// each kind once regardless of repeated ports or aliases, then fetch the
// comparison details for just the requested page in the same snapshot.
const hostIdentityMatchesSQL = `
	WITH ` + identityFactsSQL + `,
	selected AS (
		SELECT h.id, h.ip_address, h.device_id, h.retired_at, d.name AS device_name
		FROM hosts h LEFT JOIN devices d ON d.id = h.device_id WHERE h.id = $1
	),
	mine AS (SELECT DISTINCT kind, value FROM facts WHERE host_id = $1),
	hits AS (
		SELECT f.host_id, count(DISTINCT f.kind) AS kinds,
			-- A renewed certificate or another alias alone should not reopen a dismissal.
			array_agg(DISTINCT CASE WHEN f.kind IN ('mac','ssh_key') THEN f.kind || ':' || f.value
				ELSE f.kind END) AS evidence_keys
		FROM facts f JOIN mine USING (kind, value)
		WHERE f.host_id <> $1 AND ($4::uuid IS NULL OR f.host_id = $4) GROUP BY f.host_id
	),
	candidates AS (
		SELECT h.id AS host_id, h.ip_address, h.hostname, h.device_id, h.first_seen, h.last_seen, hits.kinds,
			hits.evidence_keys, prior.id AS prior_id
		FROM hits JOIN hosts h ON h.id = hits.host_id CROSS JOIN selected s
		LEFT JOIN host_identity_decisions prior ON prior.host_low = LEAST(s.id,h.id)
			AND prior.host_high = GREATEST(s.id,h.id) AND prior.superseded_at IS NULL
		WHERE s.retired_at IS NULL AND h.retired_at IS NULL
			AND (prior.action IS DISTINCT FROM 'keep_separate' OR NOT hits.evidence_keys <@ prior.evidence_keys)
			AND (s.device_id IS NULL OR h.device_id IS DISTINCT FROM s.device_id)
			AND NOT EXISTS (
				SELECT 1 FROM (VALUES (s.id,h.device_id),(h.id,s.device_id)) pair(host_id,device_id)
				WHERE pair.device_id IS NOT NULL AND ` + inheritedDismissalSQL + `
			)
			AND NOT EXISTS (
				SELECT 1 FROM device_suggestions ds
				WHERE ds.dismissed AND ds.host_id = s.id AND ds.device_id = h.device_id
			)
			AND NOT EXISTS (
				SELECT 1 FROM device_suggestions ds
				WHERE ds.dismissed AND ds.host_id = h.id AND ds.device_id = s.device_id
			)
	),
	page AS (
		SELECT * FROM candidates ORDER BY kinds DESC, ip_address, host_id LIMIT $2 OFFSET $3
	),
	comparison AS (
		SELECT p.host_id, evidence.* FROM page p CROSS JOIN LATERAL (
			SELECT f.kind,
				array_agg(DISTINCT f.value ORDER BY f.value) FILTER (WHERE m.value IS NOT NULL) AS shared,
				array_agg(DISTINCT f.value ORDER BY f.value) AS theirs
			FROM facts f LEFT JOIN mine m USING (kind, value)
			WHERE f.host_id = p.host_id
			GROUP BY f.kind
		) evidence
	),
	evidence AS (
		SELECT c.host_id,
			json_agg(json_build_object('kind', c.kind, 'values', c.shared) ORDER BY c.kind)
				FILTER (WHERE c.shared IS NOT NULL) AS shared,
			json_agg(json_build_object('kind', c.kind, 'values', self.vals, 'other_values', c.theirs) ORDER BY c.kind)
				FILTER (WHERE c.shared IS NULL AND c.kind <> 'ssh_key') AS differences
		FROM comparison c JOIN (
			SELECT kind, array_agg(value ORDER BY value) AS vals FROM mine GROUP BY kind
		) self USING (kind)
		GROUP BY c.host_id
	)
	SELECT (SELECT count(*) FROM candidates), COALESCE((
		SELECT json_agg(json_build_object(
			'selected_ip_address', host(selected.ip_address), 'selected_device_id', selected.device_id,
			'selected_device_name', selected.device_name, 'prior_id', p.prior_id, 'evidence_keys', p.evidence_keys,
			'host_id', p.host_id, 'ip_address', host(p.ip_address), 'hostname', p.hostname,
			'device_id', p.device_id, 'device_name', d.name, 'first_seen', p.first_seen, 'last_seen', p.last_seen,
			'shared', e.shared, 'differences', COALESCE(e.differences, '[]'::json)
		) ORDER BY p.kinds DESC, p.ip_address, p.host_id)
		FROM page p JOIN evidence e USING (host_id) LEFT JOIN devices d ON d.id = p.device_id
	), '[]'::json)
	FROM selected`

// GetHostIdentityMatches compares current occupants only. A retired host
// still exists for history, but has no actionable matches.
func (r *HostRepository) GetHostIdentityMatches(
	ctx context.Context, hostID uuid.UUID, offset, limit int,
) ([]HostIdentityMatch, int64, error) {
	rows, total, err := compareIdentities(ctx, r.db, hostID, nil, offset, limit)
	if err != nil {
		return nil, 0, err
	}
	matches := make([]HostIdentityMatch, len(rows))
	for i := range rows {
		matches[i] = rows[i].HostIdentityMatch
	}
	return matches, total, nil
}

// Keep the audit and suppression data out of API responses.
type identityComparison struct {
	audit []byte
	HostIdentityMatch
	PriorID *uuid.UUID `json:"prior_id"`
	Keys    []string   `json:"evidence_keys"`
}

func compareIdentities(
	ctx context.Context, q sqlx.QueryerContext, hostID uuid.UUID, otherID *uuid.UUID, offset, limit int,
) ([]identityComparison, int64, error) {
	var total int64
	var raw []byte
	err := q.QueryRowxContext(ctx, hostIdentityMatchesSQL, hostID, limit, offset, otherID).Scan(&total, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, apierrors.ErrNotFoundWithID("host", hostID.String())
	}
	if err != nil {
		return nil, 0, sanitizeDBError("compare host identities", err)
	}
	var rows []identityComparison
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, 0, fmt.Errorf("decode host identity matches: %w", err)
	}
	for i := range rows {
		snapshot, err := rows[i].snapshot(hostID)
		if err != nil {
			return nil, 0, err
		}
		// Older device edits can leave a blank name. Preserve that raw value
		// in evidence but use the same nonblank label for preview and result.
		rows[i].DeviceName = identityDeviceLabel(rows[i].DeviceID, rows[i].DeviceName)
		rows[i].SelectedDeviceName = identityDeviceLabel(rows[i].SelectedDeviceID, rows[i].SelectedDeviceName)
		rows[i].audit = snapshot
		rows[i].EvidenceVersion = fmt.Sprintf("%x", sha256.Sum256(snapshot))
	}
	return rows, total, nil
}

func identityDeviceLabel(id *uuid.UUID, name *string) *string {
	if id != nil && (name == nil || strings.TrimSpace(*name) == "") {
		label := id.String()
		return &label
	}
	return name
}

type identityEndpoint struct {
	ID         uuid.UUID  `json:"id"`
	IP         string     `json:"ip"`
	DeviceID   *uuid.UUID `json:"device_id"`
	DeviceName *string    `json:"device_name"`
}

// Canonical order makes the version the same from either address. Omit
// volatile last-seen times, but bind the review to any earlier decision so
// a detached and subsequently re-reviewed pair cannot replay an old merge.
func (c identityComparison) snapshot(id uuid.UUID) ([]byte, error) {
	low := identityEndpoint{id, c.SelectedIPAddress, c.SelectedDeviceID, c.SelectedDeviceName}
	high := identityEndpoint{c.HostID, c.IPAddress, c.DeviceID, c.DeviceName}
	diffs := c.Differences
	if bytes.Compare(id[:], c.HostID[:]) > 0 {
		low, high = high, low
		diffs = make([]HostIdentityEvidence, len(c.Differences))
		for i, d := range c.Differences {
			diffs[i] = HostIdentityEvidence{Kind: d.Kind, Values: d.OtherValues, OtherValues: d.Values}
		}
	}
	return json.Marshal(struct {
		Low         identityEndpoint       `json:"low"`
		High        identityEndpoint       `json:"high"`
		PriorID     *uuid.UUID             `json:"prior_id"`
		Shared      []HostIdentityEvidence `json:"shared"`
		Differences []HostIdentityEvidence `json:"differences"`
	}{low, high, c.PriorID, c.Shared, diffs})
}
