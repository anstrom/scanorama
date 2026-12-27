package db

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

// Fields that select the hosts behind a recommendation: smart_gap the hosts of
// a Smart scan suggestion, host_id a list of hosts.
const (
	filterFieldSmartGap = "smart_gap"
	filterFieldHostID   = "host_id"
)

// Values of the "smart_gap" filter field, the gaps the smart scan suggestions
// count. They are stricter or looser than the "missing" values: an OS here
// may be an OS name without a family, for one.
const (
	SmartGapNoOSInfo   = "no_os_info"
	SmartGapNoPorts    = "no_ports"
	SmartGapNoServices = "no_services"
	SmartGapStale      = "stale"
)

// SmartStaleDays is how long a host has not been seen when the smart scan
// planner calls it stale.
const SmartStaleDays = 30

// maxFilterHostIDs caps the hosts one host_id condition may name.
const maxFilterHostIDs = 100

const (
	smartHasOSSQL = "COALESCE(NULLIF(h.os_family, ''), h.os_name, '') <> ''"
	// A scalar count, so that the planner reads one host's ports at a time.
	openPortCountSQL = `(SELECT COUNT(*) FROM ` + currentPortScans + ` cps
		WHERE cps.host_id = h.id AND cps.state = 'open')`
)

// Conditions of the smart scan suggestions, shared by the counts and the
// filter, so a count is the number of hosts its filter lists.
var (
	smartNoOSInfoSQL   = "h.status = 'up' AND NOT " + smartHasOSSQL
	smartNoPortsSQL    = smartHasOSSQL + " AND " + openPortCountSQL + " = 0"
	smartNoServicesSQL = openPortCountSQL + ` > 0 AND NOT EXISTS (SELECT 1 FROM port_banners pb
		WHERE pb.host_id = h.id AND pb.service IS NOT NULL AND pb.service <> '' AND NOT pb.service_guessed)`
	smartStaleSQL = "h.last_seen < NOW() - INTERVAL '" + strconv.Itoa(SmartStaleDays) +
		" days' AND h.status <> 'gone'"
)

var smartGapValues = []string{SmartGapNoOSInfo, SmartGapNoPorts, SmartGapNoServices, SmartGapStale}

func smartGapSQL(gap string) (string, bool) {
	switch gap {
	case SmartGapNoOSInfo:
		return smartNoOSInfoSQL, true
	case SmartGapNoPorts:
		return smartNoPortsSQL, true
	case SmartGapNoServices:
		return smartNoServicesSQL, true
	case SmartGapStale:
		return smartStaleSQL, true
	}
	return "", false
}

func validateIsOrIsNot(expr *FilterExpr) error {
	if expr.Cmp != filterCmpIs && expr.Cmp != filterCmpIsNot {
		return fmt.Errorf("operator %q is not valid for %q: use is or is_not", expr.Cmp, expr.Field)
	}
	return nil
}

func validateSmartGapExpr(expr *FilterExpr) error {
	if !slices.Contains(smartGapValues, expr.Value) {
		return fmt.Errorf("unknown %s value %q: must be one of %s",
			filterFieldSmartGap, expr.Value, strings.Join(smartGapValues, ", "))
	}
	return validateIsOrIsNot(expr)
}

func translateSmartGapExpr(expr *FilterExpr) (sqlFrag string, args []interface{}, err error) {
	condition, ok := smartGapSQL(expr.Value)
	if !ok {
		return "", nil, fmt.Errorf("unknown %s value %q", filterFieldSmartGap, expr.Value)
	}
	sqlFrag = "(" + condition + ")"
	if expr.Cmp == filterCmpIsNot {
		sqlFrag += " IS NOT TRUE"
	}
	return sqlFrag, nil, nil
}

// parseFilterHostIDs reads the comma-separated IDs of a host_id condition.
func parseFilterHostIDs(value string) ([]uuid.UUID, error) {
	parts := strings.Split(value, ",")
	if len(parts) > maxFilterHostIDs {
		return nil, fmt.Errorf("%s takes at most %d IDs", filterFieldHostID, maxFilterHostIDs)
	}
	ids := make([]uuid.UUID, len(parts))
	for i, part := range parts {
		id, err := uuid.Parse(part)
		if err != nil {
			return nil, fmt.Errorf("%s %q is not a host ID", filterFieldHostID, part)
		}
		ids[i] = id
	}
	return ids, nil
}

func validateHostIDExpr(expr *FilterExpr) error {
	if _, err := parseFilterHostIDs(expr.Value); err != nil {
		return err
	}
	return validateIsOrIsNot(expr)
}

func translateHostIDExpr(expr *FilterExpr, startIdx int) (sqlFrag string, args []interface{}, err error) {
	ids, err := parseFilterHostIDs(expr.Value)
	if err != nil {
		return "", nil, err
	}
	sqlFrag = fmt.Sprintf("h.id = ANY($%d::uuid[])", startIdx)
	if expr.Cmp == filterCmpIsNot {
		sqlFrag = "NOT (" + sqlFrag + ")"
	}
	return sqlFrag, []interface{}{pq.Array(ids)}, nil
}
