// Package discovery provides network discovery functionality using nmap.
// This package handles host discovery operations and integrates with the
// database for proper target generation and result storage.
package discovery

import (
	"context"
	"database/sql"
	stderrors "errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/Ullaakut/nmap/v3"
	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	internaldns "github.com/anstrom/scanorama/internal/dns"
	"github.com/anstrom/scanorama/internal/nmapexec"
)

const (
	defaultConcurrency    = 10
	defaultTimeoutSeconds = 60
	maxNetworkSizeBits    = 16
	retryInterval         = 5 * time.Second
	ciConsistencyDelay    = 1 * time.Second
	nullValue             = "NULL"
	// maxTimeout is a hard ceiling on one nmap discovery run; nmap is killed
	// and the job fails when it is reached. At T3/T4 a /16 ping sweep fits well
	// inside it, but very large TCP or OS-detection sweeps may not.
	maxTimeout            = 300 * time.Second
	minTimeout            = 30 * time.Second
	timeoutMultiplierBase = 6.0
	timeoutMultiplierStep = 2.0
	timeoutMultiplierMax  = 50.0
	timeoutDivisor        = 100.0
	maxHostBits           = 24
	rfc3021NetworkSize    = 31
	singleHostNetworkSize = 32
	minNmapOutputFields   = 5

	// hostTimeout bounds how long nmap spends on a single host. A -sn probe
	// set completes in a few RTTs, so this only cuts off pathological hosts;
	// it is independent of how many targets are in the sweep.
	hostTimeout = 15 * time.Second
	// hostTimeoutOSDetect allows for the extra probes OS detection sends.
	hostTimeoutOSDetect = 60 * time.Second

	methodDNS        = "dns"
	methodTCPConnect = "tcp_connect"
	methodTCP        = "tcp"
	methodPing       = "ping"
	methodICMP       = "icmp"
	methodARP        = "arp"
	addrTypeMac      = "mac"
)

// Engine handles network discovery operations.
type Engine struct {
	db          *db.DB
	concurrency int
	timeout     time.Duration
	dnsResolver *internaldns.Resolver
	nmapBinary  string // overrides the nmap binary looked up on PATH; tests only
}

// Config holds discovery configuration parameters.
type Config struct {
	Networks    []string      `json:"networks"`
	Network     string        `json:"network"`
	NetworkID   *uuid.UUID    `json:"network_id,omitempty"`
	Method      string        `json:"method"`
	DetectOS    bool          `json:"detect_os"`
	Timeout     time.Duration `json:"timeout"`
	Concurrency int           `json:"concurrency"`
	MaxHosts    int           `json:"max_hosts"`
}

// Result represents a discovery result for a single host.
type Result struct {
	IPAddress    net.IP        `json:"ip_address"`
	Status       string        `json:"status"`
	ResponseTime time.Duration `json:"response_time"`
	OSInfo       string        `json:"os_info"`
	Method       string        `json:"method"`
	Error        string        `json:"error,omitempty"`
	Vendor       string        `json:"vendor,omitempty"`      // from MAC address OUI lookup (nmap)
	MACAddress   string        `json:"mac_address,omitempty"` // raw MAC address string
}

// NewEngine creates a new discovery engine with the given database.
func NewEngine(database *db.DB) *Engine {
	return &Engine{
		db:          database,
		concurrency: defaultConcurrency,
		timeout:     time.Duration(defaultTimeoutSeconds) * time.Second,
	}
}

// WithDNSResolver attaches a cached DNS resolver for DNS-based discovery methods.
func (e *Engine) WithDNSResolver(r *internaldns.Resolver) *Engine {
	e.dnsResolver = r
	return e
}

// SetConcurrency sets the concurrency level for discovery operations.
func (e *Engine) SetConcurrency(concurrency int) {
	e.concurrency = concurrency
}

// SetTimeout sets the timeout for discovery operations.
func (e *Engine) SetTimeout(timeout time.Duration) {
	e.timeout = timeout
}

