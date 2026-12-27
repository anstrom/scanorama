// Package handlers provides HTTP request handlers for the Scanorama API.
// This file implements the host export endpoint that streams hosts as CSV or JSON.
package handlers

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"iter"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/services"
)

const (
	exportPageSize      = 1000
	exportFormatCSV     = "csv"
	exportFormatJSON    = "json"
	exportDefaultFormat = exportFormatCSV

	// exportColHostname is the CSV column name for the hostname field.
	exportColHostname = "hostname"
)

// ExportHosts handles GET /api/v1/hosts/export?format=csv|json
// Streams all hosts matching the active filters without pagination.
// Uses chunked reads (exportPageSize rows per page) to avoid buffering all rows.
//
//	@Summary	Export hosts as CSV or JSON
//	@Description	Streams all hosts matching the active filters as a file download.
//	@Description	Columns: ip, hostname, mac, vendor, os, status, first_seen, last_seen,
//	@Description	open_port_count, device_type, notes, display_name, display_name_source.
//	@Description	hostname is the stored hostname; display_name is the host's name as in the host list,
//	@Description	or its IP address, with the source ip, when it has none.
//	@Description	Uses chunked DB reads so large exports do not buffer in memory.
//	@Tags	Hosts
//	@Produce	text/csv,application/json
//	@Param	format      query  string  false  "Output format: csv (default) or json"  Enums(csv,json)
//	@Param	status      query  string  false  "Filter by host status" Enums(up,down,unknown,gone)
//	@Param	os          query  string  false  "Filter by OS family; known names are normalized (FreeBSD matches BSD); Unknown selects hosts with no OS family"
//	@Param	network     query  string  false  "Filter by IP address or CIDR range"
//	@Param	exclude_vacated query bool false "Leave out hosts whose last known address another host holds" default(false)
//	@Param	vendor      query  string  false  "Filter by vendor, case-insensitive substring"
//	@Param	search      query  string  false  "Search IP address and every name a host can be shown under: custom name, stored hostname, mDNS, SNMP and PTR names, DNS zone names (records and CNAME aliases) and certificate names that DNS resolves to the host"
//	@Param	sort_by     query  string  false  "Sort column; display_name sorts by the name shown, hosts without one last; hostname by the stored hostname; an unknown column returns 400; last_port_scan counts a host never scanned as the oldest" Enums(id,ip_address,display_name,hostname,os_family,status,last_seen,first_seen,vendor,device_type,device_type_confidence,open_ports,scan_count,response_time_ms,response_time_avg_ms,scan_duration_ms,scan_ms_per_port,knowledge_score,last_port_scan) default(last_seen)
//	@Param	sort_order  query  string  false  "Sort direction" Enums(asc,desc) default(desc)
//	@Param	device_type query string false "Filter by device type; unknown includes unclassified hosts" Enums(router,switch,access_point,firewall,server,workstation,laptop,hypervisor,nas,printer,camera,phone,tablet,tv_media,appliance,climate,energy,iot,smart_home,game_console,voip,unknown)
//	@Param	ignore_scanning query bool false "Select paused (true) or active (false) hosts"
//	@Param	device_type_source query string false "Filter by where the device type came from; unclassified selects hosts never classified" Enums(inferred,confirmed,manual,unclassified)
//	@Param	max_confidence query int false "Only inferred hosts whose device type confidence is at most this value" minimum(0) maximum(100)
//	@Param	filter query string false "Structured filter expression, JSON-encoded"
//	@Success	200  "CSV or JSON file download"
//	@Security	ApiKeyAuth
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Router	/hosts/export [get]
//	@ID	exportHosts
func (h *HostHandler) ExportHosts(w http.ResponseWriter, r *http.Request) {
	if err := validateHostFilterParams(r); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	filters := h.getHostFilters(r)
	filters.NameRankOrder = h.ranking.Order(r.Context())
	if filters.Expr != nil {
		// A filter can name a group that is gone, which only the database
		// knows. Find out before the download starts and the status is sent.
		if _, err := h.service.ListHostIDs(r.Context(), filters, 1); err != nil {
			handleDatabaseError(w, r, err, "export", entityTypeHosts, h.logger)
			return
		}
	}
	format, ok := beginExport(w, r, entityTypeHosts, validateHostFilterParams)
	if !ok {
		return
	}

	if format == exportFormatCSV {
		h.exportHostsCSV(w, r.Context(), filters)
	} else {
		h.exportHostsJSON(w, r.Context(), filters)
	}
}

