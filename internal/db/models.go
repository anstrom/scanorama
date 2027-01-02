package db

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"net"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/anstrom/scanorama/internal/devicetype"
)

// NetworkAddr wraps net.IPNet to implement PostgreSQL CIDR type.
type NetworkAddr struct {
	net.IPNet
}

// Scan implements sql.Scanner for PostgreSQL CIDR type.
func (n *NetworkAddr) Scan(value interface{}) error {
	if value == nil {
		return nil
	}

	switch v := value.(type) {
	case string:
		_, ipnet, err := net.ParseCIDR(v)
		if err != nil {
			return fmt.Errorf("failed to parse CIDR: %w", err)
		}
		n.IPNet = *ipnet
		return nil
	case []byte:
		_, ipnet, err := net.ParseCIDR(string(v))
		if err != nil {
			return fmt.Errorf("failed to parse CIDR: %w", err)
		}
		n.IPNet = *ipnet
		return nil
	default:
		return fmt.Errorf("cannot scan %T into NetworkAddr", value)
	}
}

// Value implements driver.Valuer for PostgreSQL CIDR type.
func (n NetworkAddr) Value() (driver.Value, error) {
	if len(n.IP) == 0 {
		return nil, nil
	}
	return n.IPNet.String(), nil
}

// String returns the CIDR notation string.
func (n NetworkAddr) String() string {
	return n.IPNet.String()
}

// MarshalJSON implements json.Marshaler for NetworkAddr, encoding as a CIDR string.
func (n NetworkAddr) MarshalJSON() ([]byte, error) {
	if len(n.IP) == 0 {
		return nil, nil
	}
	return json.Marshal(n.IPNet.String())
}

// UnmarshalJSON implements json.Unmarshaler for NetworkAddr, decoding from a CIDR string.
func (n *NetworkAddr) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return fmt.Errorf("NetworkAddr.UnmarshalJSON: expected a string, got: %w", err)
	}
	_, ipnet, err := net.ParseCIDR(s)
	if err != nil {
		return fmt.Errorf("NetworkAddr.UnmarshalJSON: failed to parse CIDR %q: %w", s, err)
	}
	n.IPNet = *ipnet
	return nil
}

// IPAddr wraps net.IP to implement PostgreSQL INET type.
type IPAddr struct {
	net.IP
}

// Scan implements sql.Scanner for PostgreSQL INET type.
func (ip *IPAddr) Scan(value interface{}) error {
	if value == nil {
		return nil
	}

	switch v := value.(type) {
	case string:
		parsed := net.ParseIP(v)
		if parsed == nil {
			return fmt.Errorf("failed to parse IP address: %s", v)
		}
		ip.IP = parsed
		return nil
	case []byte:
		parsed := net.ParseIP(string(v))
		if parsed == nil {
			return fmt.Errorf("failed to parse IP address: %s", string(v))
		}
		ip.IP = parsed
		return nil
	default:
		return fmt.Errorf("cannot scan %T into IPAddr", value)
	}
}

// Value implements driver.Valuer for PostgreSQL INET type.
func (ip IPAddr) Value() (driver.Value, error) {
	if ip.IP == nil {
		return nil, nil
	}
	return ip.IP.String(), nil
}

// String returns the IP address string.
func (ip IPAddr) String() string {
	if ip.IP == nil {
		return ""
	}
	return ip.IP.String()
}

// MACAddr wraps net.HardwareAddr to implement PostgreSQL MACADDR type.
type MACAddr struct {
	net.HardwareAddr
}

// Scan implements sql.Scanner for PostgreSQL MACADDR type.
func (mac *MACAddr) Scan(value interface{}) error {
	if value == nil {
		return nil
	}

	switch v := value.(type) {
	case string:
		hw, err := net.ParseMAC(v)
		if err != nil {
			return fmt.Errorf("failed to parse MAC address: %w", err)
		}
		mac.HardwareAddr = hw
		return nil
	case []byte:
		hw, err := net.ParseMAC(string(v))
		if err != nil {
			return fmt.Errorf("failed to parse MAC address: %w", err)
		}
		mac.HardwareAddr = hw
		return nil
	default:
		return fmt.Errorf("cannot scan %T into MACAddr", value)
	}
}

// Value implements driver.Valuer for PostgreSQL MACADDR type.
func (mac MACAddr) Value() (driver.Value, error) {
	if mac.HardwareAddr == nil {
		return nil, nil
	}
	return mac.HardwareAddr.String(), nil
}

// String returns the MAC address string.
func (mac MACAddr) String() string {
	if mac.HardwareAddr == nil {
		return ""
	}
	return mac.HardwareAddr.String()
}

// MarshalText encodes the address in its usual text form, so JSON carries
// "aa:bb:cc:dd:ee:ff" and not the embedded byte slice.
func (mac MACAddr) MarshalText() ([]byte, error) {
	return []byte(mac.String()), nil
}

// UnmarshalText parses the text form; an empty value clears the address.
func (mac *MACAddr) UnmarshalText(text []byte) error {
	if len(text) == 0 {
		mac.HardwareAddr = nil
		return nil
	}
	hw, err := net.ParseMAC(string(text))
	if err != nil {
		return fmt.Errorf("parsing MAC address %q: %w", text, err)
	}
	mac.HardwareAddr = hw
	return nil
}

// JSONB wraps json.RawMessage for PostgreSQL JSONB type.
type JSONB json.RawMessage

