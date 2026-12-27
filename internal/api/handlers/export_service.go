// Package handlers provides HTTP request handlers for the Scanorama API.
// This file implements the service inventory export endpoint that streams
// service groups as CSV or JSON.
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

const (
	entityTypeServices = "services"
	// exportListSeparator joins the ports and signals of one CSV cell.
	exportListSeparator = ";"
)

// ExportServices handles GET /api/v1/services/export?format=csv|json
// Streams all service groups matching the active filters without pagination,
// in chunks of exportPageSize groups.
//
//	@Summary	Export the service inventory as CSV or JSON
//	@Description	Streams all service groups matching the active filters as a file download.
//	@Description	Columns: service, product, version, category, ports, host_count, port_count,
//	@Description	first_seen, last_seen, signals. Ports and signals are separated by semicolons.
//	@Description	Takes the same filters and sort as GET /services.
//	@Tags	services
//	@Produce	text/csv,application/json
//	@Param	format      query  string  false  "Output format: csv (default) or json"  Enums(csv,json)
//	@Param	service     query  string  false  "Exact service name (ssh, http, ...)"
//	@Param	product     query  string  false  "Product contains"
//	@Param	version     query  string  false  "Version contains"
//	@Param	search      query  string  false  "Service, product or version contains"
//	@Param	port        query  int     false  "Only this port"
//	@Param	protocol    query  string  false  "Only this protocol"  Enums(tcp, udp)
//	@Param	network_id  query  string  false  "Only hosts inside this network"  Format(uuid)
//	@Param	attention   query  string  false  "Only groups with this signal"  Enums(cleartext, database, single_host, new, version_spread)
//	@Param	new_days    query  int     false  "Look-back window of the new signal in days (1-90, default 7)"
//	@Param	sort_by     query  string  false  "Sort field (default host_count desc)"  Enums(host_count, service, product, version, first_seen, last_seen)
//	@Param	sort_order  query  string  false  "Sort direction"  Enums(asc, desc)
//	@Success	200  "CSV or JSON file download"
//	@Security	ApiKeyAuth
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Router	/services/export [get]
//	@ID	exportServices
func (h *ServiceInventoryHandler) ExportServices(w http.ResponseWriter, r *http.Request) {
	var filters *db.ServiceListFilters
	format, ok := beginExport(w, r, entityTypeServices, func(r *http.Request) (err error) {
		filters, err = parseServiceListFilters(r)
		return err
	})
	if !ok {
		return
	}
	// The export pages through every group and never reads the total.
	filters.SkipTotal = true

	if format == exportFormatCSV {
		h.exportServicesCSV(w, r.Context(), filters)
	} else {
		h.exportServicesJSON(w, r.Context(), filters)
	}
}

// exportServicesCSV streams service groups as CSV, paging through the DB in chunks.
func (h *ServiceInventoryHandler) exportServicesCSV(
	w http.ResponseWriter, ctx context.Context, filters *db.ServiceListFilters,
) {
	cw := csv.NewWriter(w)
	header := []string{
		"service", "product", "version", "category", "ports",
		"host_count", "port_count", "first_seen", "last_seen", "signals",
	}
	if err := cw.Write(header); err != nil {
		return
	}

	h.eachServiceChunk(ctx, filters, func(groups []db.ServiceGroup) bool {
		for i := range groups {
			if err := cw.Write(serviceToCSVRow(&groups[i])); err != nil {
				return false
			}
		}
		cw.Flush()
		return true
	})
	cw.Flush()
}

// exportServicesJSON streams service groups as a JSON array, paging through the DB in chunks.
func (h *ServiceInventoryHandler) exportServicesJSON(
	w http.ResponseWriter, ctx context.Context, filters *db.ServiceListFilters,
) {
	enc := json.NewEncoder(w)
	_, _ = fmt.Fprint(w, "[")
	first := true
	h.eachServiceChunk(ctx, filters, func(groups []db.ServiceGroup) bool {
		for i := range groups {
			if !first {
				_, _ = fmt.Fprint(w, ",")
			}
			first = false
			if err := enc.Encode(serviceToExportJSON(&groups[i])); err != nil {
				return false
			}
		}
		return true
	})
	_, _ = fmt.Fprint(w, "]")
}

// eachServiceChunk reads the matching service groups exportPageSize at a time
// and passes each chunk to emit until the groups run out, a read fails or
// emit returns false.
func (h *ServiceInventoryHandler) eachServiceChunk(
	ctx context.Context, filters *db.ServiceListFilters, emit func([]db.ServiceGroup) bool,
) {
	for offset := 0; ; offset += exportPageSize {
		groups, _, err := h.store.ListServices(ctx, filters, offset, exportPageSize)
		if err != nil {
			logRequestFailure(ctx, h.logger, err, "export services read error", "offset", offset)
			return
		}
		if len(groups) == 0 || !emit(groups) || len(groups) < exportPageSize {
			return
		}
	}
}

// serviceExportRow is the JSON shape for a single exported service group.
type serviceExportRow struct {
	Service   string   `json:"service"`
	Product   string   `json:"product"`
	Version   string   `json:"version"`
	Category  string   `json:"category"`
	Ports     []string `json:"ports"`
	HostCount int      `json:"host_count"`
	PortCount int      `json:"port_count"`
	FirstSeen string   `json:"first_seen"`
	LastSeen  string   `json:"last_seen"`
	Signals   []string `json:"signals"`
}

func exportTime(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func serviceToExportJSON(g *db.ServiceGroup) serviceExportRow {
	row := serviceExportRow{
		Service:   g.Service,
		Product:   g.Product,
		Version:   g.Version,
		Category:  g.Category,
		Ports:     g.Ports,
		HostCount: g.HostCount,
		PortCount: g.PortCount,
		FirstSeen: exportTime(g.FirstSeen),
		LastSeen:  exportTime(g.LastSeen),
		Signals:   g.Signals,
	}
	if row.Ports == nil {
		row.Ports = make([]string, 0)
	}
	if row.Signals == nil {
		row.Signals = make([]string, 0)
	}
	return row
}

// serviceToCSVRow formats one group. Service, product and version come from
// service detection and banners, so they can be attacker-controlled and are
// neutralized for spreadsheets.
func serviceToCSVRow(g *db.ServiceGroup) []string {
	return []string{
		csvSafe(g.Service),
		csvSafe(g.Product),
		csvSafe(g.Version),
		csvSafe(g.Category),
		strings.Join(g.Ports, exportListSeparator),
		strconv.Itoa(g.HostCount),
		strconv.Itoa(g.PortCount),
		exportTime(g.FirstSeen),
		exportTime(g.LastSeen),
		strings.Join(g.Signals, exportListSeparator),
	}
}
