package db

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

// The kinds of row ScanRowFilters.Kind selects.
const (
	ScanKindSmart   = "smart"
	ScanKindDevice  = "device"
	ScanKindNetwork = "network"
)

// ScanRowFilters are the filters of the combined scan list. They apply to a
// Smart Scan as a whole; a scan type or profile matches if any step has it.
type ScanRowFilters struct {
	ScanFilters
	Kind string
	// HostIDs are the hosts whose name matches Search.
	HostIDs []uuid.UUID
}

// ScanRow is one row of the combined scan list: a scan, or all steps of one
// Smart Scan. The ID of a combined row is the Smart Scan's, not a scan's.
type ScanRow struct {
	Scan
	// HostID is the host a scan of one address belongs to, if that is known.
	HostID      *uuid.UUID
	NetworkName string
	ProfileName string
	StartedBy   *Starter
	// Stage is the stage of a single Smart Scan step.
	Stage string
	Smart *SmartScanRow
}

// SmartScanRow describes a combined row.
type SmartScanRow struct {
	// Run is true while the report of the Smart Scan is stored.
	Run        bool
	LastScanID *uuid.UUID
	// Step and Steps are zero unless the scan is running and both are known.
	Step, Steps int
}

// scanSingleTarget is the address or name a scan with exactly one target has,
// and NULL for a network, a range or several targets, also in one string.
const scanSingleTarget = `(CASE WHEN jsonb_typeof(sj.execution_details->'scan_targets') = 'array'
	AND jsonb_array_length(sj.execution_details->'scan_targets') = 1
	AND sj.execution_details->'scan_targets'->>0 !~ '[/,*[:space:]]|:.*-|^[0-9.]*-[0-9.-]*$'
	THEN sj.execution_details->'scan_targets'->>0 END)`

// certainAddress matches text that is an address beyond doubt, so that its cast
// cannot fail: four octets, or groups of hex digits that are eight, or fewer
// around one "::". Other text is no address, or one in an unusual notation.
const certainAddress = `'^((25[0-5]|2[0-4][0-9]|1[0-9][0-9]|[1-9]?[0-9])` +
	`([.](25[0-5]|2[0-4][0-9]|1[0-9][0-9]|[1-9]?[0-9])){3}` +
	`|[0-9a-fA-F]{1,4}(:[0-9a-fA-F]{1,4}){7}` +
	`|(?!(?:.*:){8})([0-9a-fA-F]{1,4}(:[0-9a-fA-F]{1,4})*)?::([0-9a-fA-F]{1,4}(:[0-9a-fA-F]{1,4})*)?)$'`

// scanHostSQL is the host a scan of one address belongs to: the one it was
// started for, else the one its results are stored on, else the holder of the
// address if that has not changed hands since.
const scanHostSQL = `(CASE WHEN ` + scanSingleTarget + ` IS NOT NULL THEN COALESCE(
	(SELECT h.id FROM hosts h
		WHERE h.id = (sj.execution_details->'target_host_ids'->>` + scanSingleTarget + `)::uuid),
	(SELECT ps.host_id FROM port_scans ps WHERE ps.job_id = sj.id LIMIT 1),
	(SELECT t.host_id FROM host_scan_timings t WHERE t.job_id = sj.id LIMIT 1),
	(SELECT h.id FROM hosts h LEFT JOIN address_periods p ON p.ip_address = h.ip_address
		WHERE h.ip_address = CASE WHEN ` + scanSingleTarget + ` ~ ` + certainAddress + `
			THEN (` + scanSingleTarget + `)::inet END
		  AND NOT h.ip_vacated AND (p.changed_at IS NULL OR p.changed_at <= sj.created_at))) END)`

// smartScanRowsCTE is every Smart Scan shown as one row: a run, or several
// steps. A single step stays an ordinary scan. A run has its own result;
// otherwise the steps decide: under way until all have ended, then as the last.
const smartScanRowsCTE = smartStepsSelect + smartStepsGroup + smartRowsSelect + ")"