// Scan implements sql.Scanner for PostgreSQL JSONB type.
// When the pq driver uses binary wire protocol for a JSONB column it prepends a
// one-byte version marker (0x01) before the JSON text.  We strip that prefix
// so callers always receive well-formed JSON bytes.  If the resulting bytes are
// not valid JSON (e.g. the column contains unexpected binary data), Scan stores
// nil rather than propagating garbage that would later cause MarshalJSON to fail.
func (j *JSONB) Scan(value interface{}) error {
	if value == nil {
		*j = nil
		return nil
	}

	var raw []byte
	switch v := value.(type) {
	case []byte:
		// Make a copy so we don't hold a reference to the driver-owned buffer.
		raw = make([]byte, len(v))
		copy(raw, v)
	case string:
		raw = []byte(v)
	default:
		return fmt.Errorf("cannot scan %T into JSONB", value)
	}

	// PostgreSQL JSONB binary format: first byte is version 0x01 followed by
	// JSON text.  Strip the version byte when present.
	if len(raw) > 1 && raw[0] == 0x01 {
		raw = raw[1:]
	}

	if !json.Valid(raw) {
		*j = nil
		return nil
	}

	*j = JSONB(raw)
	return nil
}

// Value implements driver.Valuer for PostgreSQL JSONB type.
// Returning a string (not []byte) ensures pq uses the text wire protocol when
// binding this value as a query parameter.  This prevents pq from encoding the
// value as a PostgreSQL bytea in binary mode, which would corrupt the stored
// JSONB data.
func (j JSONB) Value() (driver.Value, error) {
	if j == nil {
		return nil, nil
	}
	return string(j), nil
}

// String returns the JSON string.
func (j JSONB) String() string {
	return string(j)
}

// MarshalJSON implements json.Marshaler.
func (j JSONB) MarshalJSON() ([]byte, error) {
	if j == nil {
		return []byte("null"), nil
	}
	return []byte(j), nil
}

// UnmarshalJSON implements json.Unmarshaler.
func (j *JSONB) UnmarshalJSON(data []byte) error {
	*j = JSONB(data)
	return nil
}

// DiscoveryJob represents a network discovery job.
type DiscoveryJob struct {
	ID              uuid.UUID   `db:"id" json:"id"`
	NetworkID       *uuid.UUID  `db:"network_id" json:"network_id,omitempty"`
	Network         NetworkAddr `db:"network" json:"network"`
	Method          string      `db:"method" json:"method"`
	StartedAt       *time.Time  `db:"started_at" json:"started_at,omitempty"`
	CompletedAt     *time.Time  `db:"completed_at" json:"completed_at,omitempty"`
	HostsDiscovered int         `db:"hosts_discovered" json:"hosts_discovered"`
	HostsResponsive int         `db:"hosts_responsive" json:"hosts_responsive"`
	Status          string      `db:"status" json:"status"`
	CreatedAt       time.Time   `db:"created_at" json:"created_at"`
	UpdatedAt       time.Time   `db:"updated_at" json:"updated_at"`
	// ErrorMessage says why a failed job failed; nil for other jobs.
	ErrorMessage *string `db:"error_message" json:"error_message,omitempty"`
	// Unprivileged is set when nmap ran without raw sockets, so the run sent
	// TCP connect probes only and collected no MAC addresses.
	Unprivileged bool `db:"unprivileged" json:"unprivileged"`
	// Remote is set when another machine ran the sweep with its own nmap and
	// sent the report here (scanorama discover --local).
	Remote bool `db:"remote" json:"remote"`
}

// Stopped reports whether a user stopped the discovery. It is stored as
// failed; the recorded reason tells it apart from a failure.
func (j *DiscoveryJob) Stopped() bool {
	return j.Status == DiscoveryJobStatusFailed && j.ErrorMessage != nil && *j.ErrorMessage == DiscoveryStoppedByUser
}

// ScanProfile represents a scanning profile configuration.
type ScanProfile struct {
	ID          string         `db:"id" json:"id"`
	Name        string         `db:"name" json:"name"`
	Description string         `db:"description" json:"description"`
	OSFamily    pq.StringArray `db:"os_family" json:"os_family"`
	OSPattern   pq.StringArray `db:"os_pattern" json:"os_pattern"`
	Ports       string         `db:"ports" json:"ports"`
	ScanType    string         `db:"scan_type" json:"scan_type"`
	Timing      string         `db:"timing" json:"timing"`
	Scripts     pq.StringArray `db:"scripts" json:"scripts"`
	Options     JSONB          `db:"options" json:"options"`
	Priority    int            `db:"priority" json:"priority"`
	BuiltIn     bool           `db:"built_in" json:"built_in"`
	CreatedAt   time.Time      `db:"created_at" json:"created_at"`
	UpdatedAt   time.Time      `db:"updated_at" json:"updated_at"`
	// UsageCount and LastUsed are not columns on scan_profiles. ProfileRepository.ListProfiles
	// fills them from scan_jobs; other readers leave them zero/nil.
	UsageCount int        `db:"-" json:"usage_count"`
	LastUsed   *time.Time `db:"-" json:"last_used,omitempty"`
}

// ScheduledJob represents a scheduled scanning or discovery job.
type ScheduledJob struct {
	ID                  uuid.UUID  `db:"id" json:"id"`
	Name                string     `db:"name" json:"name"`
	Type                string     `db:"type" json:"type"` // 'discovery' or 'scan'
	CronExpression      string     `db:"cron_expression" json:"cron_expression"`
	Config              JSONB      `db:"config" json:"config"`
	Enabled             bool       `db:"enabled" json:"enabled"`
	LastRun             *time.Time `db:"last_run" json:"last_run,omitempty"`
	NextRun             *time.Time `db:"next_run" json:"next_run,omitempty"`
	CreatedAt           time.Time  `db:"created_at" json:"created_at"`
	LastRunDurationMs   *int       `db:"last_run_duration_ms" json:"last_run_duration_ms,omitempty"`
	LastRunStatus       *string    `db:"last_run_status" json:"last_run_status,omitempty"`
	ConsecutiveFailures *int       `db:"consecutive_failures" json:"consecutive_failures,omitempty"`
	MaxFailures         *int       `db:"max_failures" json:"max_failures,omitempty"`
}