// beginExport validates the request's ?format= (csv when absent) and its
// filter params with validate, then sets the download headers for a file named
// after entity. It returns the format to write, or false after it has written
// a 400.
func beginExport(
	w http.ResponseWriter, r *http.Request, entity string, validate func(*http.Request) error,
) (string, bool) {
	format := r.URL.Query().Get("format")
	switch format {
	case "":
		format = exportDefaultFormat
	case exportFormatCSV, exportFormatJSON:
	default:
		writeError(w, r, http.StatusBadRequest,
			fmt.Errorf("unknown format %q: must be %s or %s", format, exportFormatCSV, exportFormatJSON))
		return "", false
	}

	if err := validate(r); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return "", false
	}

	filename := fmt.Sprintf("%s-%s.%s", entity, time.Now().Format("2006-01-02"), format)
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	if format == exportFormatCSV {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	} else {
		w.Header().Set("Content-Type", "application/json")
	}
	return format, true
}

// exportPages yields the hosts matching filters, exportPageSize at a time. The
// download has started by then, so an error is logged and ends it.
func (h *HostHandler) exportPages(ctx context.Context, filters *db.HostFilters) iter.Seq[[]*db.Host] {
	if filters.SortBy == db.SortHostsByDisplayName {
		return h.exportPagesByName(ctx, filters)
	}
	return func(yield func([]*db.Host) bool) {
		for offset := 0; ; offset += exportPageSize {
			hosts, _, err := h.service.ListHosts(ctx, filters, offset, exportPageSize)
			if err != nil {
				logRequestFailure(ctx, h.logger, err, "export hosts read error", "offset", offset)
				return
			}
			if len(hosts) == 0 || !yield(hosts) || len(hosts) < exportPageSize {
				return
			}
		}
	}
}

// exportPagesByName orders the hosts once: ListHosts would resolve the names of
// all of them again for each page.
func (h *HostHandler) exportPagesByName(ctx context.Context, filters *db.HostFilters) iter.Seq[[]*db.Host] {
	return func(yield func([]*db.Host) bool) {
		ids, err := h.service.ListHostIDsByName(ctx, filters)
		if err != nil {
			logRequestFailure(ctx, h.logger, err, "export hosts read error")
			return
		}
		for page := range slices.Chunk(ids, exportPageSize) {
			hosts, err := h.service.ListHostsByID(ctx, page)
			if err != nil {
				logRequestFailure(ctx, h.logger, err, "export hosts read error")
				return
			}
			if !yield(hosts) {
				return
			}
		}
	}
}

// exportHostsCSV streams hosts in CSV format, paging through the DB in chunks.
func (h *HostHandler) exportHostsCSV(w http.ResponseWriter, ctx context.Context, filters *db.HostFilters) {
	cw := csv.NewWriter(w)

	// Write header row.
	header := []string{
		"ip", exportColHostname, "mac", "vendor", "os",
		responseKeyStatus, "first_seen", "last_seen", "open_port_count", deviceTypeKey, "notes",
		// Scripts read columns by position: only ever add at the end.
		"display_name", "display_name_source",
	}
	if err := cw.Write(header); err != nil {
		return
	}

	for hosts := range h.exportPages(ctx, filters) {
		for _, host := range hosts {
			if err := cw.Write(hostToCSVRow(host, filters.NameRankOrder)); err != nil {
				return
			}
		}
		cw.Flush()
	}

	cw.Flush()
}

