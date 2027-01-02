// Package handlers provides HTTP request handlers for the Scanorama API.
// This file implements the service inventory endpoints: which services,
// products and versions are open across the network, and on which hosts.
package handlers

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/services"
)

const (
	maxServiceNewDays = 90
	maxPortNumber     = 65535
	sortAsc           = "asc"
	sortDesc          = "desc"
)

// ServiceInventoryStore supplies the service inventory.
// *db.ServiceInventoryRepository implements it.
type ServiceInventoryStore interface {
	ListReportDevices(context.Context, string, string, int, int) ([]db.ReportDevice, int64, error)
	ListReport(context.Context, db.ReportFilters, int, int) ([]db.ReportGroup, int64, error)
	ListCertificateReport(context.Context, db.ReportFilters, int, int) (
		[]db.ReportGroup, int64, db.CertificateReportCounts, error,
	)
	ListServices(
		ctx context.Context, filters *db.ServiceListFilters, offset, limit int,
	) ([]db.ServiceGroup, int64, error)
	ListServiceHosts(
		ctx context.Context, filters *db.ServiceHostFilters, offset, limit int,
	) ([]db.ServiceHost, int64, error)
	GetServiceSummary(ctx context.Context, filters db.ServiceListFilters) (*db.ServiceSummary, error)
}

// ServiceInventoryHandler handles the service inventory endpoints.
type ServiceInventoryHandler struct {
	store  ServiceInventoryStore
	names  *services.HostNamer
	logger *slog.Logger
}

// NewServiceInventoryHandler creates a new ServiceInventoryHandler.
func NewServiceInventoryHandler(store ServiceInventoryStore, logger *slog.Logger) *ServiceInventoryHandler {
	return &ServiceInventoryHandler{store: store, logger: logger.With("handler", "services")}
}

// WithHostNames sets what resolves the display names of the hosts shown.
func (h *ServiceInventoryHandler) WithHostNames(names *services.HostNamer) *ServiceInventoryHandler {
	h.names = names
	return h
}

// ServiceListResponse is one page of service groups.
type ServiceListResponse struct {
	Data       []db.ServiceGroup `json:"data"`
	Pagination PaginationInfo    `json:"pagination"`
}

// ServiceHostListResponse is one page of the open ports that run a service.
type ServiceHostListResponse struct {
	Data       []db.ServiceHost `json:"data"`
	Pagination PaginationInfo   `json:"pagination"`
}

// parseServiceScope reads the query parameters every inventory endpoint
// shares: network_id, port, protocol and new_days.
func parseServiceScope(r *http.Request) (db.ServiceScope, error) {
	q := r.URL.Query()
	var scope db.ServiceScope

	if raw := q.Get("network_id"); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			return scope, fmt.Errorf("invalid network_id %q: must be a UUID", raw)
		}
		scope.NetworkID = &id
	}
	if raw := q.Get("port"); raw != "" {
		port, err := strconv.Atoi(raw)
		if err != nil || port < 1 || port > maxPortNumber {
			return scope, fmt.Errorf("invalid port %q: must be between 1 and %d", raw, maxPortNumber)
		}
		scope.Port = port
	}
	if proto := q.Get("protocol"); proto != "" {
		if proto != db.ProtocolTCP && proto != db.ProtocolUDP {
			return scope, fmt.Errorf("invalid protocol %q: must be tcp or udp", proto)
		}
		scope.Protocol = proto
	}
	if raw := q.Get("new_days"); raw != "" {
		days, err := strconv.Atoi(raw)
		if err != nil || days < 1 || days > maxServiceNewDays {
			return scope, fmt.Errorf("invalid new_days %q: must be between 1 and %d", raw, maxServiceNewDays)
		}
		scope.NewDays = days
	}
	return scope, nil
}

// parseServiceGroupFilters selects groups for both the list and its attention counts.
func parseServiceGroupFilters(r *http.Request) (*db.ServiceListFilters, error) {
	scope, err := parseServiceScope(r)
	if err != nil {
		return nil, err
	}
	q := r.URL.Query()
	return &db.ServiceListFilters{
		ServiceScope: scope,
		Service:      strings.TrimSpace(q.Get("service")),
		Product:      strings.TrimSpace(q.Get("product")),
		Version:      strings.TrimSpace(q.Get("version")),
		Search:       strings.TrimSpace(q.Get("search")),
	}, nil
}