// pageSmartRowsCTE is smartScanRowsCTE for the Smart Scans $1 only.
const pageSmartRowsCTE = smartStepsSelect + " AND sj.smart_scan_id = ANY($1::uuid[])" + smartStepsGroup +
	smartRowsSelect + " AND s.id = ANY($1::uuid[]))"

const (
	smartStepsSelect = `smart_steps AS (
		SELECT sj.smart_scan_id AS id, COUNT(*) AS steps,
			BOOL_OR(sj.status = 'running') AS running,
			BOOL_OR(sj.status = 'pending') AS pending,
			BOOL_AND(sj.status = 'pending') AS waiting,
			MIN(sj.started_at) AS started_at, MAX(sj.completed_at) AS completed_at,
			(ARRAY_AGG(sj.id ORDER BY sj.created_at DESC, sj.id DESC))[1] AS last_scan,
			(ARRAY_AGG(sj.status ORDER BY sj.created_at DESC, sj.id DESC))[1] AS last_status,
			(ARRAY_AGG(` + stoppedScanCondition + ` ORDER BY sj.created_at DESC, sj.id DESC))[1] AS last_stopped
		FROM scan_jobs sj WHERE sj.smart_scan_id IS NOT NULL`
	smartStepsGroup = ` GROUP BY sj.smart_scan_id
	), `
	smartRowsSelect = `smart_rows AS MATERIALIZED (
		SELECT s.id, s.host_id, s.address, s.source, s.started_by, s.created_at,
			s.end_reason, s.no_answer, j.last_scan,
			CASE WHEN s.state IS NOT NULL THEN s.created_at ELSE j.started_at END AS started_at,
			CASE WHEN s.state IS NOT NULL THEN s.finished_at
				WHEN NOT (j.running OR j.pending) THEN j.completed_at END AS completed_at,
			CASE WHEN s.state = 'running' THEN 'running'
				WHEN s.state = 'done' THEN 'completed'
				WHEN s.state IS NOT NULL THEN 'failed'
				WHEN j.waiting THEN 'pending'
				WHEN j.running OR j.pending THEN 'running'
				ELSE j.last_status END AS status,
			CASE WHEN s.state IS NOT NULL THEN s.state = 'stopped'
				ELSE NOT (j.running OR j.pending) AND j.last_stopped END AS stopped
		FROM smart_scans s LEFT JOIN smart_steps j ON j.id = s.id
		WHERE (s.state IS NOT NULL OR j.steps > 1)`
)

// scanRowSortColumns are the columns of scan_rows the list sorts by.
var scanRowSortColumns = map[string]string{
	colStatus: colStatus, colCreatedAt: colCreatedAt, colStartedAt: colStartedAt,
	colCompletedAt: colCompletedAt, colDuration: "(completed_at - started_at)", colScanType: colScanType,
}

// scanRowsQuery returns the WITH clause that ends in scan_rows, the rows that
// match filters, and its arguments.
func scanRowsQuery(filters *ScanRowFilters) (string, *sqlArgs) {
	// The search of a plain list knows no device names, so it is built here.
	plainFilters := filters.ScanFilters
	plainFilters.Search = ""
	where, values := buildScanFilters(plainFilters)
	args := &sqlArgs{values: values}
	where = appendWhere(where, "NOT EXISTS (SELECT 1 FROM smart_rows s WHERE s.id = sj.smart_scan_id)")
	switch filters.Kind {
	case ScanKindSmart:
		where = appendWhere(where, "sj.smart_stage IS NOT NULL")
	case ScanKindDevice:
		where = appendWhere(where, "sj.smart_stage IS NULL AND "+scanSingleTarget+" IS NOT NULL")
	case ScanKindNetwork:
		where = appendWhere(where, "sj.smart_stage IS NULL AND "+scanSingleTarget+" IS NULL")
	}
	smart := smartRowConditions(filters, args)
	if filters.Search != "" {
		pattern := args.add(containsPattern(filters.Search))
		plainMatch := fmt.Sprintf("(%s) ILIKE %s OR (%s) ILIKE %s OR n.name ILIKE %s",
			scanNameExpr, pattern, scanTargetsExpr, pattern, pattern)
		smartMatch := "'Smart Scan ' || host(s.address) ILIKE " + pattern
		if len(filters.HostIDs) > 0 {
			hosts := args.add(pq.Array(filters.HostIDs))
			plainMatch += fmt.Sprintf(" OR %s = ANY(%s::uuid[])", scanHostSQL, hosts)
			smartMatch += fmt.Sprintf(" OR s.host_id = ANY(%s::uuid[])", hosts)
		}
		where = appendWhere(where, "("+plainMatch+")")
		smart = append(smart, "("+smartMatch+")")
	}
	return `WITH ` + smartScanRowsCTE + `, scan_rows AS (
		SELECT sj.id, false AS combined, sj.status, sj.created_at, sj.started_at, sj.completed_at,
			` + validScanSortColumns[colScanType] + ` AS scan_type
		FROM scan_jobs sj
		LEFT JOIN networks n ON sj.network_id = n.id
		LEFT JOIN scan_profiles sp ON sj.profile_id = sp.id
		` + where + `
		UNION ALL
		SELECT s.id, true, s.status, s.created_at, s.started_at, s.completed_at, ''
		FROM smart_rows s WHERE ` + strings.Join(smart, " AND ") + `
	)`, args
}

