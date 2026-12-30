package mcpserver

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/anstrom/scanorama/internal/api/handlers"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/identity"
)

// Paging and batch limits.
const (
	maxPageSize          = 100
	defaultUnidentified  = 10
	maxUnidentified      = 25
	defaultLowConfidence = 50
	recentScanCount      = 5
	summaryPageSize      = 100
	maxSummaryPages      = 10
	maxConfidencePercent = 100
	// knownTypeFilter is the GET /hosts filter that leaves out hosts of unknown type.
	knownTypeFilter = `{"field":"device_type","cmp":"is_not","value":"unknown"}`
)

// hostPage is a page of GET /hosts.
type hostPage struct {
	Data       []handlers.HostResponse `json:"data"`
	Pagination handlers.PaginationInfo `json:"pagination"`
}

// ListHostsInput mirrors the GET /hosts filters.
type ListHostsInput struct {
	PendingMAC       *bool  `json:"pending_mac,omitempty" jsonschema:"whether hosts have pending MAC conflicts"`
	Status           string `json:"status,omitempty" jsonschema:"only hosts with this status"`
	DeviceType       string `json:"device_type,omitempty" jsonschema:"device type; unknown includes unclassified"`
	DeviceTypeSource string `json:"device_type_source,omitempty" jsonschema:"where the device type came from"`
	MaxConfidence    *int   `json:"max_confidence,omitempty" jsonschema:"inferred types at or below this confidence"`
	OS               string `json:"os,omitempty" jsonschema:"OS group. Unknown means a general host without an OS"`
	Network          string `json:"network,omitempty" jsonschema:"IP address or CIDR range"`
	Vendor           string `json:"vendor,omitempty" jsonschema:"MAC vendor contains this text"`
	Search           string `json:"search,omitempty" jsonschema:"IP address or any name of the host contains this text"`
	SortBy           string `json:"sort_by,omitempty" jsonschema:"sort column (default last_seen)"`
	SortOrder        string `json:"sort_order,omitempty" jsonschema:"asc or desc (default desc)"`
	Page             int    `json:"page,omitempty" jsonschema:"page number, from 1"`
	PageSize         int    `json:"page_size,omitempty" jsonschema:"hosts per page, at most 100 (default 25)"`
}

// HostIDInput names one host.
type HostIDInput struct {
	HostID string `json:"host_id" jsonschema:"the host's UUID"`
}

// UnidentifiedInput tunes list_unidentified_hosts.
type UnidentifiedInput struct {
	PendingMAC    *bool  `json:"pending_mac,omitempty" jsonschema:"whether hosts have pending MAC conflicts"`
	MaxConfidence *int   `json:"max_confidence,omitempty" jsonschema:"inferred at or below this is low (default 50)"`
	Network       string `json:"network,omitempty" jsonschema:"only hosts in this IP address or CIDR range"`
	Limit         int    `json:"limit,omitempty" jsonschema:"hosts per page, at most 25 (default 10)"`
	Page          int    `json:"page,omitempty" jsonschema:"page number, from 1"`
}

// SearchServicesInput mirrors the GET /services filters.
type SearchServicesInput struct {
	Service   string `json:"service,omitempty" jsonschema:"exact service name, e.g. ssh or http"`
	Product   string `json:"product,omitempty" jsonschema:"product contains this text"`
	Version   string `json:"version,omitempty" jsonschema:"version contains this text"`
	Search    string `json:"search,omitempty" jsonschema:"service, product or version contains this text"`
	Port      int    `json:"port,omitempty" jsonschema:"only this port"`
	Protocol  string `json:"protocol,omitempty" jsonschema:"tcp or udp"`
	NetworkID string `json:"network_id,omitempty" jsonschema:"only hosts inside this network (UUID)"`
	Page      int    `json:"page,omitempty" jsonschema:"page number, from 1"`
	PageSize  int    `json:"page_size,omitempty" jsonschema:"groups per page, at most 100 (default 25)"`
}

