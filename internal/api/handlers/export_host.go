// Package handlers provides HTTP request handlers for the Scanorama API.
// This file implements the host export endpoint that streams hosts as CSV or JSON.
package handlers

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"iter"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/identity"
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
//	@Description	open_port_count, device_type, notes, display_name, display_name_source,
//	@Description	device, device_state, device_source, device_suggestion_state, nmap_guess, device_description.
//	@Description	hostname is the stored hostname; display_name is the host's name as in the host list,
//	@Description	or its IP address, with the source ip, when it has none.
//	@Description	Uses chunked DB reads so large exports do not buffer in memory.
//	@Tags	Hosts
//	@Produce	text/csv,application/json
//	@Param	format      query  string  false  "Output format: csv (default) or json"  Enums(csv,json)
//	@Param	status      query  string  false  "Filter by host status" Enums(up,down,unknown,gone)
//	@Param	os          query  string  false  "Filter by OS family; known names are normalized (FreeBSD matches BSD); Unknown selects hosts with no OS family"
//	@Param	product query string false "Filter by shown catalog product ID"
//	@Param	network     query  string  false  "Filter by IP address or CIDR range"
//	@Param	exclude_vacated query bool false "Leave out hosts whose last known address another host holds" default(false)
//	@Param	vendor      query  string  false  "Filter by vendor, case-insensitive substring"
//	@Param	search      query  string  false  "Search IP address and every name a host can be shown under: custom name, stored hostname, mDNS, SNMP and PTR names, DNS zone names (records and CNAME aliases) and certificate names that DNS resolves to the host"
//	@Param	sort_by     query  string  false  "Sort column; display_name sorts by the name shown, hosts without one last; hostname by the stored hostname; an unknown column returns 400; last_port_scan counts a host never scanned as the oldest" Enums(id,ip_address,display_name,hostname,os_family,status,last_seen,first_seen,vendor,device_type,device_type_confidence,open_ports,scan_count,response_time_ms,response_time_avg_ms,scan_duration_ms,scan_ms_per_port,knowledge_score,last_port_scan) default(last_seen)
//	@Param	sort_order  query  string  false  "Sort direction" Enums(asc,desc) default(desc)
//	@Param	device_type query string false "Filter by device type; unknown includes unclassified hosts" Enums(router,switch,access_point,firewall,server,workstation,laptop,hypervisor,virtual_machine,nas,printer,camera,phone,tablet,tv_media,appliance,climate,energy,iot,smart_home,game_console,voip,cluster_address,service_address,unknown)
//	@Param	pending_mac query bool false "Select hosts with (true) or without (false) pending MAC conflicts"
//	@Param	ignore_scanning query bool false "Select paused (true) or active (false) hosts"
//	@Param	device_type_source query string false "Filter by where the device type came from; unclassified selects hosts never classified" Enums(inferred,confirmed,manual,unclassified)
//	@Param	max_confidence query int false "Only inferred hosts whose device type confidence is at most this value" minimum(0) maximum(100)
//	@Param	filter query string false "Structured filter expression, JSON-encoded"
//	@Success	200  "CSV or JSON file download"
//	@Security	ApiKeyAuth
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Failure	503 {object} ErrorResponse
//	@Router	/hosts/export [get]
//	@ID	exportHosts
func (h *HostHandler) ExportHosts(w http.ResponseWriter, r *http.Request) {
	if err := validateHostFilterParams(r); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	r = r.WithContext(db.WithExportOS(r.Context()))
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

	h.streamHostExport(w, r, filters, format)
}

