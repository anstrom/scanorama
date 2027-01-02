// Package db provides typed repository for scan-related database operations.
package db

import (
	"context"
	"database/sql"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/errors"
)

// sort direction constants used in ORDER BY clauses throughout this package.
const (
	sortOrderASC  = "ASC"
	sortOrderDESC = "DESC"
)

// colName constants are DB column name strings shared across repository files.
const (
	colCreatedAt      = "created_at"
	colDuration       = "duration"
	colUpdatedAt      = "updated_at"
	colStartedAt      = "started_at"
	colCompletedAt    = "completed_at"
	colStatus         = "status"
	colName           = "name"
	colDescription    = "description"
	colScanType       = "scan_type"
	colOSDetection    = "os_detection"
	detailsRunOptions = "run_options"
	colEnabled        = "enabled"
	colCronExpression = "cron_expression"
	colNextRun        = "next_run"
	colLastRun        = "last_run"
	colNullJSON       = "null"
)

// ScanRepository implements ScanStore against a *DB connection.
type ScanRepository struct {
	db *DB
}

// NewScanRepository creates a new ScanRepository.
func NewScanRepository(db *DB) *ScanRepository {
	return &ScanRepository{db: db}
}

// DB returns the underlying *DB connection.
// This is used by the scan handler to obtain a concrete *DB for the scan runner.
func (r *ScanRepository) DB() *DB {
	return r.db
}

// GetProfile satisfies the ScanStore interface by delegating to ProfileRepository.
func (r *ScanRepository) GetProfile(ctx context.Context, id string) (*ScanProfile, error) {
	return NewProfileRepository(r.db).GetProfile(ctx, id)
}

// buildScanFilters creates WHERE clause and args for scan filtering.
func buildScanFilters(filters ScanFilters) (whereClause string, args []interface{}) {
	var conditions []filterCondition

	if filters.Status != "" {
		conditions = append(conditions, filterCondition{"sj.status", filters.Status})
	}
	if filters.ScanType != "" {
		scanTypeExpr := "COALESCE(sj.execution_details->>'scan_type', sp.scan_type, n.scan_type)"
		conditions = append(conditions, filterCondition{scanTypeExpr, filters.ScanType})
	}
	if filters.ProfileID != nil {
		conditions = append(conditions, filterCondition{"sj.profile_id", *filters.ProfileID})
	}

	whereClause, args = buildWhereClause(conditions)
	return appendScanTextFilters(filters, whereClause, args)
}

// scanOriginResultColumns are the columns processScanRow reads after
// execution_details: what started the scan, a summary of its result, the
// nmap version that ran it and the targets nmap skipped. Every query that
// feeds processScanRow selects them.
const scanOriginResultColumns = `
			sj.source,
			sj.network_id,
			NULLIF(sj.scan_stats->>'hosts_up', '')::int                    AS hosts_up,
			(SELECT COUNT(*) FROM port_scans ps
				WHERE ps.job_id = sj.id AND ps.state = 'open')             AS open_ports,
			NULLIF(sj.scan_stats->>'nmap_version', '')                     AS nmap_version,
			sj.scan_stats->'skipped_targets'                               AS skipped_targets,
			NULLIF(sj.scan_stats->>'skipped_target_count', '')::int        AS skipped_target_count`

// scanNameExpr and scanTargetsExpr are what ?search= matches: the scan's own
// name (or its network's) and its stored target list or network CIDR.
const (
	scanNameExpr    = "COALESCE(sj.execution_details->>'name', n.name, '')"
	scanTargetsExpr = "COALESCE(sj.execution_details->>'scan_targets', '') || ' ' || COALESCE(n.cidr::text, '')"
)

// stoppedScanCondition selects the scans for which Scan.Stopped is true.
const stoppedScanCondition = `(sj.status = 'failed'
	AND COALESCE(sj.error_message, '') IN ('` + scanStoppedMessage + `', '` + scanCancelledMessage + `'))`

// unresolvedScanCondition selects the scans ScanFilters.Unresolved describes.
// Two target lists are the same when each contains the other, in any order; a
// scan without a list of its own targets its network.
const unresolvedScanCondition = `sj.status = 'failed'
	AND COALESCE(sj.completed_at, sj.started_at) > NOW() - INTERVAL '24 hours'
	AND NOT ` + stoppedScanCondition + `
	AND NOT EXISTS (
		SELECT 1
		FROM scan_jobs later
		LEFT JOIN networks ln ON later.network_id = ln.id
		CROSS JOIN LATERAL (SELECT
			COALESCE(sj.execution_details->'scan_targets', jsonb_build_array(n.cidr::text)) AS failed,
			COALESCE(later.execution_details->'scan_targets', jsonb_build_array(ln.cidr::text)) AS completed
		) targets
		WHERE later.status = 'completed'
		  AND later.started_at > sj.started_at
		  AND targets.failed @> targets.completed
		  AND targets.completed @> targets.failed)`

// appendScanTextFilters adds the conditions that are not plain equality: the
// source filters, the unresolved and stopped filters and the name/target search. Values are bound as parameters.
func appendScanTextFilters(
	filters ScanFilters, whereClause string, args []interface{},
) (newWhere string, newArgs []interface{}) {
	var extra []string
	if filters.Source != "" {
		args = append(args, filters.Source)
		extra = append(extra, fmt.Sprintf("sj.source = $%d", len(args)))
	}
	if filters.HideAutomatic {
		// A remote scan is one a person ran by hand, like an API scan.
		extra = append(extra, fmt.Sprintf("(sj.source IS NULL OR sj.source IN ('%s', '%s'))",
			ScanSourceAPI, ScanSourceRemote))
	}
	if filters.Unresolved {
		extra = append(extra, unresolvedScanCondition)
	}
	if filters.Stopped != nil {
		condition := stoppedScanCondition
		if !*filters.Stopped {
			condition = "NOT " + condition
		}
		extra = append(extra, condition)
	}
	if filters.Search != "" {
		args = append(args, containsPattern(filters.Search))
		extra = append(extra, fmt.Sprintf("((%s) ILIKE $%d OR (%s) ILIKE $%d)",
			scanNameExpr, len(args), scanTargetsExpr, len(args)))
	}
	if len(extra) == 0 {
		return whereClause, args
	}
	if whereClause == "" {
		return "WHERE " + strings.Join(extra, " AND "), args
	}
	return whereClause + " AND " + strings.Join(extra, " AND "), args
}

