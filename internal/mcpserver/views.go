package mcpserver

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/anstrom/scanorama/internal/api/handlers"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/osfamily"
)

// Shapes the tools return. Fields scanorama computes (IDs, addresses, the
// MAC vendor, types, families, counts, ports) sit at the top level; text a
// device chose sits in an "untrusted" object, and text written through the
// API (custom names, notes, tags, override reasons) in a "user_supplied"
// object (see untrustedNotice).

// hostSummary is one host in a list or a write result.
type hostSummary struct {
	Addresses           []addressView             `json:"addresses,omitempty"`
	OSApplicability     string                    `json:"os_applicability,omitempty"`
	PendingMACConflicts int                       `json:"pending_mac_conflicts,omitempty"`
	PlatformHints       []devicetype.PlatformHint `json:"platform_hints,omitempty"`

	ID                   string     `json:"id"`
	IPAddress            string     `json:"ip_address"`
	MACAddress           string     `json:"mac_address,omitempty"`
	Vendor               string     `json:"vendor,omitempty"`
	Status               string     `json:"status"`
	IPVacated            bool       `json:"ip_vacated"` // another host holds ip_address now; scans are refused
	Hardware             string     `json:"hardware,omitempty"`
	HardwareSource       string     `json:"hardware_source,omitempty"`
	HardwareConfidence   *int       `json:"hardware_confidence,omitempty"`
	DeviceType           string     `json:"device_type"`
	DeviceTypeSource     string     `json:"device_type_source,omitempty"`
	DeviceTypeConfidence *int       `json:"device_type_confidence,omitempty"`
	OpenPorts            int        `json:"open_ports"`
	LastSeen             *time.Time `json:"last_seen,omitempty"`
	// UserSupplied holds what users and assistants wrote through the API.
	UserSupplied *userSupplied `json:"user_supplied,omitempty"`
	// Untrusted holds the names and OS strings a device reported.
	Untrusted *untrustedHost `json:"untrusted,omitempty"`
}

// userSupplied is text written through the API. It may repeat device text
// someone copied, so it is reported apart from what scanorama computed.
type userSupplied struct {
	CustomName       string   `json:"custom_name,omitempty"`
	DeviceTypeReason string   `json:"device_type_reason,omitempty"`
	Tags             []string `json:"tags,omitempty"`
	Notes            string   `json:"notes,omitempty"`
	Groups           []string `json:"groups,omitempty"`
	VIPReason        string   `json:"vip_reason,omitempty"`
}

// untrustedHost includes device text and the mixed sources of identity labels.
type untrustedHost struct {
	LinkedHosts []handlers.HostLink `json:"linked_hosts,omitempty"`
	identityView
	UnrecognizedMDNSTypes []string `json:"unrecognized_mdns_types,omitempty"`

	Hostname          string          `json:"hostname,omitempty"`
	DisplayName       string          `json:"display_name,omitempty"`
	DisplayNameSource string          `json:"display_name_source,omitempty"`
	MDNSModel         string          `json:"mdns_model,omitempty"`
	NameCandidates    []nameCandidate `json:"name_candidates,omitempty"`
	DNSRecords        []dnsRecord     `json:"dns_records,omitempty"`
	Banners           []banner        `json:"banners,omitempty"`
	Certificates      []certificate   `json:"tls_certificates,omitempty"`
	SNMP              *snmpData       `json:"snmp,omitempty"`
}

type nameCandidate struct {
	Name   string `json:"name"`
	Source string `json:"source"`
}

type dnsRecord struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

type banner struct {
	Port         int    `json:"port"`
	Protocol     string `json:"protocol"`
	Service      string `json:"service,omitempty"`
	Version      string `json:"version,omitempty"`
	HTTPTitle    string `json:"http_title,omitempty"`
	HTTPStatus   *int16 `json:"http_status,omitempty"`
	HTTPRedirect string `json:"http_redirect,omitempty"`
	HTTPServer   string `json:"http_server_header,omitempty"`
	RawBanner    string `json:"raw_banner,omitempty"`
}