// Wait for the first resolved row before writing even the CSV header.
// After the download starts, a failed page must break the stream so a
// client cannot mistake a partial inventory for a complete one.
func (h *HostHandler) streamHostExport(w http.ResponseWriter, r *http.Request, filters *db.HostFilters, format string) {
	next, stop := iter.Pull2(h.exportRows(r.Context(), filters))
	defer stop()
	row, err, ok := next()
	if err != nil {
		w.Header().Del("Content-Disposition")
		w.Header().Del("Content-Type")
		h.identityError(w, r, err)
		return
	}
	rows := func(yield func(*hostExportRow) bool) {
		for ok && yield(row) {
			row, err, ok = next()
			if err != nil {
				logRequestFailure(r.Context(), h.logger, err, "export hosts")
				panic(http.ErrAbortHandler)
			}
		}
	}
	if format == exportFormatCSV {
		exportHostsCSV(w, rows)
	} else {
		exportHostsJSON(w, rows)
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

// exportPages yields the hosts matching filters, exportPageSize at a time.
func (h *HostHandler) exportPages(ctx context.Context, filters *db.HostFilters) iter.Seq2[[]*db.Host, error] {
	if filters.SortBy == db.SortHostsByDisplayName {
		return h.exportPagesByName(ctx, filters)
	}
	return func(yield func([]*db.Host, error) bool) {
		for offset := 0; ; offset += exportPageSize {
			hosts, _, err := h.service.ListHosts(ctx, filters, offset, exportPageSize)
			if err != nil || len(hosts) > 0 {
				if !yield(hosts, err) {
					return
				}
			}
			if err != nil || len(hosts) < exportPageSize {
				return
			}
		}
	}
}

// exportPagesByName orders the hosts once: ListHosts would resolve the names of
// all of them again for each page.
func (h *HostHandler) exportPagesByName(ctx context.Context, filters *db.HostFilters) iter.Seq2[[]*db.Host, error] {
	return func(yield func([]*db.Host, error) bool) {
		ids, err := h.service.ListHostIDsByName(ctx, filters)
		if err != nil {
			yield(nil, err)
			return
		}
		for page := range slices.Chunk(ids, exportPageSize) {
			hosts, err := h.service.ListHostsByID(ctx, page)
			if !yield(hosts, err) || err != nil {
				return
			}
		}
	}
}

// exportHostsCSV streams hosts in CSV format, paging through the DB in chunks.
func exportHostsCSV(w http.ResponseWriter, rows iter.Seq[*hostExportRow]) {
	cw := csv.NewWriter(w)

	// Write header row.
	header := []string{
		"ip", exportColHostname, "mac", "vendor", "os",
		responseKeyStatus, "first_seen", "last_seen", "open_port_count", deviceTypeKey, "notes",
		// Scripts read columns by position: only ever add at the end.
		"display_name", "display_name_source", "device", "device_state", "device_source", "device_suggestion_state",
		"nmap_guess", "device_description",
	}
	if err := cw.Write(header); err != nil {
		return
	}

	for row := range rows {
		if err := cw.Write(row.csv()); err != nil {
			return
		}
	}
	cw.Flush()
}

// exportHostsJSON streams hosts as a JSON array, paging through the DB in chunks.
func exportHostsJSON(w http.ResponseWriter, rows iter.Seq[*hostExportRow]) {
	enc := json.NewEncoder(w)
	_, _ = fmt.Fprint(w, "[")

	first := true
	for row := range rows {
		if !first {
			_, _ = fmt.Fprint(w, ",")
		}
		first = false
		if err := enc.Encode(row); err != nil {
			return
		}
	}

	_, _ = fmt.Fprint(w, "]")
}

// Use the same batched resolver as the list. Hosts deleted between reads
// have no identity and are skipped, just as they are in the list.
func (h *HostHandler) exportRows(ctx context.Context, filters *db.HostFilters) iter.Seq2[*hostExportRow, error] {
	return func(yield func(*hostExportRow, error) bool) {
		for hosts, err := range h.exportPages(ctx, filters) {
			if err != nil {
				yield(nil, err)
				return
			}
			found, err := h.exportDevices(ctx, hosts)
			if err != nil {
				yield(nil, err)
				return
			}
			for _, host := range hosts {
				id, ok := found[host.ID]
				if !ok {
					continue
				}
				row := hostToExportRow(host, filters.NameRankOrder)
				row.setDevice(&id.Hardware)
				if id.OS.State == identity.AnswerAccepted || id.OS.State == identity.AnswerSuggested ||
					id.OS.NmapGuess != nil || host.OSMethod != nil {
					row.OS = stringValue(id.OS.DisplayFamily())
				}
				if guess := id.OS.NmapGuess; guess != nil {
					row.NmapGuess = guess.Name
					if row.NmapGuess == "" {
						row.NmapGuess = guess.Family
					}
				}
				if !yield(&row, nil) {
					return
				}
			}
		}
	}
}

// Hosts without an OS observation, including pinned hosts, still need
// their device answer from the batched identity reader.
func (h *HostHandler) exportDevices(
	ctx context.Context, hosts []*db.Host,
) (map[uuid.UUID]identity.HostIdentity, error) {
	found := make(map[uuid.UUID]identity.HostIdentity, len(hosts))
	var remaining []*db.Host
	for _, host := range hosts {
		if device, ok := db.TakeExportDevice(ctx, host.ID); ok {
			found[host.ID] = device
		} else {
			remaining = append(remaining, host)
		}
	}
	if len(remaining) != 0 {
		other, err := h.resolveHosts(ctx, remaining)
		if err != nil {
			return nil, err
		}
		maps.Copy(found, other)
	}
	return found, nil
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
	Device                string `json:"device"`
	DeviceState           string `json:"device_state"`
	DeviceSource          string `json:"device_source"`
	DeviceSuggestionState string `json:"device_suggestion_state"`
	NmapGuess             string `json:"nmap_guess"`
	DeviceDescription     string `json:"device_description"`
}

func (row *hostExportRow) setDevice(a *identity.Answer) {
	row.DeviceState = string(a.State)
	row.DeviceSuggestionState = string(a.SuggestionState)
	row.Device = stringValue(a.Label)
	row.DeviceDescription = stringValue(a.Description)
	if a.Source != nil {
		row.DeviceSource = string(*a.Source)
	}
	if a.Evidence != nil && row.DeviceSource != string(identity.SourceOperator) {
		row.DeviceSource = a.Evidence.Source
		if app := a.Evidence.Appliance; app != nil && app.MatchedMAC {
			row.DeviceSource += " + mac-address"
		} else if a.Evidence.AdapterObservedAt != nil {
			row.DeviceSource += " + " + db.SourceAdapter
		}
	}
	if a.State == identity.AnswerSuggested && len(a.Suggestions) > 0 {
		row.Device, row.DeviceSource = a.Suggestions[0].Label, a.Suggestions[0].Evidence.Source
	}
}

func hostToExportRow(host *db.Host, rankOrder []string) hostExportRow {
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
	if host.Vendor != nil && !host.IsClusterAddress() {
		row.Vendor = *host.Vendor
	}
	if host.OSFamily != nil && !host.IsClusterAddress() {
		row.OS = *host.OSFamily
	}
	return row
}

func (row *hostExportRow) csv() []string {
	return []string{
		row.IP, csvSafe(row.Hostname), row.MAC, csvSafe(row.Vendor), csvSafe(row.OS),
		row.Status, row.FirstSeen, row.LastSeen, strconv.Itoa(row.OpenPortCount), row.DeviceType, csvSafe(row.Notes),
		csvSafe(row.DisplayName), row.DisplayNameSource,
		csvSafe(row.Device), row.DeviceState, csvSafe(row.DeviceSource), row.DeviceSuggestionState,
		csvSafe(row.NmapGuess), csvSafe(row.DeviceDescription),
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
