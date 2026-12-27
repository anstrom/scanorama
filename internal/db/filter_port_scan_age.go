package db

import (
	"fmt"
	"strconv"
)

// filterFieldPortScanAge is the whole days since a host was last port-scanned.
// A host that never was is older than any number of days.
const filterFieldPortScanAge = "port_scan_age_days"

const (
	maxPortScanAgeDays = 36500
	// PortScanPresetDays is the age the coverage view counts hosts beyond.
	PortScanPresetDays = 7
)

// notPortScannedSQL holds for hosts not port-scanned in the last days days,
// given as a number or a placeholder.
func notPortScannedSQL(days string) string {
	return "(h.last_port_scan_at IS NULL OR h.last_port_scan_at < NOW() - make_interval(days => " + days + "))"
}

func parsePortScanAge(value string) (int, error) {
	days, err := strconv.Atoi(value)
	if err != nil || days < 1 || days > maxPortScanAgeDays {
		return 0, fmt.Errorf("%s must be a number of days (1-%d), got %q",
			filterFieldPortScanAge, maxPortScanAgeDays, value)
	}
	return days, nil
}

func validatePortScanAgeExpr(expr *FilterExpr) error {
	if expr.Cmp != filterCmpGt && expr.Cmp != filterCmpLt {
		return fmt.Errorf("operator %q is not valid for %q: use gt or lt", expr.Cmp, filterFieldPortScanAge)
	}
	_, err := parsePortScanAge(expr.Value)
	return err
}

// translatePortScanAgeExpr selects with "gt" the hosts not port-scanned in the
// last value days, and with "lt" the ones that were.
func translatePortScanAgeExpr(expr *FilterExpr, startIdx int) (sqlFrag string, args []interface{}, err error) {
	days, err := parsePortScanAge(expr.Value)
	if err != nil {
		return "", nil, err
	}
	sqlFrag = notPortScannedSQL(fmt.Sprintf("$%d::int", startIdx))
	if expr.Cmp == filterCmpLt {
		sqlFrag = "NOT " + sqlFrag
	}
	return sqlFrag, []interface{}{days}, nil
}