// exportHostsJSON streams hosts as a JSON array, paging through the DB in chunks.
func (h *HostHandler) exportHostsJSON(w http.ResponseWriter, ctx context.Context, filters *db.HostFilters) {
	enc := json.NewEncoder(w)
	_, _ = fmt.Fprint(w, "[")

	first := true
	for hosts := range h.exportPages(ctx, filters) {
		for _, host := range hosts {
			if !first {
				_, _ = fmt.Fprint(w, ",")
			}
			first = false
			if encErr := enc.Encode(hostToExportJSON(host, filters.NameRankOrder)); encErr != nil {
				return
			}
		}
	}

	_, _ = fmt.Fprint(w, "]")
}

// hostExportRow is the JSON shape for a single exported host.
type hostExportRow struct {
	IP            string `json:"ip"`
	Hostname      string `json:"hostname"`
	MAC           string `json:"mac"`
	Vendor        string `json:"vendor"`
	OS            string `json:"os"`
	Status        string `json:"status"`
	FirstSeen     string `json:"first_seen"`
	LastSeen      string `json:"last_seen"`
	OpenPortCount int    `json:"open_port_count"`
	DeviceType    string `json:"device_type"`
	Notes         string `json:"notes"`
	db.HostName
}

func hostToExportJSON(host *db.Host, rankOrder []string) hostExportRow {
	name := services.HostDisplayName(host, rankOrder)
	row := hostExportRow{
		HostName:      db.HostName{DisplayName: name.Name, DisplayNameSource: string(name.Source)},
		IP:            host.IPAddress.String(),
		Status:        host.Status,
		FirstSeen:     host.FirstSeen.UTC().Format(time.RFC3339),
		LastSeen:      host.LastSeen.UTC().Format(time.RFC3339),
		OpenPortCount: host.OpenPorts,
		DeviceType:    exportDeviceType(host),
		Notes:         stringValue(host.Notes),
	}
	if host.Hostname != nil {
		row.Hostname = *host.Hostname
	}
	if host.MACAddress != nil {
		row.MAC = host.MACAddress.String()
	}
	if host.Vendor != nil {
		row.Vendor = *host.Vendor
	}
	if host.OSFamily != nil {
		row.OS = *host.OSFamily
	}
	return row
}

func hostToCSVRow(host *db.Host, rankOrder []string) []string {
	hostname := ""
	if host.Hostname != nil {
		hostname = *host.Hostname
	}
	mac := ""
	if host.MACAddress != nil {
		mac = host.MACAddress.String()
	}
	vendor := ""
	if host.Vendor != nil {
		vendor = *host.Vendor
	}
	osFamily := ""
	if host.OSFamily != nil {
		osFamily = *host.OSFamily
	}
	name := services.HostDisplayName(host, rankOrder)
	return []string{
		host.IPAddress.String(),
		csvSafe(hostname),
		mac,
		csvSafe(vendor),
		csvSafe(osFamily),
		host.Status,
		host.FirstSeen.UTC().Format(time.RFC3339),
		host.LastSeen.UTC().Format(time.RFC3339),
		strconv.Itoa(host.OpenPorts),
		exportDeviceType(host),
		csvSafe(stringValue(host.Notes)),
		csvSafe(name.Name),
		string(name.Source),
	}
}

// exportDeviceType returns the host's device type, "unknown" when unclassified.
func exportDeviceType(host *db.Host) string {
	if host.DeviceType != nil && *host.DeviceType != "" {
		return *host.DeviceType
	}
	return string(devicetype.Unknown)
}

// csvSafe neutralizes a free-text CSV cell for spreadsheets: a cell starting
// with =, +, -, @, tab or CR is read as a formula, so it gets a leading
// apostrophe. Hostnames and vendors come from the network and can be
// attacker-controlled.
func csvSafe(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}