// ScanJob represents a scan job execution.
type ScanJob struct {
	ID               uuid.UUID  `db:"id" json:"id"`
	NetworkID        *uuid.UUID `db:"network_id" json:"network_id,omitempty"`
	ProfileID        *string    `db:"profile_id" json:"profile_id,omitempty"`
	Status           string     `db:"status" json:"status"`
	StartedAt        *time.Time `db:"started_at" json:"started_at,omitempty"`
	CompletedAt      *time.Time `db:"completed_at" json:"completed_at,omitempty"`
	ErrorMessage     *string    `db:"error_message" json:"error_message,omitempty"`
	ScanStats        JSONB      `db:"scan_stats" json:"scan_stats,omitempty"`
	CreatedAt        time.Time  `db:"created_at" json:"created_at"`
	ProgressPercent  *int       `db:"progress_percent" json:"progress_percent,omitempty"`
	TimeoutAt        *time.Time `db:"timeout_at" json:"timeout_at,omitempty"`
	ExecutionDetails JSONB      `db:"execution_details" json:"execution_details,omitempty"`
	WorkerID         *string    `db:"worker_id" json:"worker_id,omitempty"`
	CreatedBy        *string    `db:"created_by" json:"created_by,omitempty"`
	Source           *string    `db:"source" json:"source,omitempty"`
	QueuedAt         *time.Time `db:"queued_at" json:"queued_at,omitempty"`
	ResultsPurgedAt  *time.Time `db:"results_purged_at" json:"-"`
	SmartStage       *string    `db:"smart_stage" json:"-"`
	StageVariant     *string    `db:"stage_variant" json:"-"`
	StageAddress     *string    `db:"stage_address" json:"-"`
	AddressPeriod    *int64     `db:"address_period" json:"-"`
	StagePorts       *string    `db:"stage_ports" json:"-"`
	SmartScanID      *uuid.UUID `db:"smart_scan_id" json:"-"`
	StartedBy        *Starter   `db:"started_by" json:"-"`
}

// OSFingerprint represents OS detection information.
type OSFingerprint struct {
	Family     string                 `json:"family"`     // "windows", "linux", "macos", "freebsd", etc.
	Name       string                 `json:"name"`       // "Windows Server 2019", "Ubuntu 22.04", etc.
	Version    string                 `json:"version"`    // "10.0.17763", "22.04.1", etc.
	Confidence int                    `json:"confidence"` // 0-100 confidence score
	Method     string                 `json:"method"`     // "tcp_fingerprint", "banner", "ttl_analysis"
	Details    map[string]interface{} `json:"details"`    // Additional OS-specific data
}

// PortInfo holds the latest known state for a single (port, protocol) pair on a host.
// It is computed from port_scans using DISTINCT ON so it always reflects the most
// recent scan observation, not a historical snapshot.
type PortInfo struct {
	Port     int       `json:"port"`
	Protocol string    `json:"protocol"`
	State    string    `json:"state"`
	Service  string    `json:"service,omitempty"`
	LastSeen time.Time `json:"last_seen"`
}

