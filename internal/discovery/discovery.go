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
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Ullaakut/nmap/v4"
	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	internaldns "github.com/anstrom/scanorama/internal/dns"
	"github.com/anstrom/scanorama/internal/localiface"
	"github.com/anstrom/scanorama/internal/metrics"
	"github.com/anstrom/scanorama/internal/nmapexec"
	"github.com/anstrom/scanorama/internal/oui"
)

const (
	defaultConcurrency    = 10
	defaultTimeoutSeconds = 60
	maxNetworkHostBits    = 16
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
	minNmapOutputFields   = 5

	// hostTimeout bounds how long nmap spends on a single host. A -sn probe
	// set completes in a few RTTs, so this only cuts off pathological hosts;
	// it is independent of how many targets are in the sweep.
	hostTimeout = 15 * time.Second

	// The discovery methods, as named everywhere else (db.DiscoveryMethods).
	methodDNS  = db.DiscoveryMethodDNS
	methodTCP  = db.DiscoveryMethodTCP
	methodPing = db.DiscoveryMethodPing
	methodICMP = db.DiscoveryMethodICMP
	methodARP  = db.DiscoveryMethodARP

	addrTypeMac = "mac"

	// nmapExitSuccess is the exit state nmap's XML reports for a finished run.
	nmapExitSuccess = "success"

	// silentSweepsBeforeGone is how many sweeps in a row must find no host at
	// all before the hosts of the network go gone. One such sweep is as likely
	// to mean that the scanner could not reach the network. When some hosts
	// answer, the missing ones go gone at once.
	silentSweepsBeforeGone = 3
)

// ErrJobNotRunning is returned by ScanNetwork, and given to the JobObserver,
// when the job was stopped or deleted before its run began. Nothing was probed
// and the job is to be left as it is.
var ErrJobNotRunning = stderrors.New("discovery job is no longer running")

// Engine handles network discovery operations.
type Engine struct {
	localInterfaces localiface.List // test override for the scanner's own interfaces
	db              *db.DB
	runs            Runs
	concurrency     int
	timeout         time.Duration
	dnsResolver     *internaldns.Resolver
	observer        JobObserver
	onResultsStored func()
	// exclusions overrides the exclusion lookup; tests only
	exclusions func(ctx context.Context, targets []string) (db.ExclusionList, error)
	// rawSockets overrides the raw-socket detection; tests only
	rawSockets func() RawSocketAccess
	// route overrides the check for a route to an address; tests only
	route func(ctx context.Context, ip string) error
}

// JobObserver is told when a discovery run by Discover starts and ends.
// Discoveries run through the scan queue (ScanNetwork) report through the
// queue's observer instead. Discover calls Started after saving the job row;
// Finished is called on the discovery's own goroutine after its final state
// is saved, with the background run's copy of the job.
type JobObserver interface {
	DiscoveryStarted(job *db.DiscoveryJob)
	DiscoveryFinished(job *db.DiscoveryJob, err error)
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

	skipReverseDNS bool
}

