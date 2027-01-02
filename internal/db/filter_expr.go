// Package db provides structured filter expression support for host queries.
// This file implements the FilterExpr type and its SQL translation logic.
package db

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/identity"
)

// FilterExpr is a discriminated union representing a structured filter expression.
// Groups have Op+Conditions set; leaves have Field+Cmp+Value set.
type FilterExpr struct {
	Op         string       `json:"op,omitempty"`         // "AND" or "OR" (groups only)
	Conditions []FilterExpr `json:"conditions,omitempty"` // sub-expressions (groups only)
	Field      string       `json:"field,omitempty"`      // field name (leaves only)
	Cmp        string       `json:"cmp,omitempty"`        // "is","is_not","contains","gt","lt","between"
	Value      string       `json:"value,omitempty"`      // primary comparison value
	Value2     string       `json:"value2,omitempty"`     // secondary value used by "between"

	// nameless is the hosts a missing-name leaf stands for; nil until WithNameless.
	nameless []uuid.UUID
	gapIDs   []uuid.UUID
	// window is what evidence counts; nil for the default one, ending now.
	window *evidenceWindow
	// among is a query for the IDs of the hosts that the filter can select at most, so
	// that a leaf reads no other ports. Empty means all hosts.
	among string
}

// filterFieldSQL maps FilterExpr field names to their SQL column expressions.
var filterFieldSQL = map[string]string{
	sortColIPAddress:          "host(h.ip_address)",
	filterFieldStatus:         filterColStatus,
	filterFieldOSFamily:       filterColOSFamily,
	filterFieldVendor:         filterColVendor,
	"notes":                   "h.notes",
	filterFieldMAC:            "h.mac_address::text",
	colService:                colService,
	filterFieldHostname:       filterColHostname,
	filterFieldResponseTimeMS: filterColResponseTimeMS,
	filterFieldFirstSeen:      filterColFirstSeen,
	filterFieldLastSeen:       filterColLastSeen,
	filterFieldDeviceType:     filterColDeviceType,
	filterFieldKnowledgeScore: filterColKnowledgeScore,
}

// filterTextFields are simple-column fields that support the "contains" (ILIKE) operator.
var filterTextFields = map[string]bool{
	sortColIPAddress:    true,
	filterFieldStatus:   true,
	filterFieldOSFamily: true,
	filterFieldVendor:   true,
	"notes":             true, filterFieldMAC: true, colService: true,
	filterFieldHostname: true,
}

// filterNumericFields are simple-column fields whose values must be parsed as integers.
var filterNumericFields = map[string]bool{
	filterFieldResponseTimeMS: true,
	filterFieldKnowledgeScore: true,
}

// filterDateFields are simple-column fields whose values must be parsed as date/time.
var filterDateFields = map[string]bool{
	filterFieldFirstSeen: true,
	filterFieldLastSeen:  true,
}

// Repeated string literals extracted as constants to satisfy goconst.
const (
	filterCmpIs          = "is"
	filterCmpIsNot       = "is_not"
	filterCmpContains    = "contains"
	filterCmpGt          = "gt"
	filterCmpLt          = "lt"
	filterCmpBetween     = "between"
	filterFieldOpenPort  = "open_port"
	filterFieldScanCount = "scan_count"
	filterOpAND          = "AND"
)

const (
	filterFieldStatus         = "status"
	filterFieldOSFamily       = "os_family"
	filterFieldVendor         = "vendor"
	filterFieldHostname       = "hostname"
	filterFieldResponseTimeMS = "response_time_ms"
	filterFieldFirstSeen      = "first_seen"
	filterFieldLastSeen       = "last_seen"
	filterFieldDeviceType     = "device_type"
	filterFieldKnowledgeScore = "knowledge_score"
)