// Discover performs network discovery on the specified network.
func (e *Engine) Discover(ctx context.Context, config *Config) (*db.DiscoveryJob, error) {
	// Determine target network
	var network string
	if config.Network != "" {
		network = config.Network
	} else if len(config.Networks) > 0 {
		network = config.Networks[0]
	} else {
		return nil, fmt.Errorf("no network specified for discovery")
	}

	// Parse and validate network
	_, ipnet, err := net.ParseCIDR(network)
	if err != nil {
		return nil, fmt.Errorf("invalid network CIDR: %w", err)
	}

	// Check network size limits
	if err := e.validateNetworkSize(*ipnet); err != nil {
		return nil, err
	}

	// Create discovery job
	job := &db.DiscoveryJob{
		ID:        uuid.New(),
		NetworkID: config.NetworkID,
		Network:   db.NetworkAddr{IPNet: *ipnet},
		Method:    config.Method,
		Status:    db.DiscoveryJobStatusRunning,
		CreatedAt: time.Now(),
	}

	// Save initial job state
	if err := e.saveDiscoveryJob(ctx, job); err != nil {
		return nil, fmt.Errorf("failed to save discovery job: %w", err)
	}

	// Start discovery in background
	go e.runDiscovery(ctx, job, config)

	return job, nil
}

// ScanNetwork performs host discovery for the given config without creating or
// managing any discovery_jobs DB rows. It validates the config, runs the nmap
// scan, persists discovered hosts, and returns the number of hosts found.
// Callers are responsible for updating the job status and counts in the DB.
func (e *Engine) ScanNetwork(ctx context.Context, cfg *Config) (int, error) {
	network := cfg.Network
	if network == "" && len(cfg.Networks) > 0 {
		network = cfg.Networks[0]
	}
	if network == "" {
		return 0, fmt.Errorf("no network specified for discovery")
	}

	_, ipnet, err := net.ParseCIDR(network)
	if err != nil {
		return 0, fmt.Errorf("invalid network CIDR: %w", err)
	}

	if err := e.validateNetworkSize(*ipnet); err != nil {
		return 0, err
	}

	maxHosts := cfg.MaxHosts
	if maxHosts <= 0 {
		maxHosts = 10000
	}

	var discovered []Result
	var scanErr error
	if cfg.Method == methodDNS {
		discovered, scanErr = e.dnsScan(ctx, *ipnet, maxHosts)
	} else {
		discovered, scanErr = e.nmapScan(ctx, *ipnet, maxHosts, cfg)
	}
	if scanErr != nil {
		return 0, scanErr
	}
	if discovered == nil {
		return 0, nil // no targets or no results
	}

	if len(discovered) > 0 {
		if saveErr := e.saveDiscoveredHosts(ctx, discovered); saveErr != nil {
			slog.Warn("failed to save some discovered hosts", "error", saveErr)
		} else {
			slog.Info("saved discovered hosts to database", "count", len(discovered))
		}
		e.classifyDiscoveredHosts(ctx, discovered)
	}

	slog.Info("discovery completed", "hosts_discovered", len(discovered))
	return len(discovered), nil
}

// validateNetworkSize checks if the network is within acceptable size limits.
func (e *Engine) validateNetworkSize(ipnet net.IPNet) error {
	ones, bits := ipnet.Mask.Size()
	if ones < maxNetworkSizeBits {
		return fmt.Errorf("network size too large (/%d), maximum allowed is /%d", ones, maxNetworkSizeBits)
	}
	if bits != singleHostNetworkSize && bits != 128 {
		return fmt.Errorf("unsupported IP version")
	}
	return nil
}

// dnsScan runs a DNS PTR sweep over ipnet and returns the discovered hosts. It
// returns (nil, error) on configuration problems, and (nil, nil) if no hosts
// respond — the caller interprets a nil slice as "nothing to do".
func (e *Engine) dnsScan(ctx context.Context, ipnet net.IPNet, maxHosts int) ([]Result, error) {
	if e.dnsResolver == nil {
		return nil, fmt.Errorf("dns sweep: no DNS resolver configured on engine")
	}
	slog.Info("starting DNS PTR sweep", "network", ipnet.String())
	results := dnsSweep(ctx, ipnet, e.dnsResolver, maxHosts)
	if len(results) == 0 {
		return nil, nil
	}
	return results, nil
}