// scanCountBaseQuery is the invariant part of the COUNT query used by getScanCount.
const scanCountBaseQuery = `SELECT COUNT(*) FROM scan_jobs sj ` +
	`LEFT JOIN networks n ON sj.network_id = n.id ` +
	`LEFT JOIN scan_profiles sp ON sj.profile_id = sp.id`

// getScanCount gets total count of scans matching filters.
// whereClause is produced by buildWhereClause and contains only parameterized
// placeholders ($N) with hardcoded column names — no user data is concatenated.
func (r *ScanRepository) getScanCount(ctx context.Context, whereClause string, args []interface{}) (int64, error) {
	q := scanCountBaseQuery
	if whereClause != "" {
		q += " " + whereClause
	}

	var total int64
	if err := r.db.QueryRowContext(ctx, q, args...).Scan(&total); err != nil {
		return 0, sanitizeDBError("get scan count", err)
	}
	return total, nil
}

// processScanRow reads a scan from a *sql.Row or *sql.Rows. extra receives the
// columns a query selects after scanOriginResultColumns.
func processScanRow(rows interface{ Scan(...any) error }, extra ...any) (*Scan, error) {
	scan := &Scan{}
	var name sql.NullString
	var networkCIDR sql.NullString
	var scanType sql.NullString
	var ports sql.NullString
	var profileID *string
	var description sql.NullString
	var execDetailsStr sql.NullString
	var source, networkID sql.NullString
	var hostsUp, openPorts, skippedCount sql.NullInt64
	var skippedTargets []byte

	dest := []any{
		&scan.ID,
		&name,
		&description,
		&networkCIDR,
		&scanType,
		&ports,
		&profileID,
		&scan.Status,
		&scan.CreatedAt,
		&scan.StartedAt,
		&scan.CompletedAt,
		&scan.ErrorMessage,
		&execDetailsStr,
		&source,
		&networkID,
		&hostsUp,
		&openPorts,
		&scan.NmapVersion,
		&skippedTargets,
		&skippedCount,
	}
	err := rows.Scan(slices.Concat(dest, extra)...)
	if err != nil {
		return nil, fmt.Errorf("failed to scan row: %w", err)
	}

	if source.Valid {
		scan.Source = &source.String
	}
	if networkID.Valid {
		id, perr := uuid.Parse(networkID.String)
		if perr == nil {
			scan.NetworkID = &id
		}
	}
	if hostsUp.Valid {
		n := int(hostsUp.Int64)
		scan.HostsUp = &n
	}
	n := int(openPorts.Int64)
	scan.OpenPorts = &n
	scan.SkippedTargets = skippedTargetsFromStats(skippedTargets)
	scan.SkippedTargetCount = int(skippedCount.Int64)

	if description.Valid {
		scan.Description = description.String
	}

	scan.Name = name.String
	scan.ScanType = scanType.String
	scan.Ports = ports.String
	if err := scan.loadTargets(execDetailsStr.String, networkCIDR.String); err != nil {
		return nil, err
	}
	scan.RunOptions = runOptionsFromExecDetails(execDetailsStr.String)

	if profileID != nil {
		scan.ProfileID = profileID
	}

	if scan.CompletedAt != nil {
		scan.UpdatedAt = *scan.CompletedAt
	} else if scan.StartedAt != nil {
		scan.UpdatedAt = *scan.StartedAt
	} else {
		scan.UpdatedAt = scan.CreatedAt
	}

	if scan.StartedAt != nil && scan.CompletedAt != nil {
		d := scan.CompletedAt.Sub(*scan.StartedAt).String()
		scan.DurationStr = &d
		scan.DurationMs = DurationMs(scan.StartedAt, scan.CompletedAt)
	}

	if scan.Ports != "" {
		p := scan.Ports
		scan.PortsScanned = &p
	}

	return scan, nil
}

// validScanSortColumns maps the columns a list sorts by to SQL.
var validScanSortColumns = map[string]string{
	colStatus:      "sj.status",
	colCreatedAt:   "sj.created_at",
	colStartedAt:   "sj.started_at",
	colCompletedAt: "sj.completed_at",
	colDuration:    "(sj.completed_at - sj.started_at)",
	colScanType:    "COALESCE(sj.execution_details->>'scan_type', sp.scan_type, n.scan_type, '')",
}

// scanListSelect selects what processScanRow reads, without any condition.
const scanListSelect = `
		SELECT
			sj.id,
			COALESCE(sj.execution_details->>'name', n.name, '')           AS name,
			COALESCE(sj.execution_details->>'description', n.description) AS description,
			n.cidr::text                                                   AS network_cidr,
			COALESCE(sj.execution_details->>'scan_type', sp.scan_type, n.scan_type, '') AS scan_type,
			COALESCE(sj.execution_details->>'ports', n.scan_ports, '')    AS ports,
			sj.profile_id,
			sj.status,
			sj.created_at,
			sj.started_at,
			sj.completed_at,
			sj.error_message,
			sj.execution_details::text                                     AS execution_details,` +
	scanOriginResultColumns + `
		FROM scan_jobs sj
		LEFT JOIN networks n ON sj.network_id = n.id
		LEFT JOIN scan_profiles sp ON sj.profile_id = sp.id
	`