func smartRowConditions(filters *ScanRowFilters, args *sqlArgs) []string {
	smart := []string{"true"}
	if filters.Kind != "" && filters.Kind != ScanKindSmart {
		return []string{"false"}
	}
	if filters.Status != "" {
		smart = append(smart, "s.status = "+args.add(filters.Status))
	}
	if filters.Stopped != nil {
		smart = append(smart, "s.stopped = "+args.add(*filters.Stopped))
	}
	if filters.Source != "" {
		smart = append(smart, "s.source = "+args.add(filters.Source))
	}
	if filters.HideAutomatic {
		smart = append(smart, fmt.Sprintf("(s.source IS NULL OR s.source IN ('%s', '%s'))",
			ScanSourceAPI, ScanSourceRemote))
	}
	if filters.ScanType != "" || filters.ProfileID != nil {
		steps := ScanFilters{ScanType: filters.ScanType, ProfileID: filters.ProfileID}
		where := "WHERE sj.smart_scan_id = s.id"
		if steps.ScanType != "" {
			where += " AND COALESCE(sj.execution_details->>'scan_type', sp.scan_type) = " + args.add(steps.ScanType)
		}
		if steps.ProfileID != nil {
			where += " AND sj.profile_id = " + args.add(*steps.ProfileID)
		}
		smart = append(smart, `EXISTS (SELECT 1 FROM scan_jobs sj
			LEFT JOIN scan_profiles sp ON sj.profile_id = sp.id `+where+`)`)
	}
	return smart
}

// ListScanRows lists scans with the steps of one Smart Scan as one row.
// Filters, count, order and pages apply to the combined rows.
func (r *ScanRepository) ListScanRows(
	ctx context.Context, filters *ScanRowFilters, offset, limit int,
) ([]*ScanRow, int64, error) {
	query, args := scanRowsQuery(filters)
	page, err := r.scanRowPage(ctx, query+scanRowPageSQL("scan_rows", filters, args, offset, limit), args)
	if err != nil {
		return nil, 0, err
	}
	rows := make([]*ScanRow, 0, len(page.order))
	byID := make(map[uuid.UUID]*ScanRow, len(page.order))
	if err := r.readPlainRows(ctx, page.scans, byID); err != nil {
		return nil, 0, err
	}
	if err := r.readSmartRows(ctx, page.smart, byID); err != nil {
		return nil, 0, err
	}
	for _, id := range page.order {
		if row := byID[id]; row != nil {
			rows = append(rows, row)
		}
	}
	return rows, page.total, nil
}