// nmapScan generates targets from ipnet, runs nmap, and returns discovered
// hosts. It returns (nil, nil) when the network contains no targets to scan
// (e.g. a /32 with no usable host addresses).
func (e *Engine) nmapScan(ctx context.Context, ipnet net.IPNet, maxHosts int, cfg *Config) ([]Result, error) {
	targets, err := e.generateTargetsFromCIDR(ipnet, maxHosts)
	if err != nil {
		return nil, fmt.Errorf("failed to generate targets: %w", err)
	}
	if len(targets) == 0 {
		slog.Info("no targets to discover")
		return nil, nil
	}
	dynamicTimeout := e.calculateDynamicTimeout(len(targets), cfg.Timeout)
	slog.Info("starting nmap discovery",
		"targets", len(targets), "method", cfg.Method, "timeout", dynamicTimeout)
	return e.nmapDiscoveryWithTargets(ctx, targets, cfg, dynamicTimeout)
}

// runDiscovery executes the actual discovery process using nmap.
func (e *Engine) runDiscovery(ctx context.Context, job *db.DiscoveryJob, config *Config) {
	defer e.finalizeDiscoveryJob(ctx, job)

	// Check if context is already canceled
	select {
	case <-ctx.Done():
		job.Status = db.DiscoveryJobStatusFailed
		return
	default:
	}

	maxHosts := config.MaxHosts
	if maxHosts <= 0 {
		maxHosts = 10000
	}

	var discoveredHosts []Result
	var scanErr error
	if config.Method == methodDNS {
		discoveredHosts, scanErr = e.dnsScan(ctx, job.Network.IPNet, maxHosts)
	} else {
		discoveredHosts, scanErr = e.nmapScan(ctx, job.Network.IPNet, maxHosts, config)
	}
	if scanErr != nil {
		job.Status = db.DiscoveryJobStatusFailed
		slog.Error("discovery failed", "error", scanErr)
		return
	}
	if discoveredHosts == nil {
		return // no targets — finalizeDiscoveryJob will set status to Completed
	}

	// Save discovered hosts to database
	if len(discoveredHosts) > 0 {
		if saveErr := e.saveDiscoveredHosts(ctx, discoveredHosts); saveErr != nil {
			slog.Warn("failed to save some discovered hosts", "error", saveErr)
		} else {
			slog.Info("saved discovered hosts to database", "count", len(discoveredHosts))
		}
		e.classifyDiscoveredHosts(ctx, discoveredHosts)
	}

	// Update job with results.
	job.HostsResponsive = len(discoveredHosts)
	job.HostsDiscovered = len(discoveredHosts)

	// Mark previously-up hosts that were not found in this run as "gone".
	// Only do this when we have a known network CIDR to scope the query.
	if job.Network.IP != nil {
		discoveredIPs := make([]string, 0, len(discoveredHosts))
		for i := range discoveredHosts {
			discoveredIPs = append(discoveredIPs, discoveredHosts[i].IPAddress.String())
		}

		hostRepo := db.NewHostRepository(e.db)
		goneCount, gErr := hostRepo.MarkGoneHosts(ctx, job.Network.String(), discoveredIPs, job.ID)
		if gErr != nil {
			slog.Warn("failed to mark gone hosts",
				"network", job.Network.String(), "error", gErr)
		} else if goneCount > 0 {
			slog.Info("marked hosts as gone",
				"count", goneCount, "network", job.Network.String())
		}
	}

	slog.Info("discovery completed", "hosts_discovered", job.HostsDiscovered)
}

