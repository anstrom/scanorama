package db

import (
	"context"
	"fmt"
	"slices"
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

var smartGapValues = []string{SmartGapNoOSInfo, SmartGapNoPorts, SmartGapNoServices, SmartGapStale}

// Project the decision before SQL orders or pages the result. Only the four
// existing suggestion actions have filters. A host can match at most one.
func (db *DB) smartGaps(ctx context.Context, network string, window evidenceWindow) (
	map[string][]uuid.UUID, SmartScanSuggestionCounts, error,
) {
	hosts, err := db.scanHosts(ctx, window, nil, network)
	if err != nil {
		return nil, SmartScanSuggestionCounts{}, err
	}
	gaps := make(map[string][]uuid.UUID)
	counts := SmartScanSuggestionCounts{Total: len(hosts)}
	const wellKnown = 80
	req := ScanRequest{Intent: IntentExplicit, Now: window.until}
	for id, h := range hosts {
		if h.host.KnowledgeScore >= wellKnown {
			counts.WellKnown++
		}
		d := DecideScan(req, &h.host, h.ScanKnowledge, h.History, h.excluded)
		var gap string
		switch d.Stage {
		case StageOS:
			gap = SmartGapNoOSInfo
		case StagePorts:
			gap = SmartGapNoPorts
		case StageServices:
			gap = SmartGapNoServices
		case StageRefresh:
			gap = SmartGapStale
		default:
			continue
		}
		gaps[gap] = append(gaps[gap], id)
	}
	counts.NoOSInfo, counts.NoPorts = len(gaps[SmartGapNoOSInfo]), len(gaps[SmartGapNoPorts])
	counts.NoServices, counts.Stale = len(gaps[SmartGapNoServices]), len(gaps[SmartGapStale])
	return gaps, counts, nil
}

func (db *DB) bindGaps(ctx context.Context, expr *FilterExpr, network string) error {
	var gaps map[string][]uuid.UUID
	var err error
	var visit func(*FilterExpr)
	visit = func(e *FilterExpr) {
		if e == nil || err != nil {
			return
		}
		if e.Field == filterFieldSmartGap {
			if gaps == nil {
				if v := db.inventory(ctx); v != nil {
					v.gapFilter = true
				}
				gaps, _, err = db.smartGaps(ctx, network, *e.window)
			}
			e.gapIDs = append([]uuid.UUID{}, gaps[e.Value]...)
		}
		for i := range e.Conditions {
			visit(&e.Conditions[i])
		}
	}
	visit(expr)
	return err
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

func translateSmartGapExpr(expr *FilterExpr, startIdx int) (sqlFrag string, args []interface{}, err error) {
	if expr.gapIDs == nil {
		return "FALSE", nil, nil
	}
	sqlFrag = fmt.Sprintf("h.id = ANY($%d::uuid[])", startIdx)
	if expr.Cmp == filterCmpIsNot {
		sqlFrag = "NOT (" + sqlFrag + ")"
	}
	return sqlFrag, []any{pq.Array(expr.gapIDs)}, nil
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
