package handlers

import (
	"context"
	stderrors "errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/discovery"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/metrics"
	"github.com/anstrom/scanorama/internal/scanning"
	"github.com/anstrom/scanorama/internal/services"

	"github.com/anstrom/scanorama/internal/nmapexec"
)

// NetworkHandler handles network-related API requests.
type NetworkHandler struct {
	*BaseHandler
	service        NetworkServicer
	discoveryStore DiscoveryStore
	engine         *discovery.Engine
	scanQueue      *scanning.ScanQueue
	runs           *discovery.Runs
	hostService    HostServicer
	scanService    ScanServicer
}

// NewNetworkHandler creates a new network handler.
func NewNetworkHandler(
	service NetworkServicer, logger *slog.Logger, metricsRegistry metrics.MetricsRegistry,
) *NetworkHandler {
	return &NetworkHandler{
		BaseHandler: NewBaseHandler(logger, metricsRegistry),
		service:     service,
		runs:        &discovery.Runs{},
	}
}

// WithDiscovery injects the discovery store and engine so that
// POST /networks/{id}/discover can create and immediately run a discovery job.
func (h *NetworkHandler) WithDiscovery(store DiscoveryStore, engine *discovery.Engine) *NetworkHandler {
	h.discoveryStore = store
	h.engine = engine
	return h
}

// WithDiscoveryRuns shares the DiscoveryHandler's run registry, so
// POST /discovery/{id}/stop can cancel a run started from a network.
func (h *NetworkHandler) WithDiscoveryRuns(runs *discovery.Runs) *NetworkHandler {
	h.runs = runs
	return h
}

// WithScanQueue sets the worker pool used to execute network discovery jobs.
// When set, StartNetworkDiscovery submits a discoveryJob to the queue instead
// of spawning an unbounded goroutine.
func (h *NetworkHandler) WithScanQueue(q *scanning.ScanQueue) *NetworkHandler {
	h.scanQueue = q
	return h
}

// WithHostService wires the host service into the handler.
func (h *NetworkHandler) WithHostService(svc HostServicer) *NetworkHandler {
	h.hostService = svc
	return h
}

// WithScanService wires the scan service into the handler.
func (h *NetworkHandler) WithScanService(svc ScanServicer) *NetworkHandler {
	h.scanService = svc
	return h
}

// CreateNetworkRequest represents the request body for creating a network.
type CreateNetworkRequest struct {
	Name        string  `json:"name"             validate:"required,min=1,max=100"`
	CIDR        string  `json:"cidr"             validate:"required,cidr"`
	Description *string `json:"description,omitempty"`
	// DiscoveryMethod is ping, tcp, arp, icmp or dns. tcp_connect is accepted
	// as an alias for tcp and stored as tcp.
	DiscoveryMethod string `json:"discovery_method" validate:"required,oneof=ping tcp arp icmp dns tcp_connect"`
	IsActive        *bool  `json:"is_active,omitempty"`
	ScanEnabled     *bool  `json:"scan_enabled,omitempty"`
	// GatewayIP is the router whose ARP table, read over SNMP, supplies MAC
	// addresses for hosts on this network. Optional.
	GatewayIP *string `json:"gateway_ip,omitempty" example:"192.168.0.1"`
}

// UpdateNetworkRequest represents the request body for updating a network.
type UpdateNetworkRequest struct {
	Name        *string `json:"name,omitempty"             validate:"omitempty,min=1,max=100"`
	CIDR        *string `json:"cidr,omitempty"             validate:"omitempty,cidr"`
	Description *string `json:"description,omitempty"`
	// DiscoveryMethod is ping, tcp, arp, icmp or dns. tcp_connect is accepted
	// as an alias for tcp and stored as tcp.
	//nolint:lll // struct tags
	DiscoveryMethod *string `json:"discovery_method,omitempty" validate:"omitempty,oneof=ping tcp arp icmp dns tcp_connect"`
	IsActive        *bool   `json:"is_active,omitempty"`
	ScanEnabled     *bool   `json:"scan_enabled,omitempty"`
	// GatewayIP is the router whose ARP table, read over SNMP, supplies MAC
	// addresses for hosts on this network. An empty string clears it; omit it
	// to keep the current one.
	GatewayIP *string `json:"gateway_ip,omitempty" example:"192.168.0.1"`
}

// RenameNetworkRequest represents the request body for renaming a network.
type RenameNetworkRequest struct {
	NewName string `json:"new_name" validate:"required,min=1,max=100"`
}