// Result represents a discovery result for a single host.
type Result struct {
	IPAddress         net.IP        `json:"ip_address"`
	Status            string        `json:"status"`
	ResponseTime      time.Duration `json:"response_time"`
	OSInfo            string        `json:"os_info"`
	Method            string        `json:"method"`
	Error             string        `json:"error,omitempty"`
	Vendor            string        `json:"vendor,omitempty"`      // from MAC address OUI lookup
	MACAddress        string        `json:"mac_address,omitempty"` // raw MAC address string
	localInterfaceMAC bool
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

// SetResultsStoredHook registers a callback for completed discovery writes.
// Set it before starting discoveries.
func (e *Engine) SetResultsStoredHook(fn func()) {
	e.onResultsStored = fn
}

// SetJobObserver sets the observer told about discoveries run by Discover.
// Call it before the first Discover.
func (e *Engine) SetJobObserver(o JobObserver) {
	e.observer = o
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
	config, err := withCanonicalMethod(config)
	if err != nil {
		return nil, err
	}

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
	if err := nmapexec.RejectZoneID(network); err != nil {
		return nil, err
	}
	_, ipnet, err := net.ParseCIDR(network)
	if err != nil {
		return nil, fmt.Errorf("invalid network CIDR: %w", err)
	}

	// Check network size limits
	if err := validateDiscoveryConfig(*ipnet, config); err != nil {
		return nil, err
	}

	// Create discovery job
	now := time.Now()
	job := &db.DiscoveryJob{
		ID:        uuid.New(),
		NetworkID: config.NetworkID,
		Network:   db.NetworkAddr{IPNet: *ipnet},
		Method:    config.Method,
		Status:    db.DiscoveryJobStatusRunning,
		CreatedAt: now,
		UpdatedAt: now,
	}

	// Both scheduled discoveries and discover-before-scan runs come through
	// here. Register before the running row becomes visible to StopDiscovery.
	run := e.runs.start(ctx, job.ID)
	if err := e.saveDiscoveryJob(ctx, job); err != nil {
		run.finish()
		return nil, fmt.Errorf("failed to save discovery job: %w", err)
	}

	if e.observer != nil {
		e.observer.DiscoveryStarted(job)
	}

	// Start discovery in background. It updates its own copy of the job, so
	// the caller can read the returned one while the discovery runs.
	running := *job
	go e.runDiscovery(run, &running, config)

	return job, nil
}

// RunSummary is what ScanNetwork reports about a discovery run.
type RunSummary struct {
	// HostsFound is the number of hosts that answered.
	HostsFound int
	// HostsSaved excludes skipped sightings and failed writes.
	HostsSaved int
	// Unprivileged is set when nmap ran without raw sockets, so the run sent
	// TCP connect probes only and collected no MAC addresses from the network.
	Unprivileged bool
}

// ScanNetwork performs host discovery for the given config on behalf of the
// caller's discovery job runID. It validates the config, records that the job's
// run has started, runs the nmap scan, persists discovered hosts, marks the up
// hosts of the network it did not find as gone (keyed to runID), and reports
// how the run went. Callers create the job and are responsible for updating its
// status and counts in the DB.
func (e *Engine) ScanNetwork(ctx context.Context, cfg *Config, runID uuid.UUID) (RunSummary, error) {
	cfg, err := withCanonicalMethod(cfg)
	if err != nil {
		return RunSummary{}, err
	}

	network := cfg.Network
	if network == "" && len(cfg.Networks) > 0 {
		network = cfg.Networks[0]
	}
	if network == "" {
		return RunSummary{}, fmt.Errorf("no network specified for discovery")
	}

	if err := nmapexec.RejectZoneID(network); err != nil {
		return RunSummary{}, err
	}
	_, ipnet, err := net.ParseCIDR(network)
	if err != nil {
		return RunSummary{}, fmt.Errorf("invalid network CIDR: %w", err)
	}

	if err := validateDiscoveryConfig(*ipnet, cfg); err != nil {
		return RunSummary{}, err
	}

	maxHosts := cfg.MaxHosts
	if maxHosts <= 0 {
		maxHosts = 10000
	}

	found, scanErr := e.discoverHosts(ctx, runID, *ipnet, maxHosts, cfg)
	if scanErr != nil {
		return RunSummary{}, scanErr
	}
	summary := RunSummary{HostsFound: len(found.hosts), Unprivileged: found.unprivileged}
	if found.hosts == nil {
		return summary, nil // no targets or no results
	}

	summary.HostsSaved, _ = e.recordResults(ctx, *ipnet, cfg.Method, found, runID)

	slog.Info("discovery completed", "hosts_discovered", summary.HostsSaved, "hosts_responsive", summary.HostsFound)
	return summary, nil
}

// recordResults stores what a discovery run of ipnet with method found: it
// saves and classifies the hosts that answered, then, when the sweep could
// have seen every host of ipnet (see goneSkipReason), marks the up hosts that
// did not answer as gone, recording a timeout event keyed to runID. Excluded
// addresses were never probed, so they are left alone. Every discovery path
// (Discover and ScanNetwork) goes through here, so they agree on which hosts
// are gone. It then fires the post-discovery hook for new hosts and the sweep
// hook for the range. A remote sweep must first check for newer state.
// If that fails, nothing may be written or announced as stored. The count
// is the number of saved sightings, including updates to existing hosts.
func (e *Engine) recordResults(
	ctx context.Context, ipnet net.IPNet, method string, result sweep, runID uuid.UUID,
) (int, error) {
	found := result.hosts
	if result.remote {
		var err error
		found, err = e.withoutHostsChangedSince(ctx, found, result.started)
		if err != nil {
			return 0, err
		}
	} else if len(found) > 0 {
		e.applyScannerMACs(found, result.scannerMACs)
	}
	var saved int
	var newIPs []net.IP
	if len(found) > 0 {
		sweepCIDR := ""
		if ipnet.IP != nil {
			sweepCIDR = ipnet.String()
		}
		var saveErr error
		newIPs, saved, saveErr = e.saveDiscoveredHostsInNetwork(ctx, sweepCIDR, found, result.started)
		if saveErr != nil {
			slog.Warn("failed to save some discovered hosts", "error", saveErr)
		} else {
			slog.Info("saved discovered hosts to database", "count", saved)
		}
		if result.remote && saveErr != nil {
			// A failed write must not look like a skip for newer state.
			return saved, ErrImportHostWrite
		}
		e.classifyDiscoveredHosts(ctx, found)
	}

	// Even skipped hosts answered. Use the original sweep for the gone pass.
	e.markGoneHosts(ctx, ipnet, method, result, runID)
	if e.onResultsStored != nil && ctx.Err() == nil {
		go e.onResultsStored()
	}

	if result.remote {
		// The hooks probe from this server: enrichment and scans of the new
		// hosts, and the gateway's ARP table. It may not reach the segment the
		// sweep ran in, and where the same range is in use near it, its probes
		// would reach other devices.
		return saved, nil
	}
	if ctx.Err() != nil {
		return saved, nil
	}
	dispatchPostDiscoveryHook(e.db, newIPs)
	if ipnet.IP != nil {
		dispatchSweepHook(ipnet.String())
	}
	return saved, nil
}

// withoutHostsChangedSince drops from the hosts a remote sweep found those
// that got a status other than up after the sweep began: the server found
// them down or gone since, which is newer than the sweep. When that cannot be
// read, nothing is stored.
func (e *Engine) withoutHostsChangedSince(ctx context.Context, found []Result, since time.Time) ([]Result, error) {
	addresses := make([]string, 0, len(found))
	for i := range found {
		addresses = append(addresses, found[i].IPAddress.String())
	}
	held, err := db.NewHostRepository(e.db).AddressesNotUpSince(ctx, addresses, since)
	if err != nil {
		slog.Warn("cannot tell which hosts changed since the sweep; storing none", "error", err)
		return nil, ErrImportHostLookup
	}
	if len(held) == 0 {
		return found, nil
	}
	slog.Warn("leaving hosts that changed status after the sweep began", "hosts", held)
	return slices.DeleteFunc(slices.Clone(found), func(h Result) bool {
		return slices.Contains(held, h.IPAddress.String())
	}), nil
}

func (e *Engine) markGoneHosts(
	ctx context.Context, ipnet net.IPNet, method string, result sweep, runID uuid.UUID,
) {
	if ipnet.IP == nil {
		return
	}
	if reason := goneSkipReason(ctx, method, result); reason != "" {
		slog.Warn("not marking missing hosts gone", "network", ipnet.String(), "reason", reason)
		return
	}
	found := result.hosts
	foundIPs := make([]string, 0, len(found))
	for i := range found {
		foundIPs = append(foundIPs, found[i].IPAddress.String())
	}
	network := ipnet.String()
	minMisses := 1
	if len(found) == 0 {
		minMisses = silentSweepsBeforeGone
		slog.Warn("no host answered; hosts go gone after consecutive silent sweeps",
			"network", network, "sweeps_needed", minMisses)
	}
	hosts := db.NewHostRepository(e.db)
	var goneCount int
	var err error
	if result.remote {
		goneCount, err = hosts.MarkGoneHostsUnseenSince(
			ctx, network, foundIPs, result.excluded.Strings(), runID, minMisses, result.started)
	} else {
		goneCount, err = hosts.MarkGoneHosts(ctx, network, foundIPs, result.excluded.Strings(), runID, minMisses)
	}
	if err != nil {
		slog.Warn("failed to mark gone hosts", "network", network, "error", err)
	} else if goneCount > 0 {
		slog.Info("marked hosts as gone", "count", goneCount, "network", network)
	}
}

// goneSkipReason says why a sweep cannot tell which hosts of its network are
// gone, or returns "" when it can. A host that did not answer is only gone
// when the sweep probed it the way it was found before.
func goneSkipReason(ctx context.Context, method string, result sweep) string {
	switch {
	case ctx.Err() != nil:
		return "the run was stopped"
	case method == methodDNS:
		return "a DNS sweep finds only hosts with PTR records"
	case result.truncated:
		return "the sweep probed only part of the network (max hosts)"
	case result.unprivileged && (method == methodPing || method == methodICMP || method == methodARP):
		return "nmap had no raw sockets, so no " + method + " probes were sent"
	case len(result.hosts) == 0 && !result.silent:
		return "no host answered, and nothing shows that the sweep could probe every address"
	}
	return ""
}

// withCanonicalMethod resolves the method before the job or its hosts are stored.
func withCanonicalMethod(cfg *Config) (*Config, error) {
	method, err := db.DiscoveryJobMethod(cfg.Method)
	if err != nil {
		return nil, err
	}
	c := *cfg
	c.Method = method
	return &c, nil
}

// ValidateNetworkSize bounds a discovery network before its job is created.
func ValidateNetworkSize(ipnet net.IPNet) error {
	ones, bits := ipnet.Mask.Size()
	if bits != net.IPv4len*8 && bits != net.IPv6len*8 {
		return fmt.Errorf("unsupported IP version")
	}
	if bits-ones > maxNetworkHostBits {
		if bits == net.IPv4len*8 {
			return fmt.Errorf("network size too large (/%d), maximum allowed is /%d", ones, bits-maxNetworkHostBits)
		}
		return fmt.Errorf("network size too large: IPv6 /%d (largest supported network is /%d)",
			ones, bits-maxNetworkHostBits)
	}
	return nil
}

// ValidateNetworkMethod checks the network size and probe compatibility.
func ValidateNetworkMethod(ipnet net.IPNet, method string) error {
	if err := ValidateNetworkSize(ipnet); err != nil {
		return err
	}
	canonical, _ := db.NormalizeDiscoveryMethod(method)
	_, bits := ipnet.Mask.Size()
	if bits == net.IPv6len*8 && canonical == methodARP {
		return stderrors.New(arpIPv6Message)
	}
	return nil
}

const arpIPv6Message = "ARP discovery is IPv4 only; use ping, ICMP, TCP, or DNS for IPv6"

func validateDiscoveryConfig(ipnet net.IPNet, cfg *Config) error {
	if cfg.DetectOS {
		slog.Warn("ignoring discovery OS detection because nmap requires a port scan")
	}
	return ValidateNetworkMethod(ipnet, cfg.Method)
}

// loadExclusions returns the enabled exclusions that apply to ipnet: the
// global ones and those of every registered network overlapping it.
func (e *Engine) loadExclusions(ctx context.Context, ipnet net.IPNet) (db.ExclusionList, error) {
	return e.targetExclusions(ctx, ipnet.String())
}

func (e *Engine) targetExclusions(ctx context.Context, target string) (db.ExclusionList, error) {
	targets := []string{target}
	if e.exclusions != nil {
		return e.exclusions(ctx, targets)
	}
	if e.db == nil {
		return nil, nil
	}
	return db.NewNetworkRepository(e.db).ApplicableUserExclusions(ctx, targets)
}

// sweep is what one discovery sweep of a network found.
type sweep struct {
	// hosts are the hosts that answered; nil means there was nothing to do.
	hosts []Result
	// excluded are the exclusions the sweep honored.
	excluded db.ExclusionList
	// unprivileged is set when nmap ran without raw sockets, so it sent TCP
	// connect probes only and reported no MAC addresses.
	unprivileged bool
	// truncated is set when the network has more addresses than the sweep
	// probed (the max-hosts limit).
	truncated bool
	// remote is set for a sweep another machine ran and sent here as a
	// report (ImportReport), which began at started and is stored later. What
	// this server learned of a host after started stays, and nothing that
	// follows reaches out to the hosts from here.
	remote  bool
	started time.Time // start of either a local or an imported sweep
	// scannerMACs are the local address assignments before probing.
	scannerMACs map[string]string
	// silent is set when nmap finished normally and could probe every target,
	// and none of them answered. Without it, a sweep with no hosts has failed.
	silent bool
	// run is nmap's own result, when nmap ran; SweepReport takes its report.
	run *nmapexec.Report
}

// discoverHosts is the run of discovery job runID: it records that the run has
// started and sweeps ipnet with the configured method, skipping excluded
// addresses. Every discovery path sweeps through here, and only once the run
// actually begins, so a job's started_at does not include the time it waited.
func (e *Engine) discoverHosts(
	ctx context.Context, runID uuid.UUID, ipnet net.IPNet, maxHosts int, cfg *Config,
) (result sweep, err error) {
	started, err := e.markJobStarted(ctx, runID)
	if err != nil {
		return sweep{}, fmt.Errorf("failed to record the start of the discovery: %w", err)
	}
	if !started {
		return sweep{}, ErrJobNotRunning
	}

	// Count one sweep, including any retry, only after the job has started.
	start := time.Now()
	stage := "exclusions"
	defer func() {
		recordSweep(ctx, cfg.Method, ipnet, time.Since(start), len(result.hosts), stage, err)
	}()

	// Fail closed: without the exclusions the sweep could probe hosts the
	// user asked never to touch.
	excluded, err := e.loadExclusions(ctx, ipnet)
	if err != nil {
		return sweep{}, fmt.Errorf("failed to load exclusions: %w", err)
	}

	scannerMACs := localiface.MACs(e.localInterfaces)
	if cfg.Method == methodDNS {
		stage = methodDNS
		result.hosts, err = e.dnsScan(ctx, ipnet, maxHosts, excluded)
	} else {
		stage = "nmap"
		result, err = e.nmapScan(ctx, ipnet, maxHosts, cfg, excluded)
	}
	result.started = start
	result.scannerMACs = scannerMACs
	result.excluded = excluded
	return result, err
}

func recordSweep(
	ctx context.Context, method string, ipnet net.IPNet, duration time.Duration, hosts int, stage string, err error,
) {
	// Bound both labels. Ad hoc ranges can include individual host addresses.
	if _, ok := db.NormalizeDiscoveryMethod(method); !ok {
		method = "unknown"
	}
	m := metrics.GetGlobalMetrics()
	m.RecordDiscoveryDuration(method, duration)
	// A DNS sweep can return partial results when its context ends.
	if ctxErr := ctx.Err(); ctxErr != nil {
		err = ctxErr
	}
	switch {
	case stderrors.Is(err, context.Canceled):
		m.IncrementDiscoveryTotal(method, "cancelled")
	case err != nil:
		if stderrors.Is(err, nmap.ErrScanTimeout) || stderrors.Is(err, context.DeadlineExceeded) {
			stage = "timeout"
		}
		m.IncrementDiscoveryTotal(method, "error")
		m.IncrementDiscoveryErrors(method, stage)
	default:
		network := "ipv6"
		if ipnet.IP.To4() != nil {
			network = "ipv4"
		}
		m.IncrementDiscoveryTotal(method, "success")
		m.IncrementHostsDiscovered(method, network, hosts)
	}
}

// dnsScan runs a DNS PTR sweep over ipnet and returns the discovered hosts. It
// returns (nil, error) on configuration problems, and (nil, nil) if no hosts
// respond — the caller interprets a nil slice as "nothing to do". Excluded
// addresses are not looked up.
func (e *Engine) dnsScan(
	ctx context.Context, ipnet net.IPNet, maxHosts int, excluded db.ExclusionList,
) ([]Result, error) {
	if e.dnsResolver == nil {
		return nil, fmt.Errorf("dns sweep: no DNS resolver configured on engine")
	}
	slog.Info("starting DNS PTR sweep", "network", ipnet.String())
	results := dnsSweep(ctx, ipnet, e.dnsResolver, maxHosts, excluded)
	if len(results) == 0 {
		return nil, nil
	}
	return results, nil
}

// nmapScan generates targets from ipnet, runs nmap, and returns discovered
// hosts. It returns (nil, nil) when the network contains no targets to scan
// (e.g. a /32 with no usable host addresses, or one whose addresses are all
// excluded). Excluded addresses are removed from the targets before nmap runs.
func (e *Engine) nmapScan(
	ctx context.Context, ipnet net.IPNet, maxHosts int, cfg *Config, excluded db.ExclusionList,
) (sweep, error) {
	// One target more than the limit tells whether the network was cut short.
	targets, err := e.generateTargetsFromCIDR(ipnet, maxHosts+1)
	if err != nil {
		return sweep{}, fmt.Errorf("failed to generate targets: %w", err)
	}
	truncated := len(targets) > maxHosts
	if truncated {
		targets = targets[:maxHosts]
		slog.Warn("discovery probes only part of the network",
			"network", ipnet.String(), "max_hosts", maxHosts)
	}
	targets = dropExcludedTargets(targets, excluded)
	if len(targets) == 0 {
		slog.Info("no targets to discover")
		return sweep{truncated: truncated}, nil
	}
	dynamicTimeout := e.calculateDynamicTimeout(len(targets), cfg.Timeout)
	slog.Info("starting nmap discovery",
		"targets", len(targets), "method", cfg.Method, "timeout", dynamicTimeout)
	result, err := e.nmapDiscoveryWithTargets(ctx, targets, cfg, dynamicTimeout)
	result.truncated = truncated
	return result, err
}

// runDiscovery executes the actual discovery process using nmap.
func (e *Engine) runDiscovery(run *run, job *db.DiscoveryJob, config *Config) {
	ctx := run.ctx
	var runErr error
	defer func() {
		if runErr != nil {
			msg := runErr.Error()
			job.ErrorMessage = &msg
		}
		// A job that ended before its run began is not saved: that would
		// restore a deleted one.
		if !stderrors.Is(runErr, ErrJobNotRunning) {
			e.finalizeDiscoveryJob(ctx, job)
		}
		if run.finish() {
			runErr = errStoppedByUser
			msg := runErr.Error()
			job.Status, job.ErrorMessage = db.DiscoveryJobStatusFailed, &msg
		}
		if e.observer != nil {
			e.observer.DiscoveryFinished(job, runErr)
		}
	}()

	// Check if context is already canceled
	select {
	case <-ctx.Done():
		job.Status = db.DiscoveryJobStatusFailed
		runErr = ctx.Err()
		return
	default:
	}

	maxHosts := config.MaxHosts
	if maxHosts <= 0 {
		maxHosts = 10000
	}

	found, scanErr := e.discoverHosts(ctx, job.ID, job.Network.IPNet, maxHosts, config)
	if scanErr != nil {
		job.Status = db.DiscoveryJobStatusFailed
		runErr = scanErr
		logRunError(job.ID, scanErr)
		return
	}
	job.Unprivileged = found.unprivileged
	if found.hosts == nil {
		return // no targets — finalizeDiscoveryJob will set status to Completed
	}

	run.record(func() {
		job.HostsResponsive = len(found.hosts)
		job.HostsDiscovered, _ = e.recordResults(ctx, job.Network.IPNet, config.Method, found, job.ID)
		slog.Info("discovery completed", "hosts_discovered", job.HostsDiscovered)
	})
}

// logRunError logs why a background run did not complete.
func logRunError(jobID uuid.UUID, err error) {
	if stderrors.Is(err, ErrJobNotRunning) {
		slog.Info("discovery not run: the job was stopped or deleted before it began", "job_id", jobID)
		return
	}
	slog.Error("discovery failed", "error", err)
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
	if bits == net.IPv6len*8 {
		if err := ValidateNetworkSize(ipnet); err != nil {
			return nil, err
		}
	}
	if bits-ones > maxHostBits {
		return nil, fmt.Errorf("network too large: /%d (max /8)", ones)
	}

	targetCount := usableHostCount(ipnet, maxHosts)
	targets := make([]string, 0, targetCount)
	ip := ipnet.IP.Mask(ipnet.Mask)
	if skipsIPv4Edges(ones, bits) {
		ip = e.nextIP(ip)
	}
	for range targetCount {
		targets = append(targets, ip.String())
		ip = e.nextIP(ip)
	}
	return targets, nil
}

func skipsIPv4Edges(ones, bits int) bool {
	return bits == net.IPv4len*8 && ones < rfc3021NetworkSize
}

// usableHostCount returns the number of addresses a discovery sweep can
// generate, capped at limit (or the default sweep limit for invalid networks).
func usableHostCount(ipnet net.IPNet, limit int) int {
	ones, bits := ipnet.Mask.Size()
	if bits == 0 {
		return 1
	}
	hostBits := bits - ones
	if hostBits > maxHostBits {
		if limit > 0 {
			return limit
		}
		return defaultMaxHosts
	}
	count := 1 << hostBits
	if skipsIPv4Edges(ones, bits) {
		count -= 2
	}
	if limit > 0 {
		return min(count, limit)
	}
	return count
}

// EstimatedTargetCount returns how many addresses a default sweep can probe.
func EstimatedTargetCount(ipnet net.IPNet) int {
	return usableHostCount(ipnet, defaultMaxHosts)
}

// dropExcludedTargets returns the target addresses that no exclusion covers.
func dropExcludedTargets(targets []string, excluded db.ExclusionList) []string {
	if len(excluded) == 0 {
		return targets
	}
	kept := make([]string, 0, len(targets))
	for _, target := range targets {
		if !excluded.Contains(net.ParseIP(target)) {
			kept = append(kept, target)
		}
	}
	if skipped := len(targets) - len(kept); skipped > 0 {
		slog.Info("skipping excluded discovery targets", "excluded", skipped, "remaining", len(kept))
	}
	return kept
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

// nmapDiscoveryWithTargets performs nmap discovery on specific targets. It
// runs nmap with raw sockets (--privileged) when nmap has them, so the sweep
// sends ICMP and ARP probes and learns MAC addresses; otherwise, or when a
// privileged run fails for lack of them, it runs nmap --unprivileged and logs
// a warning.
func (e *Engine) nmapDiscoveryWithTargets(ctx context.Context, targets []string, config *Config,
	timeout time.Duration) (sweep, error) {
	if len(targets) == 0 {
		return sweep{hosts: []Result{}}, nil
	}
	if nmapexec.IsIPv6Target(targets[0]) && config.Method == methodARP {
		return sweep{}, stderrors.New(arpIPv6Message)
	}

	// A retry shares the run's time budget instead of getting a fresh one.
	deadline := time.Now().Add(timeout)
	access := e.rawSocketAccess()
	retry := access.Available
	if access.Available {
		result, warnings, runErr := e.runNmapDiscovery(ctx, targets, config, timeout, true)
		if runErr == nil || !isRawSocketError(runErr, warnings) || ctx.Err() != nil {
			return result, runErr
		}
		access = RawSocketAccess{Reason: "privileged nmap run failed: " + runErr.Error()}
		slog.Warn("nmap could not open raw sockets; retrying discovery unprivileged",
			"reason", access.Reason, "warnings", warnings)
	}

	slog.Warn(unprivilegedWarning, "method", config.Method, "reason", access.Reason)
	runTimeout := timeout
	if retry { // a privileged run failed first
		runTimeout = time.Until(deadline)
		if runTimeout <= 0 {
			return sweep{unprivileged: true}, fmt.Errorf("nmap discovery of %d targets timed out after %s: %w",
				len(targets), timeout, nmap.ErrScanTimeout)
		}
	}
	result, _, err := e.runNmapDiscovery(ctx, targets, config, runTimeout, false)
	return result, err
}

// runNmapDiscovery runs one nmap host-discovery sweep of targets and returns
// what it found and nmap's warnings.
func (e *Engine) runNmapDiscovery(ctx context.Context, targets []string, config *Config,
	timeout time.Duration, privileged bool) (sweep, []string, error) {
	found := sweep{unprivileged: !privileged}
	options := e.buildNmapLibraryOptions(targets, config, timeout, privileged)

	// Bound the whole run by the computed timeout. nmapexec kills the
	// process when the context expires (or on cancel) and reports
	// nmap.ErrScanTimeout.
	scanCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	result, warnings, err := nmapexec.Run(scanCtx, options...)
	if stderrors.Is(err, nmap.ErrScanTimeout) {
		if ctx.Err() != nil {
			// The caller's own deadline fired before ours.
			return found, warnings, fmt.Errorf(
				"nmap discovery of %d targets: caller deadline exceeded: %w", len(targets), err)
		}
		return found, warnings, fmt.Errorf(
			"nmap discovery of %d targets timed out after %s: %w", len(targets), timeout, err)
	}
	if err != nil {
		return found, warnings, fmt.Errorf("nmap scan failed: %w", err)
	}

	if len(warnings) > 0 {
		slog.Warn("discovery scan completed with warnings", "warnings", warnings)
	}

	if err := nmapexec.CheckTargets(result, warnings); err != nil {
		return found, warnings, err
	}

	found.run = result
	found.hosts = e.convertNmapResultsToDiscovery(result, config.Method)
	found.silent = probedInSilence(result, warnings, len(targets))
	if found.silent && !privileged {
		// Only raw scans look up a route. A connect probe that fails for lack
		// of one counts as a host that is down, without a warning.
		if routeErr := e.checkRoute(ctx, targets[0]); routeErr != nil {
			slog.Warn("no route to the network after a sweep without answers", "error", routeErr)
			found.silent = false
		}
	}
	return found, warnings, nil
}

// checkRoute returns an error when this machine has no route to ip. Connecting
// a UDP socket looks up the route and sends no packet.
func (e *Engine) checkRoute(ctx context.Context, ip string) error {
	if e.route != nil {
		return e.route(ctx, ip)
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "udp", net.JoinHostPort(ip, "9"))
	if err != nil {
		return fmt.Errorf("look up route to %s: %w", ip, err)
	}
	return conn.Close()
}

// probedInSilence reports whether an nmap run finished normally and probed all
// of its targets, and none answered. nmap counts only the targets it probed
// and, with raw sockets, leaves out those it has no route to and warns about
// probes the kernel refused to send. Without raw sockets the caller must check
// the route.
func probedInSilence(run *nmapexec.Report, warnings []string, targets int) bool {
	if run == nil || run.Stats.Finished.Exit != nmapExitSuccess {
		return false
	}
	for _, warning := range warnings {
		if strings.Contains(strings.ToLower(warning), "sendto") {
			return false
		}
	}
	hosts := run.Stats.Hosts
	return hosts.Up == 0 && hosts.Down == targets && hosts.Total == targets
}

// buildNmapLibraryOptions constructs nmap options using the library for
// target discovery. privileged says whether nmap has raw sockets: nmap does
// not detect file capabilities itself, so it is told with --privileged, or
// told not to try with --unprivileged.
func (e *Engine) buildNmapLibraryOptions(
	targets []string, config *Config, timeout time.Duration, privileged bool,
) []nmap.Option {
	options := []nmap.Option{
		nmap.WithTargets(targets...),
		nmap.WithPingScan(), // Host discovery only (equivalent to -sn)
	}

	if len(targets) > 0 && nmapexec.IsIPv6Target(targets[0]) {
		options = append(options, nmap.WithIPv6Scanning())
	}
	if config.skipReverseDNS {
		options = append(options, nmap.WithDisabledDNSResolution())
	}

	// Add method-specific options
	switch config.Method {
	case methodTCP:
		// TCP SYN ping on common ports
		options = append(options, nmap.WithSYNDiscovery("22", "80", "443", "8080", "8022", "8379"))
	case methodPing, methodICMP:
		// ICMP echo ping
		options = append(options, nmap.WithICMPEchoDiscovery())
	case methodARP:
		// ARP ping for local networks
		options = append(options, nmap.WithCustomArguments("-PR")) //nolint:staticcheck
	}

	if privileged {
		options = append(options, nmap.WithPrivileged())
	} else {
		options = append(options, nmap.WithUnprivileged())
	}

	options = append(options,
		nmap.WithTimingTemplate(discoveryTiming(config.Method)),
		nmap.WithHostTimeout(nmapexec.HostTimeoutDuration(discoveryHostTimeout(timeout))))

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
func discoveryHostTimeout(scanTimeout time.Duration) time.Duration {
	if scanTimeout <= 0 {
		return hostTimeout
	}
	return min(hostTimeout, scanTimeout)
}

// convertNmapResultsToDiscovery converts nmap library results to discovery results.
func (e *Engine) convertNmapResultsToDiscovery(nmapResult *nmapexec.Report, method string) []Result {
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
				result.Vendor = resolveVendor(oui.Init(""), addr.Addr, addr.Vendor)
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

// markJobStarted stamps the started_at of a running discovery job, and reports
// whether the job is still to be run.
func (e *Engine) markJobStarted(ctx context.Context, jobID uuid.UUID) (bool, error) {
	if e.db == nil {
		return true, nil
	}
	return db.NewDiscoveryRepository(e.db).MarkDiscoveryJobStarted(ctx, jobID, time.Now())
}

// saveDiscoveryJob saves or updates a discovery job in the database.
func (e *Engine) saveDiscoveryJob(ctx context.Context, job *db.DiscoveryJob) error {
	return db.NewDiscoveryRepository(e.db).SaveDiscoveryJob(ctx, job)
}

// WaitForCompletion waits for a discovery job to complete, fail or time out.
// It polls the job's status, and returns ctx's error as soon as ctx ends.
func (e *Engine) WaitForCompletion(ctx context.Context, jobID uuid.UUID, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	repo := db.NewDiscoveryRepository(e.db)

	for time.Now().Before(deadline) {
		status, _, err := repo.DiscoveryJobStatus(ctx, jobID)
		switch {
		case stderrors.Is(err, sql.ErrNoRows):
			// The job row is not written yet; poll again.
		case err != nil:
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("failed to check job status: %w", err)
		case status == db.DiscoveryJobStatusCompleted:
			return nil
		case status == db.DiscoveryJobStatusFailed:
			return fmt.Errorf("discovery job failed")
		case status != db.DiscoveryJobStatusRunning:
			return fmt.Errorf("unknown job status: %s", status)
		}

		if err := sleepUntil(ctx, deadline, retryInterval); err != nil {
			return err
		}
	}

	return fmt.Errorf("discovery job did not complete within %v", timeout)
}

// sleepUntil waits for interval, or until deadline if that is sooner. It
// returns ctx's error if ctx ends first.
func sleepUntil(ctx context.Context, deadline time.Time, interval time.Duration) error {
	if remaining := time.Until(deadline); remaining < interval {
		interval = remaining
	}
	if interval <= 0 {
		return nil
	}
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// resolveVendor picks the vendor for a MAC. nmap's vendor wins when it has
// one, because stored vendors are what saved filters match and IEEE spells
// names differently ("Apple, Inc." vs "Apple"); the exception is a 28- or
// 36-bit IEEE assignment, which names a more specific holder than nmap's
// 24-bit list can. With no nmap vendor the IEEE lookup answers, and a
// locally administered MAC nothing names is labeled randomized.
func resolveVendor(tbl *oui.Table, mac, nmapVendor string) string {
	v, bits, ok := tbl.LookupBits(mac)
	if nmapVendor != "" && (!ok || bits <= ouiBaseBits) {
		return nmapVendor
	}
	if ok {
		return v
	}
	return tbl.VendorFor(mac)
}

// ouiBaseBits is the size of an MA-L assignment, the only kind nmap knows.
const ouiBaseBits = 24

// classifyDiscoveredHosts re-runs the device type classifier for discovered
// hosts that reported a MAC vendor, the one classifier signal discovery adds.
// Errors are logged: classification must not fail a discovery run.
func (e *Engine) classifyDiscoveredHosts(ctx context.Context, results []Result) {
	repo := db.NewHostRepository(e.db)
	for i := range results {
		if context.Cause(ctx) == errStoppedByUser {
			return
		}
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
	_, err := e.saveDiscoveredHostsTrackNew(ctx, results)
	return err
}

// saveDiscoveredHostsTrackNew saves discovery results to the hosts table and
// returns the IP addresses of newly inserted hosts (excluding existing updated
// hosts, DHCP moves, and any failed inserts).
func (e *Engine) saveDiscoveredHostsTrackNew(ctx context.Context, results []Result) ([]net.IP, error) {
	newIPs, _, err := e.saveDiscoveredHostsInNetwork(ctx, "", results, time.Time{})
	return newIPs, err
}

// responseTimeMS returns a response time in whole milliseconds, 0 when none was
// measured. One below 1 ms counts as 1 ms, since 0 would drop it from the
// host's average.
func responseTimeMS(d time.Duration) int {
	if d <= 0 {
		return 0
	}
	return max(1, int(d.Milliseconds()))
}

func (e *Engine) applyScannerMACs(results []Result, before map[string]string) {
	macs := localiface.StillAssigned(before, e.localInterfaces)
	for i := range results {
		result := &results[i]
		if result.Status != db.HostStatusUp || result.MACAddress != "" {
			continue
		}
		if mac := macs[result.IPAddress.String()]; mac != "" {
			result.MACAddress = mac
			result.Vendor = oui.VendorFor(mac)
			result.localInterfaceMAC = true
		}
	}
}

// sweepIPsWithoutMoveEvidence includes local interface addresses, whose
// shared hardware cannot establish that a different address was vacated.
func sweepIPsWithoutMoveEvidence(results []Result) []string {
	ips := make([]string, 0)
	for i := range results {
		result := &results[i]
		if result.IPAddress != nil && (result.localInterfaceMAC || normalizeSweepMAC(result.MACAddress) == "") {
			ips = append(ips, result.IPAddress.String())
		}
	}
	return ips
}

// saveDiscoveredHostsInNetwork persists discovery results for a swept subnet,
// computing sweep-wide MAC counts once so proxy-ARP/shared MACs never trigger
// automatic DHCP host moves. It returns new IPs and the count of committed
// sightings. Replaying a displaced sighting does not count it twice.
func (e *Engine) saveDiscoveredHostsInNetwork(
	ctx context.Context, sweepCIDR string, results []Result, started time.Time,
) ([]net.IP, int, error) {
	if len(results) == 0 {
		return nil, 0, nil
	}

	macCounts := countSweepMACs(results)
	ambiguousIPs := sweepIPsWithoutMoveEvidence(results)

	var saveErrors []string
	var saved int
	var newIPs []net.IP
	var vacatedIDs []uuid.UUID
	conflictedByIP := make(map[string]conflictedSighting)
	movedFromIPs := make([]string, 0)
	movedFromSeen := make(map[string]struct{})
	repo := db.NewDiscoveryRepository(e.db)

	for i := range results {
		if context.Cause(ctx) == errStoppedByUser {
			return newIPs, saved, ctx.Err()
		}
		result := results[i]
		host := &db.DiscoveredHost{
			IPAddress:         result.IPAddress.String(),
			SweepStarted:      started,
			Status:            result.Status,
			Method:            result.Method,
			Vendor:            result.Vendor,
			MACAddress:        normalizeSweepMAC(result.MACAddress),
			LocalInterfaceMAC: result.localInterfaceMAC,
			ResponseTimeMS:    responseTimeMS(result.ResponseTime),
		}
		allowMove := result.canMoveByMAC(macCounts)
		outcome, err := repo.RecordDiscoveredHost(ctx, host, sweepCIDR, ambiguousIPs, allowMove)
		if err != nil {
			slog.Warn("failed to save discovered host", "ip", result.IPAddress, "error", err)
			saveErrors = append(saveErrors, fmt.Sprintf("failed to save host %s: %v", result.IPAddress, err))
			continue
		}
		if outcome.Skipped {
			continue
		}
		saved++
		if outcome.Created {
			newIPs = append(newIPs, result.IPAddress)
		}
		if outcome.VacatedHostID != uuid.Nil {
			vacatedIDs = append(vacatedIDs, outcome.VacatedHostID)
		}
		if outcome.MovedFromIP != "" {
			if _, seen := movedFromSeen[outcome.MovedFromIP]; !seen {
				movedFromSeen[outcome.MovedFromIP] = struct{}{}
				movedFromIPs = append(movedFromIPs, outcome.MovedFromIP)
			}
		}
		if outcome.RecordedConflict {
			conflictedByIP[host.IPAddress] = conflictedSighting{
				ip: result.IPAddress, host: host, allowMove: allowMove,
			}
		}
	}

	reconcileNewIPs, reconcileVacated, skipped, reconcileErrs := reconcileDisplacedSightings(
		ctx, repo, sweepCIDR, ambiguousIPs, movedFromIPs, conflictedByIP)
	// Moving the original host erased its conflict. Each distinct old IP
	// is replayed once, so each skipped or failed replay loses one counted sighting.
	saved -= skipped + len(reconcileErrs)
	newIPs = append(newIPs, reconcileNewIPs...)
	vacatedIDs = append(vacatedIDs, reconcileVacated...)
	saveErrors = append(saveErrors, reconcileErrs...)

	if context.Cause(ctx) == errStoppedByUser {
		return newIPs, saved, ctx.Err()
	}
	if len(vacatedIDs) > 0 {
		if err := repo.MarkVacatedHostsGone(ctx, vacatedIDs); err != nil {
			slog.Warn("failed to mark vacated hosts gone", "count", len(vacatedIDs), "error", err)
			saveErrors = append(saveErrors, fmt.Sprintf("failed to mark vacated hosts gone: %v", err))
		}
	}

	if len(saveErrors) > 0 {
		return newIPs, saved, fmt.Errorf("errors saving hosts: %s", strings.Join(saveErrors, "; "))
	}

	return newIPs, saved, nil
}

type conflictedSighting struct {
	ip        net.IP
	host      *db.DiscoveredHost
	allowMove bool
}

// reconcileDisplacedSightings replays any sighting that initially collided with
// an incumbent that later moved away in the same sweep (e.g. a replacement host
// seen at .10 before the previous owner was seen at .50).
func reconcileDisplacedSightings(
	ctx context.Context,
	repo *db.DiscoveryRepository,
	sweepCIDR string,
	ambiguousIPs []string,
	movedFromIPs []string,
	conflictedByIP map[string]conflictedSighting,
) (newIPs []net.IP, vacatedIDs []uuid.UUID, skipped int, errs []string) {
	for _, oldIP := range movedFromIPs {
		if context.Cause(ctx) == errStoppedByUser {
			break
		}
		sighting, ok := conflictedByIP[oldIP]
		if !ok {
			continue
		}
		outcome, err := repo.RecordDiscoveredHost(
			ctx, sighting.host, sweepCIDR, ambiguousIPs, sighting.allowMove)
		if err != nil {
			slog.Warn("failed to reconcile displaced discovered host",
				"ip", sighting.host.IPAddress, "error", err)
			errs = append(errs, fmt.Sprintf("failed to save host %s: %v", sighting.host.IPAddress, err))
			continue
		}
		if outcome.Skipped {
			skipped++
			continue
		}
		if outcome.Created && sighting.ip != nil {
			newIPs = append(newIPs, sighting.ip)
		}
		if outcome.VacatedHostID != uuid.Nil {
			vacatedIDs = append(vacatedIDs, outcome.VacatedHostID)
		}
	}
	return newIPs, vacatedIDs, skipped, errs
}