// NetworkSummaryInput chooses the network to summarize.
type NetworkSummaryInput struct {
	Network string `json:"network,omitempty" jsonschema:"CIDR range or IP address; omit for the whole inventory"`
}

func (t *tools) addReadTools(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{
		Name: "list_hosts",
		Description: "List devices with all their addresses and the web UI's filters, one page " +
			"at a time. Read untrusted.identity for hardware, OS and endpoint software. Device type, " +
			"its source and confidence, and the open port count are separate.",
		Annotations: readOnly("List hosts"),
		InputSchema: schemaFor[ListHostsInput](func(p map[string]*jsonschema.Schema) {
			p["status"].Enum = []any{"up", "down", "unknown", "gone"}
			p[keyDeviceType].Enum = deviceTypeEnum()
			p["device_type_source"].Enum = []any{"inferred", "confirmed", "manual", "unclassified"}
			p["max_confidence"].Minimum, p["max_confidence"].Maximum = bounds(0, maxConfidencePercent)
			p["sort_order"].Enum = []any{"asc", "desc"}
			p["sort_by"].Enum = []any{"id", "ip_address", "display_name", "hostname", "os_family", "status",
				"last_seen", "first_seen", "vendor", "device_type", "device_type_confidence",
				"open_ports", "scan_count"}
			p["page"].Minimum = new(float64)
			p[keyPageSize].Minimum, p[keyPageSize].Maximum = bounds(1, maxPageSize)
		}),
	}, t.listHosts)

	mcp.AddTool(s, &mcp.Tool{
		Name: "get_host",
		Description: "Everything known about one host: identity (IP, MAC, vendor, names), device type with " +
			"confidence, source and the classifier's evidence, resolved identity by scope, open ports, " +
			"banners, HTTP titles, TLS names, DNS, mDNS and SNMP data, and recent scans.",
		Annotations: readOnly("Get host"),
	}, t.getHost)

	mcp.AddTool(s, &mcp.Tool{
		Name: "list_unidentified_hosts",
		Description: "Hosts whose device type is unknown or inferred with low confidence, each with a compact " +
			"summary (identity, vendor, ports, names, HTTP titles, banners, TLS and SNMP), for " +
			"reviewing many hosts at once. A page shares the limit between the two groups and lists its unknown " +
			"hosts first, then its low-confidence ones, each group newest discovered first; pass page up to " +
			"total_pages for the rest. Identifying a host moves later ones to earlier pages, so read every page " +
			"before changing hosts. Use get_host for the full evidence of one host.",
		Annotations: readOnly("List unidentified hosts"),
		InputSchema: schemaFor[UnidentifiedInput](func(p map[string]*jsonschema.Schema) {
			p["max_confidence"].Minimum, p["max_confidence"].Maximum = bounds(0, maxConfidencePercent)
			p["limit"].Minimum, p["limit"].Maximum = bounds(1, maxUnidentified)
			p["page"].Minimum = new(float64)
		}),
	}, t.listUnidentified)

	mcp.AddTool(s, &mcp.Tool{
		Name: "search_services",
		Description: "Search the service inventory: open services grouped by service, product and version, " +
			"with how many hosts run each and on which ports.",
		Annotations: readOnly("Search services"),
		InputSchema: schemaFor[SearchServicesInput](func(p map[string]*jsonschema.Schema) {
			p["protocol"].Enum = []any{"tcp", "udp"}
			p["port"].Minimum, p["port"].Maximum = bounds(1, 65535) //nolint:mnd // highest port
			p["page"].Minimum = new(float64)
			p[keyPageSize].Minimum, p[keyPageSize].Maximum = bounds(1, maxPageSize)
		}),
	}, t.searchServices)

	mcp.AddTool(s, &mcp.Tool{
		Name: "get_network_summary",
		Description: "How hosts are distributed by device type, OS family and status, for the whole " +
			"inventory or for one network range. Without a network it also lists the configured networks, " +
			"disabled ones included (is_active). Only general hosts without an OS count as Unknown.",
		Annotations: readOnly("Get network summary"),
	}, t.networkSummary)
}