// Host represents a discovered host.
type Host struct {
	// Device is present only on grouped inventory views, never on scan inputs.
	Device               *Device                          `db:"-" json:"-"`
	NameDecidedAt        time.Time                        `db:"-" json:"-"`
	PlatformCertificates []devicetype.PlatformCertificate `db:"-" json:"-"`
	ID                   uuid.UUID                        `db:"id" json:"id"`
	IPAddress            IPAddr                           `db:"ip_address" json:"ip_address"`
	Hostname             *string                          `db:"hostname" json:"hostname,omitempty"`
	MACAddress           *MACAddr                         `db:"mac_address" json:"mac_address,omitempty"`
	// MACSource says how MACAddress was learned: MACSourceInterface on the scanner itself, MACSourceARP on its
	// segment, MACSourceRouterARP from a gateway's ARP table; nil for MACs
	// stored before sources were recorded, which were all seen locally.
	MACSource    *string    `db:"mac_source" json:"mac_source,omitempty"`
	Vendor       *string    `db:"vendor" json:"vendor,omitempty"`
	OSFamily     *string    `db:"os_family" json:"os_family,omitempty"`
	OSName       *string    `db:"os_name" json:"os_name,omitempty"`
	OSVersion    *string    `db:"os_version" json:"os_version,omitempty"`
	OSConfidence *int       `db:"os_confidence" json:"os_confidence,omitempty"`
	OSDetectedAt *time.Time `db:"os_detected_at" json:"os_detected_at,omitempty"`
	OSMethod     *string    `db:"os_method" json:"os_method,omitempty"`
	OSDetails    JSONB      `db:"os_details" json:"os_details,omitempty"`
	// OSSource is "manual" when a user set the OS and "confirmed" when a user
	// confirmed the detected one; scans keep both. It is "detected" or nil when it comes from scans.
	OSSource          *string    `db:"os_source" json:"os_source,omitempty"`
	DiscoveryMethod   *string    `db:"discovery_method" json:"discovery_method,omitempty"`
	ResponseTimeMS    *int       `db:"response_time_ms" json:"response_time_ms,omitempty"`
	DiscoveryCount    int        `db:"discovery_count" json:"discovery_count"`
	IgnoreScanning    bool       `db:"ignore_scanning" json:"ignore_scanning"`
	FirstSeen         time.Time  `db:"first_seen" json:"first_seen"`
	LastSeen          time.Time  `db:"last_seen" json:"last_seen"`
	Status            string     `db:"status" json:"status"`
	StatusChangedAt   *time.Time `db:"status_changed_at" json:"status_changed_at,omitempty"`
	PreviousStatus    *string    `db:"previous_status" json:"previous_status,omitempty"`
	TimeoutCount      int        `db:"timeout_count" json:"timeout_count"`
	LastTimeoutAt     *time.Time `db:"last_timeout_at" json:"-"`
	ResponseTimeMinMS *int       `db:"response_time_min_ms" json:"response_time_min_ms,omitempty"`
	ResponseTimeMaxMS *int       `db:"response_time_max_ms" json:"response_time_max_ms,omitempty"`
	ResponseTimeAvgMS *int       `db:"response_time_avg_ms" json:"response_time_avg_ms,omitempty"`
	// The measured response times behind the average; see responseTimeStatsSQL.
	ResponseTimeCount int   `db:"response_time_count" json:"-"`
	ResponseTimeSumMS int64 `db:"response_time_sum_ms" json:"-"`
	// ExcludeScheduledScans skips only scheduler-selected work.
	ExcludeScheduledScans bool    `db:"exclude_scheduled_scans" json:"exclude_scheduled_scans"`
	IsVIP                 bool    `db:"is_vip" json:"is_vip"`
	VIPOrigin             string  `db:"vip_origin" json:"vip_origin,omitempty"`
	KubernetesRole        string  `db:"kubernetes_role" json:"kubernetes_role,omitempty"`
	VIPReason             *string `db:"vip_reason" json:"vip_reason,omitempty"`
	VIPHint               string  `db:"-" json:"vip_hint,omitempty"`
	// PendingMACConflicts counts unresolved reports on a list row.
	PendingMACConflicts int `db:"-" json:"pending_mac_conflicts,omitempty"`
	// IPVacated is true when another host took over this host's last known IP.
	IPVacated bool `db:"ip_vacated" json:"ip_vacated"`
	// Tags is the list of user-defined labels assigned to this host.
	// Populated from the hosts.tags column (TEXT[] array).
	// pq.StringArray implements sql.Scanner for PostgreSQL TEXT[] values.
	Tags pq.StringArray `db:"tags" json:"tags,omitempty"`
	// KnowledgeScore is a 0-100 integer indicating how much is known about this
	// host. Recomputed by the knowledge service after each enrichment pass.
	KnowledgeScore int `db:"-" json:"knowledge_score"`
	// Computed from port_scans — latest known state per (port, protocol).
	// Ports holds the full PortInfo for every distinct (port, protocol) seen.
	// OpenPorts counts the (port, protocol) pairs whose latest state is open.
	// ObservedPorts counts every distinct (port, protocol) pair ever seen,
	// whatever its latest state, so OpenPorts <= ObservedPorts.
	Ports          []PortInfo `db:"-" json:"-"`
	OpenPorts      int        `db:"-" json:"-"`
	ObservedPorts  int        `db:"-" json:"-"`
	ScanDurationMs *int       `db:"-" json:"-"`
	ScanPortCount  *int       `db:"-" json:"-"`
	SlowScan       bool       `db:"-" json:"-"`
	ScanCount      int        `db:"-" json:"-"`
	// Groups the host belongs to. Populated by GetHost (detail view only, not list).
	Groups []HostGroupSummary `db:"-" json:"groups,omitempty"`
	// MDNSName is the most recently resolved mDNS .local name for this host/IP.
	MDNSName *string `db:"mdns_name" json:"mdns_name,omitempty"`
	// Hardware identifier and optional OS version from mDNS TXT records.
	MDNSModel      *string `db:"mdns_model" json:"mdns_model,omitempty"`
	MDNSOSXVersion *string `db:"mdns_osxvers" json:"mdns_osxvers,omitempty"`
	// DNSZoneNames are the forward names (A, AAAA and CNAME records) synced DNS
	// zones give the host. Populated by ListHosts only, for display names.
	DNSZoneNames []HostDNSZoneName `db:"-" json:"-"`
	// SNMPName is the sysName SNMP reported for the host, nil without one.
	// Populated by ListHosts only, for display names.
	SNMPName *HostSNMPName `db:"-" json:"-"`
	// CertDNSNames are the host's certificate names that DNS resolves to it,
	// direct names first. Populated by ListHosts only, for display names.
	CertDNSNames []string `db:"-" json:"-"`
	// PTRNames are the names in the host's stored PTR records, in name order.
	// Populated by ListHosts and ListHostIdentities only, for display names.
	PTRNames []string `db:"-" json:"-"`
	// CustomName is a user-defined display-name override. When non-null it wins
	// over any auto-discovered candidate in display_name resolution. Enrichers
	// never write this column; only the Identity tab's custom-name input does.
	CustomName *string `db:"custom_name" json:"custom_name,omitempty"`
	// HostnameSource tags the provenance of Hostname: one of
	// manual|ptr|mdns|snmp|cert. NULL means unknown/legacy.
	HostnameSource *string `db:"hostname_source" json:"hostname_source,omitempty"`
	// Notes holds free-form user notes for the host. NULL means no notes.
	Notes *string `db:"notes" json:"notes,omitempty"`
	// HardwareOverride is independent of the device type. A nil override
	// lets the classifier use the current observations on each inventory read.
	HardwareOverride *string `db:"hardware_override" json:"-"`
	// SharedMAC indicates another active, non-VIP host uses the same network interface.
	SharedMAC bool `db:"-" json:"-"`
	// OpenPortKeys holds the port/protocol pairs that are open now (current_ports in
	// migration 102) and were found so in the observation window, for what is inferred
	// from them. Ports is the history.
	OpenPortKeys []string `db:"-" json:"-"`
	// CurrentMDNSName is the mDNS name that may identify the host now (see
	// HostPlatform.MDNSName). MDNSName is for display.
	CurrentMDNSName    string             `db:"-" json:"-"`
	DeviceReportedName DeviceReportedName `db:"-" json:"-"`
	// CurrentOSFamily is the resolved family for hardware and platform hints.
	CurrentOSFamily string `db:"-" json:"-"`
	// DeviceType is the kind of device (see internal/devicetype). NULL means
	// the host has not been classified yet.
	DeviceType *string `db:"device_type" json:"device_type,omitempty"`
	// DeviceTypeSource is "inferred" (classifier), "confirmed" (inferred, and a
	// user agreed) or "manual" (user).
	DeviceTypeSource *string `db:"device_type_source" json:"device_type_source,omitempty"`
	// DeviceTypeConfidence is the classifier's 0-100 score; NULL for manual.
	DeviceTypeConfidence *int `db:"device_type_confidence" json:"device_type_confidence,omitempty"`
	// DeviceTypeEvidence is the JSON array of devicetype.Evidence behind an
	// inferred type; NULL for manual and not yet classified hosts.
	DeviceTypeEvidence JSONB `db:"device_type_evidence" json:"device_type_evidence,omitempty"`
	// When the host last answered a sweep or a scan, and the latest time it was
	// seen without that (see host_observation.go). Internal to the duplicates
	// list. GetByIP loads these fields but they stay out of host JSON.
	LastObservedAt       *time.Time `db:"last_observed_at" json:"-"`
	LastUnobservedSeenAt *time.Time `db:"last_unobserved_seen_at" json:"-"`
	// When a scan last stored port results for the host, and how many ports
	// it probed (nil when not recorded). See RecordPortScan.
	LastPortScanAt    *time.Time `db:"last_port_scan_at" json:"-"`
	LastPortScanPorts *int       `db:"last_port_scan_ports" json:"-"`
}