// CreateExclusionRequest represents the request body for creating a network exclusion.
type CreateExclusionRequest struct {
	ExcludedCIDR string  `json:"excluded_cidr" validate:"required,cidr"`
	Reason       *string `json:"reason,omitempty"`
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func (h *NetworkHandler) parseNetworkFilters(r *http.Request) (showInactive bool, nameFilter string) {
	showInactive = r.URL.Query().Get(queryShowInactive) == queryValTrue
	nameFilter = r.URL.Query().Get("name")
	return showInactive, nameFilter
}

// parseNetworkSort reads sort_by and sort_order. Both are empty when not given.
func parseNetworkSort(r *http.Request) (sortBy, sortOrder string, err error) {
	sortBy = r.URL.Query().Get("sort_by")
	if sortBy != "" && !slices.Contains(db.NetworkSortColumns, sortBy) {
		return "", "", fmt.Errorf("invalid sort_by %q: must be one of %s",
			sortBy, strings.Join(db.NetworkSortColumns, ", "))
	}
	sortOrder = strings.ToLower(r.URL.Query().Get("sort_order"))
	if sortOrder != "" && sortOrder != sortAsc && sortOrder != sortDesc {
		return "", "", fmt.Errorf("invalid sort_order %q: must be asc or desc", sortOrder)
	}
	return sortBy, sortOrder, nil
}

func (h *NetworkHandler) applyNetworkFilters(
	networks []*db.Network, showInactive bool, nameFilter string,
) []*db.Network {
	filtered := make([]*db.Network, 0, len(networks))
	for _, network := range networks {
		if !h.shouldIncludeNetwork(network, showInactive, nameFilter) {
			continue
		}
		filtered = append(filtered, network)
	}
	return filtered
}

func (h *NetworkHandler) shouldIncludeNetwork(network *db.Network, showInactive bool, nameFilter string) bool {
	if !showInactive && !network.IsActive {
		return false
	}
	if nameFilter != "" && !strings.Contains(strings.ToLower(network.Name), strings.ToLower(nameFilter)) {
		return false
	}
	return true
}

func (h *NetworkHandler) setNetworkDefaults(req *CreateNetworkRequest) (isActive, scanEnabled bool) {
	isActive = true
	if req.IsActive != nil {
		isActive = *req.IsActive
	}
	scanEnabled = true
	if req.ScanEnabled != nil {
		scanEnabled = *req.ScanEnabled
	}
	return isActive, scanEnabled
}

func (h *NetworkHandler) convertNetworkWithExclusionsToNetwork(nwe *services.NetworkWithExclusions) *db.Network {
	return nwe.Network
}

func (h *NetworkHandler) updateNetworkFields(network *db.Network, req *UpdateNetworkRequest) {
	if req.Name != nil {
		network.Name = *req.Name
	}
	if req.CIDR != nil {
		// validateUpdateNetworkRequest has already parsed it. Keep the network
		// address only: the cidr column rejects host bits (10.0.1.7/24).
		if _, ipNet, err := net.ParseCIDR(*req.CIDR); err == nil {
			network.CIDR = db.NetworkAddr{IPNet: *ipNet}
		}
	}
	if req.Description != nil {
		network.Description = req.Description
	}
	if req.DiscoveryMethod != nil {
		network.DiscoveryMethod = *req.DiscoveryMethod
	}
	if req.IsActive != nil {
		network.IsActive = *req.IsActive
	}
	if req.ScanEnabled != nil {
		network.ScanEnabled = *req.ScanEnabled
	}
}

func (h *NetworkHandler) updateNetworkStatusFields(network *db.Network, isActive, scanEnabled bool) {
	network.IsActive = isActive
	network.ScanEnabled = scanEnabled
}

func (h *NetworkHandler) parseReasonFromRequest(req *CreateExclusionRequest) string {
	if req.Reason != nil {
		return *req.Reason
	}
	return ""
}

// ---------------------------------------------------------------------------
// Validation helpers
// ---------------------------------------------------------------------------

const (
	maxNetworkNameLen  = 100
	defaultScanConnect = "connect"
	defaultPortRange   = "1-1024"
	queryShowInactive  = "show_inactive"
)

// canonicalDiscoveryMethod checks method against the discovery method names
// shared by networks, discovery jobs and schedules, and returns its canonical
// spelling, so an alias such as tcp_connect is stored as tcp.
func canonicalDiscoveryMethod(field, method string) (string, error) {
	canonical, ok := db.NormalizeDiscoveryMethod(method)
	if !ok {
		return "", fmt.Errorf("invalid %s %q: must be one of %s",
			field, method, strings.Join(db.DiscoveryMethods, ", "))
	}
	return canonical, nil
}

func (h *NetworkHandler) validateCreateNetworkRequest(req *CreateNetworkRequest) error {
	if strings.TrimSpace(req.Name) == "" {
		return fmt.Errorf("name is required")
	}
	if utf8.RuneCountInString(req.Name) > maxNetworkNameLen {
		return fmt.Errorf("name too long (max 100 characters)")
	}
	if req.CIDR == "" {
		return fmt.Errorf("cidr is required")
	}
	if err := validateNetworkCIDR(req.CIDR); err != nil {
		return err
	}
	method, err := canonicalDiscoveryMethod("discovery_method", req.DiscoveryMethod)
	if err != nil {
		return err
	}
	req.DiscoveryMethod = method
	return normalizeGatewayIP(req.GatewayIP)
}

func (h *NetworkHandler) validateUpdateNetworkRequest(req *UpdateNetworkRequest) error {
	if req.Name != nil {
		if strings.TrimSpace(*req.Name) == "" {
			return fmt.Errorf("name cannot be empty")
		}
		if utf8.RuneCountInString(*req.Name) > maxNetworkNameLen {
			return fmt.Errorf("name too long (max 100 characters)")
		}
	}
	if req.CIDR != nil {
		if err := validateNetworkCIDR(*req.CIDR); err != nil {
			return err
		}
	}
	if req.DiscoveryMethod != nil {
		method, err := canonicalDiscoveryMethod("discovery_method", *req.DiscoveryMethod)
		if err != nil {
			return err
		}
		req.DiscoveryMethod = &method
	}
	return normalizeGatewayIP(req.GatewayIP)
}

// normalizeGatewayIP checks a gateway_ip field and rewrites it in canonical
// form: surrounding space trimmed, an IPv4-mapped address written as IPv4.
// An empty value is kept: it means no gateway.
func normalizeGatewayIP(gatewayIP *string) error {
	if gatewayIP == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*gatewayIP)
	if trimmed == "" {
		*gatewayIP = ""
		return nil
	}
	ip := net.ParseIP(trimmed)
	if ip == nil {
		return fmt.Errorf("invalid gateway_ip %q: must be an IP address", trimmed)
	}
	*gatewayIP = ip.String()
	return nil
}

// validateNetworkCIDR checks that cidr parses and names a range: a /32 or
// /128 is a single host, not a network.
func validateNetworkCIDR(cidr string) error {
	if err := nmapexec.RejectZoneID(cidr); err != nil {
		return err
	}
	_, ipNet, err := net.ParseCIDR(cidr)
	if err != nil {
		return fmt.Errorf("invalid cidr %q: %w", cidr, err)
	}
	if ones, bits := ipNet.Mask.Size(); ones == bits {
		return fmt.Errorf("cidr %q is a single host, not a network: use a broader prefix", cidr)
	}
	return nil
}

func (h *NetworkHandler) validateRenameNetworkRequest(req *RenameNetworkRequest) error {
	if strings.TrimSpace(req.NewName) == "" {
		return fmt.Errorf("new_name is required")
	}
	if utf8.RuneCountInString(req.NewName) > maxNetworkNameLen {
		return fmt.Errorf("new_name too long (max 100 characters)")
	}
	return nil
}

func (h *NetworkHandler) validateCreateExclusionRequest(req *CreateExclusionRequest) error {
	if req.ExcludedCIDR == "" {
		return fmt.Errorf("excluded_cidr is required")
	}
	ip, ipNet, err := net.ParseCIDR(req.ExcludedCIDR)
	if err != nil {
		return fmt.Errorf("invalid excluded_cidr %q: %w", req.ExcludedCIDR, err)
	}
	// Unlike a network's cidr, an exclusion with host bits is ambiguous:
	// 10.0.0.5/24 may mean the host or its whole /24. Rather than guess (and
	// maybe exclude 254 hosts), ask for the intended form.
	if !ip.Equal(ipNet.IP) {
		return fmt.Errorf("excluded_cidr %q has host bits set: use %q for the range or %q for the host",
			req.ExcludedCIDR, ipNet.String(), hostCIDR(ip))
	}
	// Store the parsed form: an IPv4-mapped range (::ffff:10.0.0.0/120) is
	// written as IPv4 (10.0.0.0/24), so it matches IPv4 hosts.
	req.ExcludedCIDR = ipNet.String()
	return nil
}