// setIf adds a query parameter when the value is set.
func setIf(q url.Values, key, value string) {
	if value != "" {
		q.Set(key, value)
	}
}

func pageParams(q url.Values, page, pageSize int) {
	if page > 0 {
		q.Set("page", strconv.Itoa(page))
	}
	if pageSize <= 0 {
		pageSize = 25
	}
	q.Set(keyPageSize, strconv.Itoa(min(pageSize, maxPageSize)))
}

func (t *tools) listHosts(ctx context.Context, _ *mcp.CallToolRequest, in ListHostsInput) (
	*mcp.CallToolResult, any, error,
) {
	q := url.Values{}
	if in.PendingMAC != nil {
		q.Set("pending_mac", strconv.FormatBool(*in.PendingMAC))
	}
	setIf(q, "status", in.Status)
	setIf(q, keyDeviceType, in.DeviceType)
	setIf(q, "device_type_source", in.DeviceTypeSource)
	if in.MaxConfidence != nil {
		q.Set("max_confidence", strconv.Itoa(*in.MaxConfidence))
	}
	setIf(q, "os", in.OS)
	setIf(q, "network", in.Network)
	setIf(q, "vendor", in.Vendor)
	setIf(q, "search", in.Search)
	setIf(q, "sort_by", in.SortBy)
	setIf(q, "sort_order", in.SortOrder)
	pageParams(q, in.Page, in.PageSize)

	var page hostPage
	if err := t.c.get(ctx, "/hosts", q, &page); err != nil {
		return nil, nil, err
	}
	hosts := make([]hostSummary, 0, len(page.Data))
	for i := range page.Data {
		hosts = append(hosts, summarize(&page.Data[i]))
	}
	return result(struct {
		Hosts      []hostSummary           `json:"hosts"`
		Pagination handlers.PaginationInfo `json:"pagination"`
	}{hosts, page.Pagination}, true)
}

// fetchHost reads GET /hosts/{id}.
func (t *tools) fetchHost(ctx context.Context, id string) (*handlers.HostResponse, error) {
	if err := validHostID(id); err != nil {
		return nil, err
	}
	var h handlers.HostResponse
	if err := t.c.get(ctx, "/hosts/"+id, nil, &h); err != nil {
		return nil, err
	}
	return &h, nil
}

func (t *tools) getHost(ctx context.Context, _ *mcp.CallToolRequest, in HostIDInput) (
	*mcp.CallToolResult, any, error,
) {
	h, err := t.fetchHost(ctx, in.HostID)
	if err != nil {
		return nil, nil, err
	}
	var scans struct {
		Data []handlers.ScanResponse `json:"data"`
	}
	q := url.Values{keyPageSize: {strconv.Itoa(recentScanCount)}}
	if err := t.c.get(ctx, "/hosts/"+in.HostID+"/scans", q, &scans); err != nil {
		return nil, nil, err
	}
	t.seenNotes.set(in.HostID, h.Notes)
	return result(detail(h, scans.Data), true)
}

// unidentifiedHost is one host in list_unidentified_hosts.
type unidentifiedHost struct {
	Addresses            []addressView         `json:"addresses,omitempty"`
	OSApplicability      string                `json:"os_applicability,omitempty"`
	PendingMACConflicts  int                   `json:"pending_mac_conflicts,omitempty"`
	ID                   string                `json:"id"`
	IPAddress            string                `json:"ip_address"`
	IPVacated            bool                  `json:"ip_vacated"`
	MACAddress           string                `json:"mac_address,omitempty"`
	Vendor               string                `json:"vendor,omitempty"`
	Status               string                `json:"status"`
	DeviceType           string                `json:"device_type"`
	DeviceTypeSource     string                `json:"device_type_source,omitempty"`
	DeviceTypeConfidence *int                  `json:"device_type_confidence,omitempty"`
	OpenPorts            []string              `json:"open_ports"`
	Untrusted            *unidentifiedEvidence `json:"untrusted,omitempty"`
}