// ListScans retrieves scans with filtering and pagination.
func (r *ScanRepository) ListScans(
	ctx context.Context, filters ScanFilters, offset, limit int,
) ([]*Scan, int64, error) {
	whereClause, args := buildScanFilters(filters)

	total, err := r.getScanCount(ctx, whereClause, args)
	if err != nil {
		return nil, 0, err
	}

	argIndex := len(args)
	orderByClause := " ORDER BY sj.created_at DESC NULLS LAST, sj.id"
	if filters.SortBy != "" {
		if col, ok := validScanSortColumns[filters.SortBy]; ok {
			dir := sortOrderASC
			if strings.EqualFold(filters.SortOrder, sortOrderDESC) {
				dir = sortOrderDESC
			}
			orderByClause = fmt.Sprintf(" ORDER BY %s %s NULLS LAST, sj.id", col, dir)
		}
	}
	listQuery := fmt.Sprintf("%s %s%s LIMIT $%d OFFSET $%d",
		scanListSelect, whereClause, orderByClause, argIndex+1, argIndex+2)
	args = append(args, limit, offset)

	rows, err := r.db.QueryContext(ctx, listQuery, args...)
	if err != nil {
		return nil, 0, sanitizeDBError("list scans", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			slog.Warn("error closing rows", "error", err)
		}
	}()

	scans := make([]*Scan, 0)
	for rows.Next() {
		scan, err := processScanRow(rows)
		if err != nil {
			return nil, 0, err
		}
		scans = append(scans, scan)
	}

	if err = rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("failed to iterate scan rows: %w", err)
	}

	return scans, total, nil
}

// RunDetails is what a scan made outside CreateScan stores about itself in
// execution_details, under the same keys CreateScan uses, so it reads back
// with its own name, targets, ports and scan type rather than its network's.
type RunDetails struct {
	Name        string
	Targets     []string
	Ports       string
	ScanType    string
	OSDetection bool
	RunOptions  ScanRunOptions
}

// JSON returns the execution_details value for d.
func (d RunDetails) JSON() (JSONB, error) {
	details := map[string]interface{}{
		colOSDetection: d.OSDetection,
		"name":         d.Name,
		"ports":        d.Ports,
		colScanType:    d.ScanType,
		"scan_targets": d.Targets,
	}
	if !d.RunOptions.IsZero() {
		details[detailsRunOptions] = d.RunOptions
	}
	b, err := json.Marshal(details)
	if err != nil {
		return nil, fmt.Errorf("marshal execution details: %w", err)
	}
	return JSONB(b), nil
}

// createScanJob inserts a single scan_jobs row.
//
// The scan's own ports, scan_type and run options are always stored in
// execution_details, so a scan keeps the settings it was created with even
// when it is linked to an existing networks row or a profile.
//
// The scan's own name and description are stored there too, so a scan linked
// to a network keeps its own name instead of showing the network's. Older
// rows without a stored name still fall back to the networks row on read.
//
// networkID is nil for every scan not started for a network.
//
// The full target list is always stored in execution_details["scan_targets"],
// so GetScan returns every target instead of only the network CIDR.
func createScanJob(ctx context.Context, tx *sql.Tx, jobID uuid.UUID, networkID *uuid.UUID,
	now time.Time, input *CreateScanInput, smartScan *uuid.UUID, starter *Starter) error {
	details := map[string]interface{}{
		colOSDetection: input.OSDetection,
		"name":         input.Name,
		colDescription: input.Description,
		"ports":        input.Ports,
		colScanType:    input.ScanType,
	}

	// Always persist the target list: a scan linked to a network need not
	// target the network's CIDR (StartNetworkScan targets its up hosts), and
	// host scan history matches hosts against these targets.
	details["scan_targets"] = input.Targets
	if len(input.TargetHostIDs) > 0 {
		details["target_host_ids"] = input.TargetHostIDs
	}

	if input.RunOptions != nil && !input.RunOptions.IsZero() {
		details[detailsRunOptions] = input.RunOptions
	}

	execDetailsJSON, err := json.Marshal(details)
	if err != nil {
		return fmt.Errorf("marshal execution details: %w", err)
	}

	// Pass nil as the network_id argument when there is no linked network so
	// the driver sends a proper SQL NULL (uuid.Nil would insert a zero UUID).
	var networkIDArg interface{}
	if networkID != nil {
		networkIDArg = *networkID
	}

	key := input.Smart
	_, err = tx.ExecContext(ctx, `
		INSERT INTO scan_jobs (id, network_id, profile_id, status, created_at, execution_details, source,
			smart_stage, stage_variant, stage_address, address_period, smart_scan_id, started_by)
		VALUES ($1, $2, $3, 'pending', $4, $5, $6, NULLIF($7, ''), NULLIF($8, ''), NULLIF($9, '')::inet,
			CASE WHEN $7 <> '' THEN $10::bigint END, $11, $12)
	`, jobID, networkIDArg, input.ProfileID, now, string(execDetailsJSON), input.Source,
		key.Stage, key.Variant, key.Address, key.Period, smartScan, starter)
	if err != nil {
		return sanitizeDBError("create scan job", err)
	}
	return nil
}

// buildScanResponse builds the scan response object.
func buildScanResponse(jobID uuid.UUID, name, description string, targets []string,
	scanType, ports string, profileID *string, now time.Time) *Scan {
	scan := &Scan{
		ID:          jobID,
		Name:        name,
		Description: description,
		Targets:     targets,
		ScanType:    scanType,
		Ports:       ports,
		Status:      ScanJobStatusPending,
		CreatedAt:   now,
		UpdatedAt:   now,
	}

	if profileID != nil {
		scan.ProfileID = profileID
	}

	return scan
}

// CreateScan creates a new scan record.
func (r *ScanRepository) CreateScan(ctx context.Context, input CreateScanInput) (*Scan, error) {
	if input.Name == "" {
		return nil, errors.NewScanError(errors.CodeValidation, "name is required")
	}
	if input.ScanType == "" {
		return nil, errors.NewScanError(errors.CodeValidation, "scan_type is required")
	}
	if len(input.Targets) == 0 {
		return nil, errors.NewScanError(errors.CodeValidation, "targets are required")
	}

	tx, err := r.db.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer rollbackTx(tx)

	now := time.Now().UTC()
	jobID := uuid.New()

	// Only a scan started for a network (StartNetworkScan) is linked to it.
	// Any other scan, of hosts or of a range, is stored with network_id NULL:
	// its name, targets and settings live in execution_details, a scan never
	// creates a networks row, and deleting a network never cancels ad-hoc scans.
	networkID := input.NetworkID

	starter := StarterFrom(ctx)
	smartScan, err := joinSmartScan(ctx, tx, &input, starter)
	if err != nil {
		return nil, err
	}
	if err := createScanJob(ctx, tx, jobID, networkID, now, &input, smartScan, starter); err != nil {
		return nil, err
	}

	if opts := input.RunOptions; opts != nil && opts.SmartRunID != nil {
		if err := linkSmartRunStep(ctx, tx, *opts.SmartRunID, jobID, input.Smart); err != nil {
			return nil, err
		}
	}

	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("failed to commit transaction: %w", err)
	}

	scan := buildScanResponse(jobID, input.Name, input.Description, input.Targets,
		input.ScanType, input.Ports, input.ProfileID, now)
	scan.TargetHostIDs = input.TargetHostIDs
	scan.Smart = input.Smart
	return scan, nil
}

