// Package handlers provides HTTP request handlers for the Scanorama API.
// This file implements the scan export endpoint that streams scans as CSV or JSON.
package handlers

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/anstrom/scanorama/internal/db"
)

// ExportScans handles GET /api/v1/scans/export?format=csv|json
// Streams all scans matching the active filters without pagination.
// Uses chunked reads (exportPageSize rows per page) to avoid buffering all rows.
//
//	@Summary	Export scans as CSV or JSON
//	@Description	Streams all scans matching the active filters as a file download.
//	@Description	Uses chunked DB reads so large exports do not buffer in memory.
//	@Tags	Scans
//	@Produce	text/csv,application/json
//	@Param	format      query  string  false  "Output format: csv (default) or json"  Enums(csv,json)
//	@Param	status      query  string  false  "Filter by scan status" Enums(pending,running,completed,failed)
//	@Param	scan_type   query  string  false  "Filter by scan type" Enums(connect,syn,ack,udp,aggressive,comprehensive)
//	@Param	profile_id  query  string  false  "Filter by profile ID"
//	@Param	source      query  string  false  "Only scans started by this source" Enums(api,auto,scheduled,remote)
//	@Param	hide_automatic query bool false "Leave out scans queued by the smart-scan follow-up (auto) or by a schedule; a smart scan started through the API still lists" default(false)
//	@Param	search      query  string  false  "Match a scan's name or targets, case-insensitively"
//	@Param	sort_by     query  string  false  "Sort column; without it, scans sort by created_at descending" Enums(status,created_at,started_at,completed_at,duration,scan_type)
//	@Param	sort_order  query  string  false  "Sort direction, applied with sort_by" Enums(asc,desc) default(asc)
//	@Success	200  "CSV or JSON file download"
//	@Security	ApiKeyAuth
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Router	/scans/export [get]
//	@ID	exportScans
func (h *ScanHandler) ExportScans(w http.ResponseWriter, r *http.Request) {
	format, ok := beginExport(w, r, entityTypeScans, validateScanListParams)
	if !ok {
		return
	}

	filters := h.getScanFilters(r)
	if format == exportFormatCSV {
		h.exportScansCSV(w, r.Context(), filters)
	} else {
		h.exportScansJSON(w, r.Context(), filters)
	}
}

// exportScansCSV streams scans in CSV format, paging through the DB in chunks.
func (h *ScanHandler) exportScansCSV(w http.ResponseWriter, ctx context.Context, filters db.ScanFilters) {
	cw := csv.NewWriter(w)

	// Write header row.
	header := []string{
		"scan_id", "targets", "profile_id", responseKeyStatus,
		"started_at", "duration", "ports_scanned", "duration_ms",
	}
	if err := cw.Write(header); err != nil {
		return
	}

	offset := 0
	for {
		scans, _, err := h.service.ListScans(ctx, filters, offset, exportPageSize)
		if err != nil {
			logRequestFailure(ctx, h.logger, err, "export scans read error", "offset", offset)
			break
		}
		if len(scans) == 0 {
			break
		}

		for _, scan := range scans {
			if err := cw.Write(scanToCSVRow(scan)); err != nil {
				return
			}
		}
		cw.Flush()

		if len(scans) < exportPageSize {
			break
		}
		offset += exportPageSize
	}

	cw.Flush()
}

// exportScansJSON streams scans as a JSON array, paging through the DB in chunks.
func (h *ScanHandler) exportScansJSON(w http.ResponseWriter, ctx context.Context, filters db.ScanFilters) {
	enc := json.NewEncoder(w)
	_, _ = fmt.Fprint(w, "[")

	offset := 0
	first := true
	for {
		scans, _, err := h.service.ListScans(ctx, filters, offset, exportPageSize)
		if err != nil {
			logRequestFailure(ctx, h.logger, err, "export scans read error", "offset", offset)
			break
		}
		if len(scans) == 0 {
			break
		}

		for _, scan := range scans {
			if !first {
				_, _ = fmt.Fprint(w, ",")
			}
			first = false
			if encErr := enc.Encode(scanToExportJSON(scan)); encErr != nil {
				return
			}
		}

		if len(scans) < exportPageSize {
			break
		}
		offset += exportPageSize
	}

	_, _ = fmt.Fprint(w, "]")
}

// scanExportRow is the JSON shape for a single exported scan.
type scanExportRow struct {
	ScanID       string `json:"scan_id"`
	Targets      string `json:"targets"`
	ProfileID    string `json:"profile_id"`
	Status       string `json:"status"`
	StartedAt    string `json:"started_at"`
	Duration     string `json:"duration"`
	PortsScanned string `json:"ports_scanned"`
	DurationMs   *int64 `json:"duration_ms"`
}

func scanToExportJSON(scan *db.Scan) scanExportRow {
	row := scanExportRow{
		ScanID:  scan.ID.String(),
		Targets: strings.Join(scan.Targets, ";"),
		Status:  scan.Status,
	}
	if scan.ProfileID != nil {
		row.ProfileID = *scan.ProfileID
	}
	if scan.StartedAt != nil {
		row.StartedAt = scan.StartedAt.UTC().Format(time.RFC3339)
	}
	if scan.DurationStr != nil {
		row.Duration = *scan.DurationStr
	}
	if scan.PortsScanned != nil {
		row.PortsScanned = *scan.PortsScanned
	}
	row.DurationMs = scan.DurationMs
	return row
}

func scanToCSVRow(scan *db.Scan) []string {
	profileID := ""
	if scan.ProfileID != nil {
		profileID = *scan.ProfileID
	}
	startedAt := ""
	if scan.StartedAt != nil {
		startedAt = scan.StartedAt.UTC().Format(time.RFC3339)
	}
	duration := ""
	if scan.DurationStr != nil {
		duration = *scan.DurationStr
	}
	portsScanned := ""
	if scan.PortsScanned != nil {
		portsScanned = *scan.PortsScanned
	}
	durationMs := ""
	if scan.DurationMs != nil {
		durationMs = strconv.FormatInt(*scan.DurationMs, 10)
	}
	return []string{
		scan.ID.String(),
		csvSafe(strings.Join(scan.Targets, ";")),
		csvSafe(profileID),
		scan.Status,
		startedAt,
		duration,
		csvSafe(portsScanned),
		durationMs,
	}
}