const (
	filterColStatus         = "h.status"
	filterColOSFamily       = "h.os_family"
	filterColVendor         = "h.vendor"
	filterColHostname       = "h.hostname"
	filterColResponseTimeMS = "h.response_time_ms"
	filterColFirstSeen      = "h.first_seen"
	filterColLastSeen       = "h.last_seen"
	// The column is a smallint; the cast lets it be compared with any integer.
	filterColKnowledgeScore = "h.knowledge_score::int"
	// filterColDeviceType maps unclassified (NULL) hosts to "unknown" so that
	// filtering on unknown also finds hosts the classifier has not seen yet.
	filterColDeviceType = "COALESCE(h.device_type, 'unknown')"
	// Only a general host can be missing its OS.
	filterColOSFamilyOrUnknown = "COALESCE(NULLIF(h.os_family, ''), " +
		"CASE WHEN h.os_applicability = 'general' THEN 'Unknown' END)"
)

// OSFamilyUnknown selects general hosts missing an OS.
const OSFamilyUnknown = "Unknown"

const (
	filterFieldNetwork = "network"
	filterFieldMAC     = "mac_address"
	filterFieldTags    = "tags"
	filterFieldGroup   = "group"
	filterFieldMissing = "missing"
)

// scanCountSubquery is the correlated subquery used for the "scan_count" aggregate field.
// Split across multiple string constants to stay within the 120-character line limit.
const scanCountSubquery = "(SELECT COUNT(DISTINCT sj_f.id)" +
	" FROM scan_jobs sj_f" +
	" JOIN port_scans ps_f ON ps_f.job_id = sj_f.id" +
	" WHERE ps_f.host_id = h.id AND sj_f.status = 'completed')"

const (
	// maxFilterDepth is the maximum allowed group nesting depth (0-indexed).
	maxFilterDepth = 3

	// maxFilterConditions is the maximum number of conditions allowed in a single group.
	maxFilterConditions = 20
)

// ParseFilterExpr decodes a JSON-encoded filter expression and validates it.
// Returns an error if the JSON is malformed or the expression is structurally invalid.
func ParseFilterExpr(data []byte) (*FilterExpr, error) {
	expr, err := decodeFilterExpr(data, 0)
	if err != nil {
		return nil, err
	}
	if err := validateFilterExpr(&expr, 0); err != nil {
		return nil, err
	}
	return &expr, nil
}

// Decode each node separately so errors can name the key and the condition
// that contains it. Check key presence even for empty or null values.
func decodeFilterExpr(data []byte, depth int) (FilterExpr, error) {
	const conditionsKey = "conditions"
	var expr FilterExpr
	if depth > maxFilterDepth {
		return expr, filterDepthError()
	}
	var keys map[string]json.RawMessage
	if err := jsonv2.Unmarshal(data, &keys); err != nil {
		return expr, fmt.Errorf("invalid filter expression JSON: %w", err)
	}
	_, group := keys["op"]
	var children []json.RawMessage
	fields := map[string]any{
		"op": &expr.Op, conditionsKey: &children, "field": &expr.Field, "cmp": &expr.Cmp,
		"value": &expr.Value, "value2": &expr.Value2,
	}
	for key, raw := range keys {
		dest, known := fields[key]
		switch {
		case !known:
			return expr, fmt.Errorf("unknown key %q", key)
		case group && key != "op" && key != conditionsKey:
			return expr, fmt.Errorf("group cannot contain %q", key)
		case !group && key == conditionsKey:
			return expr, fmt.Errorf("leaf cannot contain %q", key)
		}
		if err := json.Unmarshal(raw, dest); err != nil {
			return expr, fmt.Errorf("invalid filter expression JSON in %q: %w", key, err)
		}
	}
	if !group {
		if _, present := keys["value2"]; present && expr.Cmp != filterCmpBetween {
			return expr, fmt.Errorf("%q requires cmp %q", "value2", filterCmpBetween)
		}
		return expr, nil
	}
	var err error
	expr.Conditions, err = decodeFilterConditions(children, expr.Op, depth)
	return expr, err
}

