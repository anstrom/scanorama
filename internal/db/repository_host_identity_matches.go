package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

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
	HostID      uuid.UUID              `json:"host_id"`
	IPAddress   string                 `json:"ip_address"`
	Hostname    *string                `json:"hostname,omitempty"`
	DeviceID    *uuid.UUID             `json:"device_id,omitempty"`
	DeviceName  *string                `json:"device_name,omitempty"`
	FirstSeen   *time.Time             `json:"first_seen,omitempty"`
	LastSeen    *time.Time             `json:"last_seen,omitempty"`
	Shared      []HostIdentityEvidence `json:"shared"`
	Differences []HostIdentityEvidence `json:"differences"`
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
	selected AS (SELECT id, device_id FROM hosts WHERE id = $1),
	mine AS (SELECT DISTINCT kind, value FROM facts WHERE host_id = $1),
	hits AS (
		SELECT f.host_id, count(DISTINCT f.kind) AS kinds
		FROM facts f JOIN mine USING (kind, value)
		WHERE f.host_id <> $1 GROUP BY f.host_id
	),
	candidates AS (
		SELECT h.id AS host_id, h.ip_address, h.hostname, h.device_id, h.first_seen, h.last_seen, hits.kinds
		FROM hits JOIN hosts h ON h.id = hits.host_id CROSS JOIN selected s
		WHERE (s.device_id IS NULL OR h.device_id IS DISTINCT FROM s.device_id)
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
			'host_id', p.host_id, 'ip_address', host(p.ip_address), 'hostname', p.hostname,
			'device_id', p.device_id, 'device_name', d.name, 'first_seen', p.first_seen, 'last_seen', p.last_seen,
			'shared', e.shared, 'differences', COALESCE(e.differences, '[]'::json)
		) ORDER BY p.kinds DESC, p.ip_address, p.host_id)
		FROM page p JOIN evidence e USING (host_id) LEFT JOIN devices d ON d.id = p.device_id
	), '[]'::json)
	FROM selected`

// GetHostIdentityMatches returns other addresses with shared evidence. Missing
// values do not contradict each other. No comparison creates a device link.
func (r *HostRepository) GetHostIdentityMatches(
	ctx context.Context, hostID uuid.UUID, offset, limit int,
) ([]HostIdentityMatch, int64, error) {
	var total int64
	var raw []byte
	err := r.db.QueryRowContext(ctx, hostIdentityMatchesSQL, hostID, limit, offset).Scan(&total, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, apierrors.ErrNotFoundWithID("host", hostID.String())
	}
	if err != nil {
		return nil, 0, sanitizeDBError("compare host identities", err)
	}
	matches := make([]HostIdentityMatch, 0)
	if err := json.Unmarshal(raw, &matches); err != nil {
		return nil, 0, fmt.Errorf("decode host identity matches: %w", err)
	}
	return matches, total, nil
}