// unidentifiedEvidence is the compact device-supplied evidence of a host.
type unidentifiedEvidence struct {
	identityView
	Names      []string `json:"names,omitempty"`
	HTTPTitles []string `json:"http_titles,omitempty"`
	Banners    []string `json:"banners,omitempty"`
	TLSNames   []string `json:"tls_names,omitempty"`
	SNMPDescr  string   `json:"snmp_sys_descr,omitempty"`
}

func (t *tools) listUnidentified(ctx context.Context, _ *mcp.CallToolRequest, in UnidentifiedInput) (
	*mcp.CallToolResult, any, error,
) {
	limit := in.Limit
	if limit <= 0 {
		limit = defaultUnidentified
	}
	limit = min(limit, maxUnidentified)
	maxConf := defaultLowConfidence
	if in.MaxConfidence != nil {
		maxConf = *in.MaxConfidence
	}
	page := max(in.Page, 1)

	// first_seen never changes, so discovery running between two calls does not reorder the pages.
	base := url.Values{keyPageSize: {strconv.Itoa(maxPageSize)}, "sort_by": {"first_seen"}, "sort_order": {"desc"}}
	setIf(base, "network", in.Network)
	if in.PendingMAC != nil {
		base.Set("pending_mac", strconv.FormatBool(*in.PendingMAC))
	}
	unknownQ, lowQ := cloneValues(base), cloneValues(base)
	unknownQ.Set(keyDeviceType, string(devicetype.Unknown))
	// The classifier stores unknown as an inferred type too; leave those to the first group.
	lowQ.Set("device_type_source", "inferred")
	lowQ.Set("max_confidence", strconv.Itoa(maxConf))
	lowQ.Set("filter", knownTypeFilter)

	var unknown, low hostPage
	if err := t.c.get(ctx, "/hosts", unknownQ, &unknown); err != nil {
		return nil, nil, err
	}
	if err := t.c.get(ctx, "/hosts", lowQ, &low); err != nil {
		return nil, nil, err
	}
	totalUnknown, totalLow := int(unknown.Pagination.TotalItems), int(low.Pagination.TotalItems)
	unknownSpan, lowSpan, totalPages := pageSpans(page, limit, totalUnknown, totalLow)
	unknownIDs, err := t.hostIDs(ctx, unknownQ, unknown, unknownSpan.from, unknownSpan.to)
	if err != nil {
		return nil, nil, err
	}
	lowIDs, err := t.hostIDs(ctx, lowQ, low, lowSpan.from, lowSpan.to)
	if err != nil {
		return nil, nil, err
	}

	seen := map[string]bool{}
	hosts := make([]unidentifiedHost, 0, limit)
	for _, row := range append(unknownIDs, lowIDs...) {
		id := row.id
		// A host identified between the two queries can be in both.
		if seen[id] {
			continue
		}
		seen[id] = true
		h, err := t.fetchHost(ctx, id)
		if err != nil {
			return nil, nil, fmt.Errorf("host %s: %w", id, err)
		}
		item := compact(h)
		item.PendingMACConflicts = row.pendingMACConflicts
		hosts = append(hosts, item)
	}
	hint := ""
	if page < totalPages {
		hint = fmt.Sprintf("For more hosts, call again with page=%d and the same other arguments.", page+1)
	}
	return result(struct {
		Hosts      []unidentifiedHost `json:"hosts"`
		Page       int                `json:"page"`
		TotalPages int                `json:"total_pages"`
		// TotalUnknown counts every host of type unknown, TotalLowConfidence
		// every host of another type inferred at or below MaxConfidence.
		TotalUnknown       int    `json:"total_unknown"`
		TotalLowConfidence int    `json:"total_low_confidence"`
		MaxConfidence      int    `json:"max_confidence"`
		Hint               string `json:"hint,omitempty"`
	}{hosts, page, totalPages, totalUnknown, totalLow, maxConf, hint}, true)
}