func decodeFilterConditions(children []json.RawMessage, op string, depth int) ([]FilterExpr, error) {
	if op == "" {
		return nil, fmt.Errorf("invalid group operator %q: must be AND or OR", op)
	}
	if len(children) > maxFilterConditions {
		return nil, filterConditionLimitError()
	}
	conditions := make([]FilterExpr, len(children))
	for i, raw := range children {
		child, err := decodeFilterExpr(raw, depth+1)
		if err != nil {
			return nil, fmt.Errorf("condition[%d]: %w", i, err)
		}
		conditions[i] = child
	}
	return conditions, nil
}

func filterDepthError() error {
	return fmt.Errorf("filter expression exceeds maximum nesting depth of %d", maxFilterDepth)
}

func filterConditionLimitError() error {
	return fmt.Errorf("group exceeds maximum of %d conditions", maxFilterConditions)
}

// validateFilterExpr recursively validates a filter expression.
// It enforces depth limits, group structure, and leaf field/operator compatibility.
func validateFilterExpr(expr *FilterExpr, depth int) error {
	if depth > maxFilterDepth {
		return filterDepthError()
	}

	// ── Group node ──────────────────────────────────────────────────────────
	if expr.Op != "" {
		return validateGroupExpr(expr, depth)
	}

	// ── Leaf node ───────────────────────────────────────────────────────────
	return validateLeafExpr(expr)
}

// validateGroupExpr validates a group (AND/OR) node.
func validateGroupExpr(expr *FilterExpr, depth int) error {
	if expr.Op != filterOpAND && expr.Op != "OR" {
		return fmt.Errorf("invalid group operator %q: must be AND or OR", expr.Op)
	}
	if len(expr.Conditions) == 0 {
		return emptyGroupError(expr)
	}
	if len(expr.Conditions) > maxFilterConditions {
		return filterConditionLimitError()
	}
	for i := range expr.Conditions {
		if err := validateFilterExpr(&expr.Conditions[i], depth+1); err != nil {
			return fmt.Errorf("condition[%d]: %w", i, err)
		}
	}
	return nil
}

func emptyGroupError(expr *FilterExpr) error {
	return fmt.Errorf("group with op %q must have at least one condition", expr.Op)
}

// filterAggregateFields are the fields that are not a column and are checked
// like one.
var filterAggregateFields = map[string]bool{
	filterFieldOpenPort:  true,
	filterFieldScanCount: true,
	filterFieldTags:      true,
	filterFieldGroup:     true,
}

// filterOwnValidators are the fields that check their operator and value
// themselves.
var filterOwnValidators = map[string]func(*FilterExpr) error{
	filterFieldNetwork:     validateNetworkExpr,
	filterFieldMissing:     validateMissingExpr,
	filterFieldPortScanAge: validatePortScanAgeExpr,
	filterFieldSmartGap:    validateSmartGapExpr,
	filterFieldHostID:      validateHostIDExpr,
}

func validateNetworkExpr(expr *FilterExpr) error {
	if _, err := netip.ParsePrefix(expr.Value); err != nil {
		return fmt.Errorf("invalid network: %w", err)
	}
	return validateIsOrIsNot(expr)
}

// validateLeafExpr validates a leaf (field/cmp/value) node.
func validateLeafExpr(expr *FilterExpr) error {
	if expr.Field == "" {
		return fmt.Errorf("filter expression must have either op (group) or field (leaf)")
	}

	_, isSimple := filterFieldSQL[expr.Field]
	validateOwn, hasOwnRules := filterOwnValidators[expr.Field]
	if !isSimple && !hasOwnRules && !filterAggregateFields[expr.Field] {
		return fmt.Errorf("unknown filter field %q", expr.Field)
	}

	if expr.Value == "" {
		return fmt.Errorf("filter leaf for field %q must have a non-empty value", expr.Field)
	}
	if hasOwnRules {
		return validateOwn(expr)
	}
	if expr.Field == filterFieldDeviceType && !devicetype.Valid(expr.Value) {
		return fmt.Errorf("unknown device type %q", expr.Value)
	}
	if expr.Field == filterFieldGroup {
		// uuid.Parse also takes forms PostgreSQL does not, such as urn:uuid:.
		if id, err := uuid.Parse(expr.Value); err != nil || !strings.EqualFold(id.String(), expr.Value) {
			return fmt.Errorf("group %q is not a group ID", expr.Value)
		}
	}

	return validateLeafOperator(expr)
}