type certificate struct {
	Port      int      `json:"port"`
	SubjectCN string   `json:"subject_cn,omitempty"`
	SANs      []string `json:"sans,omitempty"`
	Issuer    string   `json:"issuer,omitempty"`
}

type snmpData struct {
	SysName     string `json:"sys_name,omitempty"`
	SysDescr    string `json:"sys_descr,omitempty"`
	SysObjectID string `json:"sys_object_id,omitempty"`
	SysLocation string `json:"sys_location,omitempty"`
	SysContact  string `json:"sys_contact,omitempty"`
}

// hostDetail is everything get_host returns.
type hostDetail struct {
	hostSummary
	// IsVIP marks a floating address, whose MAC may change at a failover.
	IsVIP              bool       `json:"is_vip,omitempty"`
	VIPOrigin          string     `json:"vip_origin,omitempty"`
	KubernetesRole     string     `json:"kubernetes_role,omitempty"`
	FirstSeen          time.Time  `json:"first_seen"`
	IgnoreScanning     bool       `json:"ignore_scanning"`
	KnowledgeScore     int        `json:"knowledge_score"`
	HardwareEvidence   []evidence `json:"hardware_evidence,omitempty"`
	DeviceTypeEvidence []evidence `json:"device_type_evidence,omitempty"`
	// OpenPortList lists the open ports with nmap's service name.
	OpenPortList []string `json:"open_port_list"`
	// OtherObservedPorts counts ports seen closed or filtered.
	OtherObservedPorts int          `json:"other_observed_ports"`
	RecentScans        []scanResult `json:"recent_scans"`
}

// evidence is one classifier signal. Its detail is in Untrusted unless the
// source is in generatedEvidence.
type evidence struct {
	Source    string             `json:"source"`
	Points    int                `json:"points"`
	Detail    string             `json:"detail,omitempty"`
	Untrusted *untrustedEvidence `json:"untrusted,omitempty"`
}

type untrustedEvidence struct {
	Detail string `json:"detail"`
}

// generatedEvidence lists the evidence sources whose detail scanorama
// generates itself. Add a source only when no part of its detail can come from
// a device or a user; every other source is reported as untrusted.
var generatedEvidence = map[devicetype.EvidenceSource]bool{
	devicetype.EvidenceMACPrefix:    true, // normalized prefix from the built-in list
	devicetype.EvidenceVendor:       true, // the registry's vendor for the MAC address
	devicetype.EvidencePort:         true, // port number and protocol, a rule table key
	devicetype.EvidencePortCategory: true, // a rule table key
	devicetype.EvidenceClosedPort:   true, // a constant
	devicetype.EvidenceStructured:   true, // reviewed source and rule IDs only
	devicetype.EvidenceNamePort:     true, // generated text and a validated port key
	devicetype.EvidenceOpenWrt:      true, // a constant
	devicetype.EvidenceCertIssuer:   true, // catalog name only
}

func evidenceViews(entries []handlers.DeviceTypeEvidenceResponse) []evidence {
	if len(entries) == 0 {
		return nil
	}
	out := make([]evidence, 0, len(entries))
	for _, e := range entries {
		out = append(out, evidenceView(e))
	}
	return out
}

// evidenceView places an evidence entry's detail by its source.
func evidenceView(e handlers.DeviceTypeEvidenceResponse) evidence {
	ev := evidence{Source: e.Source, Points: e.Points}
	if e.Source == string(devicetype.EvidenceOSGuess) {
		if family, ok := osfamily.Known(e.Detail); ok {
			ev.Detail = family
		}
	} else if generatedEvidence[devicetype.EvidenceSource(e.Source)] {
		ev.Detail = clean(e.Detail)
	} else {
		ev.Untrusted = &untrustedEvidence{Detail: clean(e.Detail)}
	}
	return ev
}

