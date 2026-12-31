// Package handlers provides HTTP request handlers for the Scanorama API.
// This file implements host management endpoints including CRUD operations
// and host-related scan retrieval.
package handlers

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/metrics"
	"github.com/anstrom/scanorama/internal/osfamily"
	"github.com/anstrom/scanorama/internal/services"
)

const (
	slowScanParam       = "slow_scan_id"
	slowTargetsParam    = "slow_targets"
	pendingMACParam     = "pending_mac"
	ignoreScanningParam = "ignore_scanning"
	// excludeVacatedParam leaves out hosts whose address another host holds.
	excludeVacatedParam = "exclude_vacated"
	entityTypeHost      = "host"
	entityTypeHosts     = "hosts"
)

// Validation constants for host fields.
const (
	maxHostnameLength  = 255
	maxHostNotesLength = db.MaxHostNotesLength
	maxOSInfoLength    = 100
	maxOSNameLength    = 120 // the label limit for OS decisions
	maxOSVersionLength = 100
	maxServicesLength  = 100
	maxHostTagLength   = db.MaxHostTagLength
)

// HostHandler handles host-related API endpoints.
type HostHandler struct {
	devices    deviceEditor
	service    HostServicer
	logger     *slog.Logger
	metrics    *metrics.Registry
	dnsRepo    *db.DNSRepository    // optional; nil = DNS records not included in responses
	bannerRepo *db.BannerRepository // optional; nil = banners/certs not included in responses
	snmpRepo   *db.SNMPRepository   // optional; nil = SNMP data not included in responses
	// dnsZoneRepo lists the DNS zone records matched to a host; optional,
	// nil = zone records not included in GET /hosts/{id}.
	dnsZoneRepo HostDNSZoneRecordLister
	// ranking gives the saved order of name sources; nil = the default order.
	ranking *services.IdentityRanking
	// names resolves the display names of possible duplicates.
	names *services.HostNamer
	// reclassifier runs POST /hosts/device-type/reclassify; optional.
	reclassifier DeviceTypeReclassifyStarter
	// smartScan runs POST /smart-scan/trigger-filtered; optional.
	smartScan  SmartScanBatchQueuer
	platform   hostPlatformReader
	identities HostIdentityServicer
}

// WithBannerRepository sets an optional banner/certificate repository for
// enriched host detail responses. Safe to call with nil.
func (h *HostHandler) WithBannerRepository(repo *db.BannerRepository) *HostHandler {
	h.bannerRepo = repo
	return h
}

// NewHostHandler creates a new host handler.
func NewHostHandler(service HostServicer, logger *slog.Logger, metricsManager *metrics.Registry) *HostHandler {
	return &HostHandler{
		service: service,
		logger:  logger.With("handler", "host"),
		metrics: metricsManager,
	}
}

// WithDNSRepository attaches a DNS repository so that GetHost includes the
// host's DNS records in its response. Returns the handler for chaining.
func (h *HostHandler) WithDNSRepository(repo *db.DNSRepository) *HostHandler {
	h.dnsRepo = repo
	return h
}

// WithSNMPRepository attaches a SNMPRepository for enriching host detail responses.
func (h *HostHandler) WithSNMPRepository(repo *db.SNMPRepository) *HostHandler {
	h.snmpRepo = repo
	return h
}

// WithDNSZoneRepository attaches the DNS zone records lister so GetHost
// includes the host's zone records and resolves its display name from them.
func (h *HostHandler) WithDNSZoneRepository(repo HostDNSZoneRecordLister) *HostHandler {
	h.dnsZoneRepo = repo
	return h
}

// WithIdentityRanking attaches the saved order of name sources that display
// names are resolved with. Without it, the default order applies.
func (h *HostHandler) WithIdentityRanking(ranking *services.IdentityRanking) *HostHandler {
	h.ranking = ranking
	return h
}

// WithHostNames resolves the display names of linked hosts and possible duplicates.
func (h *HostHandler) WithHostNames(names *services.HostNamer) *HostHandler {
	h.names = names
	return h
}

// HostRequest represents a host creation/update request.
type HostRequest struct {
	IP string `json:"ip_address" validate:"required,ip"`
	// Hostname sets the hostname, with surrounding whitespace removed; a string
	// without a visible character is ignored, as an empty one is.
	Hostname string `json:"hostname,omitempty"`
	// OS is the OS family. Known names are normalized as scan results are
	// ("FreeBSD" → "BSD", "Mac OS X" → "macOS"); others are refused.
	// An OS given here is a manual override, which scans keep.
	// Surrounding whitespace is removed from os and os_version, and an empty
	// string is ignored.
	OS        string `json:"os,omitempty"`
	OSVersion string `json:"os_version,omitempty"`
	// Tags are case-insensitive: they are stored in lowercase, each one once.
	// At most 100 different tags of at most 50 characters.
	Tags []string `json:"tags,omitempty"`
	// Active controls scanning (ignore_scanning = !active). Omitted or null
	// means active: a created host is scanned unless the client opts out.
	Active *bool `json:"active,omitempty"`
}

// HostUpdateRequest is the body of PUT /hosts/{id}. Every field is optional:
// an omitted or null field leaves the stored value unchanged, so clients can
// send partial updates such as {"hostname": "web-01"}.
type HostUpdateRequest struct {
	// Hardware sets a manual classification. Use automatic to resume inference.
	Hardware *string `json:"hardware,omitempty" enums:"automatic,physical,virtual,unknown"`
	// Hostname sets the hostname, with surrounding whitespace removed; a string
	// without a visible character clears it, as an empty one does.
	Hostname *string `json:"hostname,omitempty"`
	// OS is the OS family, normalized like HostRequest.OS; empty leaves it
	// unchanged. Setting os or os_version makes the OS a manual override,
	// which scans keep, as PUT /hosts/{id}/os does: the family must be a
	// known one, os_version sets the OS name, and a name not sent is
	// cleared. PUT /hosts/{id}/os also sets the version and can switch back
	// to automatic. Surrounding whitespace is removed from both, and one that
	// is then empty counts as not sent.
	OS        *string `json:"os,omitempty"`
	OSVersion *string `json:"os_version,omitempty"`
	// Tags replaces the tag list; an empty list clears it. Tags are
	// case-insensitive: they are stored in lowercase, each one once. A host can
	// have at most 100 tags of at most 50 characters; a list that breaks a limit
	// is refused unless it adds no tag the host does not have.
	Tags *[]string `json:"tags,omitempty"`
	// Active toggles scanning (ignore_scanning = !active).
	Active *bool `json:"active,omitempty"`
	// ExcludeScheduledScans skips scheduled scans and scheduled Smart scans only.
	ExcludeScheduledScans *bool `json:"exclude_scheduled_scans,omitempty"`
	// IsVIP marks a floating address whose backing MAC may change during failover.
	IsVIP *bool `json:"is_vip,omitempty"`
	// VIPReason records why the address floats. An empty string clears it.
	VIPReason *string `json:"vip_reason,omitempty" maxLength:"10000"`
	// Notes sets the free-form host notes; an empty string clears them.
	Notes *string `json:"notes,omitempty" maxLength:"10000"`
	// ExpectedNotes is the notes the client started from, exactly as read, or
	// an empty string for a host without notes. When the stored notes differ,
	// the request fails with 409 and changes nothing. Only with notes; when
	// omitted or null, the notes are replaced whatever they are.
	ExpectedNotes *string `json:"expected_notes,omitempty"`

	// Accepted for compatibility with clients sending HostRequest. The IP is immutable.
	IP string `json:"ip_address,omitempty"`
}