// loadTargets restores the addresses and selected owners together. Only
// legacy scans without a selection can fall back to the network CIDR.
func (s *Scan) loadTargets(details, networkCIDR string) error {
	var stored struct {
		Targets json.RawMessage      `json:"scan_targets"`
		HostIDs map[string]uuid.UUID `json:"target_host_ids"`
	}
	if details != "" {
		if err := json.Unmarshal([]byte(details), &stored); err != nil {
			return fmt.Errorf("read scan target host IDs: %w", err)
		}
	}
	if err := json.Unmarshal(stored.Targets, &s.Targets); err != nil || len(s.Targets) == 0 {
		if len(stored.HostIDs) > 0 {
			return fmt.Errorf("missing targets for selected hosts")
		}
		s.Targets = []string{networkCIDR}
	}
	s.TargetHostIDs = stored.HostIDs
	return nil
}

// runOptionsFromExecDetails returns the run options stored in the
// execution_details JSON by createScanJob, or nil when there are none.
func runOptionsFromExecDetails(execDetailsJSON string) *ScanRunOptions {
	if execDetailsJSON == "" {
		return nil
	}
	var execDetails map[string]json.RawMessage
	if err := json.Unmarshal([]byte(execDetailsJSON), &execDetails); err != nil {
		return nil
	}
	raw, ok := execDetails[detailsRunOptions]
	if !ok {
		return nil
	}
	var opts ScanRunOptions
	if err := json.Unmarshal(raw, &opts); err != nil {
		slog.Warn("ignoring malformed scan run options", "error", err)
		return nil
	}
	return &opts
}

// skippedTargetsFromStats decodes the skipped_targets of a scan's stats. A
// scan that skipped none has an empty list.
func skippedTargetsFromStats(raw []byte) []SkippedTarget {
	if len(raw) == 0 {
		return make([]SkippedTarget, 0)
	}
	var skipped []SkippedTarget
	if err := json.Unmarshal(raw, &skipped); err != nil {
		slog.Warn("ignoring malformed skipped scan targets", "error", err)
		return make([]SkippedTarget, 0)
	}
	return append(make([]SkippedTarget, 0, len(skipped)), skipped...)
}

// GetScan retrieves a scan by ID.
func (r *ScanRepository) GetScan(ctx context.Context, id uuid.UUID) (*Scan, error) {
	return getScan(ctx, r.db, id)
}

// getScan reads a scan as GetScan returns it, on the database or a transaction.
func getScan(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...interface{}) *sql.Row
}, id uuid.UUID) (*Scan, error) {
	query := `
		SELECT
			sj.id,
			COALESCE(sj.execution_details->>'name', n.name, '')                           AS name,
			COALESCE(sj.execution_details->>'description', n.description)                 AS description,
			n.cidr::text                                                                   AS network_cidr,
			COALESCE(sj.execution_details->>'scan_type', sp.scan_type, n.scan_type, '')   AS scan_type,
			COALESCE(sj.execution_details->>'ports', n.scan_ports, '')                    AS ports,
			sj.profile_id,
			sj.status,
			sj.created_at,
			sj.started_at,
			sj.completed_at,
			sj.error_message,
			sj.execution_details::text                                                     AS execution_details,` +
		scanOriginResultColumns + `,
			COALESCE((sj.execution_details->>'os_detection')::boolean, false)              AS os_detection,
			COALESCE(sj.smart_stage, ''), COALESCE(host(sj.stage_address), ''),
			COALESCE(sj.address_period, 0), COALESCE(sj.stage_variant, '')
		FROM scan_jobs sj
		LEFT JOIN networks n ON sj.network_id = n.id
		LEFT JOIN scan_profiles sp ON sj.profile_id = sp.id
		WHERE sj.id = $1
	`

	var osDetection bool
	var smart StageKey
	scan, err := processScanRow(q.QueryRowContext(ctx, query, id), &osDetection,
		&smart.Stage, &smart.Address, &smart.Period, &smart.Variant)
	if err != nil {
		if stderrors.Is(err, sql.ErrNoRows) {
			return nil, errors.ErrNotFoundWithID("scan", id.String())
		}
		return nil, sanitizeDBError("get scan", err)
	}
	scan.Options = map[string]interface{}{colOSDetection: osDetection}
	scan.Smart = smart

	return scan, nil
}

// updateScanJobDetails patches the execution_details JSON column of a
// scan_job. Every scan stores its own name, description, ports and scan_type
// (see createScanJob), so all four are patched there regardless of whether
// the scan is linked to a networks row.
// When none of the editable metadata fields are present in input it returns
// immediately without touching the database.
func updateScanJobDetails(ctx context.Context, tx interface {
	ExecContext(context.Context, string, ...interface{}) (sql.Result, error)
}, id uuid.UUID, input UpdateScanInput) error {
	if input.Name == nil && input.Description == nil && input.Ports == nil && input.ScanType == nil {
		return nil
	}

	// Convert *string to interface{}: a nil pointer becomes nil which
	// jsonb_build_object encodes as JSON null; jsonb_strip_nulls then drops
	// those keys so we never overwrite an existing value with null.
	val := func(s *string) interface{} {
		if s == nil {
			return nil
		}
		return *s
	}

	_, err := tx.ExecContext(ctx, `
		UPDATE scan_jobs
		SET execution_details = execution_details
			|| jsonb_strip_nulls(jsonb_build_object(
				'name',        $1::text,
				'description', $2::text,
				'ports',       $3::text,
				'scan_type',   $4::text
			))
		WHERE id = $5
	`, val(input.Name), val(input.Description), val(input.Ports), val(input.ScanType), id)
	if err != nil {
		return sanitizeDBError("update scan job details", err)
	}
	return nil
}

