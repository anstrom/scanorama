package db

import (
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

// Values of the "missing" filter field: the inventory data a host can lack.
const (
	MissingName       = "name"
	MissingOS         = "os"
	MissingDeviceType = "device_type"
	MissingMAC        = "mac"
	MissingPorts      = "ports"    // never port-scanned
	MissingServices   = "services" // an open port with no identified service
)

var missingValues = []string{
	MissingName, MissingOS, MissingDeviceType, MissingMAC, MissingPorts, MissingServices,
}

// Conditions for hosts lacking a value. They are shared by the filter and the
// coverage counts, so a count is the number of hosts its filter lists.
const (
	missingOSSQL         = filterColOSFamilyOrUnknown + " = '" + OSFamilyUnknown + "'"
	missingDeviceTypeSQL = filterColDeviceType + " = 'unknown'"
	missingMACSQL        = "h.mac_address IS NULL"
	missingPortsSQL      = "h.last_port_scan_at IS NULL"
	// A scalar count, so that the planner reads one host's ports at a time.
	missingServicesSQL = `(SELECT COUNT(*) FROM ` + currentPortScans + ` cps
		LEFT JOIN port_banners pb
			ON pb.host_id = cps.host_id AND pb.port = cps.port AND pb.protocol = cps.protocol
		WHERE cps.host_id = h.id AND cps.state = 'open' AND NOT ` + identifiedPortSQL + `) > 0`
)

// identifiedPortSQL holds when something that answered on the port cps named
// its service: nmap's version detection (a product), a banner in pb that is not
// a port catalog guess, or SNMP on 161/udp. The scan's service name alone does
// not count, because without version detection nmap takes it from its own port
// table.
const identifiedPortSQL = `(COALESCE(BTRIM(cps.service_product), '') <> ''
	OR (NOT COALESCE(pb.service_guessed, FALSE) AND COALESCE(BTRIM(pb.service), '') <> '')
	OR (cps.port = 161 AND cps.protocol = 'udp'
		AND EXISTS (SELECT 1 FROM host_snmp_data snmp WHERE snmp.host_id = cps.host_id)))`

func validateMissingExpr(expr *FilterExpr) error {
	if !slices.Contains(missingValues, expr.Value) {
		return fmt.Errorf("unknown %s value %q: must be one of %s",
			filterFieldMissing, expr.Value, strings.Join(missingValues, ", "))
	}
	if expr.Cmp != filterCmpIs && expr.Cmp != filterCmpIsNot {
		return fmt.Errorf("operator %q is not valid for %q: use is or is_not", expr.Cmp, filterFieldMissing)
	}
	return nil
}

func (e *FilterExpr) isMissingName() bool {
	return e.Field == filterFieldMissing && e.Value == MissingName
}

// NeedsNames reports whether the expression tests for a missing name. A
// display name is chosen in Go, so the hosts without one have to be passed to
// WithNameless before the expression can select anything.
func (e *FilterExpr) NeedsNames() bool {
	if e == nil {
		return false
	}
	return e.isMissingName() || slices.ContainsFunc(e.Conditions, func(c FilterExpr) bool { return c.NeedsNames() })
}

// WithNameless returns a copy of the expression in which the conditions on a
// missing name select by ids, the hosts that have no name.
func (e *FilterExpr) WithNameless(ids []uuid.UUID) *FilterExpr {
	out := *e
	if e.isMissingName() {
		out.nameless = append(make([]uuid.UUID, 0, len(ids)), ids...)
	}
	out.Conditions = slices.Clone(e.Conditions)
	for i := range out.Conditions {
		out.Conditions[i] = *out.Conditions[i].WithNameless(ids)
	}
	return &out
}

// translateMissingExpr handles the "missing" field. A missing-name condition
// that WithNameless has not resolved matches nothing with either operator, so
// a bulk action can never act on more hosts than were asked for.
func translateMissingExpr(expr *FilterExpr, startIdx int) (sqlFrag string, args []interface{}, err error) {
	switch expr.Value {
	case MissingName:
		if expr.nameless == nil {
			return "FALSE", nil, nil
		}
		sqlFrag = fmt.Sprintf("h.id = ANY($%d::uuid[])", startIdx)
		args = []interface{}{pq.Array(expr.nameless)}
	case MissingOS:
		sqlFrag = missingOSSQL
	case MissingDeviceType:
		sqlFrag = missingDeviceTypeSQL
	case MissingMAC:
		sqlFrag = missingMACSQL
	case MissingPorts:
		sqlFrag = missingPortsSQL
	case MissingServices:
		sqlFrag = missingServicesSQL
	default:
		return "", nil, fmt.Errorf("unknown %s value %q", filterFieldMissing, expr.Value)
	}
	if expr.Cmp == filterCmpIsNot {
		sqlFrag = "NOT (" + sqlFrag + ")"
	}
	return sqlFrag, args, nil
}