// validateLeafOperator checks that the operator is valid for the leaf's field type.
func validateLeafOperator(expr *FilterExpr) error {
	// tags field: only supports "contains" and "is_not".
	if expr.Field == filterFieldTags {
		if expr.Cmp != filterCmpContains && expr.Cmp != filterCmpIsNot {
			return fmt.Errorf(
				"operator %q is not valid for %q: use contains or is_not",
				expr.Cmp, filterFieldTags,
			)
		}
		return nil
	}
	// group field: only supports "is" and "is_not".
	if expr.Field == filterFieldGroup {
		if expr.Cmp != filterCmpIs && expr.Cmp != filterCmpIsNot {
			return fmt.Errorf(
				"operator %q is not valid for %q: use is or is_not",
				expr.Cmp, filterFieldGroup,
			)
		}
		return nil
	}
	switch expr.Cmp {
	case filterCmpIs, filterCmpIsNot:
		// Valid for all fields — no additional check needed.
		return nil

	case filterCmpContains:
		if !filterTextFields[expr.Field] {
			return fmt.Errorf(
				"operator %q is only valid for text fields (status, os_family, vendor, hostname), got %q",
				expr.Cmp, expr.Field,
			)
		}
		return nil

	case filterCmpGt, filterCmpLt:
		return validateRangeField(expr.Cmp, expr.Field)

	case filterCmpBetween:
		if err := validateRangeField(expr.Cmp, expr.Field); err != nil {
			return err
		}
		if expr.Value2 == "" {
			return fmt.Errorf("operator %q requires value2 to be set", expr.Cmp)
		}
		return nil

	case "":
		return fmt.Errorf("filter leaf for field %q must have a cmp operator", expr.Field)

	default:
		return fmt.Errorf(
			"unknown cmp operator %q: must be is, is_not, contains, gt, lt, or between",
			expr.Cmp,
		)
	}
}

// validateRangeField checks whether the given field supports range operators (gt/lt/between).
func validateRangeField(cmp, field string) error {
	isRangeable := filterNumericFields[field] || filterDateFields[field] || field == filterFieldScanCount
	if !isRangeable {
		return fmt.Errorf("operator %q is only valid for numeric/date fields, got %q", cmp, field)
	}
	return nil
}

// TranslateFilterExpr converts a validated FilterExpr into a SQL fragment (no WHERE keyword)
// using positional placeholders starting at startIdx.
func TranslateFilterExpr(
	expr *FilterExpr,
	startIdx int,
) (sqlFrag string, args []interface{}, err error) {
	return filterScope(false).translate(expr, startIdx)
}

// A device matches a leaf when any address has the value. Negate the
// resulting set of devices before combining leaves, so distinct members
// can satisfy different conditions of the same AND.
type filterScope bool

func (devices filterScope) member(condition string) string {
	if !devices {
		return condition
	}
	return "h.id IN (SELECT h.device_id FROM hosts h WHERE " + condition + ")"
}

// A negative flag excludes every device with even one matching address.
// Keep the ordinary address query and its original argument for scan jobs.
func (devices filterScope) equality(c filterCondition, n int) (sql string, arg any) {
	part := fmt.Sprintf("%s = $%d", c.column, n)
	switch c.column {
	case filterColStatus, filterColDeviceType, filterColOSFamily, filterColOSFamilyOrUnknown:
		return part, c.value
	}
	if flag, ok := c.value.(bool); bool(devices) && ok && !flag {
		return "NOT (" + devices.member(part) + ")", true
	}
	return devices.member(part), c.value
}