// exclusionWithinNetwork returns an error unless the range excludedCIDR, as
// validateCreateExclusionRequest normalized it, lies inside network's CIDR.
// A network's exclusion only ever applies to addresses in that network, so a
// range outside it would be stored but never take effect.
func exclusionWithinNetwork(excludedCIDR string, network *db.Network) error {
	_, excluded, err := net.ParseCIDR(excludedCIDR)
	if err != nil {
		return fmt.Errorf("invalid excluded_cidr %q: %w", excludedCIDR, err)
	}
	// Re-parse the network's range so both sides use the same IP form: a
	// 4-byte IPv4 address with a 32-bit mask.
	_, networkNet, err := net.ParseCIDR(network.CIDR.String())
	if err != nil {
		return fmt.Errorf("network %q has an invalid cidr: %w", network.Name, err)
	}
	excludedOnes, excludedBits := excluded.Mask.Size()
	networkOnes, networkBits := networkNet.Mask.Size()
	if excludedBits != networkBits || excludedOnes < networkOnes || !networkNet.Contains(excluded.IP) {
		return fmt.Errorf("excluded_cidr %s is not inside network %q (%s); use a global exclusion for other ranges",
			excluded, network.Name, networkNet)
	}
	return nil
}

// exclusionsWithinNetwork returns an error naming every exclusion that would
// lie outside network's new CIDR. Such an exclusion would stay stored but no
// longer take effect, so a CIDR change that strands one is refused.
func exclusionsWithinNetwork(exclusions []*db.NetworkExclusion, network *db.Network) error {
	outside := make([]string, 0)
	for _, ex := range exclusions {
		if exclusionWithinNetwork(ex.ExcludedCIDR, network) != nil {
			outside = append(outside, ex.ExcludedCIDR)
		}
	}
	if len(outside) == 0 {
		return nil
	}
	return fmt.Errorf("cidr %s does not contain the network's exclusions %s; delete them first",
		network.CIDR.String(), strings.Join(outside, ", "))
}

// hostCIDR returns ip as a single-host range: /32 for IPv4 (including an
// IPv4-mapped address), /128 for IPv6.
func hostCIDR(ip net.IP) string {
	if v4 := ip.To4(); v4 != nil {
		return v4.String() + "/32"
	}
	return ip.String() + "/128"
}

// canonicalCIDR returns cidr written as its network address (10.0.1.7/24 →
// 10.0.1.0/24). The cidr column rejects host bits, and a network's prefix
// says which range is meant, so the handlers store the network address.
// cidr must already have passed net.ParseCIDR.
func canonicalCIDR(cidr string) string {
	if _, ipNet, err := net.ParseCIDR(cidr); err == nil {
		return ipNet.String()
	}
	return cidr
}

// ---------------------------------------------------------------------------
// API Handlers
// ---------------------------------------------------------------------------

// ListNetworks handles GET /api/v1/networks.
//
//	@Summary	List networks
//	@Description	Get paginated list of networks with optional filtering
//	@Tags	Networks
//	@Produce	json
//	@Param	page query int false "Page number" default(1)
//	@Param	page_size query int false "Items per page" default(50) maximum(100)
//	@Param	show_inactive query boolean false "Include inactive networks"
//	@Param	name query string false "Filter by network name"
//	@Param	sort_by query string false "Sort column: name, cidr or host_count" default(name)
//	@Param	sort_order query string false "Sort direction" Enums(asc,desc) default(asc)
//	@Success	200 {object} PaginatedResponse{data=[]db.Network}
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/networks [get]
//	@ID	listNetworks
func (h *NetworkHandler) ListNetworks(w http.ResponseWriter, r *http.Request) {
	requestID := getRequestIDFromContext(r.Context())
	h.logger.Info("Listing networks", "request_id", requestID)

	params, err := getPaginationParams(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	showInactive, nameFilter := h.parseNetworkFilters(r)

	sortBy, sortOrder, err := parseNetworkSort(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	networks, err := h.service.ListNetworks(r.Context(), db.NetworkFilters{SortBy: sortBy, SortOrder: sortOrder})
	if err != nil {
		handleDatabaseError(w, r, err, "list", "networks", h.logger)
		return
	}

	filteredNetworks := h.applyNetworkFilters(networks, showInactive, nameFilter)

	totalItems := int64(len(filteredNetworks))
	startIdx := params.Offset
	endIdx := startIdx + params.PageSize

	if startIdx >= len(filteredNetworks) {
		filteredNetworks = []*db.Network{}
	} else {
		if endIdx > len(filteredNetworks) {
			endIdx = len(filteredNetworks)
		}
		filteredNetworks = filteredNetworks[startIdx:endIdx]
	}

	writePaginatedResponse(w, r, filteredNetworks, params, totalItems)
	recordCRUDMetric(h.metrics, "networks_listed", map[string]string{responseKeyStatus: statusSuccess})
}

// CreateNetwork handles POST /api/v1/networks.
//
//	@Summary	Create network
//	@Description	Create a new network for scanning and discovery
//	@Tags	Networks
//	@Accept	json
//	@Produce	json
//	@Param	network body CreateNetworkRequest true "Network configuration"
//	@Success	201 {object} db.Network
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	409 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/networks [post]
//	@ID	createNetwork
func (h *NetworkHandler) CreateNetwork(w http.ResponseWriter, r *http.Request) {
	requestID := getRequestIDFromContext(r.Context())
	h.logger.Info("Creating network", "request_id", requestID)

	var req CreateNetworkRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid request body: %w", err))
		return
	}

	if err := h.validateCreateNetworkRequest(&req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	req.CIDR = canonicalCIDR(req.CIDR)

	isActive, scanEnabled := h.setNetworkDefaults(&req)

	description := ""
	if req.Description != nil {
		description = *req.Description
	}

	gatewayIP := ""
	if req.GatewayIP != nil {
		gatewayIP = *req.GatewayIP
	}

	network, err := h.service.CreateNetwork(
		r.Context(), req.Name, req.CIDR, description, req.DiscoveryMethod, isActive, scanEnabled, gatewayIP,
	)
	if err != nil {
		if errors.IsConflict(err) && !stderrors.Is(err, db.ErrNetworkHostCountBusy) {
			writeError(w, r, http.StatusConflict,
				fmt.Errorf("a network with that name or CIDR already exists"))
			return
		}
		handleDatabaseError(w, r, err, "create", "network", h.logger)
		return
	}

	h.logger.Info("Network created successfully", "request_id", requestID, "network_id", network.ID)
	writeJSON(w, r, http.StatusCreated, network)
	recordCRUDMetric(h.metrics, "networks_created", nil)
}

// GetNetwork handles GET /api/v1/networks/{id}.
//
//	@Summary	Get network
//	@Description	Get network details by ID
//	@Tags	Networks
//	@Produce	json
//	@Param	networkId path string true "Network ID" format(uuid)
//	@Success	200 {object} db.Network
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/networks/{networkId} [get]
//	@ID	getNetwork
func (h *NetworkHandler) GetNetwork(w http.ResponseWriter, r *http.Request) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	networkWithExclusions, err := h.service.GetNetworkByID(r.Context(), id)
	if err != nil {
		handleDatabaseError(w, r, err, "get", "network", h.logger)
		return
	}

	writeJSON(w, r, http.StatusOK, h.convertNetworkWithExclusionsToNetwork(networkWithExclusions))
	recordCRUDMetric(h.metrics, "networks_retrieved", nil)
}

// UpdateNetwork handles PUT /api/v1/networks/{id}.
//
//	@Summary	Update network
//	@Description	Update network configuration. Returns 400 when a new cidr would leave any of the
//	@Description	network's exclusions outside it.
//	@Tags	Networks
//	@Accept	json
//	@Produce	json
//	@Param	networkId path string true "Network ID" format(uuid)
//	@Param	network body UpdateNetworkRequest true "Updated network configuration"
//	@Success	200 {object} db.Network
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	409 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/networks/{networkId} [put]
//	@ID	updateNetwork
func (h *NetworkHandler) UpdateNetwork(w http.ResponseWriter, r *http.Request) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	var req UpdateNetworkRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid request body: %w", err))
		return
	}

	if err := h.validateUpdateNetworkRequest(&req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	networkWithExclusions, err := h.service.GetNetworkByID(r.Context(), id)
	if err != nil {
		handleDatabaseError(w, r, err, "get", "network", h.logger)
		return
	}

	network := h.convertNetworkWithExclusionsToNetwork(networkWithExclusions)
	oldCIDR := network.CIDR.String()
	h.updateNetworkFields(network, &req)
	if network.CIDR.String() != oldCIDR {
		if err := exclusionsWithinNetwork(networkWithExclusions.Exclusions, network); err != nil {
			writeError(w, r, http.StatusBadRequest, err)
			return
		}
	}

	description := ""
	if network.Description != nil {
		description = *network.Description
	}

	updatedNetwork, err := h.service.UpdateNetwork(r.Context(), id, network.Name,
		network.CIDR.String(), description, network.DiscoveryMethod, network.IsActive, network.ScanEnabled,
		req.GatewayIP)
	if err != nil {
		handleDatabaseError(w, r, err, "update", "network", h.logger)
		return
	}

	writeJSON(w, r, http.StatusOK, updatedNetwork)
	recordCRUDMetric(h.metrics, "networks_updated", nil)
}