// HostResponse represents a host response.
type HostResponse struct {
	// OSApplicability is absent for a shared Kubernetes address.
	OSApplicability string `json:"os_applicability,omitempty" enums:"general,embedded,undetermined"`
	// AddressIdentity is the selected address's own answer for edits and history.
	AddressIdentity *identity.HostIdentity `json:"address_identity,omitempty"`
	Addresses       []DeviceAddress        `json:"addresses,omitempty"`
	// LinkedHosts lists other confirmed interface addresses on the detail view only.
	LinkedHosts *[]HostLink `json:"linked_hosts,omitempty"`
	// Identity is what the host is: its hardware, OS and software. Every response has it.
	Identity      identity.HostIdentity     `json:"identity"`
	PlatformHints []devicetype.PlatformHint `json:"platform_hints,omitempty"`
	ID            string                    `json:"id"`
	IPAddress     string                    `json:"ip_address"`
	Hostname      string                    `json:"hostname,omitempty"`
	// IssuerOrganization and RelatedBrands describe a portfolio, not a confirmed manufacturer.
	IssuerOrganization string   `json:"issuer_organization,omitempty"`
	RelatedBrands      []string `json:"related_brands,omitempty"`

	// OSSource is "manual" when a user set the OS and "confirmed" when a
	// user confirmed the detected one; scans keep both. Omitted for a
	// detected OS.
	OSSource string `json:"os_source,omitempty" enums:"manual,confirmed"`
	// OSDetected is nmap's guess. It is evidence even when no OS is accepted.
	OSDetected *DetectedOSResponse `json:"os_detected,omitempty"`
	// OSReason is the reason given with a manual OS; omitted for a detected
	// OS and a manual OS set without one.
	OSReason string `json:"os_reason,omitempty"`
	// Tags are the user-defined tags, in lowercase.
	Tags       []string              `json:"tags,omitempty"`
	Groups     []db.HostGroupSummary `json:"groups,omitempty"`
	Status     string                `json:"status" enums:"up,down,unknown,gone"`
	MACAddress string                `json:"mac_address,omitempty"`
	// MACSource describes where the MAC was read: the scanner's own network
	// interface, its local segment via ARP or ND, or a gateway's ARP table.
	MACSource string        `json:"mac_source,omitempty" enums:"arp,arp_router,interface"`
	Ports     []db.PortInfo `json:"ports,omitempty"`
	FirstSeen time.Time     `json:"first_seen"`
	LastSeen  *time.Time    `json:"last_seen,omitempty"`
	ScanCount int           `json:"scan_count"`
	// OpenPorts counts the ports whose latest state is open.
	OpenPorts int `json:"open_ports"`
	// ObservedPorts counts every port ever observed, whatever its latest state.
	ObservedPorts     int        `json:"observed_ports"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
	StatusChangedAt   *time.Time `json:"status_changed_at,omitempty"`
	PreviousStatus    string     `json:"previous_status,omitempty"`
	Vendor            string     `json:"vendor,omitempty"`
	ResponseTimeMS    *int       `json:"response_time_ms,omitempty"`
	ResponseTimeMinMS *int       `json:"response_time_min_ms,omitempty"`
	ResponseTimeMaxMS *int       `json:"response_time_max_ms,omitempty"`
	// Latest measured duration for this host in a completed scan without service or OS detection.
	ScanDurationMs    *int           `json:"scan_duration_ms,omitempty"`
	ScanPortCount     *int           `json:"scan_port_count,omitempty"`
	AutomaticTags     []string       `json:"automatic_tags,omitempty"`
	ResponseTimeAvgMS *int           `json:"response_time_avg_ms,omitempty"`
	TimeoutCount      int            `json:"timeout_count"`
	DNSRecords        []db.DNSRecord `json:"dns_records,omitempty"`
	// DNSZoneRecords are the records synced DNS zones hold for this host: A/AAAA
	// records with its address and CNAME aliases whose chain ends at it, with
	// the zone each came from. Only on GET /hosts/{id}; omitted when none.
	DNSZoneRecords []*db.HostDNSRecord `json:"dns_zone_records,omitempty"`
	// IgnoreScanning is true when the host is excluded from automatic scans.
	IgnoreScanning bool `json:"ignore_scanning"`
	// ExcludeScheduledScans applies only when the scheduler selects targets.
	ExcludeScheduledScans bool `json:"exclude_scheduled_scans"`
	// IsVIP disables MAC conflict alerts and MAC-based host matching.
	IsVIP     bool    `json:"is_vip"`
	VIPReason *string `json:"vip_reason,omitempty"`
	// VIPHint is advisory evidence on host detail. It never sets IsVIP.
	VIPHint   string `json:"vip_hint,omitempty"`
	VIPOrigin string `json:"vip_origin,omitempty" enums:"user,detected"`

	KubernetesRole string `json:"kubernetes_role,omitempty" enums:"control_plane,worker,cluster_address,service_address"` //nolint:lll // swagger enum list

	Kubernetes *KubernetesCluster `json:"kubernetes,omitempty"`
	// PendingMACConflicts is present on list rows with unresolved MAC reports.
	PendingMACConflicts int `json:"pending_mac_conflicts,omitempty"`
	// IPVacated is true when another host took over this host's last known IP.
	IPVacated bool `json:"ip_vacated"`
	// DiscoveryMethod is how the host was first found.
	DiscoveryMethod string            `json:"discovery_method,omitempty"`
	MDNSServices    []HostMDNSService `json:"mdns_services,omitempty"`
	MDNSModel       *string           `json:"mdns_model,omitempty"`
	MDNSOSXVersion  *string           `json:"mdns_osxvers,omitempty"`
	Banners         []*db.PortBanner  `json:"banners"`
	Certificates    []*db.Certificate `json:"certificates"`
	SNMPData        *db.HostSNMPData  `json:"snmp_data"`
	KnowledgeScore  int               `json:"knowledge_score"`
	// UnrecognizedMDNSTypes were listed by this responder without verified endpoints.
	UnrecognizedMDNSTypes []string `json:"unrecognized_mdns_types,omitempty"`
	// LastPortScanAt is when the host was last port-scanned, absent if never.
	LastPortScanAt *time.Time `json:"last_port_scan_at,omitempty"`
	// LastPortScanPorts is how many ports that scan probed, absent when unknown.
	LastPortScanPorts *int `json:"last_port_scan_ports,omitempty"`
	// DisplayName is the winning name chosen by the identity resolver.
	// Always set — falls back to IPAddress when no source produced a usable name.
	DisplayName string `json:"display_name"`
	// DisplayNameSource tags where DisplayName came from:
	// custom|manual|mdns|snmp|dns_zone|ptr|cert|hostname|ip. manual is a
	// hostname a user typed; hostname is one whose source is not recorded.
	DisplayNameSource string `json:"display_name_source" enums:"custom,manual,mdns,snmp,dns_zone,ptr,cert,hostname,ip"` //nolint:lll // swagger enum list
	// CustomName is the user-defined override (nil when unset).
	CustomName *string `json:"custom_name,omitempty"`
	// HostnameSource is the provenance tag for Hostname: manual|ptr|mdns|snmp|cert.
	HostnameSource *string `json:"hostname_source,omitempty" enums:"manual,ptr,mdns,snmp,cert"`
	// Notes is the free-form user notes for the host; omitted when unset.
	Notes string `json:"notes,omitempty"`
	// Hardware is independent of the functional device type.
	Hardware           string                       `json:"hardware" enums:"physical,virtual,unknown"`
	HardwareSource     string                       `json:"hardware_source" enums:"inferred,manual"`
	HardwareConfidence *int                         `json:"hardware_confidence,omitempty"`
	HardwareEvidence   []DeviceTypeEvidenceResponse `json:"hardware_evidence,omitempty"`
	// DeviceType is the kind of device. Always set; "unknown" when the host
	// has not been classified or no type scored high enough.
	DeviceType string `json:"device_type" enums:"router,switch,access_point,firewall,server,workstation,laptop,hypervisor,virtual_machine,nas,printer,camera,phone,tablet,wearable,tv_media,appliance,climate,energy,iot,smart_home,game_console,voip,cluster_address,service_address,unknown"` //nolint:lll // swagger enum list
	// DeviceTypeSource is "inferred" (classifier), "confirmed" (inferred, and
	// a user agreed) or "manual" (user override); omitted for hosts that have
	// not been classified yet.
	DeviceTypeSource string `json:"device_type_source,omitempty" enums:"inferred,confirmed,manual"`
	// DeviceTypeConfidence is the classifier's 0-100 score for inferred types;
	// omitted for manual and confirmed types.
	DeviceTypeConfidence *int `json:"device_type_confidence,omitempty"`
	// DeviceTypeEvidence lists the signals behind an inferred or confirmed type, most
	// points first. Only on GET /hosts/{id}; omitted for manual, unknown and
	// not yet classified hosts.
	DeviceTypeEvidence []DeviceTypeEvidenceResponse `json:"device_type_evidence,omitempty"`
	// DeviceTypeReason is the reason given with a manual device type;
	// omitted for inferred types and manual types set without one.
	DeviceTypeReason string `json:"device_type_reason,omitempty"`
	// NameCandidates is every automatic name candidate (usable or not) observed
	// for this host. Always present — make([]..., 0) rather than nil so it
	// serializes as [] not null. Empty on list responses (computed only on
	// GET /hosts/{id} where the related tables are joined).
	NameCandidates []NameCandidateResponse `json:"name_candidates"`
	// OtherNames lists usable alternatives to display_name in rank order on GET /hosts.
	OtherNames []services.OtherName `json:"other_names,omitempty"`
}

// DetectedOSResponse is the OS nmap matched last, as recorded in os_details.
type DetectedOSResponse struct {
	Family     string `json:"family,omitempty"`
	Name       string `json:"name,omitempty"`
	Generation string `json:"generation,omitempty"`
	// OpenAndClosedTCP reports whether nmap had both ports. Older scans may omit it.
	OpenAndClosedTCP *bool `json:"open_and_closed_tcp,omitempty"`
	// Confidence is nmap's accuracy for the match (0-100).
	Confidence *int `json:"confidence,omitempty"`
}

// DeviceTypeEvidenceResponse describes a device type or hardware signal.
type DeviceTypeEvidenceResponse struct {
	// Source is the kind of signal.
	Source string `json:"source" enums:"os_guess,os_report,os_manual,hardware_manual,vendor,mac_prefix,hostname,name_port,port,port_category,closed_port,mdns,mdns_model,banner,snmp_sysdescr,snmp_sysobjectid,http_title,cert_issuer,openwrt,structured"` //nolint:lll // swagger enum list
	// Detail is the matched value: an OS family, a hostname,
	// a port ("8291/tcp"), a vendor or a keyword found in a banner.
	Detail string `json:"detail"`
	// Points is the adjusted device type contribution or the hardware signal weight before conflict checks.
	Points int `json:"points"`
}

// NameCandidateResponse is one entry in HostResponse.NameCandidates — a
// single name value from an auto-discovery source, tagged with whether it
// was deemed usable and why not (when applicable).
type NameCandidateResponse struct {
	Name            string     `json:"name"`
	Source          string     `json:"source" enums:"custom,manual,mdns,snmp,dns_zone,ptr,cert,hostname"`
	Usable          bool       `json:"usable"`
	NotUsableReason string     `json:"not_usable_reason,omitempty"`
	ObservedAt      *time.Time `json:"observed_at,omitempty"`
}

// ListHosts handles GET /api/v1/hosts - list all hosts with pagination.
//
//	@Summary	List hosts
//	@Description	Get paginated list of discovered hosts with optional filtering
//	@Tags	Hosts
//	@Produce	json
//	@Param	page query int false "Page number" default(1)
//	@Param	page_size query int false "Items per page" default(50) maximum(100)
//	@Param	status query string false "Filter by status" Enums(up,down,unknown,gone)
//	@Param	device_type query string false "Filter by device type; unknown includes unclassified hosts" Enums(router,switch,access_point,firewall,server,workstation,laptop,hypervisor,virtual_machine,nas,printer,camera,phone,tablet,wearable,tv_media,appliance,climate,energy,iot,smart_home,game_console,voip,cluster_address,service_address,unknown)
//	@Param	pending_mac query bool false "Select hosts with (true) or without (false) pending MAC conflicts"
//	@Param	ignore_scanning query bool false "Select paused (true) or active (false) hosts"
//	@Param	device_type_source query string false "Filter by where the device type came from; unclassified selects hosts never classified" Enums(inferred,confirmed,manual,unclassified)
//	@Param	max_confidence query int false "Only inferred hosts whose device type confidence is at most this value" minimum(0) maximum(100)
//	@Param	os query string false "Filter by OS family or platform. Unknown selects general hosts missing an OS"
//	@Param	product query string false "Filter by shown catalog product ID"
//	@Param	network query string false "Filter by IP address or CIDR range"
//	@Param	exclude_vacated query bool false "Leave out hosts whose last known address another host holds" default(false)
//	@Param	slow_scan_id query string false "Show slow hosts among the targets of a stored scan" format(uuid)
//	@Param	slow_targets query string false "Show slow hosts among these comma-separated IPs, CIDRs or inventory names"
//	@Param	vendor query string false "Filter by vendor, case-insensitive substring"
//	@Param	search query string false "Search IP address and every name a host can be shown under: custom name, stored hostname, mDNS, SNMP and PTR names, DNS zone names (records and CNAME aliases) and certificate names that DNS resolves to the host"
//	@Param	sort_by query string false "Sort column; display_name sorts by the name shown, hosts without one last; hostname by the stored hostname; an unknown column returns 400; last_port_scan counts a host never scanned as the oldest" Enums(id,ip_address,display_name,hostname,os_family,status,last_seen,first_seen,vendor,device_type,device_type_confidence,open_ports,scan_count,response_time_ms,response_time_avg_ms,scan_duration_ms,scan_ms_per_port,knowledge_score,last_port_scan) default(last_seen)
//	@Param	sort_order query string false "Sort direction" Enums(asc,desc) default(desc)
//	@Param	filter query string false "Structured filter expression, JSON-encoded"
//	@Success	200 {object} PaginatedResponse{data=[]HostResponse}
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Failure	503 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/hosts [get]
//	@Param selection query bool false "Return up to 500 matching devices for a bulk selection"
//	@ID	listHosts
func (h *HostHandler) ListHosts(w http.ResponseWriter, r *http.Request) {
	if err := validateHostFilterParams(r); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	params, err := getPaginationParams(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	ctx := r.Context()
	filters := h.getHostFilters(r)
	filters.NameRankOrder = h.ranking.Order(ctx)
	if r.URL.Query().Get("selection") == "true" {
		params = PaginationParams{Page: 1, PageSize: maxBulkHostIDs}
	}
	hosts, total, err := h.service.ListHosts(ctx, filters, params.Offset, params.PageSize)
	if err != nil {
		handleDatabaseError(w, r, err, "list", entityTypeHosts, h.logger)
		return
	}
	if err := db.InventoryFrom(ctx).AddressServices(ctx, hosts, false); err != nil {
		h.identityError(w, r, err)
		return
	}
	identities, err := h.resolveHosts(ctx, hosts)
	if err != nil {
		h.identityError(w, r, err)
		return
	}
	summaries := h.loadHostPlatform(ctx, hosts)
	rows := make([]HostResponse, 0, len(hosts))
	for _, host := range hosts {
		view, ok := identities[host.ID]
		if !ok {
			continue // deleted since the page was read
		}
		host = summaries.currentHost(host)
		resp := h.identifiedHost(host, view)
		resp.OSDetected = nil
		summaries.apply(&resp, host)
		setDisplayName(&resp, services.HostIdentityInputs(host), filters.NameRankOrder)
		resp.device(host, filters.NameRankOrder)
		resp.OtherNames = services.OtherHostNames(host, resp.DisplayName, filters.NameRankOrder)
		resp.memberDetails(db.InventoryFrom(ctx), host)
		rows = append(rows, resp)
	}
	pagination := newPaginationInfo(params, total)
	pagination.TotalAddresses = new(db.InventoryFrom(ctx).ListAddressCount(total))
	writeJSON(w, r, http.StatusOK, PaginatedResponse{Data: rows, Pagination: pagination})
	recordCRUDMetric(h.metrics, "api_hosts_listed_total", map[string]string{responseKeyStatus: statusSuccess})
}

// CreateHost handles POST /api/v1/hosts - create a new host.
//
//	@Summary	Create host
//	@Description	Manually add a host to the inventory
//	@Tags	Hosts
//	@Accept	json
//	@Produce	json
//	@Param	host body HostRequest true "Host information"
//	@Success	201 {object} HostResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	409 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Failure	503 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/hosts [post]
//	@ID	createHost
func (h *HostHandler) CreateHost(w http.ResponseWriter, r *http.Request) {
	requestID := getRequestIDFromContext(r.Context())
	h.logger.Info("Creating host", "request_id", requestID)

	// Parse request body
	var req HostRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	// Validate request
	if err := h.validateHostRequest(&req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	// Create host in database
	host, err := h.service.CreateHost(r.Context(), h.requestToCreateHost(&req))
	if err != nil {
		if errors.IsConflict(err) {
			writeError(w, r, http.StatusConflict,
				fmt.Errorf("host with IP %s already exists", req.IP))
			return
		}
		handleDatabaseError(w, r, err, "create", "host", h.logger)
		return
	}

	// The host is stored, also if its response fails.
	h.logger.Info("Host created successfully",
		"request_id", requestID,
		"host_id", host.ID,
		"host_ip", host.IPAddress)

	// Record metrics
	if h.metrics != nil {
		h.metrics.Counter("api_hosts_created_total", nil)
	}
	h.writeHost(w, r, http.StatusCreated, host, false)
}

// GetHost handles GET /api/v1/hosts/{id} - get a specific host.
//
//	@Summary	Get host
//	@Description	Get host details by ID
//	@Tags	Hosts
//	@Produce	json
//	@Param	hostId path string true "Host ID" format(uuid)
//	@Success	200 {object} HostResponse{snmp_data=db.HostSNMPData{interfaces=[]db.SNMPInterface}}
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Failure	503 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/hosts/{hostId} [get]
//	@ID	getHost
func (h *HostHandler) GetHost(w http.ResponseWriter, r *http.Request) {
	hostID, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	h.writeHostDetail(w, r, hostID)
}

// writeHostDetail answers with all that is known about one host.
func (h *HostHandler) writeHostDetail(w http.ResponseWriter, r *http.Request, id uuid.UUID) {
	v := db.InventoryFrom(r.Context())
	if v != nil {
		if err := v.PrepareDevice(r.Context()); err != nil {
			h.identityError(w, r, err)
			return
		}
	}
	host, err := h.service.GetHost(r.Context(), id)
	if err != nil {
		handleDatabaseError(w, r, err, "get", entityTypeHost, h.logger)
		return
	}
	if v != nil {
		if err := v.DeviceDetail(r.Context(), host); err != nil {
			h.identityError(w, r, err)
			return
		}
	}
	if h.writeHost(w, r, http.StatusOK, host, true) {
		recordCRUDMetric(h.metrics, "api_hosts_retrieved_total", nil)
	}
}

// UpdateHost handles PUT /api/v1/hosts/{id} - update a host.
//
//	@Summary	Update host
//	@Description	Partially update a host. Only fields present in the body are changed; send an empty hostname or
//	@Description	notes to clear it. Scans and DNS enrichment keep a hostname set here until it is cleared.
//	@Description	Send expected_notes with notes to get a 409, and no change, when the notes changed since they
//	@Description	were read.
//	@Tags	Hosts
//	@Accept	json
//	@Produce	json
//	@Param	hostId path string true "Host ID" format(uuid)
//	@Param	host body HostUpdateRequest true "Fields to change; omitted fields are left unchanged"
//	@Success	200 {object} HostResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	409 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Failure	503 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/hosts/{hostId} [put]
//	@ID	updateHost
func (h *HostHandler) UpdateHost(w http.ResponseWriter, r *http.Request) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	var req HostUpdateRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if err := validateHostUpdateRequest(&req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	input := h.requestToUpdateHost(&req)
	// Reject bodies that would change nothing, e.g. {} or only the
	// compatibility fields, instead of failing in the DB layer.
	if hostUpdateIsEmpty(&input) {
		writeError(w, r, http.StatusBadRequest,
			errors.NewScanError(errors.CodeValidation, "no updatable fields in request"))
		return
	}
	host, err := h.service.UpdateHost(r.Context(), id, input)
	if err != nil {
		handleDatabaseError(w, r, err, "update", entityTypeHost, h.logger)
		return
	}
	h.logger.Info("Host updated successfully", "request_id", getRequestIDFromContext(r.Context()), "host_id", id)
	recordCRUDMetric(h.metrics, "api_hosts_updated_total", nil)
	h.writeHost(w, r, http.StatusOK, host, false)
}

// AppendNotesRequest is the body of POST /hosts/{id}/notes.
type AppendNotesRequest struct {
	// Append is added on a new line after the current notes, as given.
	Append string `json:"append" validate:"required" minLength:"1" maxLength:"10000"`
}

// AppendHostNotes handles POST /api/v1/hosts/{id}/notes.
//
//	@Summary	Append to a host's notes
//	@Description	Add text on a new line after the host's notes. Appends made at the same time are all kept.
//	@Description	Fails with 400, adding nothing, when the notes would be longer than 10,000 characters.
//	@Tags	Hosts
//	@Accept	json
//	@Produce	json
//	@Param	hostId path string true "Host ID" format(uuid)
//	@Param	body body AppendNotesRequest true "Text to add"
//	@Success	200 {object} HostResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Failure	503 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/hosts/{hostId}/notes [post]
//	@ID	appendHostNotes
func (h *HostHandler) AppendHostNotes(w http.ResponseWriter, r *http.Request) {
	hostID, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	var req AppendNotesRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(req.Append) == "" {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("append is required"))
		return
	}
	if utf8.RuneCountInString(req.Append) > maxHostNotesLength {
		writeError(w, r, http.StatusBadRequest,
			fmt.Errorf("append too long (max %d characters)", maxHostNotesLength))
		return
	}
	host, err := h.service.AppendNotes(r.Context(), hostID, req.Append)
	if err != nil {
		handleDatabaseError(w, r, err, "append to the notes of", entityTypeHost, h.logger.With("host_id", hostID))
		return
	}
	h.writeHost(w, r, http.StatusOK, host, false)
}

// CustomNameRequest is the body of PATCH /hosts/{id}/custom-name.
// Nil CustomName clears the override; non-nil (after trim) sets it.
type CustomNameRequest struct {
	CustomName *string `json:"custom_name" extensions:"x-nullable"`
}

const maxCustomNameLength = 255

// UpdateCustomName handles PATCH /api/v1/hosts/{id}/custom-name.
// Sets or clears the user-defined display-name override for a host.
// Pass null or a string without a visible character to clear.
//
//	@Summary	Set or clear a host's custom display name
//	@Description	PATCH the user-defined display-name override. Pass {"custom_name": null}, an empty string
//	@Description	or one without a visible character to clear.
//	@Tags	Hosts
//	@Accept	json
//	@Produce	json
//	@Param	id path string true "Host UUID" format(uuid)
//	@Param	body body CustomNameRequest true "Custom name payload"
//	@Success	200 {object} HostResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Failure	503 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/hosts/{id}/custom-name [patch]
//	@ID	updateHostCustomName
func (h *HostHandler) UpdateCustomName(w http.ResponseWriter, r *http.Request) {
	hostID, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	var req CustomNameRequest
	if parseErr := parseJSON(r, &req); parseErr != nil {
		writeError(w, r, http.StatusBadRequest, parseErr)
		return
	}

	// Normalize: no visible character = clear. Over-length = 400.
	var name *string
	if req.CustomName != nil {
		trimmed := db.NormalizeHostName(*req.CustomName)
		switch {
		case trimmed == "":
			name = nil
		case utf8.RuneCountInString(trimmed) > maxCustomNameLength:
			writeError(w, r, http.StatusBadRequest,
				fmt.Errorf("custom_name too long (max %d characters)", maxCustomNameLength))
			return
		default:
			name = &trimmed
		}
	}

	host, err := h.service.UpdateCustomName(r.Context(), hostID, name)
	if err != nil {
		if errors.IsNotFound(err) {
			writeError(w, r, http.StatusNotFound, err)
			return
		}
		handleDatabaseError(w, r, err, "update the custom name of", "host", h.logger.With("host_id", hostID))
		return
	}

	h.writeHost(w, r, http.StatusOK, host, false)
}

// DeviceTypeRequest is the body of PUT /hosts/{id}/device-type.
// A device type sets a manual override; null or "automatic" clears it, handing the host
// back to the classifier.
type DeviceTypeRequest struct {
	DeviceType *string `json:"device_type" binding:"required" extensions:"x-nullable" enums:"automatic,router,switch,access_point,firewall,server,workstation,laptop,hypervisor,virtual_machine,nas,printer,camera,phone,tablet,wearable,tv_media,appliance,climate,energy,iot,smart_home,game_console,voip,cluster_address,service_address,unknown"` //nolint:lll // swagger enum list
	// Reason says why the type was chosen; it is kept with the manual type
	// and returned as device_type_reason. Only with a device type.
	Reason string `json:"reason,omitempty" maxLength:"500"`
	// Confirm marks the inferred type as confirmed by the user, instead of
	// setting one. Send it with the device_type the user saw; a 409 means
	// the classifier has changed it since. Not with a reason.
	Confirm bool `json:"confirm,omitempty"`
	// present records whether the body had a device_type key at all, so an
	// empty body is rejected rather than read as "clear the override".
	present bool
}

// UnmarshalJSON requires the device_type key, a string or null.
// It also rejects unknown keys, matching parseJSON's strict decoding.
func (d *DeviceTypeRequest) UnmarshalJSON(b []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return fmt.Errorf("request body must be a JSON object")
	}
	for k := range raw {
		if k != deviceTypeKey && k != reasonKey && k != confirmKey {
			return fmt.Errorf("unknown field %q", k)
		}
	}
	if c, ok := raw[confirmKey]; ok {
		if err := json.Unmarshal(c, &d.Confirm); err != nil {
			return fmt.Errorf("confirm must be true or false")
		}
	}
	if r, ok := raw[reasonKey]; ok {
		if err := json.Unmarshal(r, &d.Reason); err != nil {
			return fmt.Errorf("reason must be a string")
		}
	}
	v, ok := raw[deviceTypeKey]
	if !ok {
		return fmt.Errorf("device_type is required (use null to clear the override)")
	}
	d.present = true
	if string(v) == "null" {
		d.DeviceType = nil
		return nil
	}
	var t string
	if err := json.Unmarshal(v, &t); err != nil {
		return fmt.Errorf("device_type must be a string or null")
	}
	if t == deviceTypeAutomatic {
		d.DeviceType = nil
	} else {
		d.DeviceType = &t
	}
	return nil
}

// deviceTypeKey is the JSON key and query parameter for a host's device type.
const deviceTypeKey = "device_type"

// confirmKey is the JSON key that confirms an inferred device type.
const confirmKey = "confirm"

// reasonKey is the JSON key for the reason a manual override was set with.
const reasonKey = "reason"

// maxOverrideReasonLength caps the reason stored with a manual device type
// or OS.
const maxOverrideReasonLength = 500

// validateOverrideReason trims a manual override's reason and checks that it
// can be stored: within the length limit and without NUL characters, which
// PostgreSQL text cannot hold.
func validateOverrideReason(reason string) (string, error) {
	reason = strings.TrimSpace(reason)
	if strings.ContainsRune(reason, 0) {
		return "", fmt.Errorf("reason must not contain NUL characters")
	}
	if utf8.RuneCountInString(reason) > maxOverrideReasonLength {
		return "", fmt.Errorf("reason too long (max %d characters)", maxOverrideReasonLength)
	}
	return reason, nil
}

// Query parameters that filter hosts by where their device type came from
// and by the classifier's confidence.
const (
	deviceTypeSourceKey = "device_type_source"
	maxConfidenceKey    = "max_confidence"
	maxConfidenceValue  = 100
)

// validDeviceTypeSources are the values ?device_type_source= accepts.
var validDeviceTypeSources = map[string]bool{
	db.DeviceTypeSourceInferred:     true,
	db.DeviceTypeSourceConfirmed:    true,
	db.DeviceTypeSourceManual:       true,
	db.DeviceTypeSourceUnclassified: true,
}

// validateDeviceTypeSourceParams rejects an unknown ?device_type_source= and
// a ?max_confidence= that is not a whole number from 0 to 100.
func validateDeviceTypeSourceParams(r *http.Request) error {
	if src := r.URL.Query().Get(deviceTypeSourceKey); src != "" && !validDeviceTypeSources[src] {
		return fmt.Errorf("unknown device_type_source %q: must be inferred, confirmed, manual or unclassified", src)
	}
	if v := r.URL.Query().Get(maxConfidenceKey); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > maxConfidenceValue {
			return fmt.Errorf("max_confidence %q must be a whole number from 0 to 100", v)
		}
	}
	return nil
}

func validateSlowTargets(r *http.Request) error {
	if value := r.URL.Query().Get(slowScanParam); value != "" {
		if _, err := uuid.Parse(value); err != nil || r.URL.Query().Get(slowTargetsParam) != "" {
			return fmt.Errorf("provide one valid slow_scan_id or slow_targets")
		}
	}
	if value := r.URL.Query().Get(slowTargetsParam); value != "" {
		targets := strings.Split(value, ",")
		if len(targets) > services.MaxTargetCount {
			return fmt.Errorf("too many targets")
		}
		if err := validateRequestTargets(targets); err != nil {
			return err
		}
	}
	return nil
}

// hostBoolFilter distinguishes an omitted filter from an explicit false.
func hostBoolFilter(r *http.Request, key string) (*bool, error) {
	values, ok := r.URL.Query()[key]
	if !ok {
		return nil, nil
	}
	if len(values) != 1 {
		return nil, fmt.Errorf("provide only one %s value", key)
	}
	value, err := strconv.ParseBool(values[0])
	if err != nil {
		return nil, fmt.Errorf("%s %q must be true or false", key, values[0])
	}
	return &value, nil
}

// validateHostFilterParams checks the filters shared by the list, counts,
// export and bulk actions before getHostFilters reads them.
func validateHostFilterParams(r *http.Request) error {
	if column := r.URL.Query().Get("sort_by"); !db.ValidHostSortColumn(column) {
		return fmt.Errorf("unknown sort_by %q", column)
	}
	if err := validateSlowTargets(r); err != nil {
		return err
	}
	if status := r.URL.Query().Get(responseKeyStatus); status != "" && !slices.Contains(db.HostStatuses, status) {
		return fmt.Errorf("unknown status %q: must be one of %s", status, strings.Join(db.HostStatuses, ", "))
	}
	if dt := r.URL.Query().Get(deviceTypeKey); dt != "" && !devicetype.Valid(dt) {
		return fmt.Errorf("unknown device_type %q", dt)
	}
	if err := validateDeviceTypeSourceParams(r); err != nil {
		return err
	}
	if v := r.URL.Query().Get(excludeVacatedParam); v != "" {
		if _, err := strconv.ParseBool(v); err != nil {
			return fmt.Errorf("exclude_vacated %q must be true or false", v)
		}
	}
	if network := strings.TrimSpace(r.URL.Query().Get("network")); network != "" && !isIPOrCIDR(network) {
		return fmt.Errorf("network %q is not an IP address or CIDR range", network)
	}
	if filterJSON := r.URL.Query().Get("filter"); filterJSON != "" {
		expr, err := db.ParseFilterExpr([]byte(filterJSON))
		if err != nil {
			return fmt.Errorf("invalid filter: %w", err)
		}
		// Values such as a port or a timestamp are checked only when the
		// expression is translated to SQL, and the repository drops that error.
		if _, _, err := db.TranslateFilterExpr(expr, 1); err != nil {
			return fmt.Errorf("invalid filter: %w", err)
		}
	}
	return validateHostSelection(r)
}

var localFilter = regexp.MustCompile(`^~[0-9a-f]{64}$`)

func validateHostSelection(r *http.Request) error {
	if values, ok := r.URL.Query()["product"]; ok && (len(values) != 1 ||
		!catalogID.MatchString(values[0]) && !localFilter.MatchString(values[0])) {
		return fmt.Errorf("provide one valid product ID")
	}
	if _, err := hostBoolFilter(r, pendingMACParam); err != nil {
		return err
	}
	_, err := hostBoolFilter(r, ignoreScanningParam)
	return err
}

// confirmDeviceType is SetDeviceType with "confirm": true; seen is the type the
// user looked at.
func (h *HostHandler) confirmDeviceType(
	w http.ResponseWriter, r *http.Request, hostID uuid.UUID, seen *devicetype.Type, reason string,
) {
	if seen == nil || reason != "" {
		writeError(w, r, http.StatusBadRequest,
			fmt.Errorf("confirm needs the inferred device_type and takes no reason"))
		return
	}
	host, err := h.service.ConfirmDeviceType(r.Context(), hostID, *seen)
	if err != nil {
		handleDatabaseError(w, r, err, "confirm device type of", entityTypeHost, h.logger)
		return
	}
	h.writeHost(w, r, http.StatusOK, host, false)
}

// SetDeviceType handles PUT /api/v1/hosts/{id}/device-type.
//
//	@Summary	Set, confirm or clear a host's device type
//	@Description	Set a manual device type, which automatic classification never overwrites.
//	@Description	Pass "confirm": true with the inferred type to confirm it instead: classification then
//	@Description	keeps it too, and device_type_source is "confirmed".
//	@Description	Set device_type to null or "automatic" to clear the override and re-run classification.
//	@Tags	Hosts
//	@Accept	json
//	@Produce	json
//	@Param	id path string true "Host UUID" format(uuid)
//	@Param	body body DeviceTypeRequest true "Device type payload"
//	@Success	200 {object} HostResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	409 {object} ErrorResponse "Confirm: the host has no inferred type, or another one than sent"
//	@Failure	500 {object} ErrorResponse
//	@Failure	503 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/hosts/{id}/device-type [put]
//	@ID	setHostDeviceType
func (h *HostHandler) SetDeviceType(w http.ResponseWriter, r *http.Request) {
	hostID, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	var req DeviceTypeRequest
	if parseErr := parseJSON(r, &req); parseErr != nil {
		writeError(w, r, http.StatusBadRequest, parseErr)
		return
	}

	var typ *devicetype.Type
	if req.DeviceType != nil {
		if !devicetype.Valid(*req.DeviceType) {
			writeError(w, r, http.StatusBadRequest, fmt.Errorf("unknown device_type %q", *req.DeviceType))
			return
		}
		t := devicetype.Type(*req.DeviceType)
		typ = &t
	}
	if req.Confirm {
		h.confirmDeviceType(w, r, hostID, typ, req.Reason)
		return
	}
	reason, err := validateOverrideReason(req.Reason)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if typ == nil && reason != "" {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("reason needs a device_type; null takes none"))
		return
	}

	host, err := h.service.SetDeviceType(r.Context(), hostID, typ, reason)
	if err != nil {
		if errors.IsNotFound(err) {
			writeError(w, r, http.StatusNotFound, err)
			return
		}
		handleDatabaseError(w, r, err, "set the device type of", "host", h.logger.With("host_id", hostID))
		return
	}

	h.writeHost(w, r, http.StatusOK, host, false)
}

// populateDeviceTypeFields copies the device type columns into the response,
// mapping an unclassified host (NULL) to "unknown".
func populateDeviceTypeFields(r *HostResponse, host *db.Host) {
	r.DeviceType = string(devicetype.Unknown)
	if host.DeviceType != nil && *host.DeviceType != "" {
		r.DeviceType = *host.DeviceType
	}
	if host.DeviceTypeSource != nil {
		r.DeviceTypeSource = *host.DeviceTypeSource
	}
	r.DeviceTypeConfidence = host.DeviceTypeConfidence
	evidence := deviceTypeEvidence(host.DeviceTypeEvidence, stringValue(host.OSFamily))
	if r.DeviceTypeSource != db.DeviceTypeSourceManual {
		r.DeviceTypeEvidence = evidence
		return
	}
	// A manual type keeps only the reason it was set with.
	for _, e := range evidence {
		if e.Source == string(devicetype.EvidenceManualReason) {
			r.DeviceTypeReason = e.Detail
		}
	}
}

// deviceTypeEvidence decodes the stored evidence JSON. Evidence only
// explains a type, so unreadable JSON yields nil rather than an error.
func deviceTypeEvidence(raw db.JSONB, family string) []DeviceTypeEvidenceResponse {
	if len(raw) == 0 {
		return nil
	}
	var ev []devicetype.Evidence
	if err := json.Unmarshal(raw, &ev); err != nil || len(ev) == 0 {
		return nil
	}
	out := make([]DeviceTypeEvidenceResponse, 0, len(ev))
	for _, e := range ev {
		if e.Source == devicetype.EvidenceOSGuess {
			e.Detail = ""
			if name, ok := osfamily.Known(family); ok {
				e.Detail = name
			}
		}
		out = append(out, DeviceTypeEvidenceResponse{Source: string(e.Source), Detail: e.Detail, Points: e.Points})
	}
	return out
}

// DeleteHost handles DELETE /api/v1/hosts/{id} - delete a host.
//
//	@Summary	Delete host
//	@Description	Remove host from inventory
//	@Tags	Hosts
//	@Param	hostId path string true "Host ID" format(uuid)
//	@Success	204 "Successfully deleted"
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/hosts/{hostId} [delete]
//	@ID	deleteHost
func (h *HostHandler) DeleteHost(w http.ResponseWriter, r *http.Request) {
	hostID, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	crudOp := &CRUDOperation[db.Host]{
		EntityType: entityTypeHost,
		Logger:     h.logger,
		Metrics:    h.metrics,
	}

	crudOp.ExecuteDelete(w, r, hostID, h.service.DeleteHost, "api_hosts_deleted_total")
}

// BulkDeleteHostsRequest is the body for the bulk-delete endpoint.
type BulkDeleteHostsRequest struct {
	IDs []string `json:"ids" validate:"required,min=1,max=500"`
}

// BulkDeleteHostsResponse reports how many hosts were removed.
type BulkDeleteHostsResponse struct {
	Deleted int64 `json:"deleted"`
}

// BulkDeleteHosts handles DELETE /api/v1/hosts - delete multiple hosts in one call.
// The request body must contain a JSON object with an "ids" array of UUID strings.
// IDs that do not exist are silently skipped; only genuine DB errors are returned.
//
//	@Summary	Delete several hosts
//	@Description	Deletes the listed hosts and reports how many were removed.
//	@Tags	Hosts
//	@Accept	json
//	@Produce	json
//	@Param	body body BulkDeleteHostsRequest true "Hosts to delete"
//	@Success	200 {object} BulkDeleteHostsResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/hosts [delete]
//	@ID	bulkDeleteHosts
func (h *HostHandler) BulkDeleteHosts(w http.ResponseWriter, r *http.Request) {
	requestID := getRequestIDFromContext(r.Context())

	var req BulkDeleteHostsRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	if len(req.IDs) == 0 {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("ids must not be empty"))
		return
	}

	if len(req.IDs) > maxBulkHostIDs {
		writeError(w, r, http.StatusBadRequest,
			fmt.Errorf("too many ids: maximum %d per request", maxBulkHostIDs))
		return
	}

	uuids := make([]uuid.UUID, 0, len(req.IDs))
	for _, raw := range req.IDs {
		id, err := uuid.Parse(raw)
		if err != nil {
			writeError(w, r, http.StatusBadRequest,
				fmt.Errorf("invalid host id %q: %w", raw, err))
			return
		}
		uuids = append(uuids, id)
	}

	deleted, err := h.service.BulkDeleteHosts(r.Context(), uuids)
	if err != nil {
		handleInternalError(w, r, h.logger, err, "failed to delete hosts")
		return
	}

	h.logger.Info("Hosts bulk-deleted", "request_id", requestID, "count", deleted)

	writeJSON(w, r, http.StatusOK, BulkDeleteHostsResponse{Deleted: deleted})

	if h.metrics != nil {
		h.metrics.Counter("api_hosts_bulk_deleted_total", nil)
	}
}

// GetHostScans handles GET /api/v1/hosts/{id}/scans - get scans for a specific host.
//
//	@Summary	Get host scans
//	@Description	Get scans associated with a specific host, in the same shape as the scans list
//	@Tags	Hosts
//	@Produce	json
//	@Param	hostId path string true "Host ID" format(uuid)
//	@Param	page query int false "Page number" default(1)
//	@Param	page_size query int false "Items per page" default(50) maximum(100)
//	@Success	200 {object} PaginatedResponse{data=[]ScanResponse}
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/hosts/{hostId}/scans [get]
//	@ID	getHostScans
func (h *HostHandler) GetHostScans(w http.ResponseWriter, r *http.Request) {
	requestID := getRequestIDFromContext(r.Context())

	// Extract host ID from URL
	hostID, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	h.logger.Info("Getting host scans", "request_id", requestID, "host_id", hostID)

	// Verify the host exists before fetching its scans.
	if _, err := h.service.GetHost(r.Context(), hostID); err != nil {
		if errors.IsNotFound(err) {
			writeError(w, r, http.StatusNotFound, fmt.Errorf("host not found"))
			return
		}
		handleInternalError(w, r, h.logger, err, "failed to retrieve host", "host_id", hostID)
		return
	}

	// Parse pagination parameters
	params, err := getPaginationParams(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	// Parse filter parameters
	filters := h.getScanFilters(r)
	filters["host_id"] = hostID

	// Get host scans from database
	scans, total, err := h.service.GetHostScans(r.Context(), hostID, params.Offset, params.PageSize)
	if err != nil {
		if errors.IsNotFound(err) {
			writeError(w, r, http.StatusNotFound,
				fmt.Errorf("host not found"))
			return
		}
		handleInternalError(w, r, h.logger, err, "failed to retrieve host scans", "host_id", hostID)
		return
	}

	// Convert to response format
	responses := make([]ScanResponse, len(scans))
	for i, scan := range scans {
		responses[i] = scanToScanResponse(scan)
	}

	// Write paginated response
	writePaginatedResponse(w, r, responses, params, total)

	// Record metrics
	if h.metrics != nil {
		h.metrics.Counter("api_host_scans_retrieved_total", nil)
	}
}

// GetHostNetworks handles GET /api/v1/hosts/{id}/networks - list the registered
// networks containing this host, ordered by longest prefix first. Membership is
// derived from the host_network_memberships view via CIDR containment; no row
// is persisted. Empty results encode as "[]" (never "null") for wire stability.
//
//	@Summary	List networks a host is a member of
//	@Description	List registered networks whose CIDR contains the host's IP, ordered by longest prefix first
//	@Tags	Hosts
//	@Produce	json
//	@Param	hostId path string true "Host ID" format(uuid)
//	@Success	200 {array} db.Network
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/hosts/{hostId}/networks [get]
//	@ID	getHostNetworks
func (h *HostHandler) GetHostNetworks(w http.ResponseWriter, r *http.Request) {
	hostID, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	if _, err := h.service.GetHost(r.Context(), hostID); err != nil {
		if errors.IsNotFound(err) {
			writeError(w, r, http.StatusNotFound, fmt.Errorf("host not found"))
			return
		}
		handleInternalError(w, r, h.logger, err, "failed to retrieve host", "host_id", hostID)
		return
	}

	networks, err := h.service.GetHostNetworks(r.Context(), hostID)
	if err != nil {
		handleInternalError(w, r, h.logger, err, "failed to list host networks", "host_id", hostID)
		return
	}

	writeJSON(w, r, http.StatusOK, networks)

	if h.metrics != nil {
		h.metrics.Counter("api_host_networks_retrieved_total", nil)
	}
}

// Helper methods

// validateHostRequest validates a host request, rewriting req.IP to its
// canonical form and trimming req.Hostname.
func (h *HostHandler) validateHostRequest(req *HostRequest) error {
	if req.IP == "" {
		return fmt.Errorf("host IP is required")
	}

	ip := net.ParseIP(req.IP)
	if ip == nil {
		return fmt.Errorf("invalid IP address format: %s", req.IP)
	}
	// Store the canonical form: an IPv4-mapped IPv6 address (::ffff:a.b.c.d)
	// becomes plain IPv4, so it hits the unique constraint of the existing
	// IPv4 host instead of creating a second inet row of family 6.
	req.IP = ip.String()

	req.Hostname = db.NormalizeHostName(req.Hostname)
	if utf8.RuneCountInString(req.Hostname) > maxHostnameLength {
		return fmt.Errorf("hostname too long (max %d characters)", maxHostnameLength)
	}

	req.OS = strings.TrimSpace(req.OS)
	if utf8.RuneCountInString(req.OS) > maxOSInfoLength {
		return fmt.Errorf("OS info too long (max %d characters)", maxOSInfoLength)
	}

	req.OSVersion = strings.TrimSpace(req.OSVersion)
	if err := validateOSName(req.OSVersion); err != nil {
		return err
	}

	// Validate tags
	for i, tag := range req.Tags {
		tag = db.NormalizeHostTag(tag)
		if tag == "" {
			return fmt.Errorf("tag %d is empty", i+1)
		}
		if utf8.RuneCountInString(tag) > maxHostTagLength {
			return fmt.Errorf("tag %d too long (max %d characters)", i+1, maxHostTagLength)
		}
	}

	return validateManualTags(req.Tags)
}

// getHostFilters extracts filter parameters from request.
func (h *HostHandler) getHostFilters(r *http.Request) *db.HostFilters {
	filters := &db.HostFilters{Product: r.URL.Query().Get("product")}
	if id, err := uuid.Parse(r.URL.Query().Get(slowScanParam)); err == nil {
		filters.SlowScanID = &id
	}
	if value := r.URL.Query().Get(slowTargetsParam); value != "" {
		filters.SlowTargets = services.CanonicalTargets(strings.Split(value, ","))
	}

	if os := r.URL.Query().Get("os"); os != "" {
		filters.OSFamily = os
	}

	if status := r.URL.Query().Get("status"); status != "" {
		filters.Status = status
	}

	if network := strings.TrimSpace(r.URL.Query().Get("network")); network != "" {
		filters.Network = network
	}

	if search := r.URL.Query().Get("search"); search != "" {
		filters.Search = search
	}

	if sortBy := r.URL.Query().Get("sort_by"); sortBy != "" {
		filters.SortBy = sortBy
	}

	if sortOrder := r.URL.Query().Get("sort_order"); sortOrder != "" {
		filters.SortOrder = sortOrder
	}

	if vendor := r.URL.Query().Get("vendor"); vendor != "" {
		filters.Vendor = vendor
	}

	// Callers validate these first with validateHostFilterParams.
	filters.IgnoreScanning, _ = hostBoolFilter(r, ignoreScanningParam)
	filters.PendingMAC, _ = hostBoolFilter(r, pendingMACParam)
	filters.ExcludeVacated, _ = strconv.ParseBool(r.URL.Query().Get(excludeVacatedParam))
	filters.DeviceType = r.URL.Query().Get(deviceTypeKey)
	filters.DeviceTypeSource = r.URL.Query().Get(deviceTypeSourceKey)
	if v := r.URL.Query().Get(maxConfidenceKey); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			filters.MaxConfidence = &n
		}
	}

	// Callers reject an invalid expression first with validateHostFilterParams.
	if filterJSON := r.URL.Query().Get("filter"); filterJSON != "" {
		if expr, err := db.ParseFilterExpr([]byte(filterJSON)); err == nil {
			filters.Expr = expr
		}
	}

	return filters
}

// getScanFilters extracts scan filter parameters from request.
func (h *HostHandler) getScanFilters(r *http.Request) map[string]interface{} {
	filters := make(map[string]interface{})

	if status := r.URL.Query().Get("status"); status != "" {
		filters["status"] = status
	}

	if scanType := r.URL.Query().Get("scan_type"); scanType != "" {
		filters["scan_type"] = scanType
	}

	if createdAfter := r.URL.Query().Get("created_after"); createdAfter != "" {
		if timestamp, err := time.Parse(time.RFC3339, createdAfter); err == nil {
			filters["created_after"] = timestamp
		}
	}

	if createdBefore := r.URL.Query().Get("created_before"); createdBefore != "" {
		if timestamp, err := time.Parse(time.RFC3339, createdBefore); err == nil {
			filters["created_before"] = timestamp
		}
	}

	return filters
}

// requestToCreateHost converts a HostRequest to a typed CreateHostInput for the DB layer.
func (h *HostHandler) requestToCreateHost(req *HostRequest) db.CreateHostInput {
	input := db.CreateHostInput{
		IPAddress:      req.IP,
		Status:         "up",
		IgnoreScanning: req.Active != nil && !*req.Active,
		Tags:           req.Tags,
	}
	if req.Hostname != "" {
		input.Hostname = req.Hostname
	}
	if req.OS != "" {
		input.OSFamily = osfamily.Canonical(req.OS)
	}
	if req.OSVersion != "" {
		input.OSName = req.OSVersion
	}
	return input
}

// hostUpdateIsEmpty reports whether input would leave the host unchanged.
func hostUpdateIsEmpty(input *db.UpdateHostInput) bool {
	return input.Hostname == nil && input.OSFamily == nil && input.OSName == nil &&
		input.Tags == nil && input.IgnoreScanning == nil && input.Notes == nil && input.ExcludeScheduledScans == nil &&
		input.IsVIP == nil && input.VIPReason == nil && input.HardwareOverride == nil
}

// validateHostUpdateRequest enforces the same length limits as host creation
// on the fields that are present, and trims a hostname and the OS fields before
// checking them.
func validateHostUpdateRequest(req *HostUpdateRequest) error {
	if req.Hardware != nil {
		switch *req.Hardware {
		case "automatic", devicetype.Physical, devicetype.Virtual, devicetype.HardwareUnknown:
		default:
			return fmt.Errorf("invalid hardware classification %q", *req.Hardware)
		}
	}
	if req.Hostname != nil {
		// No visible character becomes "", which clears the hostname.
		hostname := db.NormalizeHostName(*req.Hostname)
		req.Hostname = &hostname
		if utf8.RuneCountInString(hostname) > maxHostnameLength {
			return fmt.Errorf("hostname too long (max %d characters)", maxHostnameLength)
		}
	}
	if err := trimHostUpdateOS(req); err != nil {
		return err
	}
	if req.VIPReason != nil && utf8.RuneCountInString(*req.VIPReason) > maxHostNotesLength {
		return fmt.Errorf("VIP reason too long (max %d characters)", maxHostNotesLength)
	}
	if req.Notes != nil && utf8.RuneCountInString(*req.Notes) > maxHostNotesLength {
		return fmt.Errorf("notes too long (max %d characters)", maxHostNotesLength)
	}
	if req.ExpectedNotes != nil && req.Notes == nil {
		return fmt.Errorf("expected_notes needs notes")
	}
	if req.Tags != nil {
		return validateManualTags(*req.Tags)
	}
	return nil
}

// trimHostUpdateOS trims the OS fields that are present and checks their length.
func trimHostUpdateOS(req *HostUpdateRequest) error {
	if req.OS != nil {
		family := strings.TrimSpace(*req.OS)
		req.OS = &family
		if utf8.RuneCountInString(family) > maxOSInfoLength {
			return fmt.Errorf("OS info too long (max %d characters)", maxOSInfoLength)
		}
	}
	if req.OSVersion != nil {
		version := strings.TrimSpace(*req.OSVersion)
		req.OSVersion = &version
		if err := validateOSName(version); err != nil {
			return err
		}
	}
	return nil
}

// requestToUpdateHost converts a HostUpdateRequest to a typed UpdateHostInput
// for the DB layer. Only fields present in the request are set.
func (h *HostHandler) requestToUpdateHost(req *HostUpdateRequest) db.UpdateHostInput {
	input := db.UpdateHostInput{
		Hostname:              req.Hostname,
		Tags:                  req.Tags,
		Notes:                 req.Notes,
		ExpectedNotes:         req.ExpectedNotes,
		ExcludeScheduledScans: req.ExcludeScheduledScans,
		IsVIP:                 req.IsVIP,
		VIPReason:             req.VIPReason,
	}
	if req.Hardware != nil {
		value := *req.Hardware
		if value == "automatic" {
			value = ""
		}
		input.HardwareOverride = &value
	}
	// Empty OS strings have always meant "leave unchanged"; keep that.
	if req.OS != nil && *req.OS != "" {
		family := osfamily.Canonical(*req.OS)
		input.OSFamily = &family
	}
	if req.OSVersion != nil && *req.OSVersion != "" {
		input.OSName = req.OSVersion
	}
	if req.Active != nil {
		ignoreScanning := !*req.Active
		input.IgnoreScanning = &ignoreScanning
	}
	return input
}

// hostToResponse converts a database host to response format, without the
// display name: the caller sets it with setDisplayName, which needs the names
// from the related tables and the saved rank order.
// populateOSFields fills OS-related fields on the response from the host model.
// hosts.os_source for an OS a user set by hand, and for a detected one a user
// confirmed.
const (
	osSourceManual    = "manual"
	osSourceConfirmed = "confirmed"
)

// detectedOS reads nmap's last match from os_details. Details recorded
// before the match name was stored have no name or family; then nil.
func detectedOS(host *db.Host) *DetectedOSResponse {
	if len(host.OSDetails) == 0 {
		return nil
	}
	var d struct {
		Method     string `json:"method"`
		Name       string `json:"name"`
		OSFamily   string `json:"os_family"`
		Generation string `json:"generation"`
		Accuracy   *int   `json:"accuracy"`
	}
	if err := json.Unmarshal(host.OSDetails, &d); err != nil || (d.Name == "" && d.OSFamily == "") {
		return nil
	}
	if d.Method == "smb" || d.Method == "" && host.OSMethod != nil && *host.OSMethod == "smb" {
		return nil
	}
	// Details written before the accuracy was stored in them fall back to
	// os_confidence, which is NULL under a manual OS, so there is nothing
	// to show for them.
	conf := d.Accuracy
	if conf == nil {
		conf = host.OSConfidence
	}
	return &DetectedOSResponse{Family: d.OSFamily, Name: d.Name, Generation: d.Generation, Confidence: conf}
}

// manualOSReason reads the reason a manual OS was set with from
// os_details.manual_reason.
func manualOSReason(host *db.Host) string {
	if len(host.OSDetails) == 0 {
		return ""
	}
	var d struct {
		Reason string `json:"manual_reason"`
	}
	if err := json.Unmarshal(host.OSDetails, &d); err != nil {
		return ""
	}
	return d.Reason
}

func populateOSFields(r *HostResponse, host *db.Host) {
	if host.OSSource != nil && (*host.OSSource == osSourceManual || *host.OSSource == osSourceConfirmed) {
		r.OSSource = *host.OSSource
		r.OSDetected = detectedOS(host)
		r.OSReason = manualOSReason(host)
	}
}

// populateResponseTimeFields fills response-time statistics on the response.
func populateResponseTimeFields(r *HostResponse, host *db.Host) {
	if host.ResponseTimeMS != nil {
		r.ResponseTimeMS = host.ResponseTimeMS
	}
	if host.ResponseTimeMinMS != nil {
		r.ResponseTimeMinMS = host.ResponseTimeMinMS
	}
	if host.ResponseTimeMaxMS != nil {
		r.ResponseTimeMaxMS = host.ResponseTimeMaxMS
	}
	if host.ResponseTimeAvgMS != nil {
		r.ResponseTimeAvgMS = host.ResponseTimeAvgMS
	}
	r.ScanDurationMs = host.ScanDurationMs
	r.ScanPortCount = host.ScanPortCount
	if host.SlowScan {
		r.AutomaticTags = []string{slowScanTag}
	}
	r.TimeoutCount = host.TimeoutCount
}

func (h *HostHandler) resolvedResponse(host *db.Host, form devicetype.HardwareResult) HostResponse {
	response := HostResponse{
		ID:             host.ID.String(),
		IPAddress:      host.IPAddress.String(),
		Status:         host.Status,
		FirstSeen:      host.FirstSeen,
		CreatedAt:      host.FirstSeen,
		UpdatedAt:      host.LastSeen,
		CustomName:     host.CustomName,
		HostnameSource: host.HostnameSource,
		NameCandidates: []NameCandidateResponse{},

		MDNSModel:             host.MDNSModel,
		MDNSOSXVersion:        host.MDNSOSXVersion,
		IgnoreScanning:        host.IgnoreScanning,
		ExcludeScheduledScans: host.ExcludeScheduledScans,
		IsVIP:                 host.IsVIP,
		VIPOrigin:             host.VIPOrigin,
		KubernetesRole:        host.KubernetesRole,
		VIPReason:             host.VIPReason,
		VIPHint:               host.VIPHint,
		IPVacated:             host.IPVacated,
		PendingMACConflicts:   host.PendingMACConflicts,
		Banners:               []*db.PortBanner{},
		Certificates:          []*db.Certificate{},
	}
	if host.DiscoveryMethod != nil {
		response.DiscoveryMethod = *host.DiscoveryMethod
	}

	// Handle optional fields
	if host.Hostname != nil {
		response.Hostname = *host.Hostname
	}
	if host.Notes != nil {
		response.Notes = *host.Notes
	}
	populateDeviceTypeFields(&response, host)

	if !host.IsClusterAddress() {
		populateOSFields(&response, host)
	}

	// Set last seen time
	response.LastSeen = &host.LastSeen

	if host.MACAddress != nil {
		response.MACAddress = host.MACAddress.String()
		if host.MACSource != nil {
			response.MACSource = *host.MACSource
		}
	}

	response.OpenPorts = host.OpenPorts
	response.ObservedPorts = host.ObservedPorts
	response.ScanCount = host.ScanCount
	if host.Ports != nil {
		response.Ports = host.Ports
	} else {
		response.Ports = []db.PortInfo{}
	}
	if len(host.Tags) > 0 {
		response.Tags = host.Tags
	} else {
		response.Tags = []string{}
	}
	response.Groups = host.Groups

	if host.StatusChangedAt != nil {
		response.StatusChangedAt = host.StatusChangedAt
	}
	if host.PreviousStatus != nil {
		response.PreviousStatus = *host.PreviousStatus
	}
	if host.Vendor != nil && !host.IsClusterAddress() {
		response.Vendor = *host.Vendor
	}
	populateHardwareFields(&response, host, form)
	populateResponseTimeFields(&response, host)

	response.KnowledgeScore = host.KnowledgeScore
	response.LastPortScanAt = host.LastPortScanAt
	response.LastPortScanPorts = host.LastPortScanPorts

	return response
}

func populatePlatformHints(r *HostResponse, host *db.Host) {
	signals := devicetype.HardwareSignals{
		Vendor: r.Vendor, MAC: r.MACAddress, Hostname: r.Hostname, VIP: host.IsVIP, Vacated: host.IPVacated,
		OpenPorts: host.OpenPortKeys, Hypervisor: r.DeviceType == string(devicetype.Hypervisor),
		OSFamily: host.CurrentOSFamily, OSManual: r.OSSource != "", SharedMAC: host.SharedMAC,
		MDNSName: host.CurrentMDNSName,
	}
	if signals.OSManual {
		signals.OSFamily = stringValue(host.OSFamily) // the operator's answer
	}
	if host.MDNSModel != nil {
		signals.MDNSModel = *host.MDNSModel
	}
	if from := host.HostnameSource; from != nil &&
		(*from == string(services.SourceMDNS) || *from == string(services.SourceSNMP)) {
		signals.Hostname = "" // on display only: the answer it was taken from may no longer count
	}
	r.PlatformHints = devicetype.PlatformHints(signals, host.PlatformCertificates)
	r.PlatformHints = slices.DeleteFunc(r.PlatformHints, func(h devicetype.PlatformHint) bool {
		return strings.EqualFold(stringValue(host.OSName), h.Name)
	})
}

// The list and the details use the same inputs. OpenPortKeys are open now, while
// Ports is the history of the host.
func populateHardwareFields(r *HostResponse, host *db.Host, result devicetype.HardwareResult) {
	if host.IsClusterAddress() {
		r.Hardware = "unknown"
		return
	}
	// A device-wide OS or role is not evidence about this endpoint.
	if host.Device == nil {
		populatePlatformHints(r, host)
	}
	if host.HardwareOverride != nil {
		r.Hardware = *host.HardwareOverride
		r.HardwareSource = db.DeviceTypeSourceManual
		return
	}
	if result.Hardware == "" {
		result.Hardware = devicetype.HardwareUnknown
	}
	r.Hardware = result.Hardware
	r.HardwareSource = db.DeviceTypeSourceInferred
	r.HardwareConfidence = &result.Confidence
	for _, e := range result.Evidence {
		r.HardwareEvidence = append(r.HardwareEvidence, DeviceTypeEvidenceResponse{
			Source: string(e.Source), Detail: e.Detail, Points: e.Points,
		})
	}
}