// ListScanRowSteps lists the single scans behind the rows ListScanRows lists
// for filters: a Smart Scan counts with all of its steps.
func (r *ScanRepository) ListScanRowSteps(
	ctx context.Context, filters *ScanRowFilters, offset, limit int,
) ([]*Scan, int64, error) {
	query, args := scanRowsQuery(filters)
	query += `, row_scans AS (
		SELECT sj.id, false AS combined, sj.status, sj.created_at, sj.started_at, sj.completed_at,
			COALESCE(sj.execution_details->>'scan_type', '') AS scan_type
		FROM scan_jobs sj
		WHERE sj.id IN (SELECT id FROM scan_rows WHERE NOT combined)
		   OR sj.smart_scan_id IN (SELECT id FROM scan_rows WHERE combined)
	)`
	page, err := r.scanRowPage(ctx, query+scanRowPageSQL("row_scans", filters, args, offset, limit), args)
	if err != nil {
		return nil, 0, err
	}
	byID := make(map[uuid.UUID]*ScanRow, len(page.order))
	if err := r.readPlainRows(ctx, page.scans, byID); err != nil {
		return nil, 0, err
	}
	scans := make([]*Scan, 0, len(page.order))
	for _, id := range page.order {
		if row := byID[id]; row != nil {
			scans = append(scans, &row.Scan)
		}
	}
	return scans, page.total, nil
}

func scanRowOrder(filters *ScanRowFilters) string {
	column, ok := scanRowSortColumns[filters.SortBy]
	direction := sortOrderASC
	if !ok {
		column, direction = colCreatedAt, sortOrderDESC
	} else if strings.EqualFold(filters.SortOrder, sortOrderDESC) {
		direction = sortOrderDESC
	}
	return fmt.Sprintf("ORDER BY %s %s NULLS LAST, id", column, direction)
}

// scanRowPage holds the IDs of one page, in order and by kind, and the number
// of rows on all pages.
type scanRowPage struct {
	total               int64
	order, scans, smart []uuid.UUID
}

// scanRowPageSQL continues a WITH clause that has table. It selects one page
// and the count of all rows at once, as both need every row of the table. A page
// without rows still gives the count, in a row without an ID.
func scanRowPageSQL(table string, filters *ScanRowFilters, args *sqlArgs, offset, limit int) string {
	return fmt.Sprintf(`, page AS (
		SELECT id, combined, ROW_NUMBER() OVER (%[2]s) AS position
		FROM %[1]s ORDER BY position LIMIT %[3]s OFFSET %[4]s
	)
	SELECT total.rows, page.id, page.combined
	FROM (SELECT COUNT(*) AS rows FROM %[1]s) total LEFT JOIN page ON true
	ORDER BY page.position`, table, scanRowOrder(filters), args.add(limit), args.add(offset))
}

func (r *ScanRepository) scanRowPage(ctx context.Context, query string, args *sqlArgs) (scanRowPage, error) {
	var page scanRowPage
	rows, err := r.db.QueryContext(ctx, query, args.values...)
	if err != nil {
		return page, sanitizeDBError("list scan rows", err)
	}
	defer closeRows(rows)
	for rows.Next() {
		var id uuid.NullUUID
		var combined sql.NullBool
		if err := rows.Scan(&page.total, &id, &combined); err != nil {
			return page, fmt.Errorf("read scan row: %w", err)
		}
		if !id.Valid {
			continue
		}
		page.order = append(page.order, id.UUID)
		if combined.Bool {
			page.smart = append(page.smart, id.UUID)
		} else {
			page.scans = append(page.scans, id.UUID)
		}
	}
	return page, sanitizeDBError("list scan rows", rows.Err())
}

// plainRowSelect reads the scans $1 with what only the combined list shows.
var plainRowSelect = strings.Replace(scanListSelect, scanOriginResultColumns, scanOriginResultColumns+`,
			`+scanHostSQL+`, COALESCE(n.name, ''), COALESCE(sp.name, ''), sj.started_by, COALESCE(sj.smart_stage, '')`,
	1) + " WHERE sj.id = ANY($1::uuid[])"

func (r *ScanRepository) readPlainRows(ctx context.Context, ids []uuid.UUID, into map[uuid.UUID]*ScanRow) error {
	if len(ids) == 0 {
		return nil
	}
	rows, err := r.db.QueryContext(ctx, plainRowSelect, pq.Array(ids))
	if err != nil {
		return sanitizeDBError("read scans of scan rows", err)
	}
	defer closeRows(rows)
	for rows.Next() {
		row := &ScanRow{}
		var starter *Starter
		scan, err := processScanRow(rows, &row.HostID, &row.NetworkName, &row.ProfileName, &starter, &row.Stage)
		if err != nil {
			return err
		}
		row.Scan = *scan
		row.StartedBy = starterOf(starter, scan.Source)
		into[row.ID] = row
	}
	return sanitizeDBError("read scans of scan rows", rows.Err())
}