// span is the positions [from, to) in one group of hosts.
type span struct{ from, to int }

// pageSpans returns which hosts of each group are on a page, and the number of
// pages.
func pageSpans(page, limit, unknown, low int) (unknownSpan, lowSpan span, totalPages int) {
	total := unknown + low
	totalPages = (total + limit - 1) / limit
	// The first and last position of the page in the list of both groups. min
	// keeps a huge page number from overflowing.
	from := min(min(page-1, totalPages)*limit, total)
	to := min(from+limit, total)
	unknownSpan = span{firstShare(from, unknown, low), firstShare(to, unknown, low)}
	lowSpan = span{from - unknownSpan.from, to - unknownSpan.to}
	return unknownSpan, lowSpan, totalPages
}

// firstShare is how many of the first n hosts of all pages come from the first
// group: every other one, or all that the second group cannot fill, but never
// more than the first group has.
func firstShare(n, first, second int) int {
	return min(first, max((n+1)/2, n-second))
}

type listedHost struct {
	id                  string
	pendingMACConflicts int
}

// hostIDs returns the IDs and pending counts at positions [from, to) of the hosts matching q.
// q asks for maxPageSize hosts a page and block is its first page.
func (t *tools) hostIDs(ctx context.Context, q url.Values, block hostPage, from, to int) ([]listedHost, error) {
	if from >= to {
		return nil, nil
	}
	ids := make([]listedHost, 0, to-from)
	number := 1
	for pos := from; pos < to; pos++ {
		if want := pos/maxPageSize + 1; want != number {
			number = want
			next := cloneValues(q)
			next.Set("page", strconv.Itoa(number))
			block = hostPage{}
			if err := t.c.get(ctx, "/hosts", next, &block); err != nil {
				return nil, err
			}
		}
		i := pos % maxPageSize
		if i >= len(block.Data) {
			break
		}
		ids = append(ids, listedHost{block.Data[i].ID, block.Data[i].PendingMACConflicts})
	}
	return ids, nil
}

func cloneValues(v url.Values) url.Values {
	out := url.Values{}
	for k, vs := range v {
		out[k] = append([]string(nil), vs...)
	}
	return out
}