func (devices filterScope) leaf(expr *FilterExpr, startIdx int) (sqlFrag string, values []any, err error) {
	// Unresolved conditions match nothing, even when negated.
	if !bool(devices) || (expr.isMissingName() && expr.nameless == nil) ||
		(expr.Field == filterFieldSmartGap && expr.gapIDs == nil) {
		return translateLeafExpr(expr, startIdx)
	}
	positive := *expr
	negative := expr.Cmp == filterCmpIsNot
	if negative {
		positive.Cmp = filterCmpIs
		if expr.Field == filterFieldTags {
			positive.Cmp = filterCmpContains
		}
	}
	part, args, err := translateLeafExpr(&positive, startIdx)
	if err != nil {
		return "", nil, err
	}
	part = devices.member(part)
	if negative {
		part = "NOT (" + part + ")"
	}
	return part, args, nil
}

func (devices filterScope) translate(expr *FilterExpr, startIdx int) (sqlFrag string, values []any, err error) {
	if expr.Op == "" {
		return devices.leaf(expr, startIdx)
	}
	if len(expr.Conditions) == 0 {
		return "", nil, emptyGroupError(expr)
	}
	var parts []string
	var allArgs []interface{}
	idx := startIdx

	for i := range expr.Conditions {
		part, a, e := devices.translate(&expr.Conditions[i], idx)
		if e != nil {
			return "", nil, e
		}
		parts = append(parts, "("+part+")")
		allArgs = append(allArgs, a...)
		idx += len(a)
	}

	sep := " " + expr.Op + " "
	return strings.Join(parts, sep), allArgs, nil
}

// translateLeafExpr dispatches leaf translation based on field name.
func translateLeafExpr(
	expr *FilterExpr,
	startIdx int,
) (sqlFrag string, args []interface{}, err error) {
	switch expr.Field {
	case filterFieldNetwork:
		condition := fmt.Sprintf("h.ip_address <<= $%d::inet", startIdx)
		if expr.Cmp == filterCmpIsNot {
			condition = "NOT (" + condition + ")"
		}
		return condition, []any{expr.Value}, nil
	case filterFieldOpenPort:
		return translateOpenPortExpr(expr, startIdx)
	case filterFieldScanCount:
		return translateScanCountExpr(expr, startIdx)
	case filterFieldTags:
		return translateTagsExpr(expr, startIdx)
	case colService:
		return translateServiceExpr(expr, startIdx)
	case filterFieldGroup:
		return translateGroupMembershipExpr(expr, startIdx)
	case filterFieldMissing:
		return translateMissingExpr(expr, startIdx)
	case filterFieldPortScanAge:
		return translatePortScanAgeExpr(expr, startIdx)
	case filterFieldSmartGap:
		return translateSmartGapExpr(expr, startIdx)
	case filterFieldHostID:
		return translateHostIDExpr(expr, startIdx)
	default:
		return translateSimpleExpr(expr, startIdx)
	}
}

// translateTagsExpr handles the tags array-containment field.
// "contains" checks that the host has the given tag, in any case; "is_not"
// inverts it.
func translateTagsExpr(
	expr *FilterExpr,
	startIdx int,
) (sqlFrag string, args []interface{}, err error) {
	subquery := fmt.Sprintf("h.tags @> ARRAY[$%d]::text[]", startIdx)
	tag := NormalizeHostTag(expr.Value)
	args = []interface{}{tag}
	if tag == "slow-scan" {
		// Existing manual labels must not make a fast host match the automatic filter.
		subquery = "EXISTS (SELECT FROM latest_host_scan_timing t WHERE t.host_id = h.id AND t.slow)"
		args = nil
	}
	if expr.Cmp == filterCmpIsNot {
		subquery = "NOT (" + subquery + ")"
	}
	return subquery, args, nil
}

