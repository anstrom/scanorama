package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

const (
	CertificatesExpired     = "expired"
	CertificatesNext30Days  = "next_30_days"
	certificateExpiryWindow = 30 * 24 * time.Hour
)

type CertificateReportCounts struct {
	All        int64 `json:"all" validate:"required"`
	Expired    int64 `json:"expired" validate:"required"`
	Next30Days int64 `json:"next_30_days" validate:"required"`
	Hosts      int64 `json:"hosts" validate:"required"`
}

// Both the list and its expanded rows use the same certificate identity and
// evidence window. The fallback key uses an array so names cannot collide
// with delimiters in another name. Epoch seconds make the key timezone independent.
func (r *ServiceInventoryRepository) certificateReportQuery(ctx context.Context) (string, *sqlArgs, deviceSQL, error) {
	v := r.db.inventory(ctx)
	if v == nil {
		return "", nil, "", errors.New("service report requires an inventory snapshot")
	}
	window := newEvidenceWindow(v.at, v.repo.Policy)
	args := &sqlArgs{}
	since, until := args.add(window.since), args.add(window.until)
	devices, err := r.db.memberIDs(ctx, args)
	if err != nil {
		return "", nil, "", err
	}
	return `WITH current_certificates AS (
		SELECT cert.host_id, ` + devices.id("cert.host_id") + ` AS device_id,
			host((cert.origin).address) AS address, cert.port, (cert.origin).observed_at AS observed,
			COALESCE(cert.subject_cn, '') AS subject, COALESCE(cert.issuer, '') AS issuer,
			COALESCE(cert.fingerprint, '') AS fingerprint, cert.not_after AS expires,
			ARRAY(SELECT DISTINCT name FROM unnest(
				ARRAY[cert.subject_cn] || COALESCE(cert.sans, '{}') ||
				ARRAY(SELECT host(ip) FROM unnest(cert.ip_sans) AS ip)
			) AS name WHERE name <> '' ORDER BY name) AS names
		` + currentCertificateSource(since, until) + `
	), endpoints AS (
		SELECT *, encode(sha256(convert_to(
			CASE WHEN fingerprint <> '' THEN '[' || to_json(fingerprint)::text || ']'
				ELSE jsonb_build_array(names, issuer, extract(epoch FROM expires))::text END,
			'UTF8')), 'hex') AS key
		FROM current_certificates
	)`, args, devices, nil
}

// Search all addresses of each device using the same names as the host list.
func certificateSearchCondition(ctx context.Context, v *InventoryRead, devices deviceSQL, text string, args *sqlArgs) (
	string, error,
) {
	if text == "" {
		return "", nil
	}
	search := args.add(containsPattern(text))
	names, err := (hostTextSearch{search: strings.ToLower(text)}).reportedNames(ctx, v)
	if err != nil {
		return "", err
	}
	hostCondition, values := appendTextMatches(hostSearchCondition(len(args.values)), args.values, names)
	args.values = values
	return ` WHERE concat_ws(' ', array_to_string(names, ' '), issuer, address) ILIKE ` + search + `
		OR (subject <> '' AND subject = issuer AND 'Itself' ILIKE ` + search + `)
		OR device_id IN (SELECT ` + devices.id("h.id") + ` FROM hosts h WHERE ` + hostCondition + `)`, nil
}

func certificateReportOrder(f ReportFilters) string {
	column := "expires"
	switch f.SortBy {
	case MissingName, "issuer", colHostCount:
		column = f.SortBy
	}
	direction := " ASC"
	if f.SortOrder == "desc" {
		direction = " DESC"
	}
	return " ORDER BY " + column + direction + " NULLS LAST, name, key"
}