// DeleteNetwork handles DELETE /api/v1/networks/{id}.
//
//	@Summary	Delete network
//	@Description	Delete a network and its exclusions, cancel pending scans, and disable its schedules.
//	@Description	Scan history is preserved.
//	@Tags	Networks
//	@Param	networkId path string true "Network ID" format(uuid)
//	@Success	204 "Successfully deleted"
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/networks/{networkId} [delete]
//	@ID	deleteNetwork
func (h *NetworkHandler) DeleteNetwork(w http.ResponseWriter, r *http.Request) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	if err := h.service.DeleteNetwork(r.Context(), id); err != nil {
		handleDatabaseError(w, r, err, "delete", "network", h.logger)
		return
	}

	w.WriteHeader(http.StatusNoContent)
	recordCRUDMetric(h.metrics, "networks_deleted", map[string]string{responseKeyStatus: statusSuccess})
}

// EnableNetwork handles POST /api/v1/networks/{id}/enable.
//
//	@Summary	Enable network
//	@Description	Enable a network for scanning and discovery
//	@Tags	Networks
//	@Produce	json
//	@Param	networkId path string true "Network ID" format(uuid)
//	@Success	200 {object} db.Network
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/networks/{networkId}/enable [post]
//	@ID	enableNetwork
func (h *NetworkHandler) EnableNetwork(w http.ResponseWriter, r *http.Request) {
	h.updateNetworkStatus(w, r, true, true, "enable")
}

// DisableNetwork handles POST /api/v1/networks/{id}/disable.
//
//	@Summary	Disable network
//	@Description	Disable a network from scanning and discovery
//	@Tags	Networks
//	@Produce	json
//	@Param	networkId path string true "Network ID" format(uuid)
//	@Success	200 {object} db.Network
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/networks/{networkId}/disable [post]
//	@ID	disableNetwork
func (h *NetworkHandler) DisableNetwork(w http.ResponseWriter, r *http.Request) {
	h.updateNetworkStatus(w, r, false, false, "disable")
}

// RenameNetwork handles PUT /api/v1/networks/{id}/rename.
//
//	@Summary	Rename network
//	@Description	Rename an existing network
//	@Tags	Networks
//	@Accept	json
//	@Produce	json
//	@Param	networkId path string true "Network ID" format(uuid)
//	@Param	rename body RenameNetworkRequest true "New network name"
//	@Success	200 {object} db.Network
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	409 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/networks/{networkId}/rename [put]
//	@ID	renameNetwork
func (h *NetworkHandler) RenameNetwork(w http.ResponseWriter, r *http.Request) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	var req RenameNetworkRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid request body: %w", err))
		return
	}

	if err := h.validateRenameNetworkRequest(&req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	networkWithExclusions, err := h.service.GetNetworkByID(r.Context(), id)
	if err != nil {
		handleDatabaseError(w, r, err, "get", "network", h.logger)
		return
	}

	network := h.convertNetworkWithExclusionsToNetwork(networkWithExclusions)
	description := ""
	if network.Description != nil {
		description = *network.Description
	}

	updatedNetwork, err := h.service.UpdateNetwork(r.Context(), id, req.NewName,
		network.CIDR.String(), description, network.DiscoveryMethod, network.IsActive, network.ScanEnabled, nil)
	if err != nil {
		if strings.Contains(err.Error(), "already exists") {
			writeError(w, r, http.StatusConflict, fmt.Errorf("network name %q already exists", req.NewName))
			return
		}
		handleDatabaseError(w, r, err, "rename", "network", h.logger)
		return
	}

	writeJSON(w, r, http.StatusOK, updatedNetwork)
	recordCRUDMetric(h.metrics, "networks_renamed", nil)
}

// GetNetworkStats handles GET /api/v1/networks/stats.
//
//	@Summary	Get network statistics
//	@Description	Returns aggregate statistics about networks, hosts, and exclusions
//	@Tags	Networks
//	@Produce	json
//	@Success	200 {object} services.NetworkStatsSummary
//	@Failure	401 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/networks/stats [get]
//	@ID	getNetworkStats
func (h *NetworkHandler) GetNetworkStats(w http.ResponseWriter, r *http.Request) {
	requestID := getRequestIDFromContext(r.Context())
	h.logger.Info("Getting network statistics", "request_id", requestID)

	stats, err := h.service.GetNetworkStats(r.Context())
	if err != nil {
		handleDatabaseError(w, r, err, "get", "network stats", h.logger)
		return
	}

	writeJSON(w, r, http.StatusOK, stats)
	recordCRUDMetric(h.metrics, "network_stats_retrieved", nil)
}