// translateGroupMembershipExpr handles the group membership field via a correlated EXISTS subquery.
// "is" checks that the host is a member of the given group; "is_not" inverts it, but
// matches nothing once the group is deleted, rather than every host.
func translateGroupMembershipExpr(
	expr *FilterExpr,
	startIdx int,
) (sqlFrag string, args []interface{}, err error) {
	subquery := fmt.Sprintf(
		"EXISTS (SELECT 1 FROM host_group_members hgm_f"+
			" WHERE hgm_f.host_id = h.id AND hgm_f.group_id = $%d::uuid)",
		startIdx,
	)
	if expr.Cmp == filterCmpIsNot {
		subquery = fmt.Sprintf(
			"(EXISTS (SELECT 1 FROM host_groups hg_f WHERE hg_f.id = $%d::uuid) AND NOT %s)", startIdx, subquery)
	}
	return subquery, []interface{}{expr.Value}, nil
}

// Match the same current, attributable service as the address list.
func translateServiceExpr(expr *FilterExpr, n int) (condition string, args []any, err error) {
	op, val := "=", expr.Value
	if expr.Cmp == filterCmpContains {
		op, val = "ILIKE", containsPattern(val)
	}
	window := expr.window
	if window == nil {
		fallback := newEvidenceWindow(time.Now(), identity.Policy{})
		window = &fallback
	}
	since, until := "$"+strconv.Itoa(n+1), "$"+strconv.Itoa(n+2)
	args = []any{val, window.since, window.until}
	condition = `h.id IN (SELECT p.host_id FROM ` + openPortStates + ` p
	JOIN hosts service_host ON service_host.id = p.host_id
	` + confirmedServiceJoin("p", expr.among, since, until, true, "") + `
	WHERE ` + displayServiceSQL("service_host", "p") + " " + op + " $" + strconv.Itoa(n) + ")"
	if expr.Cmp == filterCmpIsNot {
		condition = "NOT " + condition
	}
	return condition, args, nil
}

// translateOpenPortExpr handles the open_port aggregate field via a correlated EXISTS subquery.
// Operator "is" checks that the port's latest state is open on some protocol; "is_not" wraps
// with NOT EXISTS. It is the rule the dashboard's top ports count uses.
func translateOpenPortExpr(
	expr *FilterExpr,
	startIdx int,
) (sqlFrag string, args []interface{}, err error) {
	port, e := strconv.Atoi(expr.Value)
	if e != nil || port < 1 || port > 65535 {
		return "", nil, fmt.Errorf(
			"open_port value must be a valid port number (1-65535), got %q", expr.Value,
		)
	}

	subquery := fmt.Sprintf(
		"EXISTS (SELECT 1 FROM "+currentPortScans+" ps_f"+
			" WHERE ps_f.host_id = h.id AND ps_f.port = $%d AND ps_f.state = 'open')",
		startIdx,
	)
	if expr.Cmp == filterCmpIsNot {
		subquery = "NOT " + subquery
	}
	return subquery, []interface{}{port}, nil
}