// smartRowSelect reads the combined rows $1. Open ports are counted once over
// all steps, and not at all when no step stored port results. The step under
// way is the report's running stage, else its next one.
const smartRowSelect = `WITH ` + pageSmartRowsCTE + `
	SELECT s.id, s.host_id, host(s.address), s.source, s.started_by, s.created_at, s.started_at,
		s.completed_at, s.status, s.stopped, s.end_reason, s.no_answer,
		EXISTS (SELECT 1 FROM smart_scan_runs r WHERE r.id = s.id AND r.host_id = s.host_id),
		s.last_scan, ports.open_ports,
		COALESCE(progress.step, 0), COALESCE(progress.steps, 0)
	FROM smart_rows s
	LEFT JOIN LATERAL (
		SELECT CASE WHEN COUNT(*) > 0 THEN
			COUNT(DISTINCT (ps.port, ps.protocol)) FILTER (WHERE ps.state = 'open') END AS open_ports
		FROM scan_jobs j JOIN port_scans ps ON ps.job_id = j.id WHERE j.smart_scan_id = s.id
	) ports ON true
	LEFT JOIN LATERAL (
		SELECT COALESCE(MIN(stage.n) FILTER (WHERE stage.item->>'state' = 'running'),
			MIN(stage.n) FILTER (WHERE stage.item->>'state' = 'waiting')) AS step, COUNT(*) AS steps
		FROM smart_scan_runs run
		CROSS JOIN LATERAL jsonb_array_elements(run.report->'stages') WITH ORDINALITY AS stage(item, n)
		WHERE run.id = s.id AND s.status = 'running' AND jsonb_typeof(run.report->'stages') = 'array'
	) progress ON true`

func (r *ScanRepository) readSmartRows(ctx context.Context, ids []uuid.UUID, into map[uuid.UUID]*ScanRow) error {
	if len(ids) == 0 {
		return nil
	}
	rows, err := r.db.QueryContext(ctx, smartRowSelect, pq.Array(ids))
	if err != nil {
		return sanitizeDBError("read Smart Scan rows", err)
	}
	defer closeRows(rows)
	for rows.Next() {
		row, err := readSmartRow(rows)
		if err != nil {
			return err
		}
		into[row.ID] = row
	}
	return sanitizeDBError("read Smart Scan rows", rows.Err())
}

func readSmartRow(rows *sql.Rows) (*ScanRow, error) {
	row := &ScanRow{Smart: &SmartScanRow{}}
	row.Name = "Smart Scan"
	var address string
	var starter *Starter
	var stopped, noAnswer bool
	if err := rows.Scan(&row.ID, &row.HostID, &address, &row.Source, &starter, &row.CreatedAt, &row.StartedAt,
		&row.CompletedAt, &row.Status, &stopped, &row.ErrorMessage, &noAnswer,
		&row.Smart.Run, &row.Smart.LastScanID, &row.OpenPorts, &row.Smart.Step, &row.Smart.Steps); err != nil {
		return nil, fmt.Errorf("read Smart Scan row: %w", err)
	}
	if row.Smart.Step == 0 {
		row.Smart.Steps = 0
	}
	if stopped {
		// The message is what marks a scan as stopped; see Scan.Stopped.
		row.ErrorMessage = new(scanStoppedMessage)
	}
	if noAnswer {
		row.HostsUp = new(0)
	}
	row.StartedBy = starterOf(starter, row.Source)
	row.Targets = []string{address}
	row.DurationMs = DurationMs(row.StartedAt, row.CompletedAt)
	row.UpdatedAt = latestTime(row.CreatedAt, row.StartedAt, row.CompletedAt)
	return row, nil
}

func latestTime(at time.Time, later ...*time.Time) time.Time {
	for _, t := range later {
		if t != nil && t.After(at) {
			at = *t
		}
	}
	return at
}
