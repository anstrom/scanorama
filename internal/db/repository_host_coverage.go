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
	if filters == nil {
		filters = &HostFilters{}
	}
	where, args, none, err := r.hostListWhere(ctx, filters)
	if err != nil {
		return nil, err
	}
	out := &HostCoverage{}
	if none {
		return out, nil
	}
	// The conditions are compile-time constants and the filter values are bound.
	// nosemgrep: go.lang.security.audit.database.string-formatted-query.string-formatted-query
	row := r.db.QueryRowContext(ctx, `
		SELECT COUNT(*),
			COUNT(*) FILTER (WHERE `+missingOSSQL+`),
			COUNT(*) FILTER (WHERE `+missingDeviceTypeSQL+`),
			COUNT(*) FILTER (WHERE `+missingMACSQL+`),
			COUNT(*) FILTER (WHERE `+missingPortsSQL+`),
			COUNT(*) FILTER (WHERE `+missingServicesSQL+`),
			COUNT(*) FILTER (WHERE `+notPortScannedSQL(strconv.Itoa(PortScanPresetDays))+`),
			COUNT(*) FILTER (WHERE `+hostHasOpenPortSQL+`),
			COALESCE(AVG(h.knowledge_score), 0),
			COUNT(*) FILTER (WHERE h.knowledge_score < 25),
			COUNT(*) FILTER (WHERE h.knowledge_score >= 25 AND h.knowledge_score < 50),
			COUNT(*) FILTER (WHERE h.knowledge_score >= 50 AND h.knowledge_score < 75),
			COUNT(*) FILTER (WHERE h.knowledge_score >= 75)
		FROM hosts h `+where, args...)
	if err := row.Scan(&out.Total, &out.MissingOS, &out.MissingDeviceType, &out.MissingMAC,
		&out.MissingPorts, &out.MissingServices, &out.NotPortScannedRecently, &out.WithOpenPorts,
		&out.Score.Average, &out.Score.Band0to25, &out.Score.Band25to50,
		&out.Score.Band50to75, &out.Score.Band75to100); err != nil {
		return nil, sanitizeDBError("count host coverage", err)
	}
	return out, nil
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

// hostCoverageDetailsQuery reads each host's ports once, in the lateral join.
const hostCoverageDetailsQuery = `
	SELECT h.id, p.open_ports, p.identified_ports, p.guessed_ports,
		(SELECT COUNT(*) FROM certificates c WHERE c.host_id = h.id)
	FROM hosts h
	CROSS JOIN LATERAL (
		SELECT COUNT(*) AS open_ports,
			COUNT(*) FILTER (WHERE ` + identifiedPortSQL + `) AS identified_ports,
			COUNT(*) FILTER (WHERE NOT ` + identifiedPortSQL + `
				AND (COALESCE(NULLIF(LOWER(BTRIM(cps.service_name)), 'unknown'), '') <> ''
					OR COALESCE(BTRIM(pb.service), '') <> '')) AS guessed_ports
		FROM ` + currentPortScans + ` cps
		LEFT JOIN port_banners pb
			ON pb.host_id = cps.host_id AND pb.port = cps.port AND pb.protocol = cps.protocol
		WHERE cps.host_id = h.id AND cps.state = 'open'
	) p
	WHERE h.id = ANY($1::uuid[])`

// HostCoverageDetails returns the details of the hosts in ids that exist, in no
// particular order.
func (r *HostRepository) HostCoverageDetails(ctx context.Context, ids []uuid.UUID) ([]HostCoverageDetail, error) {
	rows, err := r.db.QueryContext(ctx, hostCoverageDetailsQuery, pq.Array(ids))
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
	return out, nil
}