// translateScanCountExpr handles the scan_count aggregate field via a correlated COUNT subquery.
func translateScanCountExpr(
	expr *FilterExpr,
	startIdx int,
) (sqlFrag string, args []interface{}, err error) {
	switch expr.Cmp {
	case filterCmpIs:
		val, e := strconv.Atoi(expr.Value)
		if e != nil {
			return "", nil, fmt.Errorf("scan_count value must be an integer: %w", e)
		}
		return fmt.Sprintf("%s = $%d", scanCountSubquery, startIdx), []interface{}{val}, nil

	case filterCmpIsNot:
		val, e := strconv.Atoi(expr.Value)
		if e != nil {
			return "", nil, fmt.Errorf("scan_count value must be an integer: %w", e)
		}
		return fmt.Sprintf("%s != $%d", scanCountSubquery, startIdx), []interface{}{val}, nil

	case filterCmpGt:
		val, e := strconv.Atoi(expr.Value)
		if e != nil {
			return "", nil, fmt.Errorf("scan_count value must be an integer: %w", e)
		}
		return fmt.Sprintf("%s > $%d", scanCountSubquery, startIdx), []interface{}{val}, nil

	case filterCmpLt:
		val, e := strconv.Atoi(expr.Value)
		if e != nil {
			return "", nil, fmt.Errorf("scan_count value must be an integer: %w", e)
		}
		return fmt.Sprintf("%s < $%d", scanCountSubquery, startIdx), []interface{}{val}, nil

	case filterCmpBetween:
		val1, e := strconv.Atoi(expr.Value)
		if e != nil {
			return "", nil, fmt.Errorf("scan_count value must be an integer: %w", e)
		}
		val2, e := strconv.Atoi(expr.Value2)
		if e != nil {
			return "", nil, fmt.Errorf("scan_count value2 must be an integer: %w", e)
		}
		sql := fmt.Sprintf("%s BETWEEN $%d AND $%d", scanCountSubquery, startIdx, startIdx+1)
		return sql, []interface{}{val1, val2}, nil

	default:
		return "", nil, fmt.Errorf("unsupported operator %q for scan_count", expr.Cmp)
	}
}

// isOSFamilyUnknownExpr reports whether expr compares os_family with
// OSFamilyUnknown, which stands for hosts with no OS family, as the os
// query parameter does.
func isOSFamilyUnknownExpr(expr *FilterExpr) bool {
	return expr.Field == filterFieldOSFamily &&
		(expr.Cmp == filterCmpIs || expr.Cmp == filterCmpIsNot) &&
		strings.EqualFold(strings.TrimSpace(expr.Value), OSFamilyUnknown)
}

// normalizeOSFamilyExpr rewrites an os_family is/is_not leaf: Unknown
// compares hosts without a family, as the os query parameter does, and any
// other value is normalized ("FreeBSD" → "BSD") like stored families.
// Other leaves are returned unchanged.
func normalizeOSFamilyExpr(expr *FilterExpr, col string) (out *FilterExpr, outCol string) {
	if expr.Field != filterFieldOSFamily || (expr.Cmp != filterCmpIs && expr.Cmp != filterCmpIsNot) {
		return expr, col
	}
	if isOSFamilyUnknownExpr(expr) {
		return &FilterExpr{Field: expr.Field, Cmp: expr.Cmp, Value: OSFamilyUnknown}, filterColOSFamilyOrUnknown
	}
	return &FilterExpr{Field: expr.Field, Cmp: expr.Cmp, Value: osGroupName(expr.Value)}, col
}

// translateSimpleExpr handles fields that map directly to a SQL column expression.
func translateSimpleExpr(
	expr *FilterExpr,
	startIdx int,
) (sqlFrag string, args []interface{}, err error) {
	col, ok := filterFieldSQL[expr.Field]
	if !ok {
		return "", nil, fmt.Errorf("unknown filter field %q", expr.Field)
	}
	expr, col = normalizeOSFamilyExpr(expr, col)

	if filterDateFields[expr.Field] && expr.Cmp != filterCmpBetween {
		if day, e := time.Parse(time.DateOnly, expr.Value); e == nil {
			return translateWholeDayExpr(expr, col, day, startIdx)
		}
	}

	switch expr.Cmp {
	case filterCmpIs:
		val, e := parseFieldValue(expr.Field, expr.Value)
		if e != nil {
			return "", nil, e
		}
		return fmt.Sprintf("%s = $%d", col, startIdx), []interface{}{val}, nil

	case filterCmpIsNot:
		val, e := parseFieldValue(expr.Field, expr.Value)
		if e != nil {
			return "", nil, e
		}
		return fmt.Sprintf("%s IS DISTINCT FROM $%d", col, startIdx), []interface{}{val}, nil

	case filterCmpContains:
		pattern := containsPattern(expr.Value)
		return fmt.Sprintf("%s ILIKE $%d", col, startIdx), []interface{}{pattern}, nil

	case filterCmpGt:
		val, e := parseFieldValue(expr.Field, expr.Value)
		if e != nil {
			return "", nil, e
		}
		return fmt.Sprintf("%s > $%d", col, startIdx), []interface{}{val}, nil

	case filterCmpLt:
		val, e := parseFieldValue(expr.Field, expr.Value)
		if e != nil {
			return "", nil, e
		}
		return fmt.Sprintf("%s < $%d", col, startIdx), []interface{}{val}, nil

	case filterCmpBetween:
		return translateBetweenExpr(expr, col, startIdx)

	default:
		return "", nil, fmt.Errorf("unsupported operator %q for field %q", expr.Cmp, expr.Field)
	}
}

