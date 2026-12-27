package db

import (
	"context"
	"strconv"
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