// updateNetworkStatus is a helper for enabling/disabling a network.
func (h *NetworkHandler) updateNetworkStatus(
	w http.ResponseWriter, r *http.Request, isActive, scanEnabled bool, action string,
) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	networkWithExclusions, err := h.service.GetNetworkByID(r.Context(), id)
	if err != nil {
		handleDatabaseError(w, r, err, action, "network", h.logger)
		return
	}

	network := h.convertNetworkWithExclusionsToNetwork(networkWithExclusions)
	h.updateNetworkStatusFields(network, isActive, scanEnabled)

	description := ""
	if network.Description != nil {
		description = *network.Description
	}

	updatedNetwork, err := h.service.UpdateNetwork(r.Context(), id, network.Name,
		network.CIDR.String(), description, network.DiscoveryMethod, network.IsActive, network.ScanEnabled, nil)
	if err != nil {
		handleDatabaseError(w, r, err, action, "network", h.logger)
		return
	}

	writeJSON(w, r, http.StatusOK, updatedNetwork)
	recordCRUDMetric(h.metrics, "networks_"+action+"d", nil)
}

// ListNetworkExclusions handles GET /api/v1/networks/{id}/exclusions.
//
//	@Summary	List network exclusions
//	@Description	Get exclusion rules for a specific network
//	@Tags	Networks
//	@Produce	json
//	@Param	networkId path string true "Network ID" format(uuid)
//	@Success	200 {array} db.NetworkExclusion
//	@Failure	400 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/networks/{networkId}/exclusions [get]
//	@ID	listNetworkExclusions
func (h *NetworkHandler) ListNetworkExclusions(w http.ResponseWriter, r *http.Request) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	exclusions, err := h.service.GetNetworkExclusions(r.Context(), id)
	if err != nil {
		handleDatabaseError(w, r, err, "list exclusions for", "network", h.logger)
		return
	}

	if exclusions == nil {
		exclusions = make([]*db.NetworkExclusion, 0)
	}
	writeJSON(w, r, http.StatusOK, exclusions)
	recordCRUDMetric(h.metrics, "network_exclusions_listed", nil)
}

// CreateNetworkExclusion handles POST /api/v1/networks/{id}/exclusions.
//
//	@Summary	Create network exclusion
//	@Description	Add an exclusion rule to a specific network. The excluded range must lie inside the
//	@Description	network's CIDR; use a global exclusion for any other range.
//	@Tags	Networks
//	@Accept	json
//	@Produce	json
//	@Param	networkId path string true "Network ID" format(uuid)
//	@Param	exclusion body CreateExclusionRequest true "Exclusion configuration"
//	@Success	201 {object} db.NetworkExclusion
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	409 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/networks/{networkId}/exclusions [post]
//	@ID	createNetworkExclusion
func (h *NetworkHandler) CreateNetworkExclusion(w http.ResponseWriter, r *http.Request) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	var req CreateExclusionRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid request body: %w", err))
		return
	}

	if err := h.validateCreateExclusionRequest(&req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	nwe, err := h.service.GetNetworkByID(r.Context(), id)
	if err != nil {
		handleDatabaseError(w, r, err, "get", "network", h.logger)
		return
	}
	if err := exclusionWithinNetwork(req.ExcludedCIDR, nwe.Network); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	reason := h.parseReasonFromRequest(&req)
	exclusion, err := h.service.AddExclusion(r.Context(), &id, req.ExcludedCIDR, reason)
	if err != nil {
		handleDatabaseError(w, r, err, "create", "network exclusion", h.logger)
		return
	}

	writeJSON(w, r, http.StatusCreated, exclusion)
	recordCRUDMetric(h.metrics, "network_exclusions_created", nil)
}

// ListGlobalExclusions handles GET /api/v1/exclusions.
//
//	@Summary	List global exclusions
//	@Description	Get all global exclusion rules not tied to a specific network
//	@Tags	Exclusions
//	@Produce	json
//	@Success	200 {array} db.NetworkExclusion
//	@Failure	401 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/exclusions [get]
//	@ID	listGlobalExclusions
func (h *NetworkHandler) ListGlobalExclusions(w http.ResponseWriter, r *http.Request) {
	exclusions, err := h.service.GetGlobalExclusions(r.Context())
	if err != nil {
		handleDatabaseError(w, r, err, "list", "global exclusions", h.logger)
		return
	}

	if exclusions == nil {
		exclusions = make([]*db.NetworkExclusion, 0)
	}
	writeJSON(w, r, http.StatusOK, exclusions)
	recordCRUDMetric(h.metrics, "global_exclusions_listed", nil)
}

// CreateGlobalExclusion handles POST /api/v1/exclusions.
//
//	@Summary	Create global exclusion
//	@Description	Create a global exclusion rule that applies to all networks
//	@Tags	Exclusions
//	@Accept	json
//	@Produce	json
//	@Param	exclusion body CreateExclusionRequest true "Exclusion configuration"
//	@Success	201 {object} db.NetworkExclusion
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	409 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/exclusions [post]
//	@ID	createGlobalExclusion
func (h *NetworkHandler) CreateGlobalExclusion(w http.ResponseWriter, r *http.Request) {
	var req CreateExclusionRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid request body: %w", err))
		return
	}

	if err := h.validateCreateExclusionRequest(&req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	reason := h.parseReasonFromRequest(&req)
	exclusion, err := h.service.AddExclusion(r.Context(), nil, req.ExcludedCIDR, reason)
	if err != nil {
		handleDatabaseError(w, r, err, "create", "global exclusion", h.logger)
		return
	}

	writeJSON(w, r, http.StatusCreated, exclusion)
	recordCRUDMetric(h.metrics, "global_exclusions_created", nil)
}

// StartNetworkDiscovery handles POST /api/v1/networks/{id}/discover.
// It creates a discovery job from the network's own CIDR and discovery_method,
// immediately starts it, and returns the running job.
//
//	@Summary	Start a discovery run for a network
//	@Description	Creates a discovery job linked to the network, immediately transitions it to running, and
//	@Description	returns the job. If a discovery engine is configured the actual nmap scan executes
//	@Description	asynchronously. A network larger than IPv4 /16 or IPv6 /112 returns 400, and a network that
//	@Description	already has a running discovery job with 409.
//	@Tags	Networks
//	@Produce	json
//	@Param	networkId path string true "Network ID" format(uuid)
//	@Success	202 {object} DiscoveryResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	409 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Failure	503 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/networks/{networkId}/discover [post]
//	@ID	startNetworkDiscovery
func (h *NetworkHandler) StartNetworkDiscovery(w http.ResponseWriter, r *http.Request) {
	requestID := getRequestIDFromContext(r.Context())

	if h.discoveryStore == nil {
		writeError(w, r, http.StatusServiceUnavailable,
			fmt.Errorf("discovery is not configured on this server"))
		return
	}

	networkID, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	// Look up the registered network to get its CIDR and preferred method.
	nwe, err := h.service.GetNetworkByID(r.Context(), networkID)
	if err != nil {
		handleDatabaseError(w, r, err, "get", "network", h.logger)
		return
	}
	job, status, err := h.launchDiscovery(r.Context(), nwe.Network, false)
	if err != nil {
		if status == http.StatusInternalServerError {
			handleInternalError(w, r, h.logger, err, "failed to start discovery job", "network_id", networkID)
		} else {
			writeError(w, r, status, err)
		}
		return
	}
	h.logger.Info("Network discovery started", "request_id", requestID, "network_id", networkID,
		"job_id", job.ID, "cidr", job.Network.String(), "method", job.Method)
	writeJSON(w, r, http.StatusAccepted, discoveryJobToResponse(job))
	if h.metrics != nil {
		h.metrics.Counter("api_network_discovery_started_total", nil)
	}
}