// parseServiceListFilters reads and validates the query of GET /services.
func parseServiceListFilters(r *http.Request) (*db.ServiceListFilters, error) {
	filters, err := parseServiceGroupFilters(r)
	if err != nil {
		return nil, err
	}
	q := r.URL.Query()
	filters.Attention = q.Get("attention")
	filters.SortBy = q.Get("sort_by")
	filters.SortOrder = strings.ToLower(q.Get("sort_order"))
	if filters.Attention != "" && !slices.Contains(db.ServiceSignals, filters.Attention) {
		return nil, fmt.Errorf("invalid attention %q: must be one of %s",
			filters.Attention, strings.Join(db.ServiceSignals, ", "))
	}
	if _, ok := db.ServiceSortColumns[filters.SortBy]; filters.SortBy != "" && !ok {
		return nil, fmt.Errorf("invalid sort_by %q", filters.SortBy)
	}
	if filters.SortOrder != "" && filters.SortOrder != sortAsc && filters.SortOrder != sortDesc {
		return nil, fmt.Errorf("invalid sort_order %q: must be asc or desc", filters.SortOrder)
	}
	return filters, nil
}

// ListServices handles GET /api/v1/services.
//
//	@Summary	List services open on the network
//	@Description	Groups the currently open ports of all hosts by service, product and version.
//	@Description	Only the latest state of each host, port and protocol counts, so the numbers
//	@Description	match the host inventory. Product and version come from nmap service detection
//	@Description	or, failing that, from the port banner. Each group lists the attention signals
//	@Description	it carries: cleartext (unencrypted remote access or file transfer), database
//	@Description	(a service in the catalog's database category), single_host (the service name runs
//	@Description	on one host), new (first seen open within new_days on a host that was scanned
//	@Description	before) and version_spread (the product runs in two or more versions).
//	@Description	new cannot tell a port that opened from one an earlier, narrower scan did not
//	@Description	cover, so widening a scan profile also marks the ports it adds.
//	@Description	Counts and signals are computed inside network_id, port and protocol.
//	@Tags	services
//	@Produce	json
//	@Param	service     query  string  false  "Exact service name (ssh, http, ...)"
//	@Param	product     query  string  false  "Product contains"
//	@Param	version     query  string  false  "Version contains"
//	@Param	search      query  string  false  "Service, product or version contains, or exact port"
//	@Param	port        query  int     false  "Only this port"
//	@Param	protocol    query  string  false  "Only this protocol"  Enums(tcp, udp)
//	@Param	network_id  query  string  false  "Only hosts inside this network"  Format(uuid)
//	@Param	attention   query  string  false  "Only groups with this signal"  Enums(cleartext, database, single_host, new, version_spread)
//	@Param	new_days    query  int     false  "Look-back window of the new signal in days (1-90, default 7)"
//	@Param	sort_by     query  string  false  "Sort field (default host_count desc)"  Enums(host_count, service, product, version, first_seen, last_seen)
//	@Param	sort_order  query  string  false  "Sort direction"  Enums(asc, desc)
//	@Param	page        query  int     false  "Page number"
//	@Param	page_size   query  int     false  "Results per page"
//	@Success	200 {object} ServiceListResponse
//	@Failure	400  {object} ErrorResponse
//	@Failure	500  {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/services [get]
//	@ID	listServices
func (h *ServiceInventoryHandler) ListServices(w http.ResponseWriter, r *http.Request) {
	params, err := getPaginationParams(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	filters, err := parseServiceListFilters(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	groups, total, err := h.store.ListServices(r.Context(), filters, params.Offset, params.PageSize)
	if err != nil {
		handleInternalError(w, r, h.logger, err, "failed to list services")
		return
	}
	if groups == nil {
		groups = make([]db.ServiceGroup, 0)
	}
	writeJSON(w, r, http.StatusOK, ServiceListResponse{
		Data:       groups,
		Pagination: newPaginationInfo(params, total),
	})
}

// ListServiceHosts handles GET /api/v1/services/hosts.
//
//	@Summary	List the hosts running a service
//	@Description	Returns the open ports that run a service, with host, product, version and banner.
//	@Description	product and version match exactly; pass them empty (product=) to select the
//	@Description	ports without a detected product or version, or leave them out to match any.
//	@Description	display_name is the host's name as in the host list, hostname its stored hostname.
//	@Tags	services
//	@Produce	json
//	@Param	service     query  string  true   "Exact service name"
//	@Param	product     query  string  false  "Exact product; empty selects ports without one"
//	@Param	version     query  string  false  "Exact version; empty selects ports without one"
//	@Param	port        query  int     false  "Only this port"
//	@Param	protocol    query  string  false  "Only this protocol"  Enums(tcp, udp)
//	@Param	network_id  query  string  false  "Only hosts inside this network"  Format(uuid)
//	@Param	page        query  int     false  "Page number"
//	@Param	page_size   query  int     false  "Results per page"
//	@Success	200 {object} ServiceHostListResponse
//	@Failure	400  {object} ErrorResponse
//	@Failure	500  {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/services/hosts [get]
//	@ID	listServiceHosts
func (h *ServiceInventoryHandler) ListServiceHosts(w http.ResponseWriter, r *http.Request) {
	params, err := getPaginationParams(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	scope, err := parseServiceScope(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	q := r.URL.Query()
	filters := &db.ServiceHostFilters{ServiceScope: scope, Service: strings.TrimSpace(q.Get("service"))}
	if filters.Service == "" {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("service is required"))
		return
	}
	if q.Has("product") {
		product := q.Get("product")
		filters.Product = &product
	}
	if q.Has("version") {
		version := q.Get("version")
		filters.Version = &version
	}

	hosts, total, err := h.store.ListServiceHosts(r.Context(), filters, params.Offset, params.PageSize)
	if err != nil {
		handleInternalError(w, r, h.logger, err, "failed to list service hosts")
		return
	}
	if hosts == nil {
		hosts = make([]db.ServiceHost, 0)
	}
	named := make([]services.NamedHost, 0, len(hosts))
	for i := range hosts {
		row := &hosts[i]
		named = append(named, services.NamedHost{ID: row.HostID, IPAddress: row.IPAddress, Name: &row.HostName})
	}
	if err := h.names.SetNames(r.Context(), named); err != nil {
		handleInternalError(w, r, h.logger, err, "failed to name service hosts")
		return
	}
	writeJSON(w, r, http.StatusOK, ServiceHostListResponse{
		Data:       hosts,
		Pagination: newPaginationInfo(params, total),
	})
}

// GetServiceSummary handles GET /api/v1/services/summary.
//
//	@Summary	Summarize the service inventory
//	@Param	service     query  string  false  "Exact service name for attention counts"
//	@Param	product     query  string  false  "Product contains (attention counts)"
//	@Param	version     query  string  false  "Version contains (attention counts)"
//	@Param	search      query  string  false  "Service, product or version contains, or exact port"
//	@Description	Returns the number of open ports, hosts, service names and products, the number
//	@Description	of service groups per attention signal, and a page of products in two or more
//	@Description	versions, oldest first. Text filters narrow counts and select matching products.
//	@Description	Totals retain the full network, port and protocol scope.
//	@Tags	services
//	@Produce	json
//	@Param	port        query  int     false  "Only this port"
//	@Param	protocol    query  string  false  "Only this protocol"  Enums(tcp, udp)
//	@Param	network_id  query  string  false  "Only hosts inside this network"  Format(uuid)
//	@Param	new_days    query  int     false  "Look-back window of the new signal in days (1-90, default 7)"
//	@Param	page        query  int     false  "Version spread page number"
//	@Param	page_size   query  int     false  "Products per version spread page"
//	@Success	200 {object} db.ServiceSummary
//	@Failure	400  {object} ErrorResponse
//	@Failure	500  {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/services/summary [get]
//	@ID	getServiceSummary
func (h *ServiceInventoryHandler) GetServiceSummary(w http.ResponseWriter, r *http.Request) {
	params, err := getPaginationParams(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	filters, err := parseServiceGroupFilters(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	summary, err := h.store.GetServiceSummary(r.Context(), *filters)
	if err != nil {
		handleInternalError(w, r, h.logger, err, "failed to summarize services")
		return
	}
	if summary.VersionSpread == nil {
		summary.VersionSpread = make([]db.ServiceVersionSpread, 0)
	}
	start := max(0, min(params.Offset, len(summary.VersionSpread)))
	end := start + min(params.PageSize, len(summary.VersionSpread)-start)
	summary.VersionSpread = summary.VersionSpread[start:end]
	writeJSON(w, r, http.StatusOK, summary)
}
