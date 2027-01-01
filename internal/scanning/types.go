package scanning

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/localiface"
	"github.com/anstrom/scanorama/internal/nmapexec"
)

const (
	// Port validation constants.
	expectedPortRangeParts = 2

	opValidateConfig = "validate config"
)

// ExecError represents error types for scan operations.
type ExecError struct {
	Op   string // Operation that failed
	Err  error  // Original error
	Host string // Host where the error occurred, if applicable
	Port uint16 // Port where the error occurred, if applicable
}

func (e *ExecError) Error() string {
	if e.Host != "" && e.Port > 0 {
		return fmt.Sprintf("%s failed for %s:%d: %v", e.Op, e.Host, e.Port, e.Err)
	}
	if e.Host != "" {
		return fmt.Sprintf("%s failed for %s: %v", e.Op, e.Host, e.Err)
	}
	return fmt.Sprintf("%s failed: %v", e.Op, e.Err)
}

func (e *ExecError) Unwrap() error {
	return e.Err
}

// ScanConfig represents the configuration for a network scan.
type ScanConfig struct {
	smart             db.StageKey
	waitForTCPRecheck func(context.Context, time.Duration) error
	smartRunID        *uuid.UUID
	smartRunStage     string
	smartRunPlugin    string
	localInterfaces   localiface.List // test override for the scanner's own interfaces
	// Probes is provided by the local application, never by a report or
	// profile. A nil engine leaves existing enrichment unchanged.
	Probes *probe.Engine `json:"-" yaml:"-"`
	// Targets is a list of targets to scan (IPs, hostnames, CIDR ranges)
	Targets []string
	// TargetHostIDs binds selected IPs to their owners. Other targets are address scans.
	TargetHostIDs map[string]uuid.UUID
	// Exclusions are addresses and CIDR ranges nmap must skip (--exclude).
	// RunScanWithContext fills it from the stored network exclusions when it
	// has a database.
	Exclusions []string
	// Ports specifies which ports to scan (e.g., "80,443" or "1-1000").
	// Empty means nmap's default: the 1000 most common TCP ports.
	Ports string
	// ScanType determines the type of scan: "connect", "syn", "ack", "udp", "aggressive", or "comprehensive"
	ScanType string
	// Timing sets the nmap timing template explicitly: "paranoid", "polite", "normal", "aggressive", "insane".
	// When set, this takes precedence over any timing derived from TimeoutSec.
	Timing string
	// OSDetection enables nmap OS fingerprinting (-O)
	OSDetection bool
	// TimeoutSec specifies scan timeout in seconds (0 = default timeout)
	TimeoutSec int
	// Concurrency specifies the number of concurrent scans (0 = auto)
	Concurrency int
	// RetryCount specifies the number of retry attempts for failed scans
	RetryCount int
	// RetryDelay specifies the delay between retries
	RetryDelay time.Duration
	// ScanID is the UUID of the existing scan_jobs row that triggered this scan.
	// When set, storeScanResults reuses this ID so that port_scans rows are
	// linked to the same UUID exposed to the API client via GetScanResults.
	// When nil a fresh UUID is generated (scheduler path).
	ScanID *uuid.UUID
	// Source records what started the scan (db.ScanSource*) on a scan job
	// created after the run. Empty leaves it unrecorded.
	Source string
	// Name is the name stored for a scan job created after the run (ScanID
	// nil); empty names it after its targets.
	Name string
	// NetworkID is the network the scan was run for. A scan job created
	// after the run (ScanID nil) is linked to it; when nil it is linked to
	// the most specific registered network containing the first target.
	NetworkID *uuid.UUID
	// SNMPCommunity is the SNMPv2c community string used during post-scan SNMP
	// enrichment on a host eligible to receive credentials. When empty, the
	// global credential or "public" is used.
	SNMPCommunity string
	snmpPort      uint16 // zero uses the standard SNMP service port
	// ProbeIdentitySNMP explicitly probes the identity scan's target via SNMP.
	ProbeIdentitySNMP bool
	// explicitIdentityRefresh is set only for the per-host refresh action.
	explicitIdentityRefresh bool
	// Scripts are NSE script names or categories passed to --script.
	Scripts []string
	// ServiceDetection adds -sV for scan types that don't already include it.
	ServiceDetection bool
	// UDPScan adds -sU for TCP scan types whose port spec has no U: ports.
	// The connect scan cannot run -sU, so it ignores this.
	UDPScan bool
	// DefaultScripts adds -sC for scan types that don't already include it.
	DefaultScripts bool
	// MaxRetries caps port-probe retransmissions (--max-retries); nil leaves
	// nmap's default.
	MaxRetries *int
	// MaxRatePPS caps packets per second (--max-rate); 0 means no cap.
	MaxRatePPS int
	// HostTimeout limits nmap's work on one host. Zero uses the scan deadline.
	HostTimeout time.Duration
	// ScanDelay waits between probes (--scan-delay); 0 means none.
	ScanDelay time.Duration
}