// calculateDynamicTimeout calculates timeout based on network size and base timeout.
func (e *Engine) calculateDynamicTimeout(targetCount int, baseTimeout time.Duration) time.Duration {
	if baseTimeout <= 0 {
		baseTimeout = e.timeout
	}

	// Calculate multiplier: 6x for small networks, scaling up to 50x for large networks
	// Formula: multiplier = 6 + (targetCount / 100) * 2
	multiplier := timeoutMultiplierBase + (float64(targetCount)/timeoutDivisor)*timeoutMultiplierStep
	if multiplier > timeoutMultiplierMax {
		multiplier = timeoutMultiplierMax
	}

	calculatedTimeout := time.Duration(float64(baseTimeout) * multiplier)

	// Apply bounds
	if calculatedTimeout < minTimeout {
		calculatedTimeout = minTimeout
	}
	if calculatedTimeout > maxTimeout {
		calculatedTimeout = maxTimeout
	}

	return calculatedTimeout
}

// generateTargetsFromCIDR generates individual IP addresses from a CIDR block.
func (e *Engine) generateTargetsFromCIDR(ipnet net.IPNet, maxHosts int) ([]string, error) {
	ones, bits := ipnet.Mask.Size()

	// Handle special case of /31 networks (RFC 3021)
	if ones == rfc3021NetworkSize && bits == singleHostNetworkSize {
		ip := ipnet.IP.Mask(ipnet.Mask)
		return []string{
			ip.String(),
			e.nextIP(ip).String(),
		}, nil
	}

	// Handle /32 single host
	if ones == singleHostNetworkSize {
		return []string{ipnet.IP.String()}, nil
	}

	// Calculate network size
	hostBits := bits - ones
	if hostBits > maxHostBits {
		return nil, fmt.Errorf("network too large: /%d (max /8)", ones)
	}

	maxPossibleHosts := 1 << hostBits

	// For regular networks, subtract 2 for network and broadcast addresses
	usableHosts := maxPossibleHosts
	if ones < rfc3021NetworkSize {
		usableHosts = maxPossibleHosts - 2
	}

	// Apply maxHosts limit
	targetCount := usableHosts
	if maxHosts > 0 && maxHosts < usableHosts {
		targetCount = maxHosts
	}

	// Generate target list
	targets := make([]string, 0, targetCount)
	ip := ipnet.IP.Mask(ipnet.Mask)

	// Skip network address for regular networks
	if ones < rfc3021NetworkSize {
		ip = e.nextIP(ip)
	}

	for i := 0; i < targetCount && ipnet.Contains(ip); i++ {
		targets = append(targets, ip.String())
		ip = e.nextIP(ip)
	}

	return targets, nil
}

// nextIP returns the next IP address.
func (e *Engine) nextIP(ip net.IP) net.IP {
	next := make(net.IP, len(ip))
	copy(next, ip)

	for i := len(next) - 1; i >= 0; i-- {
		next[i]++
		if next[i] != 0 {
			break
		}
	}

	return next
}

// nmapDiscoveryWithTargets performs nmap discovery on specific targets.
func (e *Engine) nmapDiscoveryWithTargets(ctx context.Context, targets []string, config *Config,
	timeout time.Duration) ([]Result, error) {
	if len(targets) == 0 {
		return []Result{}, nil
	}

	// Build nmap options using the library
	options := e.buildNmapLibraryOptions(targets, config, timeout)

	// Bound the whole run by the computed timeout. nmapexec kills the
	// process when the context expires (or on cancel) and reports
	// nmap.ErrScanTimeout.
	scanCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Execute nmap scan; e.nmapBinary is "" (nmap from PATH) outside tests
	result, warnings, err := nmapexec.RunBinary(scanCtx, e.nmapBinary, options...)
	if stderrors.Is(err, nmap.ErrScanTimeout) {
		if ctx.Err() != nil {
			// The caller's own deadline fired before ours.
			return nil, fmt.Errorf("nmap discovery of %d targets: caller deadline exceeded: %w", len(targets), err)
		}
		return nil, fmt.Errorf("nmap discovery of %d targets timed out after %s: %w", len(targets), timeout, err)
	}
	if err != nil {
		return nil, fmt.Errorf("nmap scan failed: %w", err)
	}

	if len(warnings) > 0 {
		slog.Warn("discovery scan completed with warnings", "warnings", warnings)
	}

	// Convert nmap results to discovery results
	results := e.convertNmapResultsToDiscovery(result, config.Method)

	return results, nil
}