// updateScanJob updates the scan_jobs row within a transaction.
func updateScanJob(ctx context.Context, tx interface {
	ExecContext(context.Context, string, ...interface{}) (sql.Result, error)
}, id uuid.UUID, input UpdateScanInput) error {
	var setParts []string
	var args []interface{}
	argIndex := 1

	if input.Status != nil {
		setParts = append(setParts, fmt.Sprintf("status = $%d", argIndex))
		args = append(args, *input.Status)
		argIndex++
	}
	if input.ProfileID != nil {
		setParts = append(setParts, fmt.Sprintf("profile_id = $%d", argIndex))
		args = append(args, *input.ProfileID)
		argIndex++
	}

	if len(setParts) == 0 {
		return nil
	}

	var jobQueryBuilder strings.Builder
	jobQueryBuilder.WriteString("UPDATE scan_jobs SET ")
	jobQueryBuilder.WriteString(strings.Join(setParts, ", "))
	jobQueryBuilder.WriteString(" WHERE id = $")
	jobQueryBuilder.WriteString(strconv.Itoa(argIndex))

	args = append(args, id)
	if _, err := tx.ExecContext(ctx, jobQueryBuilder.String(), args...); err != nil {
		return sanitizeDBError("update scan job", err)
	}
	return nil
}

// lockScanForUpdate locks the scan's row for the rest of the transaction and
// refuses an input that would change what a started scan does. A scan counts as
// started once it is queued: the dispatcher may already have copied these
// fields into a queue job. The lock makes a start wait for the update, and the
// update for a start under way. A started scan's input comes back without the
// fields it repeats, so they are not written again.
func lockScanForUpdate(ctx context.Context, tx *sql.Tx, id uuid.UUID, input *UpdateScanInput) error {
	var status string
	var queued bool
	err := tx.QueryRowContext(ctx,
		`SELECT status, queued_at IS NOT NULL FROM scan_jobs WHERE id = $1 FOR UPDATE`, id,
	).Scan(&status, &queued)
	if stderrors.Is(err, sql.ErrNoRows) {
		return errors.ErrNotFoundWithID("scan", id.String())
	}
	if err != nil {
		return sanitizeDBError("check scan status", err)
	}
	if !input.sendsDefinition() || (status == ScanJobStatusPending && !queued) {
		return nil
	}

	stored, err := getScan(ctx, tx, id)
	if err != nil {
		return err
	}
	if !input.changesDefinition(stored) {
		input.ScanType, input.Ports, input.ProfileID = nil, nil, nil
		return nil
	}

	state := fmt.Sprintf("is in state %q", status)
	if status == ScanJobStatusPending {
		state = "is waiting for a worker"
	}
	return errors.NewScanError(errors.CodeConflict, fmt.Sprintf(
		"scan %s; targets, ports, scan type, profile and options can be changed only before it starts "+
			"(name and description can be changed at any time)", state))
}

// UpdateScan updates an existing scan. Name and description can always be
// changed; the rest only before the scan starts. After that a different value
// is a conflict, and a repeated or empty one is ignored.
func (r *ScanRepository) UpdateScan(ctx context.Context, id uuid.UUID, input UpdateScanInput) (*Scan, error) {
	tx, err := r.db.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer rollbackTx(tx)

	if err := lockScanForUpdate(ctx, tx, id, &input); err != nil {
		return nil, err
	}

	if err := updateScanJobDetails(ctx, tx, id, input); err != nil {
		return nil, err
	}
	if err := updateScanJob(ctx, tx, id, input); err != nil {
		return nil, err
	}

	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("failed to commit transaction: %w", err)
	}

	return r.GetScan(ctx, id)
}

// DeleteScan deletes a scan by ID.
func (r *ScanRepository) DeleteScan(ctx context.Context, id uuid.UUID) error {
	tx, err := r.db.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer rollbackTx(tx)

	var exists bool
	if err = tx.QueryRowContext(ctx,
		"SELECT EXISTS(SELECT 1 FROM scan_jobs WHERE id = $1)", id).Scan(&exists); err != nil {
		return sanitizeDBError("check scan existence", err)
	}
	if !exists {
		return errors.ErrNotFoundWithID("scan", id.String())
	}

	var status string
	if err = tx.QueryRowContext(ctx, "SELECT status FROM scan_jobs WHERE id = $1", id).Scan(&status); err != nil {
		return sanitizeDBError("get scan status", err)
	}
	if status == ScanJobStatusRunning {
		return errors.ErrConflictWithReason("scan", "cannot delete a running scan; stop it first")
	}

	var smartScan uuid.NullUUID
	if err = tx.QueryRowContext(ctx,
		"DELETE FROM scan_jobs WHERE id = $1 RETURNING smart_scan_id", id).Scan(&smartScan); err != nil {
		return sanitizeDBError("delete scan job", err)
	}
	if smartScan.Valid {
		// A Smart Scan goes with its last scan.
		if _, err = tx.ExecContext(ctx, `
			DELETE FROM smart_scans s WHERE id = $1 AND state IS DISTINCT FROM 'running'
			AND NOT EXISTS (SELECT 1 FROM scan_jobs j WHERE j.smart_scan_id = s.id)`, smartScan); err != nil {
			return sanitizeDBError("delete emptied Smart Scan", err)
		}
	}

	if err = tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}

	return nil
}

