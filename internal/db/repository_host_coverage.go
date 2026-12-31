package db

import (
	"context"
	"log/slog"
	"strconv"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

// HostCoverage counts the hosts a filter selects and, among them, those that
// lack inventory data.
type HostCoverage struct {
	Total             int
	MissingName       int // set by the service: names are resolved in Go
	MissingOS         int
	OSGeneral         int
	OSUndetermined    int
	MissingDeviceType int
	MissingMAC        int
	MissingPorts      int // never port-scanned
	MissingServices   int
	// NotPortScannedRecently counts the hosts not port-scanned in the last
	// PortScanPresetDays days, including those never scanned.
	NotPortScannedRecently int
	// WithOpenPorts is the hosts MissingServices is counted among.
	WithOpenPorts int
	Score         KnowledgeScoreStats
}

// HostCoverage counts every host matching filters, except MissingName, which
// it leaves at 0.
func (r *HostRepository) HostCoverage(ctx context.Context, filters *HostFilters) (*HostCoverage, error) {
	ctx, release, err := r.db.knowledgeInventory(ctx)
	if err != nil {
		return nil, err
	}
	defer release()

	if filters == nil {
		filters = &HostFilters{}
	}
	where, args, none, err := r.hostConditions(ctx, filters)
	if err != nil {
		return nil, err
	}
	out := &HostCoverage{}
	if none {
		return out, nil
	}
	window, params := r.db.evidenceWindow(InventoryTime(ctx)), &sqlArgs{values: args}
	var devices deviceSQL
	if !filters.AddressesOnly {
		devices, where, err = r.db.deviceSelection(ctx, params, where)
		if err != nil {
			return nil, err
		}
	}
	ports := devices.coveragePorts(params.add(window.since), params.add(window.until))
	selection, err := r.db.bindOSFamily(ctx, `
		SELECT h.id, h.os_known AS os_known, h.os_applicability AS os_applicability,
			`+devices.sort(filterColDeviceType)+` AS device_type,
 `+devices.field("h.id", "HasMAC", "boolean", "h.mac_address IS NOT NULL")+` AS has_mac,
 `+devices.sort("h.last_port_scan_at")+` AS last_port_scan_at,
 `+scoreColumn+` AS knowledge_score
		FROM hosts h `+where, params)
	if err != nil {
		return nil, err
	}
	selection, err = r.db.bindScore(ctx, selection, params, !filters.AddressesOnly)
	if err != nil {
		return nil, err
	}
	// The conditions are fixed and the filter values are bound.
	// nosemgrep: go.lang.security.audit.database.string-formatted-query.string-formatted-query
	row := r.db.QueryRowContext(ctx, `
		WITH h AS MATERIALIZED ( `+selection+` )
		SELECT COUNT(*),
			COUNT(*) FILTER (WHERE `+missingOSSQL+`),
			COUNT(*) FILTER (WHERE h.os_applicability = 'general'),
			COUNT(*) FILTER (WHERE h.os_applicability = 'undetermined'),
			COUNT(*) FILTER (WHERE `+missingDeviceTypeSQL+`),
			COUNT(*) FILTER (WHERE NOT h.has_mac),
			COUNT(*) FILTER (WHERE `+missingPortsSQL+`),
			COUNT(*) FILTER (WHERE p.open_ports > p.identified_ports),
			COUNT(*) FILTER (WHERE `+notPortScannedSQL(strconv.Itoa(PortScanPresetDays))+`),
			COUNT(*) FILTER (WHERE p.open_ports > 0),
			COALESCE(AVG(h.knowledge_score), 0),
			COUNT(*) FILTER (WHERE h.knowledge_score < 25),
			COUNT(*) FILTER (WHERE h.knowledge_score >= 25 AND h.knowledge_score < 50),
			COUNT(*) FILTER (WHERE h.knowledge_score >= 50 AND h.knowledge_score < 75),
			COUNT(*) FILTER (WHERE h.knowledge_score >= 75)
		FROM h LEFT JOIN (`+ports+`) p ON p.host_id = h.id`, params.values...)
	if err := row.Scan(&out.Total, &out.MissingOS, &out.OSGeneral, &out.OSUndetermined,
		&out.MissingDeviceType, &out.MissingMAC,
		&out.MissingPorts, &out.MissingServices, &out.NotPortScannedRecently, &out.WithOpenPorts,
		&out.Score.Average, &out.Score.Band0to25, &out.Score.Band25to50,
		&out.Score.Band50to75, &out.Score.Band75to100); err != nil {
		return nil, sanitizeDBError("count host coverage", err)
	}
	return out, nil
}

func (d deviceSQL) coveragePorts(since, until string) string {
	if d == "" {
		return portCoverageSQL("SELECT id FROM h", since, until)
	}
	return "SELECT " + d.id("host_id") + " AS host_id,SUM(open_ports) AS open_ports," +
		"SUM(identified_ports) AS identified_ports FROM (" + portCoverageSQL("", since, until) + ") ports GROUP BY 1"
}

// HostCoverageDetail is what the coverage view shows of one host beyond the
// host list: how many of its open ports are identified, and its certificates.
type HostCoverageDetail struct {
	HostID    uuid.UUID
	OpenPorts int
	// IdentifiedPorts and GuessedPorts are open ports whose service was
	// identified, or only has a name from a port table. The rest have neither.
	IdentifiedPorts int
	GuessedPorts    int
	Certificates    int
}

// portCoverageSQL counts the open ports of each host that has any, and those identified:
// where something that answered on the port named its service. That is nmap's version
// detection (a product), a banner that is not a port catalog guess, or SNMP on
// 161/udp. The scan's service name alone does not count, because without version
// detection nmap takes it from its own port table.
//
// Coverage counts current listeners and applies the evidence window to their
// identification. selected is a query for the IDs of the hosts, empty for all of them, and
// since and until are the placeholders of the evidenceWindow.
func portCoverageSQL(selected, since, until string) string {
	scan := "cps.identifies AND cps.scan_observed_at > " + since + " AND cps.scan_observed_at <= " + until
	detected := scan + " AND COALESCE(BTRIM(cps.service_product), '') <> ''"
	banner := "NOT COALESCE(pb.service_guessed, FALSE) AND COALESCE(BTRIM(pb.service), '') <> ''"
	service := "CASE WHEN " + detected + " THEN cps.service_name WHEN " + banner + " THEN pb.service END"
	cluster := kubernetesService("hosts", "cps.protocol", "cps.port", service)
	identified := "(" + cluster + " IS NOT NULL OR (" + detected + ") OR (" + banner +
		") OR " + snmpAnswersSQL("cps", since, until) + ")"

	return `
		SELECT cps.host_id, COUNT(*) AS open_ports,
			COUNT(*) FILTER (WHERE ` + identified + `) AS identified_ports,
			COUNT(*) FILTER (WHERE NOT ` + identified + `
				AND ((` + scan + ` AND COALESCE(NULLIF(LOWER(BTRIM(cps.service_name)), 'unknown'), '') <> '')
					OR COALESCE(BTRIM(pb.service), '') <> '')) AS guessed_ports
		FROM ` + portRowsSQL(selected, true, "service_name", "service_product") + ` cps
		JOIN hosts ON hosts.id = cps.host_id
		LEFT JOIN address_periods held ON held.ip_address = hosts.ip_address
		` + portBannersSQL("pb", "origin", "cps", since, until) + `
		WHERE cps.state = 'open'
		GROUP BY cps.host_id`
}

var hostCoverageDetailsQuery = `
	SELECT h.id, COALESCE(p.open_ports, 0), COALESCE(p.identified_ports, 0), COALESCE(p.guessed_ports, 0),
		(SELECT COUNT(*) FROM certificates c WHERE c.host_id = h.id)
	FROM hosts h
	LEFT JOIN (` + portCoverageSQL("SELECT unnest($1::uuid[])", "$2", "$3") + `) p ON p.host_id = h.id
	WHERE h.id = ANY($1::uuid[])`

// HostCoverageDetails returns the details of the hosts in ids that exist, in no
// particular order.
func (r *HostRepository) HostCoverageDetails(ctx context.Context, ids []uuid.UUID) ([]HostCoverageDetail, error) {
	window := r.db.evidenceWindow(InventoryTime(ctx))
	index, err := r.db.devicesFor(ctx)
	if err != nil {
		return nil, err
	}
	requested := ids
	if len(index) > 0 {
		ids = r.db.inventory(ctx).groups.expand(ids)
	}
	rows, err := r.db.QueryContext(ctx, hostCoverageDetailsQuery, pq.Array(ids), window.since, window.until)
	if err != nil {
		return nil, sanitizeDBError("read host coverage details", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			slog.Warn("failed to close rows", "error", closeErr)
		}
	}()

	out := make([]HostCoverageDetail, 0, len(ids))
	for rows.Next() {
		var d HostCoverageDetail
		if err := rows.Scan(&d.HostID, &d.OpenPorts, &d.IdentifiedPorts, &d.GuessedPorts, &d.Certificates); err != nil {
			return nil, sanitizeDBError("scan host coverage details", err)
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, sanitizeDBError("read host coverage details", err)
	}
	if len(index) == 0 {
		return out, nil
	}
	return index.coverage(requested, out), nil
}