// Validate checks if the scan configuration is valid.
func (c *ScanConfig) Validate() error {
	if len(c.Targets) == 0 {
		return &ExecError{Op: opValidateConfig, Err: fmt.Errorf("no targets specified")}
	}
	validScanTypes := map[string]bool{
		scanTypeConnect:       true,
		scanTypeSYN:           true,
		scanTypeACK:           true,
		scanTypeUDP:           true,
		scanTypeAggressive:    true,
		scanTypeComprehensive: true,
	}
	if !validScanTypes[c.ScanType] {
		return &ExecError{Op: opValidateConfig, Err: fmt.Errorf("invalid scan type: %s", c.ScanType)}
	}

	if err := c.validateTargets(); err != nil {
		return err
	}
	if c.Ports == "" {
		return nil // nmap's default port set
	}
	if err := c.validatePorts(); err != nil {
		return err
	}
	return ValidatePortSpecForScan(c.ScanType, c.Ports)
}

// MaxTargetHostBits is the maximum address space of a single CIDR target.
const MaxTargetHostBits = 16

// validateTargets also rejects flags for callers that bypass the API.
func (c *ScanConfig) validateTargets() error {
	for _, target := range c.Targets {
		if err := nmapexec.RejectZoneID(target); err != nil {
			return errors.NewScanError(errors.CodeValidation, err.Error())
		}
		if strings.HasPrefix(strings.TrimSpace(target), "-") {
			return &ExecError{
				Op:  opValidateConfig,
				Err: fmt.Errorf("invalid target %q: targets must not start with '-'", target),
			}
		}
		if err := validateIPv6Size(target); err != nil {
			return errors.NewScanError(errors.CodeValidation, err.Error())
		}
	}
	return nil
}

// validatePorts validates the port specification.
// Supports nmap mixed-protocol syntax e.g. "T:22,80,U:53,161".
func (c *ScanConfig) validatePorts() error {
	parts := strings.Split(c.Ports, ",")
	for _, part := range parts {
		if err := c.validatePortPart(part); err != nil {
			return err
		}
	}
	return nil
}

// validatePortPart validates a single port or port range, stripping any
// leading protocol prefix (T: or U:) before parsing.
func (c *ScanConfig) validatePortPart(part string) error {
	// Spaces around an entry are allowed, also before its prefix: "T:22, U:53".
	// Empty entries pass here; buildScanOptions drops them.
	part = strings.TrimSpace(part)
	// Strip nmap protocol prefixes T: and U:
	for _, prefix := range []string{"T:", "U:", "t:", "u:"} {
		if strings.HasPrefix(part, prefix) {
			part = part[len(prefix):]
			break
		}
	}
	// A prefix-only token (e.g. bare "T:") after stripping is empty — skip it.
	if part == "" {
		return nil
	}
	// nmap refuses a "+", which strconv.Atoi would take.
	if strings.Contains(part, "+") {
		return &ExecError{Op: opValidateConfig, Err: fmt.Errorf("invalid port: %s", part)}
	}
	if strings.Contains(part, "-") {
		return c.validatePortRange(part)
	}
	return c.validateSinglePort(part)
}