// buildNmapLibraryOptions constructs nmap options using the library for target discovery.
func (e *Engine) buildNmapLibraryOptions(targets []string, config *Config, timeout time.Duration) []nmap.Option {
	options := []nmap.Option{
		nmap.WithTargets(targets...),
		nmap.WithPingScan(), // Host discovery only (equivalent to -sn)
	}

	// Add method-specific options
	switch config.Method {
	case methodTCP, methodTCPConnect:
		// TCP SYN ping on common ports
		options = append(options, nmap.WithSYNDiscovery("22", "80", "443", "8080", "8022", "8379"))
	case methodPing, methodICMP:
		// ICMP echo ping
		options = append(options, nmap.WithICMPEchoDiscovery())
	case methodARP:
		// ARP ping for local networks
		options = append(options, nmap.WithCustomArguments("-PR")) //nolint:staticcheck
	}

	// Add OS detection if requested
	if config.DetectOS {
		options = append(options, nmap.WithOSDetection())
	}

	options = append(options,
		nmap.WithTimingTemplate(discoveryTiming(config.Method)),
		nmap.WithHostTimeout(discoveryHostTimeout(config.DetectOS, timeout)))

	return options
}

// discoveryTiming picks the nmap timing template for a host-discovery sweep.
// It depends only on the probe type, never on network size: the slower
// templates serialize probes, so tying them to larger networks made big
// sweeps take minutes. ICMP and ARP sweeps send one tiny probe per host and
// run at T4; TCP SYN pings touch service ports, so they stay at T3.
func discoveryTiming(method string) nmap.Timing {
	switch method {
	case methodPing, methodICMP, methodARP:
		return nmap.TimingAggressive // T4
	default:
		return nmap.TimingNormal // T3
	}
}

// discoveryHostTimeout returns the per-host nmap timeout. nmap probes hosts
// in parallel, so dividing the overall timeout by the target count gives a
// meaningless value; a fixed per-host bound is used instead, never longer
// than the overall scan timeout.
func discoveryHostTimeout(detectOS bool, scanTimeout time.Duration) time.Duration {
	perHost := hostTimeout
	if detectOS {
		perHost = hostTimeoutOSDetect
	}
	if scanTimeout > 0 && scanTimeout < perHost {
		return scanTimeout
	}
	return perHost
}

// convertNmapResultsToDiscovery converts nmap library results to discovery results.
func (e *Engine) convertNmapResultsToDiscovery(nmapResult *nmap.Run, method string) []Result {
	if nmapResult == nil {
		return []Result{}
	}

	results := make([]Result, 0, len(nmapResult.Hosts))

	for i := range nmapResult.Hosts {
		host := &nmapResult.Hosts[i]
		if len(host.Addresses) == 0 {
			continue
		}

		// Get the first IP address
		ip := net.ParseIP(host.Addresses[0].Addr)
		if ip == nil {
			continue
		}

		// Only include hosts that are up (filter out down hosts)
		if host.Status.State != "up" {
			continue
		}

		result := Result{
			IPAddress: ip,
			Status:    "up", // We know it's up since we filtered above
			Method:    method,
		}

		// Add OS information if available
		if len(host.OS.Matches) > 0 {
			result.OSInfo = host.OS.Matches[0].Name
		}

		// Capture smoothed RTT (SRTT) reported by nmap in microseconds.
		// The nmap library exposes Times.SRTT as a string; parse it defensively.
		if host.Times.SRTT != "" {
			if srtt, err := strconv.ParseInt(host.Times.SRTT, 10, 64); err == nil && srtt > 0 {
				result.ResponseTime = time.Duration(srtt) * time.Microsecond
			}
		}

		// Extract MAC address and vendor from nmap results.
		// For ARP scans nmap populates the Vendor field from its built-in OUI DB.
		for _, addr := range host.Addresses {
			if addr.AddrType == addrTypeMac {
				result.MACAddress = addr.Addr
				if addr.Vendor != "" {
					result.Vendor = addr.Vendor
				}
			}
		}

		results = append(results, result)
	}

	return results
}