// DiscoverForRefresh waits for queue capacity and for this discovery's
// completion. Canceling the wait leaves an accepted job with its worker.
func (h *NetworkHandler) DiscoverForRefresh(ctx context.Context, network *db.Network) error {
	if h.engine == nil || h.scanQueue == nil {
		return fmt.Errorf("discovery is unavailable")
	}
	job, _, err := h.launchDiscovery(ctx, network, true)
	if err != nil {
		return err
	}
	if job.Status != db.DiscoveryJobStatusCompleted {
		return fmt.Errorf("discovery ended with status %s", job.Status)
	}
	return nil
}

func (h *NetworkHandler) launchDiscovery(
	ctx context.Context, network *db.Network, wait bool,
) (*db.DiscoveryJob, int, error) {
	if status, err := checkNetworkDiscoverable(network); err != nil {
		return nil, status, err
	}
	cidr := network.CIDR.String()
	method := network.DiscoveryMethod
	if method == "" {
		method = db.DiscoveryMethodTCP
	}
	job, err := h.discoveryStore.CreateDiscoveryJob(ctx, db.CreateDiscoveryJobInput{
		Networks: []string{cidr}, Method: method, NetworkID: &network.ID,
	})
	if err != nil {
		return nil, http.StatusInternalServerError, fmt.Errorf("create discovery job: %w", err)
	}
	if status, err := h.startNetworkDiscoveryJob(ctx, job.ID, network); err != nil {
		if wait && status == http.StatusConflict {
			return nil, status, db.ErrDiscoveryAlreadyRunning
		}
		return nil, status, err
	}
	if h.engine != nil {
		run, done := h.runs.Register(job.ID)
		djob := &discoveryJob{id: job.ID.String(), jobID: job.ID, network: cidr, method: method,
			engine: h.engine, database: h.discoveryStore, logger: h.logger, cancelCtx: run, cleanup: done}
		if err := h.submitDiscoveryJob(ctx, djob, wait); err != nil {
			done()
			return nil, http.StatusServiceUnavailable, err
		}
		if wait {
			select {
			case <-ctx.Done():
				return nil, 0, ctx.Err()
			case <-run.Done():
			}
		}
	} else {
		h.logger.Warn("No discovery engine configured — job marked running but no scan will execute", "job_id", job.ID)
	}
	updated, err := h.discoveryStore.GetDiscoveryJob(ctx, job.ID)
	if err != nil {
		return nil, http.StatusInternalServerError, fmt.Errorf("retrieve started discovery job: %w", err)
	}
	return updated, 0, nil
}

// startNetworkDiscoveryJob moves the job just created for network to running.
// When the network already has a running discovery job it deletes the new
// job, which never ran, and returns 409: the database refuses the second
// running job atomically, so concurrent requests cannot both start one.
func (h *NetworkHandler) startNetworkDiscoveryJob(
	ctx context.Context, jobID uuid.UUID, network *db.Network,
) (int, error) {
	err := h.discoveryStore.StartDiscoveryJob(ctx, jobID)
	if err == nil {
		return 0, nil
	}
	requestID := getRequestIDFromContext(ctx)
	if !stderrors.Is(err, db.ErrDiscoveryAlreadyRunning) {
		return http.StatusInternalServerError, fmt.Errorf("failed to start discovery job: %w", err)
	}
	if delErr := h.discoveryStore.DeleteDiscoveryJob(context.WithoutCancel(ctx), jobID); delErr != nil {
		h.logger.Warn("Failed to delete a discovery job refused because one is already running",
			"request_id", requestID, "job_id", jobID, "error", delErr)
	}
	return http.StatusConflict,
		fmt.Errorf("network %q already has a discovery job running; wait for it to finish or stop it", network.Name)
}

// checkNetworkDiscoverable returns the HTTP status and error to answer with
// when discovery cannot start on network, or nil.
func checkNetworkDiscoverable(network *db.Network) (int, error) {
	// is_active is the network's "enabled for discovery" switch.
	if !network.IsActive {
		return http.StatusConflict,
			fmt.Errorf("network %q has discovery disabled; enable it before starting discovery", network.Name)
	}
	// Refuse a network the engine would reject, before a job is created:
	// otherwise the client is told discovery started and the job fails a
	// moment later.
	if err := discovery.ValidateNetworkMethod(network.CIDR.IPNet, network.DiscoveryMethod); err != nil {
		return http.StatusBadRequest, fmt.Errorf("cannot discover network %q: %w", network.Name, err)
	}
	return 0, nil
}

// submitDiscoveryJob routes djob to the scan queue if one is configured, or
// falls back to a bare goroutine. On queue-submission failure it reverts the
// DB row and returns an error; the caller writes the HTTP response.
func (h *NetworkHandler) submitDiscoveryJob(ctx context.Context, djob *discoveryJob, wait bool) error {
	if h.scanQueue == nil {
		go func() {
			err := djob.Execute(context.Background())
			if err != nil && !stderrors.Is(err, scanning.ErrScanStopped) {
				h.logger.Error("Network discovery goroutine failed", "job_id", djob.jobID, "error", err)
			}
		}()
		return nil
	}
	var err error
	if wait {
		err = h.scanQueue.SubmitWait(ctx, djob)
	} else {
		err = h.scanQueue.Submit(djob)
	}
	if err != nil {
		const cleanupTimeout = 5 * time.Second
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
		defer cancel()
		_ = h.discoveryStore.StopDiscoveryJob(cleanup, djob.jobID, errDiscoveryQueueUnavailable)
		return fmt.Errorf("job queue unavailable, please try again later")
	}
	return nil
}

// discoveryJobToResponse converts a db.DiscoveryJob to a DiscoveryResponse.
// This is a package-level helper shared between DiscoveryHandler and NetworkHandler.
func discoveryJobToResponse(job *db.DiscoveryJob) DiscoveryResponse {
	resp := DiscoveryResponse{
		ID:         job.ID,
		Networks:   []string{job.Network.String()},
		NetworkID:  job.NetworkID,
		Method:     job.Method,
		Enabled:    job.Status != db.DiscoveryJobStatusFailed,
		Status:     job.Status,
		Stopped:    job.Stopped(),
		HostsFound: job.HostsDiscovered,
		CreatedAt:  job.CreatedAt,
		UpdatedAt:  job.CreatedAt,
		LastError:  stringValue(job.ErrorMessage),

		Unprivileged: job.Unprivileged,
		Remote:       job.Remote,
	}
	switch job.Status {
	case db.DiscoveryJobStatusCompleted:
		resp.Progress = 100.0
		if job.Remote {
			skipped := job.HostsResponsive - job.HostsDiscovered
			resp.HostsReported = &job.HostsResponsive
			resp.HostsSkipped = &skipped
		}
	case db.DiscoveryJobStatusRunning:
		resp.Progress = 5.0 // minimal progress indicator; real progress is in DiscoveryHandler
	}
	resp.StartedAt = job.StartedAt
	resp.CompletedAt = job.CompletedAt
	return resp
}