// validatePortRange validates a port range (e.g., "80-100").
func (c *ScanConfig) validatePortRange(part string) error {
	rangeParts := strings.Split(part, "-")
	if len(rangeParts) != expectedPortRangeParts {
		return &ExecError{Op: opValidateConfig, Err: fmt.Errorf("invalid port range format: %s", part)}
	}

	start, err := strconv.Atoi(strings.TrimSpace(rangeParts[0]))
	if err != nil {
		return &ExecError{Op: opValidateConfig, Err: fmt.Errorf("invalid start port: %s", rangeParts[0])}
	}
	end, err := strconv.Atoi(strings.TrimSpace(rangeParts[1]))
	if err != nil {
		return &ExecError{Op: opValidateConfig, Err: fmt.Errorf("invalid end port: %s", rangeParts[1])}
	}

	if start < 0 || start > 65535 || end < 0 || end > 65535 {
		return &ExecError{
			Op:  opValidateConfig,
			Err: fmt.Errorf("invalid port range: %s (must be 0-65535)", part),
		}
	}
	if start > end {
		return &ExecError{
			Op:  opValidateConfig,
			Err: fmt.Errorf("invalid port range: start port must be less than end port"),
		}
	}
	return nil
}

// validateSinglePort validates a single port.
func (c *ScanConfig) validateSinglePort(part string) error {
	port, err := strconv.Atoi(strings.TrimSpace(part))
	if err != nil {
		return &ExecError{Op: opValidateConfig, Err: fmt.Errorf("invalid port: %s", part)}
	}
	if port < 0 || port > 65535 {
		return &ExecError{Op: opValidateConfig, Err: fmt.Errorf("invalid port: %d (must be 0-65535)", port)}
	}
	return nil
}

// ScanResult contains the complete results of a network scan.
type ScanResult struct {
	// Hosts contains all scanned hosts and their findings
	Hosts []Host
	// Stats contains summary statistics about the scan
	Stats HostStats
	// StartTime is when the scan started
	StartTime time.Time
	// timeUnknown says that an imported report did not tell when nmap ran.
	// StartTime then only serves the scan job.
	timeUnknown bool
	// EndTime is when the scan completed
	EndTime time.Time
	// Duration is how long the scan took
	Duration time.Duration
	// Error is any error that occurred during the scan
	Error error
	// NmapVersion is the version of the nmap that ran the scan, from its
	// XML report ("7.94SVN"); empty when the report does not say.
	NmapVersion string
	// SkippedTargets are targets skipped before or during the scan.
	SkippedTargets nmapexec.Skipped
	// adhocJobID is the scan job a scan without a ScanID is stored under,
	// set when that job is first built.
	adhocJobID        uuid.UUID
	bulkTCPRefusals   *bulkTCPRefusals
	ownershipSnapshot string
	// remote says another machine ran the scan (see db.HostRepository.ForRemoteScan).
	remote bool
}

// NewScanResult creates a new scan result with the current time as start time.
func NewScanResult() *ScanResult {
	return &ScanResult{
		StartTime: time.Now(),
		Hosts:     make([]Host, 0),
	}
}

// Complete marks the scan as complete and calculates duration.
func (r *ScanResult) Complete() {
	r.EndTime = time.Now()
	r.Duration = r.EndTime.Sub(r.StartTime)
}