// GetScanResults retrieves a page of scan results, optionally filtered by state.
//
// One scan writes many rows with the same scanned_at and port (one per host),
// so the ORDER BY ends in unique tiebreakers (host IP, protocol, row id).
// Without them LIMIT/OFFSET pages overlap: some rows repeat and others never
// appear.
func (r *ScanRepository) GetScanResults(ctx context.Context, scanID uuid.UUID, offset, limit int, state string) (
	[]*ScanResult, int64, error) {
	var total int64
	if err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM port_scans ps WHERE ps.job_id = $1 AND ($2 = '' OR ps.state = $2)`, scanID, state,
	).Scan(&total); err != nil {
		return nil, 0, sanitizeDBError("get scan results count", err)
	}

	query := `
		SELECT
			ps.id,
			ps.job_id,
			ps.host_id,
			host(h.ip_address) AS host_ip,
			ps.port,
			ps.protocol,
			ps.state,
			ps.service_name,
			ps.scanned_at,
			COALESCE(h.os_name, '')    AS os_name,
			COALESCE(h.os_family, '')  AS os_family,
			COALESCE(h.os_version, '') AS os_version,
			h.os_confidence,
			ps.scan_duration_ms
		FROM port_scans ps
		LEFT JOIN hosts h ON h.id = ps.host_id
		WHERE ps.job_id = $1 AND ($2 = '' OR ps.state = $2)
		ORDER BY ps.scanned_at DESC, ps.port ASC, h.ip_address ASC, ps.protocol ASC, ps.id ASC
		LIMIT $3 OFFSET $4
	`

	rows, err := r.db.QueryContext(ctx, query, scanID, state, limit, offset)
	if err != nil {
		return nil, 0, sanitizeDBError("query scan results", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			slog.Warn("error closing rows", "error", err)
		}
	}()

	results := make([]*ScanResult, 0)
	for rows.Next() {
		result := &ScanResult{}
		var serviceName *string

		if err := rows.Scan(
			&result.ID,
			&result.ScanID,
			&result.HostID,
			&result.HostIP,
			&result.Port,
			&result.Protocol,
			&result.State,
			&serviceName,
			&result.ScannedAt,
			&result.OSName,
			&result.OSFamily,
			&result.OSVersion,
			&result.OSConfidence,
			&result.ScanDurationMs,
		); err != nil {
			return nil, 0, fmt.Errorf("failed to scan result row: %w", err)
		}

		if serviceName != nil {
			result.Service = *serviceName
		}

		results = append(results, result)
	}

	if err = rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("failed to iterate scan result rows: %w", err)
	}

	return results, total, r.projectResults(ctx, results)
}

// GetAllScanResults returns all port scan results for a scan without pagination.
// Used for diff computation where we need the full result set.
func (r *ScanRepository) GetAllScanResults(ctx context.Context, scanID uuid.UUID) ([]*ScanResult, error) {
	query := `
		SELECT
			ps.id,
			ps.job_id,
			ps.host_id,
			host(h.ip_address) AS host_ip,
			ps.port,
			ps.protocol,
			ps.state,
			ps.service_name,
			ps.scanned_at,
			COALESCE(h.os_name, '')    AS os_name,
			COALESCE(h.os_family, '')  AS os_family,
			COALESCE(h.os_version, '') AS os_version,
			h.os_confidence,
			ps.scan_duration_ms
		FROM port_scans ps
		LEFT JOIN hosts h ON h.id = ps.host_id
		WHERE ps.job_id = $1
		ORDER BY ps.port ASC
	`

	rows, err := r.db.QueryContext(ctx, query, scanID)
	if err != nil {
		return nil, sanitizeDBError("query all scan results", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			slog.Warn("error closing rows", "error", err)
		}
	}()

	results := make([]*ScanResult, 0)
	for rows.Next() {
		result := &ScanResult{}
		var serviceName *string

		if err := rows.Scan(
			&result.ID,
			&result.ScanID,
			&result.HostID,
			&result.HostIP,
			&result.Port,
			&result.Protocol,
			&result.State,
			&serviceName,
			&result.ScannedAt,
			&result.OSName,
			&result.OSFamily,
			&result.OSVersion,
			&result.OSConfidence,
			&result.ScanDurationMs,
		); err != nil {
			return nil, fmt.Errorf("failed to scan result row: %w", err)
		}

		if serviceName != nil {
			result.Service = *serviceName
		}

		results = append(results, result)
	}

	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to iterate scan result rows: %w", err)
	}

	return results, r.projectResults(ctx, results)
}

// A result and its diff use the host's current inventory answer.
func (r *ScanRepository) projectResults(ctx context.Context, results []*ScanResult) error {
	seen := make(map[uuid.UUID]bool)
	var ids []uuid.UUID
	for _, row := range results {
		if !seen[row.HostID] {
			seen[row.HostID] = true
			ids = append(ids, row.HostID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	systems, err := r.db.operatingSystems(ctx, r.db.evidenceWindow(InventoryTime(ctx)), ids)
	if err != nil {
		return err
	}
	text := func(s *string) string {
		if s == nil {
			return ""
		}
		return *s
	}
	for _, row := range results {
		if a, ok := systems[row.HostID]; ok {
			row.OSName, row.OSFamily, row.OSVersion = text(a.Label), text(a.Family), text(a.Version)
			row.OSConfidence = a.Accuracy
		}
	}
	return nil
}

// GetScanSummary retrieves aggregated scan statistics. Duration is the scan's
// run time in milliseconds, from started_at to completed_at, and 0 while the
// scan has not finished. A scan without port results still gets its duration.
func (r *ScanRepository) GetScanSummary(ctx context.Context, scanID uuid.UUID) (*ScanSummary, error) {
	query := `
		SELECT
			COUNT(DISTINCT ps.host_id) as total_hosts,
			COUNT(ps.id) as total_ports,
			COUNT(ps.id) FILTER (WHERE ps.state = 'open') as open_ports,
			COUNT(ps.id) FILTER (WHERE ps.state = 'closed') as closed_ports,
			COUNT(ps.id) FILTER (WHERE ps.state = 'filtered') as filtered_ports,
			ROUND(EXTRACT(EPOCH FROM (sj.completed_at - sj.started_at)) * 1000)::bigint as duration_ms
		FROM scan_jobs sj
		LEFT JOIN port_scans ps ON ps.job_id = sj.id
		WHERE sj.id = $1
		GROUP BY sj.id
	`

	summary := &ScanSummary{ScanID: scanID}

	var durationMs *int64
	err := r.db.QueryRowContext(ctx, query, scanID).Scan(
		&summary.TotalHosts,
		&summary.TotalPorts,
		&summary.OpenPorts,
		&summary.ClosedPorts,
		&summary.FilteredPorts,
		&durationMs,
	)
	if err != nil {
		if stderrors.Is(err, sql.ErrNoRows) {
			return summary, nil
		}
		return nil, sanitizeDBError("get scan summary", err)
	}

	if durationMs != nil {
		summary.Duration = *durationMs
	}

	return summary, nil
}

// StartScan starts scan execution.
func (r *ScanRepository) StartScan(ctx context.Context, id uuid.UUID) error {
	result, err := r.db.ExecContext(ctx, `
		UPDATE scan_jobs
		SET status = 'running', started_at = NOW()
		WHERE id = $1 AND status = 'pending'
	`, id)
	if err != nil {
		return sanitizeDBError("start scan", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}
	if rowsAffected == 0 {
		// The conditional UPDATE matched nothing. Distinguish between:
		//   (a) the scan no longer exists → NOT FOUND
		//   (b) the scan exists but is not pending → CONFLICT
		var currentStatus string
		queryErr := r.db.QueryRowContext(ctx,
			`SELECT status FROM scan_jobs WHERE id = $1`, id,
		).Scan(&currentStatus)
		if queryErr != nil {
			if stderrors.Is(queryErr, sql.ErrNoRows) {
				return errors.ErrNotFoundWithID("scan", id.String())
			}
			return sanitizeDBError("check scan status", queryErr)
		}
		return errors.ErrConflictWithReason("scan",
			fmt.Sprintf("scan is in state %q, expected %q", currentStatus, ScanJobStatusPending))
	}

	return nil
}

// QueueScan marks a pending scan as waiting for a worker by stamping
// queued_at. The scan stays pending until a worker picks it up and calls
// StartScan. A scan that is already waiting, or not pending, is a conflict.
func (r *ScanRepository) QueueScan(ctx context.Context, id uuid.UUID) error {
	result, err := r.db.ExecContext(ctx, `
		UPDATE scan_jobs
		SET queued_at = NOW()
		WHERE id = $1 AND status = 'pending' AND queued_at IS NULL
	`, id)
	if err != nil {
		return sanitizeDBError("queue scan", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}
	if rowsAffected > 0 {
		return nil
	}

	var currentStatus string
	var queued bool
	queryErr := r.db.QueryRowContext(ctx,
		`SELECT status, queued_at IS NOT NULL FROM scan_jobs WHERE id = $1`, id,
	).Scan(&currentStatus, &queued)
	if queryErr != nil {
		if stderrors.Is(queryErr, sql.ErrNoRows) {
			return errors.ErrNotFoundWithID("scan", id.String())
		}
		return sanitizeDBError("check scan status", queryErr)
	}
	if currentStatus == ScanJobStatusPending && queued {
		return errors.ErrConflictWithReason("scan", "scan is already queued")
	}
	return errors.ErrConflictWithReason("scan",
		fmt.Sprintf("scan is in state %q, expected %q", currentStatus, ScanJobStatusPending))
}

// UnqueuedScanMessage is the error_message of a scan that stayed pending
// without ever being queued, so no worker would ever run it.
const UnqueuedScanMessage = "never queued to run; start the scan again"

// FailUnqueuedScans marks failed, with UnqueuedScanMessage, every scan that
// is pending, was never queued and was created before createdBefore. Such a
// scan was created but never started (its start failed, or it predates the
// scan queue) and would otherwise stay pending forever. started_at is set
// too, as check_status_timing requires of a failed scan. It returns how many
// scans it failed.
func (r *ScanRepository) FailUnqueuedScans(ctx context.Context, createdBefore time.Time) (int64, error) {
	result, err := r.db.ExecContext(ctx, `
		UPDATE scan_jobs
		SET status = 'failed', started_at = NOW(), completed_at = NOW(), error_message = $2
		WHERE status = 'pending' AND queued_at IS NULL AND created_at < $1
	`, createdBefore, UnqueuedScanMessage)
	if err != nil {
		return 0, sanitizeDBError("fail unqueued scans", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("failed to get rows affected: %w", err)
	}
	return n, nil
}

// ListQueuedScanIDs returns up to limit scans waiting for a worker, oldest
// submission first.
func (r *ScanRepository) ListQueuedScanIDs(ctx context.Context, limit int) ([]uuid.UUID, error) {
	ids := make([]uuid.UUID, 0)
	if limit <= 0 {
		return ids, nil
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT id
		FROM scan_jobs
		WHERE status = 'pending' AND queued_at IS NOT NULL
		ORDER BY queued_at, id
		LIMIT $1
	`, limit)
	if err != nil {
		return nil, sanitizeDBError("list queued scans", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("failed to scan queued scan id: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, sanitizeDBError("list queued scans", err)
	}
	return ids, nil
}

// CountQueuedScans returns how many scans are waiting for a worker.
func (r *ScanRepository) CountQueuedScans(ctx context.Context) (int, error) {
	var n int
	err := r.db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM scan_jobs
		WHERE status = 'pending' AND queued_at IS NOT NULL
	`).Scan(&n)
	if err != nil {
		return 0, sanitizeDBError("count queued scans", err)
	}
	return n, nil
}

// CompleteScan marks a running scan as successfully completed. A scan that
// was stopped while it ran is already failed and stays so: the call returns a
// conflict.
func (r *ScanRepository) CompleteScan(ctx context.Context, id uuid.UUID) error {
	return r.completeScan(ctx, id, nil)
}

// CompleteScanAt is CompleteScan for a scan another machine ran, which ended
// at endedAt, before its report was stored. The scan is completed then, not
// now, and its network was last scanned then unless it has been scanned
// since. A time after now, or before the scan started, is brought within.
func (r *ScanRepository) CompleteScanAt(ctx context.Context, id uuid.UUID, endedAt time.Time) error {
	return r.completeScan(ctx, id, &endedAt)
}

func (r *ScanRepository) completeScan(ctx context.Context, id uuid.UUID, endedAt *time.Time) error {
	// The completion must consume the network lock before touching the job.
	// Stamp only after winning the status transition.
	var rowsAffected int
	err := r.db.QueryRowContext(ctx, `
		WITH locked_network AS MATERIALIZED (
			SELECT id FROM networks
			WHERE id = (SELECT network_id FROM scan_jobs WHERE id = $1 AND status = 'running')
			FOR NO KEY UPDATE
		), completed AS (
			UPDATE scan_jobs
			SET status = 'completed', completed_at = CASE WHEN $2::timestamptz IS NULL THEN NOW()
				ELSE GREATEST(LEAST($2::timestamptz, NOW()), started_at) END
			WHERE id = $1 AND status = 'running'
			  AND (SELECT count(*) FROM locked_network) >= 0
			RETURNING id
		), stamp AS (
			UPDATE networks SET last_scan = CASE WHEN $2::timestamptz IS NULL THEN NOW()
				ELSE GREATEST(last_scan, LEAST($2::timestamptz, NOW())) END
			WHERE `+networkTargetedByJobSQL+`
			  AND EXISTS (SELECT FROM completed)
		)
		SELECT count(*) FROM completed
	`, id, endedAt).Scan(&rowsAffected)
	if err != nil {
		return sanitizeDBError("complete scan", err)
	}

	if rowsAffected == 0 {
		var currentStatus string
		queryErr := r.db.QueryRowContext(ctx,
			`SELECT status FROM scan_jobs WHERE id = $1`, id,
		).Scan(&currentStatus)
		if queryErr != nil {
			if stderrors.Is(queryErr, sql.ErrNoRows) {
				return errors.ErrNotFoundWithID("scan", id.String())
			}
			return sanitizeDBError("check scan status", queryErr)
		}
		return errors.ErrConflictWithReason("scan",
			fmt.Sprintf("scan is in state %q, expected %q", currentStatus, ScanJobStatusRunning))
	}

	return nil
}

// scanCancelledMessage is recorded when a scan is stopped while it is still
// waiting for a worker.
const scanCancelledMessage = "cancelled before it started"

// scanStoppedMessage is recorded when a running scan is stopped without a
// reason, as POST /scans/{id}/stop does.
const scanStoppedMessage = "stopped by user"

// Stopped reports whether the scan was stopped on request rather than failing
// on its own. Both are stored as failed; the recorded reason tells them apart.
func (s *Scan) Stopped() bool {
	return s.Status == ScanJobStatusFailed && s.ErrorMessage != nil &&
		(*s.ErrorMessage == scanStoppedMessage || *s.ErrorMessage == scanCancelledMessage)
}

// StopScan marks a running scan, or a pending scan waiting for a worker, as
// failed. A waiting scan has no started_at yet; it is stamped so the row
// satisfies check_status_timing, and the worker that later dequeues it finds
// it no longer pending and skips it. errMsg is stored as the reason; without
// one a waiting scan records scanCancelledMessage and a running scan
// scanStoppedMessage.
func (r *ScanRepository) StopScan(ctx context.Context, id uuid.UUID, errMsg ...string) error {
	var msg *string
	if len(errMsg) > 0 && errMsg[0] != "" {
		msg = &errMsg[0]
	}

	result, err := r.db.ExecContext(ctx, `
		UPDATE scan_jobs
		SET status        = 'failed',
		    started_at    = COALESCE(started_at, NOW()),
		    completed_at  = NOW(),
		    error_message = COALESCE($2, error_message,
		                             CASE WHEN status = 'pending' THEN $3::text ELSE $4::text END)
		WHERE id = $1
		  AND (status = 'running' OR (status = 'pending' AND queued_at IS NOT NULL))
	`, id, msg, scanCancelledMessage, scanStoppedMessage)
	if err != nil {
		return sanitizeDBError("stop scan", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}
	if rowsAffected == 0 {
		var currentStatus string
		queryErr := r.db.QueryRowContext(ctx,
			`SELECT status FROM scan_jobs WHERE id = $1`, id,
		).Scan(&currentStatus)
		if queryErr != nil {
			if stderrors.Is(queryErr, sql.ErrNoRows) {
				return errors.ErrNotFoundWithID("scan", id.String())
			}
			return sanitizeDBError("check scan status", queryErr)
		}
		return errors.ErrConflictWithReason("scan",
			fmt.Sprintf("scan is in state %q, expected %q", currentStatus, ScanJobStatusRunning))
	}

	return nil
}

// GetScanActivity counts scans per UTC day and status, bucketed by
// started_at (or created_at for scans that never started), for scans on or
// after since. Days without scans are omitted; callers fill the gaps. The
// WHERE clause is the index-friendly form of COALESCE(started_at, created_at) >= $1.
func (r *ScanRepository) GetScanActivity(ctx context.Context, since time.Time) ([]ScanActivityDay, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT to_char(COALESCE(started_at, created_at) AT TIME ZONE 'UTC', 'YYYY-MM-DD') AS day,
		       COUNT(*) FILTER (WHERE status = 'completed')             AS completed,
		       COUNT(*) FILTER (WHERE status = 'failed')                AS failed,
		       COUNT(*) FILTER (WHERE status IN ('running', 'pending')) AS running
		FROM scan_jobs
		WHERE started_at >= $1 OR (started_at IS NULL AND created_at >= $1)
		GROUP BY day
		ORDER BY day`, since)
	if err != nil {
		return nil, sanitizeDBError("get scan activity", err)
	}
	defer func() { _ = rows.Close() }()

	days := make([]ScanActivityDay, 0)
	for rows.Next() {
		var d ScanActivityDay
		if err := rows.Scan(&d.Date, &d.Completed, &d.Failed, &d.Running); err != nil {
			return nil, fmt.Errorf("scan activity row: %w", err)
		}
		days = append(days, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate scan activity rows: %w", err)
	}
	return days, nil
}