type scanResult struct {
	ID          string     `json:"id"`
	Status      string     `json:"status"`
	ScanType    string     `json:"scan_type"`
	CreatedAt   time.Time  `json:"created_at"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
	OpenPorts   *int       `json:"open_ports,omitempty"`
}

func summarize(h *handlers.HostResponse) hostSummary {
	return summarizeWithLimit(h, summarySoftwareLimit)
}

func summarizeWithLimit(h *handlers.HostResponse, limit int) hostSummary {
	s := hostSummary{
		Addresses:            addressViews(h),
		OSApplicability:      h.OSApplicability,
		PendingMACConflicts:  h.PendingMACConflicts,
		ID:                   h.ID,
		IPAddress:            h.IPAddress,
		MACAddress:           h.MACAddress,
		Vendor:               h.Vendor,
		Status:               h.Status,
		IPVacated:            h.IPVacated,
		PlatformHints:        h.PlatformHints,
		Hardware:             h.Hardware,
		HardwareSource:       h.HardwareSource,
		HardwareConfidence:   h.HardwareConfidence,
		DeviceType:           h.DeviceType,
		DeviceTypeSource:     h.DeviceTypeSource,
		DeviceTypeConfidence: h.DeviceTypeConfidence,
		OpenPorts:            h.OpenPorts,
		LastSeen:             h.LastSeen,
	}
	us := &userSupplied{
		CustomName:       cleanPtr(h.CustomName),
		DeviceTypeReason: clean(h.DeviceTypeReason),
		Tags:             cleanAll(h.Tags),
	}
	if h.DisplayNameSource == sourceCustom && len(h.Addresses) > 0 {
		us.CustomName = clean(h.DisplayName)
	}
	if us.CustomName != "" || us.DeviceTypeReason != "" || len(us.Tags) > 0 {
		s.UserSupplied = us
	}
	u := &untrustedHost{identityView: inventoryView(h.Identity, limit), Hostname: clean(h.Hostname)}
	// A custom name is the user's, shown in user_supplied; an IP is no name.
	if h.DisplayNameSource != sourceCustom && h.DisplayNameSource != "ip" {
		u.DisplayName = clean(h.DisplayName)
		u.DisplayNameSource = h.DisplayNameSource
	}
	if u.Identity != nil || u.Hostname != "" || u.DisplayName != "" {
		s.Untrusted = u
	}
	return s
}

func detail(h *handlers.HostResponse, scans []handlers.ScanResponse) hostDetail {
	d := hostDetail{
		hostSummary:        summarizeWithLimit(h, len(h.Identity.Software)),
		HardwareEvidence:   evidenceViews(h.HardwareEvidence),
		DeviceTypeEvidence: evidenceViews(h.DeviceTypeEvidence),
		IsVIP:              h.IsVIP,
		VIPOrigin:          h.VIPOrigin,
		KubernetesRole:     h.KubernetesRole,
		FirstSeen:          h.FirstSeen,
		IgnoreScanning:     h.IgnoreScanning,
		KnowledgeScore:     h.KnowledgeScore,
		OpenPortList:       make([]string, 0, len(h.Ports)),
		RecentScans:        make([]scanResult, 0, len(scans)),
	}
	us := d.UserSupplied
	if us == nil {
		us = &userSupplied{}
	}
	us.Notes = cleanN(h.Notes, maxNotesOutputRunes)
	for _, g := range h.Groups {
		if name := clean(g.Name); name != "" {
			us.Groups = append(us.Groups, name)
		}
	}
	// A reason left on a host no longer marked as a VIP says nothing.
	if h.IsVIP {
		us.VIPReason = cleanPtr(h.VIPReason)
	}
	if us.Notes != "" || len(us.Groups) > 0 || us.VIPReason != "" {
		d.UserSupplied = us
	}
	for _, p := range h.Ports {
		if p.State == "open" {
			d.OpenPortList = append(d.OpenPortList, portLabel(p))
		} else {
			d.OtherObservedPorts++
		}
	}
	for i := range scans {
		sc := &scans[i]
		d.RecentScans = append(d.RecentScans, scanResult{
			ID: sc.ID.String(), Status: sc.Status, ScanType: sc.ScanType,
			CreatedAt: sc.CreatedAt, CompletedAt: sc.EndTime, OpenPorts: sc.OpenPorts,
		})
	}

	u := d.Untrusted
	if u == nil {
		u = &untrustedHost{}
	}
	u.MDNSModel = cleanPtr(h.MDNSModel)
	if h.LinkedHosts != nil {
		for _, peer := range *h.LinkedHosts {
			peer.DisplayName = clean(peer.DisplayName)
			u.LinkedHosts = append(u.LinkedHosts, peer)
		}
	}
	u.UnrecognizedMDNSTypes = cleanAll(h.UnrecognizedMDNSTypes)
	u.NameCandidates = nameCandidates(h.NameCandidates)
	for _, r := range h.DNSRecords {
		u.DNSRecords = append(u.DNSRecords, dnsRecord{Type: r.RecordType, Value: clean(r.Value)})
	}
	u.Banners = banners(h.Banners)
	u.Certificates = certificates(h.Certificates)
	u.SNMP = snmp(h.SNMPData)
	d.Untrusted = u
	return d
}

// portLabel reads "22/tcp ssh", or "22/tcp" without a service name.
func portLabel(p db.PortInfo) string {
	label := fmt.Sprintf("%d/%s", p.Port, p.Protocol)
	if service := clean(p.Service); service != "" {
		label += " " + service
	}
	return label
}

func nameCandidates(in []handlers.NameCandidateResponse) []nameCandidate {
	var out []nameCandidate
	for _, c := range in {
		if c.Source == sourceCustom {
			continue
		}
		if name := clean(c.Name); name != "" {
			out = append(out, nameCandidate{Name: name, Source: c.Source})
		}
	}
	return out
}

func banners(in []*db.PortBanner) []banner {
	var out []banner
	for _, b := range in {
		if b == nil {
			continue
		}
		out = append(out, banner{
			Port:         b.Port,
			Protocol:     b.Protocol,
			Service:      cleanPtr(b.Service),
			Version:      cleanPtr(b.Version),
			HTTPTitle:    cleanPtr(b.HTTPTitle),
			HTTPStatus:   b.HTTPStatusCode,
			HTTPRedirect: cleanPtr(b.HTTPRedirect),
			HTTPServer:   clean(serverHeader(b.HTTPResponseHeaders)),
			RawBanner:    cleanPtr(b.RawBanner),
		})
	}
	return out
}

// serverHeader reads the Server header from a banner's stored headers.
func serverHeader(raw db.JSONB) string {
	if len(raw) == 0 {
		return ""
	}
	var headers map[string]any
	if err := json.Unmarshal(raw, &headers); err != nil {
		return ""
	}
	for k, v := range headers {
		if strings.EqualFold(k, "server") {
			if s, ok := v.(string); ok {
				return s
			}
		}
	}
	return ""
}

func certificates(in []*db.Certificate) []certificate {
	var out []certificate
	for _, c := range in {
		if c == nil {
			continue
		}
		out = append(out, certificate{
			Port: c.Port, SubjectCN: cleanPtr(c.SubjectCN), SANs: cleanAll(c.SANs), Issuer: cleanPtr(c.Issuer),
		})
	}
	return out
}

func snmp(in *db.HostSNMPData) *snmpData {
	if in == nil {
		return nil
	}
	s := &snmpData{
		SysName:     cleanPtr(in.SysName),
		SysDescr:    cleanPtr(in.SysDescr),
		SysObjectID: cleanPtr(in.SysObjectID),
		SysLocation: cleanPtr(in.SysLocation),
		SysContact:  cleanPtr(in.SysContact),
	}
	if *s == (snmpData{}) {
		return nil
	}
	return s
}