// Host represents a scanned host and its findings.
type Host struct {
	// Address is the IP address or hostname of the scanned host
	Address string
	// Hostname is the DNS name used as the scan target, if any (type="user" from
	// nmap's <hostnames> element), else the name in the address's PTR record.
	Hostname string
	// hostnameFromPTR is whether Hostname is the PTR name.
	hostnameFromPTR bool
	// targetName keeps nmap's exact user-supplied name before normalization.
	targetName string
	// MACAddress is the MAC nmap saw answer or the MAC of the local interface
	// that held the address during the scan.
	MACAddress        string
	localInterfaceMAC bool
	// Status indicates whether the host is "up" or "down"
	Status string
	// Ports contains information about all scanned ports
	Ports []Port
	// folded holds the ports nmap summarized instead of listing in Ports.
	folded          []foldedPorts
	tcpRefusals     []int
	skipTCPRefusals bool
	tcpRecheck      *tcpRecheckReply
	// pluginPorts marks endpoints whose summarized closures matter
	// even before the first plugin observation has been written.
	pluginPorts   []probe.Endpoint
	storeCoverage bool
	timedOut      bool
	// OSName is the detected operating system name, if available
	OSName string
	// OSFamily is the normalized operating system family, one of the
	// OSFamily* constants (e.g. "Linux", "Embedded").
	OSFamily string
	// OSRawFamily, OSVendor and OSDeviceClass are nmap's osclass family,
	// vendor and type ("2-Series", "Crestron", "specialized") before
	// normalization. They are stored in hosts.os_details.
	OSRawFamily   string
	OSVendor      string
	OSDeviceClass string
	// ambiguousClasses holds all candidate classes for conflicting OS families.
	ambiguousClasses []osClassDetails
	tiedNames        []string
	smbOS            string
	smbFamily        string
	// OSMethod says how the OS was detected: "nmap" or "smb".
	OSMethod string
	// OSPortEvidence is whether nmap had an open and a closed TCP port for
	// OS detection; nil when nmap reported no OS match.
	OSPortEvidence *bool
	// OSVersion is the detected operating system version, if available
	OSVersion string
	// OSAccuracy is the confidence percentage (0-100) of the OS detection
	OSAccuracy int
	// observedAt is when nmap was done with this host, in whole seconds; zero
	// when nmap did not report it.
	observedAt time.Time
	// answeredAt is the time stored as the observation of a host the scan
	// found up, set by markAnswerTimes; zero stores none.
	answeredAt time.Time
	// startedAt is when nmap started with this host, in whole seconds; zero when
	// nmap did not report it. readAt is the time stored with what its scripts
	// read, set by markAnswerTimes: they read it no earlier.
	startedAt, readAt time.Time
	ownershipSnapshot string
	selectedHost      uuid.UUID
	// remote says another machine ran the scan, copied from the ScanResult.
	remote bool
	// late says that the host is known more recently than this report of it, so only
	// its ports are stored.
	late bool
	// ScanDurationMs is the wall-clock milliseconds nmap spent scanning this
	// host, derived from the per-host start/end timestamps in the XML output.
	// Nil when nmap did not report per-host timing (e.g. the host was down).
	ScanDurationMs *int
	// PortCount includes summarized ports missing from Ports.
	PortCount int
	// SMBHostname is the hostname reported by the smb-os-discovery or nbstat NSE script.
	SMBHostname string
	// SMBDomain is the domain or workgroup from the smb-os-discovery NSE script.
	SMBDomain string
}

// NSECertData holds SSL certificate fields extracted from the ssl-cert NSE script.
type NSECertData struct {
	SubjectOrganizations []string
	SubjectUnits         []string
	IPSANs               []net.IP
	AuthorityKeyID       string
	SubjectCN            string
	SANs                 []string
	Issuer               string
	NotBefore            time.Time
	NotAfter             time.Time
	KeyType              string
	// Fingerprint is the SHA-256 of the certificate in hex, "" when unknown.
	Fingerprint string
}

// NSEData holds parsed output from NSE scripts for a single port.
type NSEData struct {
	// Banner is the raw service banner from the `banner` NSE script.
	Banner string
	// HTTPTitle is the page title from the `http-title` NSE script.
	HTTPTitle string
	// titleURL is where nmap found HTTPTitle after a redirect, "" without one.
	titleURL string
	// SSHKeyFingerprint is the key fingerprint from the `ssh-hostkey` NSE script.
	SSHKeyFingerprint string
	// SSLCert holds structured TLS certificate data from the `ssl-cert` NSE script.
	SSLCert *NSECertData
}

func (n *NSEData) isEmpty() bool {
	return n.Banner == "" && n.HTTPTitle == "" && n.SSHKeyFingerprint == "" && n.SSLCert == nil
}

// Port represents the scan results for a single port.
type Port struct {
	// Number is the port number (1-65535)
	Number uint16
	// Protocol is the transport protocol ("tcp" or "udp")
	Protocol string
	// State is the normalized open, closed, filtered, or unknown state.
	State string
	// openOrFiltered preserves nmap's uncertainty for enrichment decisions only.
	openOrFiltered bool
	// serviceTLS preserves nmap's tunnel="ssl" for banner enrichment.
	serviceTLS  bool
	nmapDetails *nmapPortDetails
	// Service is the name nmap reported, if any.
	Service string
	// Version is the version of the detected service, if available
	Version string
	// ServiceInfo contains additional service details, if available
	ServiceInfo string
	// NSE holds structured output from NSE scripts, if any were run for this port.
	NSE *NSEData
}

// HostStats contains summary statistics about a network scan.
type HostStats struct {
	// Up is the number of hosts that were up
	Up int
	// Down is the number of hosts that were down
	Down int
	// Total is the total number of hosts scanned
	Total int
}