// finalizeDiscoveryJob handles the completion and saving of a discovery job.
func (e *Engine) finalizeDiscoveryJob(ctx context.Context, job *db.DiscoveryJob) {
	// Check if context is canceled before finalizing
	select {
	case <-ctx.Done():
		slog.Warn("discovery finalization canceled", "job_id", job.ID)
		return
	default:
	}

	now := time.Now()
	job.CompletedAt = &now
	if job.Status == db.DiscoveryJobStatusRunning {
		job.Status = db.DiscoveryJobStatusCompleted
	}

	if err := e.saveDiscoveryJob(ctx, job); err != nil {
		slog.Error("error saving discovery job completion", "error", err)
	} else {
		slog.Info("discovery job finalized", "job_id", job.ID)
	}
}

// saveDiscoveryJob saves or updates a discovery job in the database.
func (e *Engine) saveDiscoveryJob(ctx context.Context, job *db.DiscoveryJob) error {
	query := `
		INSERT INTO discovery_jobs (id, network_id, network, method, status, created_at, completed_at,
			hosts_discovered, hosts_responsive)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (id) DO UPDATE SET
			status = EXCLUDED.status,
			completed_at = EXCLUDED.completed_at,
			hosts_discovered = EXCLUDED.hosts_discovered,
			hosts_responsive = EXCLUDED.hosts_responsive`

	_, err := e.db.ExecContext(ctx, query,
		job.ID,
		job.NetworkID,
		job.Network.String(),
		job.Method,
		job.Status,
		job.CreatedAt,
		job.CompletedAt,
		job.HostsDiscovered,
		job.HostsResponsive,
	)

	return err
}

// WaitForCompletion waits for a discovery job to complete or timeout.
func (e *Engine) WaitForCompletion(ctx context.Context, jobID uuid.UUID, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)

	for time.Now().Before(deadline) {
		var status string
		var completedAt *time.Time
		query := `SELECT status, completed_at FROM discovery_jobs WHERE id = $1`
		err := e.db.QueryRowContext(ctx, query, jobID).Scan(&status, &completedAt)

		if err != nil {
			if stderrors.Is(err, sql.ErrNoRows) {
				time.Sleep(retryInterval)
				continue
			}
			return fmt.Errorf("failed to check job status: %w", err)
		}

		switch status {
		case db.DiscoveryJobStatusCompleted:
			return nil
		case db.DiscoveryJobStatusFailed:
			return fmt.Errorf("discovery job failed")
		case db.DiscoveryJobStatusRunning:
			time.Sleep(retryInterval)
		default:
			return fmt.Errorf("unknown job status: %s", status)
		}
	}

	return fmt.Errorf("discovery job did not complete within %v", timeout)
}

// classifyDiscoveredHosts re-runs the device type classifier for discovered
// hosts that reported a MAC vendor, the one classifier signal discovery adds.
// Errors are logged: classification must not fail a discovery run.
func (e *Engine) classifyDiscoveredHosts(ctx context.Context, results []Result) {
	repo := db.NewHostRepository(e.db)
	for i := range results {
		if results[i].Vendor == "" {
			continue
		}
		host, err := repo.GetByIP(ctx, db.IPAddr{IP: results[i].IPAddress})
		if err != nil {
			slog.Debug("device type: discovered host not found", "ip", results[i].IPAddress, "error", err)
			continue
		}
		if err := repo.RefreshDeviceType(ctx, host.ID); err != nil {
			slog.Warn("device type classification failed", "ip", results[i].IPAddress, "error", err)
		}
	}
}