// ListNetworkDiscoveryJobs handles GET /api/v1/networks/{id}/discovery.
// Returns a paginated list of discovery jobs linked to the specified network,
// ordered most-recent first.
//
//	@Summary	List discovery jobs for a network
//	@Description	Returns paginated history of discovery runs linked to the network, ordered most-recent first.
//	@Tags	Networks
//	@Produce	json
//	@Param	networkId path string true "Network ID" format(uuid)
//	@Param	page query int false "Page number (default 1)"
//	@Param	page_size query int false "Page size (default 50, max 100)"
//	@Success	200 {object} PaginatedResponse{data=[]DiscoveryResponse}
//	@Failure	400 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Failure	503 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/networks/{networkId}/discovery [get]
//	@ID	listNetworkDiscoveryJobs
func (h *NetworkHandler) ListNetworkDiscoveryJobs(w http.ResponseWriter, r *http.Request) {
	requestID := getRequestIDFromContext(r.Context())

	if h.discoveryStore == nil {
		writeError(w, r, http.StatusServiceUnavailable,
			fmt.Errorf("discovery is not configured on this server"))
		return
	}

	networkID, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	params, err := getPaginationParams(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	jobs, total, err := h.discoveryStore.ListDiscoveryJobsByNetwork(
		r.Context(), networkID, params.Offset, params.PageSize)
	if err != nil {
		handleDatabaseError(w, r, err, "list discovery jobs for", "network", h.logger)
		return
	}

	items := make([]interface{}, len(jobs))
	for i, job := range jobs {
		resp := discoveryJobToResponse(job)
		items[i] = resp
	}

	h.logger.Info("Listed network discovery jobs",
		"request_id", requestID,
		"network_id", networkID,
		"count", len(jobs),
		"total", total)

	writePaginatedResponse(w, r, items, params, total)
}

// networkScanRequest is the optional JSON body accepted by StartNetworkScan.
//
// Without ProfileID the scan is a connect scan of ports 1-1024 unless
// ScanType or Ports say otherwise. With ProfileID, omitted fields take the
// profile's values, as for POST /scans.
type networkScanRequest struct {
	// ExcludeSlow leaves slow hosts out of this run's active host selection.
	ExcludeSlow bool `json:"exclude_slow,omitempty"`
	// OSDetection enables nmap OS fingerprinting (-O) on every target.
	// Requires the scanner to run with elevated privileges.
	OSDetection *bool `json:"os_detection,omitempty"`
	// ProfileID names a scan profile whose settings the scan uses.
	ProfileID *string `json:"profile_id,omitempty"`
	// ScanType overrides the profile's or the default scan type.
	ScanType string `json:"scan_type,omitempty" enums:"connect,syn,ack,udp,aggressive,comprehensive"`
	// Ports overrides the profile's or the default ports.
	Ports string `json:"ports,omitempty"`
}

// networkScanResponse is the pending scan that POST /networks/{id}/scan created.
type networkScanResponse struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Targets []string `json:"targets"`
	Status  string   `json:"status"`
}

// toCreateScanInput builds the scan input for a network scan of targets.
func (req *networkScanRequest) toCreateScanInput(
	name string, targets []string, networkID *uuid.UUID,
) db.CreateScanInput {
	// A network scan is started by a user through the API, like POST /scans.
	src := db.ScanSourceAPI
	input := db.CreateScanInput{
		Name:      name,
		Targets:   targets,
		ScanType:  req.ScanType,
		Ports:     req.Ports,
		ProfileID: req.ProfileID,
		NetworkID: networkID,
		Source:    &src,
	}
	if req.ProfileID == nil || *req.ProfileID == "" {
		input.ProfileID = nil
		if input.ScanType == "" {
			input.ScanType = defaultScanConnect
		}
		if input.Ports == "" {
			input.Ports = defaultPortRange
		}
	}
	if req.OSDetection != nil {
		input.OSDetection = *req.OSDetection
		input.OSDetectionSet = true
	}
	return input
}

// StartNetworkScan handles POST /api/v1/networks/{id}/scan.
// Lists all active (status=up) hosts in the network's CIDR, drops those an
// enabled exclusion covers, creates a pending scan job targeting the rest,
// and returns it ready to be started.
//
//	@Summary		Scan all active hosts in a network
//	@Description	Creates a pending scan targeting every active host discovered in the network's CIDR,
//	@Description	except hosts covered by an enabled global or network exclusion and hosts whose address
//	@Description	another host has taken over (400 if none remain).
//	@Description	With profile_id, scan_type, ports and os_detection are optional overrides of the profile.
//	@Description	Returns 409 unless the network is active and has scanning enabled.
//	@Tags			Networks
//	@Accept			json
//	@Produce		json
//	@Param			networkId	path		string				true	"Network ID"	format(uuid)
//	@Param			body		body		networkScanRequest	false	"Scan options"
//	@Success		201			{object}	networkScanResponse
//	@Failure		400			{object}	ErrorResponse
//	@Failure		401			{object}	ErrorResponse
//	@Failure		404			{object}	ErrorResponse
//	@Failure		409			{object}	ErrorResponse
//	@Failure		413			{object}	ErrorResponse
//	@Failure		500			{object}	ErrorResponse
//	@Failure		503			{object}	ErrorResponse
//	@Security		ApiKeyAuth
//	@Router			/networks/{networkId}/scan [post]
//	@ID				startNetworkScan
func (h *NetworkHandler) StartNetworkScan(w http.ResponseWriter, r *http.Request) {
	requestID := getRequestIDFromContext(r.Context())

	if h.hostService == nil || h.scanService == nil {
		writeError(w, r, http.StatusServiceUnavailable,
			fmt.Errorf("scan service is not configured on this server"))
		return
	}

	networkID, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	// Without a body, the scan uses the defaults.
	var req networkScanRequest
	if err := parseOptionalJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid request body: %w", err))
		return
	}

	nwe, err := h.service.GetNetworkByID(r.Context(), networkID)
	if err != nil {
		handleDatabaseError(w, r, err, "get", "network", h.logger)
		return
	}
	network := nwe.Network
	// POST /networks/{id}/disable clears both flags.
	if !network.IsActive || !network.ScanEnabled {
		writeError(w, r, http.StatusConflict,
			fmt.Errorf("network %q is disabled or has scanning disabled; enable it before scanning", network.Name))
		return
	}
	cidr := network.CIDR.String()

	targets, hostIDs, status, err := h.networkScanTargets(r.Context(), cidr, req.ExcludeSlow)
	if err != nil {
		if status == http.StatusInternalServerError {
			handleInternalError(w, r, h.logger, err, "failed to collect network scan targets", "network_id", networkID)
			return
		}
		writeError(w, r, status, err)
		return
	}

	scanName := networkScanName(network.Name, cidr, len(targets))
	input := req.toCreateScanInput(scanName, targets, &networkID)
	input.TargetHostIDs = hostIDs
	scan, err := h.scanService.CreateScan(r.Context(), input)
	if err != nil {
		if errors.IsCode(err, errors.CodeValidation) {
			writeError(w, r, http.StatusBadRequest, err)
			return
		}
		if errors.IsNotFound(err) {
			writeError(w, r, http.StatusNotFound, err)
			return
		}
		handleInternalError(w, r, h.logger, err, "failed to create scan", "network_id", networkID)
		return
	}

	h.logger.Info("Network scan created",
		"request_id", requestID,
		"network_id", networkID,
		"scan_id", scan.ID,
		"target_count", len(targets),
		"profile_id", req.ProfileID)

	writeJSON(w, r, http.StatusCreated, networkScanResponse{
		ID:      scan.ID.String(),
		Name:    scan.Name,
		Targets: scan.Targets,
		Status:  scan.Status,
	})

	recordCRUDMetric(h.metrics, "api_network_scan_created_total", nil)
}