// GetOSFingerprint returns the OS fingerprint information, or nil when the
// host has no OS family: NULL, or the empty string older versions stored.
func (h *Host) GetOSFingerprint() *OSFingerprint {
	if h.OSFamily == nil || *h.OSFamily == "" {
		return nil
	}

	fp := &OSFingerprint{
		Family:     *h.OSFamily,
		Confidence: 0,
		Method:     "unknown",
	}

	if h.OSName != nil {
		fp.Name = *h.OSName
	}
	if h.OSVersion != nil {
		fp.Version = *h.OSVersion
	}
	if h.OSConfidence != nil {
		fp.Confidence = *h.OSConfidence
	}
	if h.OSMethod != nil {
		fp.Method = *h.OSMethod
	}

	// Parse details from JSONB
	if len(h.OSDetails) > 0 {
		var details map[string]interface{}
		if err := json.Unmarshal([]byte(h.OSDetails), &details); err == nil {
			fp.Details = details
		}
	}

	return fp
}

// SetOSFingerprint updates the host with OS fingerprint information.
func (h *Host) SetOSFingerprint(fp *OSFingerprint) error {
	if fp == nil {
		return nil
	}

	h.OSFamily = &fp.Family
	h.OSName = &fp.Name
	h.OSVersion = &fp.Version
	h.OSConfidence = &fp.Confidence
	h.OSMethod = &fp.Method
	now := time.Now()
	h.OSDetectedAt = &now

	if fp.Details != nil {
		detailsJSON, err := json.Marshal(fp.Details)
		if err != nil {
			return fmt.Errorf("failed to marshal OS details: %w", err)
		}
		h.OSDetails = JSONB(detailsJSON)
	}

	return nil
}

// PortScan represents a port scan result.
type PortScan struct {
	ID             uuid.UUID `db:"id" json:"id"`
	JobID          uuid.UUID `db:"job_id" json:"job_id"`
	HostID         uuid.UUID `db:"host_id" json:"host_id"`
	Port           int       `db:"port" json:"port"`
	Protocol       string    `db:"protocol" json:"protocol"`
	State          string    `db:"state" json:"state"`
	ServiceName    *string   `db:"service_name" json:"service_name,omitempty"`
	ServiceMethod  string    `db:"service_method" json:"-"`
	ServiceTLS     bool      `db:"service_tls" json:"-"`
	ServiceOS      string    `db:"service_os" json:"-"`
	ServiceCPEs    []string  `db:"service_cpes" json:"-"`
	ServiceVersion *string   `db:"service_version" json:"service_version,omitempty"`
	ServiceProduct *string   `db:"service_product" json:"service_product,omitempty"`
	Banner         *string   `db:"banner" json:"banner,omitempty"`
	ScannedAt      time.Time `db:"scanned_at" json:"scanned_at"`
	ScanDurationMs *int      `db:"scan_duration_ms" json:"scan_duration_ms,omitempty"`
}

// Service represents detailed service detection.
type Service struct {
	ID          uuid.UUID `db:"id" json:"id"`
	PortScanID  uuid.UUID `db:"port_scan_id" json:"port_scan_id"`
	ServiceType *string   `db:"service_type" json:"service_type,omitempty"`
	Version     *string   `db:"version" json:"version,omitempty"`
	CPE         *string   `db:"cpe" json:"cpe,omitempty"`
	Confidence  *int      `db:"confidence" json:"confidence,omitempty"`
	Details     JSONB     `db:"details" json:"details,omitempty"`
	DetectedAt  time.Time `db:"detected_at" json:"detected_at"`
}