func compact(h *handlers.HostResponse) unidentifiedHost {
	u := unidentifiedHost{
		Addresses:       addressViews(h),
		OSApplicability: h.OSApplicability,
		ID:              h.ID, IPAddress: h.IPAddress, IPVacated: h.IPVacated, MACAddress: h.MACAddress,
		Vendor: h.Vendor, Status: h.Status,
		DeviceType: h.DeviceType, DeviceTypeSource: h.DeviceTypeSource,
		DeviceTypeConfidence: h.DeviceTypeConfidence,
		OpenPorts:            make([]string, 0, h.OpenPorts),
	}
	for _, p := range h.Ports {
		if p.State == "open" {
			u.OpenPorts = append(u.OpenPorts, portLabel(p))
		}
	}
	ev := &unidentifiedEvidence{identityView: inventoryView(h.Identity, summarySoftwareLimit)}
	names := []string{h.Hostname}
	for _, c := range h.NameCandidates {
		if c.Source != sourceCustom {
			names = append(names, c.Name)
		}
	}
	ev.Names = uniqueClean(names)
	for _, b := range h.Banners {
		if b == nil {
			continue
		}
		ev.HTTPTitles = append(ev.HTTPTitles, cleanPtr(b.HTTPTitle))
		if desc := clean(fmt.Sprintf("%s %s", deref(b.Service), deref(b.Version))); desc != "" {
			ev.Banners = append(ev.Banners, fmt.Sprintf("%d/%s %s", b.Port, b.Protocol, desc))
		}
	}
	ev.HTTPTitles = uniqueClean(ev.HTTPTitles)
	for _, c := range h.Certificates {
		if c != nil {
			ev.TLSNames = append(append(ev.TLSNames, c.SANs...), deref(c.SubjectCN))
		}
	}
	ev.TLSNames = uniqueClean(ev.TLSNames)
	if h.SNMPData != nil {
		ev.SNMPDescr = cleanPtr(h.SNMPData.SysDescr)
	}
	if len(ev.Names)+len(ev.HTTPTitles)+len(ev.Banners)+len(ev.TLSNames) > 0 || ev.SNMPDescr != "" ||
		ev.Identity != nil {
		u.Untrusted = ev
	}
	return u
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// uniqueClean cleans the values and drops empty ones and repeats.
func uniqueClean(values []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, v := range cleanAll(values) {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// serviceGroup is one row of search_services.
type serviceGroup struct {
	Service   string     `json:"service"`
	Category  string     `json:"category,omitempty"`
	Ports     []string   `json:"ports"`
	HostCount int        `json:"host_count"`
	PortCount int        `json:"port_count"`
	FirstSeen *time.Time `json:"first_seen,omitempty"`
	LastSeen  *time.Time `json:"last_seen,omitempty"`
	Signals   []string   `json:"signals,omitempty"`
	// Untrusted holds the product and version the service reported.
	Untrusted *productVersion `json:"untrusted,omitempty"`
}

type productVersion struct {
	Product string `json:"product,omitempty"`
	Version string `json:"version,omitempty"`
}

func (t *tools) searchServices(ctx context.Context, _ *mcp.CallToolRequest, in SearchServicesInput) (
	*mcp.CallToolResult, any, error,
) {
	q := url.Values{}
	setIf(q, "service", in.Service)
	setIf(q, "product", in.Product)
	setIf(q, "version", in.Version)
	setIf(q, "search", in.Search)
	if in.Port > 0 {
		q.Set("port", strconv.Itoa(in.Port))
	}
	setIf(q, "protocol", in.Protocol)
	setIf(q, "network_id", in.NetworkID)
	pageParams(q, in.Page, in.PageSize)

	var page handlers.ServiceListResponse
	if err := t.c.get(ctx, "/services", q, &page); err != nil {
		return nil, nil, err
	}
	groups := make([]serviceGroup, 0, len(page.Data))
	for i := range page.Data {
		g := &page.Data[i]
		row := serviceGroup{
			Service: clean(g.Service), Category: g.Category, Ports: g.Ports, HostCount: g.HostCount,
			PortCount: g.PortCount, FirstSeen: g.FirstSeen, LastSeen: g.LastSeen, Signals: g.Signals,
		}
		if pv := (productVersion{Product: clean(g.Product), Version: clean(g.Version)}); pv != (productVersion{}) {
			row.Untrusted = &pv
		}
		groups = append(groups, row)
	}
	return result(struct {
		Services   []serviceGroup          `json:"services"`
		Pagination handlers.PaginationInfo `json:"pagination"`
	}{groups, page.Pagination}, true)
}

// count is one bucket of a distribution.
type count struct {
	Value string `json:"value"`
	Count int    `json:"count"`
}

// sortedCounts orders a distribution by count, largest first.
func sortedCounts(m map[string]int) []count {
	out := make([]count, 0, len(m))
	for k, v := range m {
		out = append(out, count{k, v})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Value < out[j].Value
	})
	return out
}

func (t *tools) networkSummary(ctx context.Context, _ *mcp.CallToolRequest, in NetworkSummaryInput) (
	*mcp.CallToolResult, any, error,
) {
	if in.Network == "" {
		return t.inventorySummary(ctx)
	}
	byType, byOS, byStatus := map[string]int{}, map[string]int{}, map[string]int{}
	var total int64
	counted := 0
	for page := 1; page <= maxSummaryPages; page++ {
		// Host IDs stay fixed when discovery updates last_seen or a host's address.
		q := url.Values{
			"network": {in.Network}, "page": {strconv.Itoa(page)}, keyPageSize: {strconv.Itoa(summaryPageSize)},
			"sort_by": {"id"}, "sort_order": {"asc"},
		}
		var hp hostPage
		if err := t.c.get(ctx, "/hosts", q, &hp); err != nil {
			return nil, nil, err
		}
		total = hp.Pagination.TotalItems
		for i := range hp.Data {
			h := &hp.Data[i]
			byType[h.DeviceType]++
			family := ""
			if group := h.Identity.OS.InventoryGroup(); group != nil {
				family = clean(*group)
			}
			if family == "" && h.OSApplicability == identity.OSGeneral {
				family = db.OSFamilyUnknown
			}
			if family != "" {
				byOS[family]++
			}
			byStatus[h.Status]++
			counted++
		}
		if page >= hp.Pagination.TotalPages {
			break
		}
	}
	return result(struct {
		Network      string  `json:"network"`
		TotalHosts   int64   `json:"total_hosts"`
		CountedHosts int     `json:"counted_hosts"`
		Truncated    bool    `json:"truncated"`
		ByDeviceType []count `json:"by_device_type"`
		ByOSFamily   []count `json:"by_os_family"`
		ByStatus     []count `json:"by_status"`
	}{in.Network, total, counted, int64(counted) < total,
		sortedCounts(byType), sortedCounts(byOS), sortedCounts(byStatus)}, false)
}

// allNetworks reads the networks, disabled ones included, up to
// maxSummaryPages pages, and returns them with the number there are.
func (t *tools) allNetworks(ctx context.Context) ([]db.Network, int64, error) {
	var all []db.Network
	for page := 1; ; page++ {
		q := url.Values{
			"show_inactive": {"true"}, "page": {strconv.Itoa(page)}, keyPageSize: {strconv.Itoa(maxPageSize)},
		}
		var block struct {
			Data       []db.Network            `json:"data"`
			Pagination handlers.PaginationInfo `json:"pagination"`
		}
		if err := t.c.get(ctx, "/networks", q, &block); err != nil {
			return nil, 0, err
		}
		all = append(all, block.Data...)
		if page >= block.Pagination.TotalPages || page == maxSummaryPages {
			return all, block.Pagination.TotalItems, nil
		}
	}
}

// inventorySummary is get_network_summary without a network.
func (t *tools) inventorySummary(ctx context.Context) (*mcp.CallToolResult, any, error) {
	var stats handlers.StatsSummaryResponse
	if err := t.c.get(ctx, "/stats/summary", nil, &stats); err != nil {
		return nil, nil, err
	}
	for i := range stats.HostsByOSFamily {
		stats.HostsByOSFamily[i].Family = clean(stats.HostsByOSFamily[i].Family)
	}
	networks, totalNetworks, err := t.allNetworks(ctx)
	if err != nil {
		return nil, nil, err
	}
	type networkText struct {
		Name string `json:"name"`
	}
	type network struct {
		ID           string       `json:"id"`
		CIDR         string       `json:"cidr"`
		IsActive     bool         `json:"is_active"`
		UserSupplied *networkText `json:"user_supplied,omitempty"`
	}
	nets := make([]network, 0, len(networks))
	for i := range networks {
		n := &networks[i]
		row := network{ID: n.ID.String(), CIDR: n.CIDR.String(), IsActive: n.IsActive}
		if name := clean(n.Name); name != "" {
			row.UserSupplied = &networkText{Name: name}
		}
		nets = append(nets, row)
	}
	return result(struct {
		HostsByStatus     map[string]int             `json:"hosts_by_status"`
		HostsByDeviceType []handlers.DeviceTypeCount `json:"hosts_by_device_type"`
		HostsByOSFamily   []handlers.OSFamilyCount   `json:"hosts_by_os_family"`
		Networks          []network                  `json:"networks"`
		TotalNetworks     int64                      `json:"total_networks"`
		NetworksTruncated bool                       `json:"networks_truncated"`
		Hint              string                     `json:"hint"`
	}{stats.HostsByStatus, stats.HostsByDeviceType, stats.HostsByOSFamily, nets,
		totalNetworks, int64(len(nets)) < totalNetworks,
		"Pass a network's CIDR as network for its own distribution."}, true)
}