// networkScanName names a network scan after the network and its CIDR, so
// the scan reads as a scan of the network although its targets are the
// network's active hosts, e.g. "Network scan: Lab (10.0.0.0/23, 12 active hosts)".
// A network name too long for the scan name limit is cut short with "...".
func networkScanName(network, cidr string, hosts int) string {
	noun := "hosts"
	if hosts == 1 {
		noun = "host"
	}
	const format = "Network scan: %s (%s, %d active %s)"
	budget := services.MaxScanNameLength - utf8.RuneCountInString(fmt.Sprintf(format, "", cidr, hosts, noun))
	return fmt.Sprintf(format, truncateRunes(network, budget), cidr, hosts, noun)
}

// truncateRunes shortens s to at most limit characters, ending in "..." when
// it cuts.
func truncateRunes(s string, limit int) string {
	const ellipsis = "..."
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	if limit < len(ellipsis) {
		return ""
	}
	return string([]rune(s)[:limit-len(ellipsis)]) + ellipsis
}

// maxNetworkScanTargets caps how many active hosts a network scan lists.
const maxNetworkScanTargets = 500

// networkScanTargets returns the addresses of the active hosts in cidr that
// still hold their address and that no exclusion covers. On failure it also returns the HTTP status to answer.
func (h *NetworkHandler) networkScanTargets(
	ctx context.Context, cidr string, excludeSlow bool,
) (targets []string, hostIDs map[string]uuid.UUID, status int, err error) {
	if err := db.StartInventory(ctx); err != nil {
		return nil, nil, http.StatusInternalServerError, err
	}
	defer db.EndInventory(ctx)
	hosts, _, err := h.hostService.ListHosts(ctx, &db.HostFilters{
		AddressesOnly: true, Status: "up",
		Network:        cidr,
		ExcludeSlow:    excludeSlow,
		ExcludeVacated: true,
	}, 0, maxNetworkScanTargets)
	if err != nil {
		return nil, nil, http.StatusInternalServerError, fmt.Errorf("failed to list hosts: %w", err)
	}
	if len(hosts) == 0 {
		status, err = h.noTargetsReason(ctx, cidr, excludeSlow)
		return nil, nil, status, err
	}
	targets, hostIDs, err = h.unexcludedTargets(ctx, hosts)
	if err != nil {
		return nil, nil, http.StatusInternalServerError, fmt.Errorf("failed to load exclusions: %w", err)
	}
	if len(targets) == 0 {
		return nil, nil, http.StatusBadRequest,
			fmt.Errorf("every active host in network %s is excluded from scanning", cidr)
	}
	return targets, hostIDs, http.StatusOK, nil
}

// noTargetsReason returns the HTTP status and error for a network scan that
// found no host to scan in cidr, naming what left none.
func (h *NetworkHandler) noTargetsReason(ctx context.Context, cidr string, excludeSlow bool) (int, error) {
	up := db.HostFilters{AddressesOnly: true, Status: db.HostStatusUp, Network: cidr}
	holding := up
	holding.ExcludeVacated = true
	if excludeSlow {
		_, held, err := h.hostService.ListHosts(ctx, &holding, 0, 1)
		if err != nil {
			return http.StatusInternalServerError, fmt.Errorf("failed to list hosts: %w", err)
		}
		if held > 0 {
			return http.StatusBadRequest,
				fmt.Errorf("no active hosts remain after excluding slow targets in %s", cidr)
		}
	}
	_, active, err := h.hostService.ListHosts(ctx, &up, 0, 1)
	if err != nil {
		return http.StatusInternalServerError, fmt.Errorf("failed to list hosts: %w", err)
	}
	if active > 0 {
		return http.StatusBadRequest,
			fmt.Errorf("every active host in network %s has lost its address to another host", cidr)
	}
	return http.StatusBadRequest, fmt.Errorf("no active hosts found in network %s", cidr)
}

// unexcludedTargets returns the addresses of hosts that no enabled global
// or network exclusion covers.
func (h *NetworkHandler) unexcludedTargets(
	ctx context.Context, hosts []*db.Host,
) (targets []string, hostIDs map[string]uuid.UUID, err error) {
	addresses := make([]string, len(hosts))
	for i, host := range hosts {
		addresses[i] = host.IPAddress.String()
	}
	excluded, err := h.service.ApplicableExclusions(ctx, addresses)
	if err != nil {
		return nil, nil, err
	}
	hostIDs = make(map[string]uuid.UUID)
	targets = make([]string, 0, len(addresses))
	for i, address := range addresses {
		if !excluded.CoversTarget(address) {
			targets = append(targets, address)
			hostIDs[address] = hosts[i].ID
		}
	}
	return targets, hostIDs, nil
}

// DeleteExclusion serves DELETE /exclusions/{exclusionId}.
//
//	@Summary	Delete exclusion
//	@Description	Delete an exclusion rule by ID
//	@Tags	Exclusions
//	@Param	exclusionId path string true "Exclusion ID" format(uuid)
//	@Success	204 "Successfully deleted"
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/exclusions/{exclusionId} [delete]
//	@ID	deleteExclusion
func (h *NetworkHandler) DeleteExclusion(w http.ResponseWriter, r *http.Request) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	if err := h.service.RemoveExclusion(r.Context(), id); err != nil {
		handleDatabaseError(w, r, err, "delete", "exclusion", h.logger)
		return
	}

	w.WriteHeader(http.StatusNoContent)
	recordCRUDMetric(h.metrics, "exclusions_deleted", nil)
}