// DiffHost is a lightweight host snapshot used in discovery diff results.
type DiffHost struct {
	ID        uuid.UUID `db:"id"              json:"id"`
	IPAddress string    `db:"ip_address"      json:"ip_address"`
	HostName
	// Hostname is the stored hostname, which may not be the display name.
	Hostname       *string   `db:"hostname"        json:"hostname,omitempty"`
	Status         string    `db:"status"          json:"status"`
	PreviousStatus *string   `db:"previous_status" json:"previous_status,omitempty"`
	Vendor         *string   `db:"vendor"          json:"vendor,omitempty"`
	MACAddress     *string   `db:"mac_address"     json:"mac_address,omitempty"`
	LastSeen       time.Time `db:"last_seen"       json:"last_seen"`
	FirstSeen      time.Time `db:"first_seen"      json:"first_seen"`
}

// DiscoveryDiff summarizes what changed during a single discovery run.
type DiscoveryDiff struct {
	JobID          uuid.UUID  `json:"job_id"`
	NewHosts       []DiffHost `json:"new_hosts"`
	GoneHosts      []DiffHost `json:"gone_hosts"`
	ChangedHosts   []DiffHost `json:"changed_hosts"`
	UnchangedCount int        `json:"unchanged_count"`
}

// DiscoveryCompareDiff summarizes what changed between two discovery runs.
type DiscoveryCompareDiff struct {
	RunAID         uuid.UUID  `json:"run_a_id"`
	RunBID         uuid.UUID  `json:"run_b_id"`
	NewHosts       []DiffHost `json:"new_hosts"`
	GoneHosts      []DiffHost `json:"gone_hosts"`
	ChangedHosts   []DiffHost `json:"changed_hosts"`
	UnchangedCount int        `json:"unchanged_count"`
}

// hosts.mac_source values.
const (
	// MACSourceARP is a MAC seen on the scanner's own segment (ARP or ND).
	MACSourceARP = "arp"
	// MACSourceInterface is a MAC read from the scanner's own network interface.
	MACSourceInterface = "interface"
	// MACSourceRouterARP is a MAC read from a gateway's ARP table over SNMP.
	MACSourceRouterARP = "arp_router"
)

// Network represents a network configured for discovery and scanning.
type Network struct {
	ID                  uuid.UUID   `db:"id" json:"id"`
	Name                string      `db:"name" json:"name"`
	CIDR                NetworkAddr `db:"cidr" json:"cidr"`
	Description         *string     `db:"description" json:"description,omitempty"`
	DiscoveryMethod     string      `db:"discovery_method" json:"discovery_method" enums:"ping,tcp,arp,icmp,dns"`
	IsActive            bool        `db:"is_active" json:"is_active"`
	ScanEnabled         bool        `db:"scan_enabled" json:"scan_enabled"`
	ScanIntervalSeconds int         `db:"scan_interval_seconds" json:"scan_interval_seconds"`
	ScanPorts           string      `db:"scan_ports" json:"scan_ports"`
	// ScanType is the scan type used when this network is scanned.
	ScanType string `db:"scan_type" json:"scan_type"`
	// GatewayIP is the router whose SNMP ARP table supplies MAC addresses for
	// hosts on this network; omitted when none is configured.
	GatewayIP       *IPAddr    `db:"gateway_ip" json:"gateway_ip,omitempty"`
	LastDiscovery   *time.Time `db:"last_discovery" json:"last_discovery,omitempty"`
	LastScan        *time.Time `db:"last_scan" json:"last_scan,omitempty"`
	HostCount       int        `db:"host_count" json:"host_count"`
	ActiveHostCount int        `db:"active_host_count" json:"active_host_count"`
	CreatedAt       time.Time  `db:"created_at" json:"created_at"`
	UpdatedAt       time.Time  `db:"updated_at" json:"updated_at"`
	CreatedBy       *string    `db:"created_by" json:"created_by,omitempty"`
	ModifiedBy      *string    `db:"modified_by" json:"modified_by,omitempty"`
}

// NetworkExclusion represents an IP exclusion rule for networks.
type NetworkExclusion struct {
	ID           uuid.UUID  `db:"id" json:"id"`
	NetworkID    *uuid.UUID `db:"network_id" json:"network_id,omitempty"` // NULL for global exclusions
	ExcludedCIDR string     `db:"excluded_cidr" json:"excluded_cidr"`
	Reason       *string    `db:"reason" json:"reason,omitempty"`
	Enabled      bool       `db:"enabled" json:"enabled"`
	CreatedAt    time.Time  `db:"created_at" json:"created_at"`
	UpdatedAt    time.Time  `db:"updated_at" json:"updated_at"`
	CreatedBy    *string    `db:"created_by" json:"created_by,omitempty"`
}

// HostGroupSummary is a lightweight representation of a group embedded in host responses.
type HostGroupSummary struct {
	ID    uuid.UUID `json:"id"`
	Name  string    `json:"name"`
	Color string    `json:"color,omitempty"`
}

// HostGroup is the full host group record returned by group endpoints.
type HostGroup struct {
	ID          uuid.UUID `json:"id"                    db:"id"`
	Name        string    `json:"name"                  db:"name"`
	Description string    `json:"description"           db:"description"`
	FilterRule  JSONB     `json:"filter_rule,omitempty" db:"filter_rule" swaggertype:"object"`
	Color       string    `json:"color,omitempty"       db:"color"`
	MemberCount int       `json:"member_count"          db:"-"` // computed via COUNT JOIN
	CreatedAt   time.Time `json:"created_at"            db:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"            db:"updated_at"`
}

// ScanJobStatus constants.
const (
	ScanJobStatusPending   = "pending"
	ScanJobStatusRunning   = "running"
	ScanJobStatusCompleted = "completed"
	ScanJobStatusFailed    = "failed"
)