// translateWholeDayExpr compares a date column with a calendar date, which
// stands for the full UTC day: gt means after its end, lt before its start.
func translateWholeDayExpr(
	expr *FilterExpr, col string, day time.Time, startIdx int,
) (sqlFrag string, args []interface{}, err error) {
	nextDay := day.AddDate(0, 0, 1)
	within := fmt.Sprintf("(%s >= $%d AND %s < $%d)", col, startIdx, col, startIdx+1)

	switch expr.Cmp {
	case filterCmpIs:
		return within, []interface{}{day, nextDay}, nil
	case filterCmpIsNot:
		// IS NOT TRUE also matches hosts without a value, like IS DISTINCT FROM.
		return within + " IS NOT TRUE", []interface{}{day, nextDay}, nil
	case filterCmpGt:
		return fmt.Sprintf("%s >= $%d", col, startIdx), []interface{}{nextDay}, nil
	case filterCmpLt:
		return fmt.Sprintf("%s < $%d", col, startIdx), []interface{}{day}, nil
	default:
		return "", nil, fmt.Errorf("unsupported operator %q for field %q", expr.Cmp, expr.Field)
	}
}

func translateBetweenExpr(expr *FilterExpr, col string, startIdx int) (sqlFrag string, args []interface{}, err error) {
	from, err := parseFieldValue(expr.Field, expr.Value)
	if err != nil {
		return "", nil, err
	}
	if filterDateFields[expr.Field] {
		if day, err := time.Parse(time.DateOnly, expr.Value2); err == nil {
			// A calendar date includes the full UTC day. Timestamps below
			// remain exact, inclusive upper bounds.
			query := fmt.Sprintf("(%s >= $%d AND %s < $%d)", col, startIdx, col, startIdx+1)
			return query, []interface{}{from, day.AddDate(0, 0, 1)}, nil
		}
	}
	to, err := parseFieldValue(expr.Field, expr.Value2)
	if err != nil {
		return "", nil, err
	}
	return fmt.Sprintf("%s BETWEEN $%d AND $%d", col, startIdx, startIdx+1), []interface{}{from, to}, nil
}

// parseFieldValue converts a raw string value to the appropriate Go type for the given field.
// Numeric fields are parsed as int; date fields are parsed as time.Time; others remain strings.
func parseFieldValue(field, value string) (interface{}, error) {
	if filterNumericFields[field] {
		val, err := strconv.Atoi(value)
		if err != nil {
			return nil, fmt.Errorf("field %q value %q must be an integer: %w", field, value, err)
		}
		return val, nil
	}
	if filterDateFields[field] {
		return parseDateTimeValue(value)
	}
	return value, nil
}

// parseDateTimeValue parses a date/time string in RFC3339 or date-only ("2006-01-02") format.
func parseDateTimeValue(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	if t, err := time.Parse(time.DateOnly, s); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf(
		"invalid date/time value %q: must be RFC3339 or YYYY-MM-DD format", s,
	)
}