func (r *ServiceInventoryRepository) ListCertificateReport(ctx context.Context, f ReportFilters, offset, limit int) (
	[]ReportGroup, int64, CertificateReportCounts, error,
) {
	var counts CertificateReportCounts
	cte, args, devices, err := r.certificateReportQuery(ctx)
	if err != nil {
		return nil, 0, counts, err
	}
	v := r.db.inventory(ctx)
	now, soon := args.add(v.at), args.add(v.at.Add(certificateExpiryWindow))
	search, err := certificateSearchCondition(ctx, v, devices, f.Search, args)
	if err != nil {
		return nil, 0, counts, err
	}
	limitArg, offsetArg := args.add(limit), args.add(offset)
	var where string
	switch f.Expiry {
	case CertificatesExpired:
		where = " WHERE expired"
	case CertificatesNext30Days:
		where = " WHERE next_30_days"
	}
	order := certificateReportOrder(f)
	query := cte + `, matching AS (
		SELECT DISTINCT key FROM endpoints` + search + `
	), representative AS (
		SELECT DISTINCT ON (e.key) e.* FROM endpoints e JOIN matching USING (key)
		ORDER BY e.key, observed DESC, host_id, port
	), usage AS (
		SELECT key, COUNT(DISTINCT device_id) AS host_count, ARRAY_AGG(DISTINCT port ORDER BY port) AS ports,
			(ARRAY_AGG(device_id ORDER BY address, port, host_id))[1] AS host_id, MIN(address) AS address
		FROM endpoints JOIN matching USING (key) GROUP BY key
	), groups AS (
		SELECT key, COALESCE(NULLIF(subject, ''), names[1], '') AS name,
			GREATEST(cardinality(names) - 1, 0) AS other_names,
			CASE WHEN subject <> '' AND subject = issuer THEN 'Itself' ELSE issuer END AS issuer,
			expires, expires <= ` + now + ` AS expired,
			expires > ` + now + ` AND expires <= ` + soon + ` AS next_30_days,
			host_count, ports, u.host_id, u.address
		FROM representative JOIN usage u USING (key)
	), totals AS (
		SELECT COUNT(*) AS all_count, COUNT(*) FILTER (WHERE expired) AS expired_count,
			COUNT(*) FILTER (WHERE next_30_days) AS soon_count,
			(SELECT COUNT(DISTINCT device_id) FROM endpoints JOIN matching USING (key)) AS hosts,
			(SELECT COUNT(*) FROM groups` + where + `) AS total
		FROM groups
	)
	SELECT t.all_count, t.expired_count, t.soon_count, t.hosts, t.total,
		g.key, g.name, g.other_names, g.issuer, g.expires, g.host_count, g.ports, g.host_id, g.address
	FROM totals t
	LEFT JOIN (SELECT * FROM groups` + where + order +
		` LIMIT ` + limitArg + ` OFFSET ` + offsetArg + `) g ON true` + order

	rows, err := r.db.QueryContext(ctx, query, args.values...)
	if err != nil {
		return nil, 0, counts, sanitizeDBError("list certificate report", err)
	}
	defer closeRows(rows)
	groups := make([]ReportGroup, 0)
	var total int64
	for rows.Next() {
		var key, name, issuer, address *string
		var otherNames, hostCount *int
		var hostID *uuid.UUID
		var ports []int64
		var expires *time.Time
		if err := rows.Scan(&counts.All, &counts.Expired, &counts.Next30Days, &counts.Hosts, &total,
			&key, &name, &otherNames, &issuer, &expires, &hostCount, pq.Array(&ports), &hostID, &address); err != nil {
			return nil, 0, counts, fmt.Errorf("scan certificate group: %w", err)
		}
		if key == nil {
			continue
		}
		groups = append(groups, ReportGroup{Key: *key, Name: reportText(*name), OtherNames: *otherNames,
			Issuer: reportText(*issuer), Expires: expires, HostCount: *hostCount, Ports: ports,
			FirstHostID: *hostID, FirstAddress: *address, Versions: []string{}})
	}
	if err := rows.Err(); err != nil {
		return nil, 0, counts, fmt.Errorf("iterate certificate groups: %w", err)
	}
	return groups, total, counts, nil
}

func (r *ServiceInventoryRepository) listCertificateDevices(ctx context.Context, key string, offset, limit int) (
	[]ReportDevice, int64, error,
) {
	cte, args, _, err := r.certificateReportQuery(ctx)
	if err != nil {
		return nil, 0, err
	}
	keyArg, limitArg, offsetArg := args.add(key), args.add(limit), args.add(offset)
	query := cte + `, devices AS (
		SELECT device_id, MIN(address) AS address,
			jsonb_agg(jsonb_build_object('host_id', host_id, 'address', address, 'port', port, 'protocol', 'tcp')
				ORDER BY address, port, host_id) AS endpoints
		FROM endpoints WHERE key = ` + keyArg + ` GROUP BY device_id
	)
	SELECT t.total, d.device_id, d.endpoints FROM (SELECT COUNT(*) AS total FROM devices) t
	LEFT JOIN (SELECT * FROM devices ORDER BY address, device_id LIMIT ` + limitArg + ` OFFSET ` + offsetArg + `)
		d ON true ORDER BY d.address, d.device_id`
	rows, err := r.db.QueryContext(ctx, query, args.values...)
	if err != nil {
		return nil, 0, sanitizeDBError("list certificate devices", err)
	}
	defer closeRows(rows)
	devices := make([]ReportDevice, 0)
	var total int64
	for rows.Next() {
		var id *uuid.UUID
		var endpoints []byte
		if err := rows.Scan(&total, &id, &endpoints); err != nil {
			return nil, 0, fmt.Errorf("scan certificate device: %w", err)
		}
		if id == nil {
			continue
		}
		device := ReportDevice{HostID: *id}
		if err := json.Unmarshal(endpoints, &device.Endpoints); err != nil {
			return nil, 0, fmt.Errorf("decode certificate endpoints: %w", err)
		}
		devices = append(devices, device)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("iterate certificate devices: %w", err)
	}
	if len(devices) > 0 {
		if err := r.db.inventory(ctx).PrepareDevice(ctx); err != nil {
			return nil, 0, err
		}
	}
	return devices, total, nil
}
