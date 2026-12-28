package db

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/anstrom/scanorama/internal/identity"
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
)

// missingServicesSQL holds for a host with an open port that nothing identified, among
// the hosts selected (see portCoverageSQL).
func missingServicesSQL(selected, since, until string) string {
	return "h.id IN (SELECT host_id FROM (" + portCoverageSQL(selected, since, until) + ") ports" +
		" WHERE open_ports > identified_ports)"
}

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
	return e.edited(func(c *FilterExpr) {
		if c.isMissingName() {
			c.nameless = append(make([]uuid.UUID, 0, len(ids)), ids...)
		}
	})
}

// within returns a copy of the expression that uses the evidence of window.
func (e *FilterExpr) within(window evidenceWindow) *FilterExpr {
	return e.edited(func(c *FilterExpr) { c.window = &window })
}

// edited returns a copy of the expression after edit has changed each of its parts.
func (e *FilterExpr) edited(edit func(*FilterExpr)) *FilterExpr {
	if e == nil {
		return nil
	}
	out := *e
	edit(&out)
	out.Conditions = slices.Clone(e.Conditions)
	for i := range out.Conditions {
		out.Conditions[i] = *out.Conditions[i].edited(edit)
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
		window := newEvidenceWindow(time.Now(), identity.Policy{})
		if expr.window != nil {
			window = *expr.window
		}
		sqlFrag = missingServicesSQL(expr.among, fmt.Sprintf("$%d", startIdx), fmt.Sprintf("$%d", startIdx+1))
		args = []interface{}{window.since, window.until}
	default:
		return "", nil, fmt.Errorf("unknown %s value %q", filterFieldMissing, expr.Value)
	}
	if expr.Cmp == filterCmpIsNot {
		sqlFrag = "NOT (" + sqlFrag + ")"
	}
	return sqlFrag, args, nil
}