// DiscoveryJobStatus constants.
const (
	DiscoveryJobStatusPending   = "pending"
	DiscoveryJobStatusRunning   = "running"
	DiscoveryJobStatusCompleted = "completed"
	DiscoveryJobStatusFailed    = "failed"
)

// ScheduledJobType constants.
const (
	ScheduledJobTypeDiscovery = "discovery"
	ScheduledJobTypeScan      = "scan"
	ScheduledJobTypeSmartScan = "smart_scan"
)

// ScanSource constants describe what triggered a scan job.
const (
	ScanSourceAPI       = "api"       // triggered by a user via the API
	ScanSourceAuto      = "auto"      // triggered by post-scan auto-progression
	ScanSourceScheduled = "scheduled" // triggered by the cron scheduler
	// ScanSourceRemote is a scan another machine ran with its own nmap and
	// sent here as a report (scanorama scan --local).
	ScanSourceRemote = "remote"
)

// Discovery method names. Networks, discovery jobs, discovery schedules and
// the discovery engine all use this one set.
const (
	DiscoveryMethodPing = "ping"
	DiscoveryMethodTCP  = "tcp"
	DiscoveryMethodARP  = "arp"
	DiscoveryMethodICMP = "icmp"
	DiscoveryMethodDNS  = "dns"
)

// DiscoveryMethods lists the canonical discovery method names.
var DiscoveryMethods = []string{
	DiscoveryMethodPing, DiscoveryMethodTCP, DiscoveryMethodARP, DiscoveryMethodICMP, DiscoveryMethodDNS,
}

// discoveryMethodAliases maps older spellings onto canonical names, so stored
// data and existing clients keep working. The discovery API called tcp
// "tcp_connect" before the names were unified (#1282).
var discoveryMethodAliases = map[string]string{
	"tcp_connect": DiscoveryMethodTCP,
}

// NormalizeDiscoveryMethod returns the canonical name for method, mapping an
// alias such as tcp_connect onto tcp. ok is false for an unknown method.
func NormalizeDiscoveryMethod(method string) (canonical string, ok bool) {
	if alias, found := discoveryMethodAliases[method]; found {
		return alias, true
	}
	if slices.Contains(DiscoveryMethods, method) {
		return method, true
	}
	return "", false
}

// DiscoveryJobMethod resolves a new job's method after any network default
// has been applied. Historical observations must never inherit this default.
func DiscoveryJobMethod(method string) (string, error) {
	if method == "" {
		return DiscoveryMethodTCP, nil
	}
	canonical, ok := NormalizeDiscoveryMethod(method)
	if !ok {
		return "", fmt.Errorf("invalid discovery method %q: expected ping, tcp, arp, icmp or dns", method)
	}
	return canonical, nil
}

// ScanTiming constants.
const (
	ScanTimingParanoid   = "paranoid"
	ScanTimingPolite     = "polite"
	ScanTimingNormal     = "normal"
	ScanTimingAggressive = "aggressive"
	ScanTimingInsane     = "insane"
)

// HostStatus constants.
const (
	HostStatusUp      = "up"
	HostStatusDown    = "down"
	HostStatusUnknown = "unknown"
	HostStatusGone    = "gone"
)

// HostStatuses lists the values of hosts.status, the ones hosts can be
// filtered by.
var HostStatuses = []string{HostStatusUp, HostStatusDown, HostStatusUnknown, HostStatusGone}

// PortState constants.
const (
	PortStateOpen     = "open"
	PortStateClosed   = "closed"
	PortStateFiltered = "filtered"
	PortStateUnknown  = "unknown"
)

// ScanType constants.
const (
	ScanTypeConnect       = "connect"
	ScanTypeSYN           = "syn"
	ScanTypeACK           = "ack"
	ScanTypeUDP           = "udp"
	ScanTypeAggressive    = "aggressive"
	ScanTypeComprehensive = "comprehensive"
)

// Protocol constants.
const (
	ProtocolTCP = "tcp"
	ProtocolUDP = "udp"
)

// DNSRecord represents one resolved DNS record for a host.
type DNSRecord struct {
	ID         uuid.UUID `db:"id"          json:"id"`
	HostID     uuid.UUID `db:"host_id"     json:"host_id"`
	RecordType string    `db:"record_type" json:"record_type" enums:"A,AAAA,PTR,CNAME,MX,TXT,SRV"`
	Value      string    `db:"value"       json:"value"`
	TTL        *int      `db:"ttl"         json:"ttl,omitempty"`
	ResolvedAt time.Time `db:"resolved_at" json:"resolved_at"`
}

// HostHistoryEvent constants.
const (
	HostEventDiscovered   = "discovered"
	HostEventStatusChange = "status_change"
	HostEventPortsChanged = "ports_changed"
	HostEventServiceFound = "service_found"
)

// PortDefinition is a curated port/protocol entry with service metadata.
type PortDefinition struct {
	Port        int      `db:"port"        json:"port"`
	Protocol    string   `db:"protocol"    json:"protocol"`
	Service     string   `db:"service"     json:"service"`
	Description string   `db:"description" json:"description,omitempty"`
	Category    string   `db:"category"    json:"category,omitempty"`
	OSFamilies  []string `db:"os_families" json:"os_families"`
	IsStandard  bool     `db:"is_standard" json:"is_standard"`
}

// PortFilters holds query parameters for listing port definitions.
type PortFilters struct {
	Search     string
	Category   string
	Protocol   string
	IsStandard *bool
	SortBy     string
	SortOrder  string
}