// saveDiscoveredHosts saves discovery results to the hosts table.
func (e *Engine) saveDiscoveredHosts(ctx context.Context, results []Result) error {
	if len(results) == 0 {
		return nil
	}

	var errors []string

	for i := range results {
		result := results[i]
		// Check if host already exists
		var existingID string
		checkQuery := `SELECT id FROM hosts WHERE ip_address = $1`
		err := e.db.QueryRowContext(ctx, checkQuery, result.IPAddress.String()).Scan(&existingID)

		if err != nil && !stderrors.Is(err, sql.ErrNoRows) {
			// Some other error occurred
			slog.Error("error checking existing host", "ip", result.IPAddress, "error", err)
			errors = append(errors, fmt.Sprintf("failed to check host %s: %v", result.IPAddress, err))
			continue
		}

		// Prepare nullable args — pass nil (SQL NULL) for empty strings so that
		// COALESCE leaves existing DB values untouched and the macaddr cast doesn't fail.
		var vendorArg interface{}
		if result.Vendor != "" {
			vendorArg = result.Vendor
		}
		var macArg interface{}
		if result.MACAddress != "" {
			macArg = result.MACAddress
		}
		// Pass nil (SQL NULL) when there is no RTT so CASE expressions leave
		// existing min/max/avg values untouched.
		var responseTimeMSArg interface{}
		if rttMS := result.ResponseTime.Milliseconds(); rttMS > 0 {
			responseTimeMSArg = int(rttMS)
		}

		if existingID != "" {
			// Host exists, update it — reset timeout_count and maintain RTT stats.
			updateQuery := `
				UPDATE hosts SET
					status = $2,
					discovery_method = $3,
					last_seen = NOW(),
					discovery_count = COALESCE(discovery_count, 0) + 1,
					vendor = COALESCE($4, vendor),
					mac_address = COALESCE($5::macaddr, mac_address),
					timeout_count = 0,
					response_time_ms = CASE WHEN $6::integer IS NOT NULL THEN $6::integer ELSE response_time_ms END,
					response_time_min_ms = CASE WHEN $6::integer IS NOT NULL
						THEN LEAST(COALESCE(response_time_min_ms, $6::integer), $6::integer)
						ELSE response_time_min_ms END,
					response_time_max_ms = CASE WHEN $6::integer IS NOT NULL
						THEN GREATEST(COALESCE(response_time_max_ms, $6::integer), $6::integer)
						ELSE response_time_max_ms END,
					response_time_avg_ms = CASE WHEN $6::integer IS NOT NULL
						THEN (COALESCE(response_time_avg_ms, 0) * COALESCE(discovery_count, 0) + $6::integer)
						     / (COALESCE(discovery_count, 0) + 1)
						ELSE response_time_avg_ms END
				WHERE ip_address = $1`

			_, err = e.db.ExecContext(ctx, updateQuery,
				result.IPAddress.String(),
				result.Status,
				result.Method,
				vendorArg,
				macArg,
				responseTimeMSArg)

			if err != nil {
				slog.Warn("failed to update host", "ip", result.IPAddress, "error", err)
				errors = append(errors, fmt.Sprintf("failed to update host %s: %v", result.IPAddress, err))
			}
		} else {
			// Host doesn't exist, create it
			insertQuery := `
				INSERT INTO hosts (ip_address, status, discovery_method, first_seen, last_seen, discovery_count,
				                   vendor, mac_address,
				                   response_time_ms, response_time_min_ms, response_time_max_ms, response_time_avg_ms)
				VALUES ($1, $2, $3, NOW(), NOW(), 1, $4, $5::macaddr, $6, $6, $6, $6)`

			_, err = e.db.ExecContext(ctx, insertQuery,
				result.IPAddress.String(),
				result.Status,
				result.Method,
				vendorArg,
				macArg,
				responseTimeMSArg)

			if err != nil {
				slog.Warn("failed to insert host", "ip", result.IPAddress, "error", err)
				errors = append(errors, fmt.Sprintf("failed to insert host %s: %v", result.IPAddress, err))
			}
		}
	}

	if len(errors) > 0 {
		return fmt.Errorf("errors saving hosts: %s", strings.Join(errors, "; "))
	}

	return nil
}