// Certificate is a TLS certificate record captured from a host/port.
type Certificate struct {
	SubjectOrganizations []string   `json:"subject_organizations,omitempty"`
	SubjectUnits         []string   `json:"subject_units,omitempty"`
	ID                   uuid.UUID  `db:"id"           json:"id"`
	HostID               uuid.UUID  `db:"host_id"      json:"host_id"`
	Port                 int        `db:"port"         json:"port"`
	SubjectCN            *string    `db:"subject_cn"   json:"subject_cn,omitempty"`
	SANs                 []string   `db:"sans"         json:"sans,omitempty"`
	Issuer               *string    `db:"issuer"       json:"issuer,omitempty"`
	NotBefore            *time.Time `db:"not_before"   json:"not_before,omitempty"`
	NotAfter             *time.Time `db:"not_after"    json:"not_after,omitempty"`
	KeyType              *string    `db:"key_type"     json:"key_type,omitempty"`
	TLSVersion           *string    `db:"tls_version"  json:"tls_version,omitempty"`
	CipherSuite          *string    `db:"cipher_suite" json:"cipher_suite,omitempty"`
	RawBanner            *string    `db:"raw_banner"   json:"raw_banner,omitempty"`
	ScannedAt            time.Time  `db:"scanned_at"   json:"scanned_at"`
	// Fingerprint is the SHA-256 of the certificate in hex, "" when the reader
	// did not see the certificate itself. Queries leave it empty.
	Fingerprint    string   `db:"-" json:"-"`
	IPSANs         []net.IP `db:"-" json:"-"`
	AuthorityKeyID string   `db:"-" json:"-"`
	// Read says where and when a write's values were read. Queries leave it empty.
	Read EvidenceRead `db:"-" json:"-"`
	// DNSNames are the CN and SANs that resolve to the host's address,
	// direct names before CNAME aliases. Empty until DNSCheckedAt is set.
	DNSNames []string `db:"dns_names" json:"dns_names,omitempty"`
	// DNSCheckedAt is when the names were last looked up; nil when the
	// certificate's current names have not been looked up yet.
	DNSCheckedAt *time.Time `db:"dns_checked_at" json:"dns_checked_at,omitempty"`
}

// PortBanner is a raw service banner captured from a host/port.
type PortBanner struct {
	ID                uuid.UUID `db:"id"                     json:"id"`
	HostID            uuid.UUID `db:"host_id"                json:"host_id"`
	Port              int       `db:"port"                   json:"port"`
	Protocol          string    `db:"protocol"               json:"protocol" enums:"tcp,udp"`
	RawBanner         *string   `db:"raw_banner"             json:"raw_banner,omitempty"`
	Service           *string   `db:"service"                json:"service,omitempty"`
	ServiceGuessed    bool      `db:"service_guessed"        json:"-"` // Service is a port-catalog guess
	Version           *string   `db:"version"                json:"version,omitempty"`
	HTTPTitle         *string   `db:"http_title"             json:"http_title,omitempty"`
	SSHKeyFingerprint *string   `db:"ssh_key_fingerprint"    json:"ssh_key_fingerprint,omitempty"`
	HTTPStatusCode    *int16    `db:"http_status_code"       json:"http_status_code,omitempty"`
	HTTPRedirect      *string   `db:"http_redirect"          json:"http_redirect,omitempty"`
	// HTTPResponseHeaders is a JSON object of header name to value.
	//nolint:lll // struct tags
	HTTPResponseHeaders JSONB     `db:"http_response_headers"  json:"http_response_headers,omitempty" swaggertype:"object"`
	ScannedAt           time.Time `db:"scanned_at"             json:"scanned_at"`
	ExtendedProbeDone   bool      `db:"extended_probe_done"    json:"-"`
	// Read says where and when a write's values were read. Queries leave it empty.
	Read EvidenceRead `db:"-" json:"-"`
}

// SNMPInterface describes a single network interface collected via SNMP.
type SNMPInterface struct {
	Name        string `json:"name,omitempty"`
	AdminStatus string `json:"admin_status,omitempty"`
	Status      string `json:"status,omitempty"`
	Speed       uint   `json:"speed_mbps,omitempty"`
	MAC         string `json:"mac,omitempty"`
	RxBytes     uint64 `json:"rx_bytes,omitempty"`
	TxBytes     uint64 `json:"tx_bytes,omitempty"`
}

// HostSNMPData holds SNMP data collected from a network device.
type HostSNMPData struct {
	HostID   uuid.UUID `db:"host_id"      json:"host_id"`
	SysName  *string   `db:"sys_name"     json:"sys_name,omitempty"`
	SysDescr *string   `db:"sys_descr"    json:"sys_descr,omitempty"`
	// SysObjectID is the vendor's object identifier, e.g. ".1.3.6.1.4.1.9.1.1208".
	SysObjectID *string `db:"sys_object_id" json:"sys_object_id,omitempty"`
	SysLocation *string `db:"sys_location" json:"sys_location,omitempty"`
	SysContact  *string `db:"sys_contact"  json:"sys_contact,omitempty"`
	SysUptime   *int64  `db:"sys_uptime"   json:"sys_uptime_cs,omitempty"`
	IfCount     *int    `db:"if_count"     json:"if_count,omitempty"`
	// Interfaces is a JSON array of SNMPInterface.
	Interfaces  JSONB     `db:"interfaces"   json:"interfaces,omitempty" swaggertype:"array,object"`
	Community   *string   `db:"community"    json:"-"`
	CollectedAt time.Time `db:"collected_at" json:"collected_at"`
	// Read says when and from whom the data was read (see EvidenceRead).
	Read EvidenceRead `db:"-" json:"-"`
}

// HostSNMPName is the sysName SNMP reported for a host.
type HostSNMPName struct {
	SysName     string
	CollectedAt time.Time
}
