// Package scanning provides core scanning functionality and shared types for scanorama.
// It contains scan execution logic, result processing, XML handling,
// and common data structures used throughout the application.
package scanning

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Ullaakut/nmap/v4"
	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	internaldns "github.com/anstrom/scanorama/internal/dns"
	"github.com/anstrom/scanorama/internal/enrichment"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/localiface"
	"github.com/anstrom/scanorama/internal/logging"
	"github.com/anstrom/scanorama/internal/metrics"
	"github.com/anstrom/scanorama/internal/nmapexec"
)

// Constants for scan configuration validation.
const (
	minTimeoutSeconds           = 60
	nmapDefaultPortCount        = 1000 // ports nmap scans when -p is not given
	minTimeoutSecondsScripted   = 300  // aggressive/comprehensive run NSE scripts
	mediumTimeoutSeconds        = 300
	maxConcurrency              = 20
	ipv6CIDRBits                = 128
	defaultTargetCapacity       = 10
	nullMethodValue             = "NULL"
	scanTypeConnect             = "connect"
	scanTypeSYN                 = "syn"
	scanTypeACK                 = "ack"
	scanTypeUDP                 = "udp"
	scanTypeAggressive          = "aggressive"
	scanTypeComprehensive       = "comprehensive"
	udpTimeoutMultiplier        = 4
	scriptedOverheadNumerator   = 3
	scriptedOverheadDenominator = 2
)

const (
	// Database null value representation.
	nullValue = "NULL"

	// Output formatting constants.
	outputSeparatorLength = 80

	// Port state constants — must match the port_scans_state_check DB constraint.
	portStateOpen     = "open"
	portStateClosed   = "closed"
	portStateFiltered = "filtered"
	portStateUnknown  = "unknown"

	// portStateUnfiltered is nmap's ACK-scan state for a port that answered
	// with a RST. It is never stored (normalizePortState maps it to unknown)
	// but it still proves the host replied.
	portStateUnfiltered     = "unfiltered"
	portStateOpenOrFiltered = "open|filtered"

	// nmapReasonUserSet is the status reason nmap gives a host it was told to
	// treat as up (-Pn) rather than one that answered a probe.
	nmapReasonUserSet = "user-set"

	// Nmap hostname type constants.
	hostnameTypeUser = "user"
	hostnameTypePTR  = "PTR"

	// addrTypeMAC is the type of the MAC entry in nmap's <address> elements.
	addrTypeMAC = "mac"

	// Nmap timing template names.
	timingParanoid = "paranoid"
	timingSneaky   = "sneaky"
	timingPolite   = "polite"
	timingNormal   = "normal"
	timingInsane   = "insane"
)

// CalculateTimeout estimates a reasonable scan timeout based on the number of
// ports, targets, and scan type.
//
// Baseline: 1 second per port per target for TCP connect.
// UDP is ~4× slower due to retransmits and lack of RST responses.
// A floor of minTimeoutSeconds and a ceiling of 1 hour are applied.
func CalculateTimeout(ports string, targetCount int, scanType string) int {
	ports = portsForScan(scanType, ports)
	portCount := countPorts(ports)
	if portCount <= 0 {
		portCount = nmapDefaultPortCount
	}
	if targetCount <= 0 {
		targetCount = 1
	}

	// Base: ~1s per port per target for TCP connect at T3 timing.
	seconds := portCount * targetCount

	// UDP is significantly slower — retransmit delays add up.
	hasUDP := HasUDPPorts(ports)
	if scanType == scanTypeUDP || hasUDP {
		seconds *= udpTimeoutMultiplier
	}

	// Aggressive/comprehensive scan types do service detection and scripting —
	// add 50% overhead on the base count, and use a higher floor because NSE
	// scripts routinely take longer than 60s even on a small number of ports.
	isScripted := scanType == scanTypeAggressive || scanType == scanTypeComprehensive
	if isScripted {
		seconds = seconds * scriptedOverheadNumerator / scriptedOverheadDenominator
	}

	floor := minTimeoutSeconds
	if isScripted {
		floor = minTimeoutSecondsScripted
	}
	if seconds < floor {
		seconds = floor
	}
	const maxTimeoutSeconds = 3600
	if seconds > maxTimeoutSeconds {
		seconds = maxTimeoutSeconds
	}
	return seconds
}

// countPorts counts the total number of ports in a port specification,
// handling comma-separated values, ranges (e.g. "1-1024"), and T:/U: prefixes.
func countPorts(ports string) int {
	total := 0
	for _, part := range strings.Split(ports, ",") {
		part = strings.TrimSpace(part)
		// Strip protocol prefix.
		for _, prefix := range []string{"T:", "U:", "t:", "u:"} {
			if strings.HasPrefix(part, prefix) {
				part = part[len(prefix):]
				break
			}
		}
		if part == "" {
			continue
		}
		if strings.Contains(part, "-") {
			bounds := strings.SplitN(part, "-", 2)
			lo, err1 := strconv.Atoi(strings.TrimSpace(bounds[0]))
			hi, err2 := strconv.Atoi(strings.TrimSpace(bounds[1]))
			if err1 == nil && err2 == nil && hi >= lo {
				total += hi - lo + 1
			} else {
				total++ // malformed range — count as 1
			}
		} else {
			total++
		}
	}
	return total
}

// RunScanWithDB is a convenience wrapper that includes database storage.
func RunScanWithDB(config *ScanConfig, database *db.DB) (*ScanResult, error) {
	return RunScanWithContext(context.Background(), config, database)
}

// recordScanDuration records scan duration to Prometheus.
// It is nil-safe: both the global metrics instance and config may be nil.
func recordScanDuration(config *ScanConfig, start time.Time) {
	m := metrics.GetGlobalMetrics()
	if m == nil || config == nil {
		return
	}
	m.RecordScanDuration(config.ScanType, time.Since(start))
}

// runCancelled reports whether a stop or a shutdown ended the run under ctx.
// A deadline that expired is a timeout, not a cancellation.
func runCancelled(ctx context.Context) bool {
	return stderrors.Is(ctx.Err(), context.Canceled)
}

// completionStatus is the status a finished scan is counted under. An error
// after the run was cancelled is not a failure of the scan.
func completionStatus(ctx context.Context, err error) string {
	switch {
	case err == nil:
		return "success"
	case runCancelled(ctx):
		return "cancelled"
	default:
		return "error"
	}
}

// recordScanError counts a scan failure, unless the run was cancelled.
func recordScanError(ctx context.Context, config *ScanConfig, errorType string) {
	if runCancelled(ctx) {
		return
	}
	metrics.GetGlobalMetrics().IncrementScanErrors(config.ScanType, errorType)
}

// RunScanWithContext performs a network scan based on the provided configuration and context.
// It uses nmap to scan the specified targets and ports, returning detailed results
// about discovered hosts and services. If database is provided, results are stored.
// A scan without a ScanID that fails is stored too, as a failed scan job; with a
// ScanID the caller marks its scan job failed.
func RunScanWithContext(
	ctx context.Context, config *ScanConfig, database *db.DB,
) (_ *ScanResult, scanErr error) {
	// Start timing for Prometheus metrics
	scanStart := time.Now()
	defer recordScanDuration(config, scanStart)

	// Log scan start
	logging.Info("Starting scan operation",
		"scan_type", config.ScanType,
		"target_count", len(config.Targets),
		"ports", config.Ports,
		"timeout_sec", config.TimeoutSec)

	// Initialize scan result with start time
	scanResult := NewScanResult()
	nothingToScan := false
	defer func() {
		// A scan with every target excluded did not run, unlike one that failed.
		if nothingToScan {
			return
		}
		scanResult.Complete()
		// Record scan completion metrics
		status := completionStatus(ctx, scanErr)
		metrics.GetGlobalMetrics().IncrementScansTotal(config.ScanType, status)
		logging.Info("Scan operation completed",
			"scan_type", config.ScanType,
			"duration", scanResult.Duration,
			"hosts_scanned", len(scanResult.Hosts),
			"status", status)
		reportRunTimeout(ctx, database, config, scanErr)
		if scanErr != nil {
			recordAdhocFailure(ctx, database, config, scanResult, scanErr)
		}
	}()

	// Validate the configuration
	if err := validateScanConfig(config); err != nil {
		recordScanError(ctx, config, "config_invalid")
		return nil, err
	}

	if proceed, result, err := excludeTargets(ctx, database, config); !proceed {
		nothingToScan = err == nil
		return result, err
	}

	if err := checkSmartRun(ctx, database, config); err != nil {
		return nil, err
	}
	stale, err := checkTargetHosts(ctx, database, config)
	if err != nil {
		return nil, err
	}

	// Use the whole run as the ownership window, even when nmap omits a
	// host time or reports only the second it finished probing that host.
	if database != nil {
		scanResult.ownershipSnapshot, err = db.NewHostRepository(database).ScanSnapshot(ctx)
		if err != nil {
			return nil, fmt.Errorf("check scan ownership: %w", err)
		}
	}

	var scannerMACs map[string]string
	if config.Source != db.ScanSourceRemote {
		scannerMACs = localiface.MACs(config.localInterfaces)
	}

	// Limit nmap's run without imposing its deadline on result storage.
	nmapCtx := ctx
	if config.TimeoutSec > 0 {
		var cancel context.CancelFunc
		nmapCtx, cancel = context.WithTimeout(ctx, time.Duration(config.TimeoutSec)*time.Second)
		defer cancel()
	}

	runs, skipped, err := runScanFamilies(nmapCtx, config)
	if cancelledAfterScan(ctx, err) {
		return nil, errors.WrapScanError(errors.CodeScanFailed, "scan cancelled before its results were stored",
			context.Cause(ctx))
	}
	if err != nil {
		err = scannerError(nmapCtx, config, err, stale)
	}
	if len(runs) == 0 || runCancelled(ctx) {
		return nil, err
	}
	return finishScan(ctx, nmapCtx, database, config, scanResult, runs, skipped, stale, err, scannerMACs)
}

func cancelledAfterScan(ctx context.Context, err error) bool {
	return runCancelled(ctx) && (err == nil || stderrors.Is(err, nmapexec.ErrNoTargets))
}

func finishScan(
	ctx, nmapCtx context.Context, database *db.DB, config *ScanConfig, result *ScanResult,
	runs []*nmapexec.Report, skipped, stale nmapexec.Skipped, scanErr error, scannerMACs map[string]string,
) (*ScanResult, error) {
	for _, run := range runs {
		var batch ScanResult
		convertNmapResults(run, &batch)
		recordScanResults(config.ScanType, batch.Stats, run)
		result.Hosts = append(result.Hosts, batch.Hosts...)
		result.Stats.Up += batch.Stats.Up
		result.Stats.Down += batch.Stats.Down
		result.Stats.Total += batch.Stats.Total
		result.NmapVersion = batch.NmapVersion
	}
	applyScannerMACs(result.Hosts, localiface.StillAssigned(scannerMACs, config.localInterfaces))
	result.SkippedTargets = skipped
	result.SkippedTargets.Merge(stale)
	result.Error = scanErr

	if database != nil {
		if config.rechecksTCPRefusals() {
			result.Duration = time.Since(result.StartTime)
			recheckBulkTCP(nmapCtx, database, config, result)
			if ctx.Err() != nil {
				return nil, errors.WrapScanError(errors.CodeScanFailed, "scan cancelled before its results were stored",
					context.Cause(ctx))
			}
		}
		if err := storeScanResults(ctx, database, config, result, config.ScanID); err != nil {
			recordScanError(ctx, config, "storage_failed")
			result.Error = stderrors.Join(scanErr, fmt.Errorf("failed to store scan results: %w", err))
			return nil, result.Error
		}
	}
	return result, scanErr
}

// applyScannerMACs supplies nmap's missing MAC for an up address owned by
// the scanner. Imported reports go straight to storage, without this lookup.
func applyScannerMACs(hosts []Host, macs map[string]string) {
	for i := range hosts {
		host := &hosts[i]
		if mac := macs[host.Address]; mac != "" && host.Status == db.HostStatusUp && host.MACAddress == "" {
			host.MACAddress = mac
			host.localInterfaceMAC = true
		}
	}
}

// recordScanResults counts the work done by a local scan, even if storage
// later fails. Use the corrected summary: down hosts may have no host entry
// and a target assumed up by -Pn may have been reclassified as unknown.
func recordScanResults(scanType string, stats HostStats, run *nmapexec.Report) {
	m := metrics.GetGlobalMetrics()
	m.IncrementHostsScanned(scanType, db.HostStatusUp, stats.Up)
	m.IncrementHostsScanned(scanType, db.HostStatusDown, stats.Down)
	m.IncrementHostsScanned(scanType, db.HostStatusUnknown, max(0, stats.Total-stats.Up-stats.Down))

	// Sum locally so even a large scan updates Prometheus once per state.
	ports := make(map[string]int)
	for i := range run.Hosts {
		host := &run.Hosts[i]
		for j := range host.Ports {
			ports[normalizePortState(host.Ports[j].State.State)]++
		}
		for _, extra := range host.ExtraPorts {
			ports[normalizePortState(extra.State)] += extra.Count
		}
	}
	for state, count := range ports {
		m.IncrementPortsScanned(scanType, state, count)
	}
}

// scannerError classifies an nmap failure: every target rejected, a timeout,
// missing privileges, or a generic execution failure. It records the matching
// error metric, except for a cancelled run.
func scannerError(ctx context.Context, config *ScanConfig, err error, stale nmapexec.Skipped) error {
	// The message names the rejected targets: it is all the scan record keeps.
	var noTargets *nmapexec.NoTargetsError
	if stderrors.As(err, &noTargets) {
		noTargets.Skipped.Merge(stale)
	}
	if noTargets != nil || stderrors.Is(err, nmapexec.ErrNoTargets) {
		recordScanError(ctx, config, "targets_rejected")
		logging.Error("Scanner rejected every target", "scan_type", config.ScanType, "error", err)
		return errors.WrapScanError(errors.CodeScanFailed, err.Error(), err)
	}

	// Check if this is a timeout error and preserve that information
	if strings.Contains(err.Error(), "timed out") || ctx.Err() == context.DeadlineExceeded {
		recordScanError(ctx, config, "timeout")
		logging.Error("Scanner execution timed out", "scan_type", config.ScanType, "error", err)
		return errors.WrapScanError(errors.CodeTimeout, familyFailureMessage("scan operation timed out", err), err)
	}

	// Detect privilege errors: several nmap features require raw sockets
	// (root / CAP_NET_RAW). Surface a clear, actionable message rather than
	// the generic "scanner execution failed".
	if isPrivilegeError(err) {
		recordScanError(ctx, config, "permission_denied")
		logging.Error("Scanner requires elevated privileges",
			"scan_type", config.ScanType, "os_detection", config.OSDetection, "error", err)
		message := familyFailureMessage(privilegeErrorMessage(config), err)
		return errors.WrapScanError(errors.CodeScanFailed, message, err)
	}

	// A run cancelled by a stop or a shutdown did not fail on its own; the
	// caller records why it ended.
	if runCancelled(ctx) {
		logging.Info("Scanner stopped before it finished", "scan_type", config.ScanType, "error", err)
		return errors.WrapScanError(errors.CodeScanFailed, "scan cancelled", err)
	}

	recordScanError(ctx, config, "execution_failed")
	logging.Error("Scanner execution failed", "scan_type", config.ScanType, "error", err)
	return errors.WrapScanError(errors.CodeScanFailed, familyFailureMessage("scanner execution failed", err), err)
}

// isPrivilegeError reports whether nmap failed for want of raw-socket rights.
func isPrivilegeError(err error) bool {
	errStr := err.Error()
	return strings.Contains(errStr, "Operation not permitted") ||
		strings.Contains(errStr, "requires root privileges") ||
		strings.Contains(errStr, "requires elevated privileges") ||
		strings.Contains(errStr, "raw sockets") ||
		strings.Contains(errStr, "You requested a scan type which requires")
}

// excludeTargets drops excluded targets from config and tells nmap to skip
// the excluded addresses inside the remaining ones. It returns proceed=false,
// with the scan's outcome, when the scan must not run: the exclusions could
// not be read (failing closed, since the scan could otherwise probe hosts the
// user asked never to touch), or every target is excluded. Without a
// database there are no exclusions to apply.
func excludeTargets(ctx context.Context, database *db.DB, config *ScanConfig) (bool, *ScanResult, error) {
	if err := applyExclusions(ctx, database, config); err != nil {
		recordScanError(ctx, config, "exclusions_unavailable")
		return false, nil, errors.WrapScanError(errors.CodeScanFailed, "failed to load network exclusions", err)
	}
	if len(config.Targets) == 0 {
		logging.Info("Every scan target is excluded; nothing to scan", "scan_id", config.ScanID)
		if config.ScanID != nil {
			return false, nil, errors.NewScanError(errors.CodeScanFailed, allExcludedMessage)
		}
		result := NewScanResult()
		result.Complete()
		return false, result, nil
	}
	return true, nil, nil
}

// applyExclusions loads the exclusions that apply to config's targets,
// removes the targets they cover entirely and records the rest in
// config.Exclusions so nmap skips them inside CIDR and hostname targets.
func applyExclusions(ctx context.Context, database *db.DB, config *ScanConfig) error {
	if database == nil {
		config.Exclude(nil)
		return nil
	}
	excluded, err := db.NewNetworkRepository(database).ApplicableExclusions(ctx, config.Targets)
	if err != nil {
		return err
	}
	if skipped := config.Exclude(excluded); skipped > 0 {
		logging.Info("Skipping excluded scan targets", "excluded", skipped, "remaining", len(config.Targets))
	}
	return nil
}

// Exclude removes the targets that excluded covers entirely and adds
// excluded to c.Exclusions, so nmap skips those addresses inside the CIDR
// and hostname targets that remain. The scan's own exclusions are kept. It
// returns how many targets it removed.
func (c *ScanConfig) Exclude(excluded db.ExclusionList) int {
	// Preserve the scan's own exclusions even when network rules have changed.
	excluded = append(excluded, db.ParseExclusionList(strings.Split(strings.Join(c.Exclusions, ","), ","))...)
	if len(excluded) == 0 {
		return 0
	}
	covered := excluded.TargetCoverage()
	kept := make([]string, 0, len(c.Targets))
	for _, target := range c.Targets {
		if !covered(nmapexec.NormalizeTarget(target)) {
			kept = append(kept, target)
		}
	}
	skipped := len(c.Targets) - len(kept)
	c.Targets = kept
	c.Exclusions = excluded.Strings()
	return skipped
}

const allExcludedMessage = "every scan target is excluded"

// normalizePortSpec prepares a validated list for nmap.
func normalizePortSpec(config *ScanConfig) bool {
	config.Ports = portsForScan(config.ScanType, config.Ports)
	return HasUDPPorts(config.Ports)
}

// wantsUDPScan reports whether -sU is needed: the port spec has U: ports, or
// the profile's udp_scan option is set on a scan type that can run it (the
// connect scan cannot).
func wantsUDPScan(config *ScanConfig, hasUDPPorts bool) bool {
	return hasUDPPorts || (config.UDPScan && config.ScanType != scanTypeConnect)
}

// buildScanOptions creates nmap options based on scan configuration.
func buildScanOptions(config *ScanConfig) []nmap.Option {
	hasUDP := normalizePortSpec(config)

	options := []nmap.Option{nmap.WithTargets(config.Targets...)}
	if len(config.Exclusions) > 0 {
		options = append(options, nmap.WithTargetExclusions(config.Exclusions...))
	}
	// Without -p nmap scans its 1000 most common TCP ports.
	if config.Ports != "" {
		options = append(options, nmap.WithPorts(config.Ports))
	}

	if wantsUDPScan(config, hasUDP) {
		options = append(options, nmap.WithUDPScan())
	}

	// Add scan type options with enhanced capabilities
	switch config.ScanType {
	case scanTypeConnect:
		options = append(options, nmap.WithConnectScan())
	case scanTypeSYN:
		options = append(options, nmap.WithSYNScan())
	case scanTypeACK:
		options = append(options, nmap.WithACKScan())
	case scanTypeUDP:
		options = append(options, nmap.WithUDPScan())
	case scanTypeAggressive:
		options = append(options,
			nmap.WithSYNScan(),
			nmap.WithServiceInfo(),
			nmap.WithVersionAll(),
			nmap.WithAggressiveScan(),
		)
	case scanTypeComprehensive:
		options = append(options,
			nmap.WithSYNScan(),
			nmap.WithServiceInfo(),
			nmap.WithVersionAll(),
			nmap.WithDefaultScript(),
		)
	}

	if config.OSDetection {
		options = append(options, nmap.WithOSDetection())
	}

	options = append(options, profileTuningOptions(config)...)

	// Tell nmap to assume it is fully privileged when the scan requires raw
	// sockets (SYN/ACK/UDP/OS-detection). This is necessary when the nmap
	// binary runs via SUID root or Linux capabilities (CAP_NET_RAW): without
	// --privileged nmap checks its own EUID and may abort before even trying,
	// even though it actually has the OS-level access it needs.
	// Connect-only scans without OS detection never need raw sockets, so we
	// leave --privileged off to avoid unnecessary permission escalation.
	if scanNeedsPrivileged(config, hasUDP) {
		options = append(options, nmap.WithPrivileged())
	}

	// Add nmap timing template. The Timing field (set from the scan profile) takes
	// precedence. If not set, fall back to a concurrency-based heuristic.
	if opt := buildTimingOption(config.Timing); opt != nil {
		options = append(options, opt)
	} else if config.Concurrency > maxConcurrency {
		// No explicit timing — apply T4 when high concurrency is requested,
		// otherwise leave nmap to use its own default (T3).
		options = append(options, nmap.WithTimingTemplate(nmap.TimingAggressive))
	}

	if timeout := config.hostTimeout(); timeout > 0 {
		options = append(options, nmap.WithHostTimeout(nmapexec.HostTimeoutDuration(timeout)))
	}

	// Add host discovery options for better reliability and useful scanning options
	options = append(options,
		nmap.WithSkipHostDiscovery(), // Skip ping and go straight to port scan
		nmap.WithVerbosity(1),        // Basic verbosity for better debugging
	)

	return options
}

// A profile can shorten the per-host limit without changing the deadline
// for the whole scan. Otherwise keep the scan's timeout.
func (c *ScanConfig) hostTimeout() time.Duration {
	deadline := time.Duration(c.TimeoutSec) * time.Second
	if c.HostTimeout > 0 && (deadline <= 0 || c.HostTimeout < deadline) {
		return c.HostTimeout
	}
	return deadline
}

// profileTuningOptions returns the nmap options for the tuning a scan takes
// from its profile: service detection, NSE scripts, retries, rate and delay.
// -sV and -sC are skipped for scan types whose own flags already include them.
func profileTuningOptions(config *ScanConfig) []nmap.Option {
	var options []nmap.Option
	includesServiceInfo := config.ScanType == scanTypeAggressive || config.ScanType == scanTypeComprehensive
	if config.ServiceDetection && !includesServiceInfo {
		options = append(options, nmap.WithServiceInfo())
	}
	// -A (aggressive) and the comprehensive type both run the default scripts.
	if config.DefaultScripts && !includesServiceInfo {
		options = append(options, nmap.WithDefaultScript())
	}
	if len(config.Scripts) > 0 {
		options = append(options, nmap.WithScripts(config.Scripts...))
	}
	if config.MaxRetries != nil && *config.MaxRetries >= 0 {
		options = append(options, nmap.WithMaxRetries(*config.MaxRetries))
	}
	if config.MaxRatePPS > 0 {
		options = append(options, nmap.WithMaxRate(config.MaxRatePPS))
	}
	if config.ScanDelay > 0 {
		options = append(options, nmap.WithScanDelay(config.ScanDelay.Truncate(time.Millisecond)))
	}
	return options
}

// buildTimingOption maps a timing string from the scan profile to the
// corresponding nmap timing-template option. It returns nil when the timing
// value is empty or unrecognized so the caller can apply its own fallback.
func buildTimingOption(timing string) nmap.Option {
	switch timing {
	case timingParanoid:
		return nmap.WithTimingTemplate(nmap.TimingSlowest)
	case timingSneaky:
		return nmap.WithTimingTemplate(nmap.TimingSneaky)
	case timingPolite:
		return nmap.WithTimingTemplate(nmap.TimingPolite)
	case timingNormal:
		return nmap.WithTimingTemplate(nmap.TimingNormal)
	case scanTypeAggressive:
		return nmap.WithTimingTemplate(nmap.TimingAggressive)
	case timingInsane:
		return nmap.WithTimingTemplate(nmap.TimingFastest)
	default:
		return nil
	}
}

// convertNmapResults converts nmap results to our internal format.
func convertNmapResults(result *nmapexec.Report, scanResult *ScanResult) {
	scanResult.NmapVersion = result.Version

	// Convert stats
	scanResult.Stats = HostStats{
		Up:    result.Stats.Hosts.Up,
		Down:  result.Stats.Hosts.Down,
		Total: result.Stats.Hosts.Total,
	}

	// Convert hosts. A host nmap counted as up only because of -Pn is not
	// counted as up here either (see hostStatusFromNmap).
	scanResult.Hosts = make([]Host, 0, len(result.Hosts))
	folded := foldedPortsByAddress(result)
	for i := range result.Hosts {
		var summarized []foldedPorts
		if addresses := result.Hosts[i].Addresses; len(addresses) > 0 {
			summarized = folded[addresses[0].Addr]
		}
		host := convertNmapHost(&result.Hosts[i], summarized...)
		if host == nil {
			continue
		}
		// A host downgraded to unknown leaves hosts_up but is deliberately
		// not added to hosts_down: nothing showed it is down either.
		if result.Hosts[i].Status.State == db.HostStatusUp && host.Status != db.HostStatusUp &&
			scanResult.Stats.Up > 0 {
			scanResult.Stats.Up--
		}
		scanResult.Hosts = append(scanResult.Hosts, *host)
	}
}

// hostStatusFromNmap returns the status a scan has evidence for. Scans run
// nmap with -Pn, so nmap reports every target as up with reason "user-set",
// whether or not anything answered. Such a host counts as up only when
// hostAnswered finds a reply from it; otherwise its status is unknown, which
// storage treats as "no information": no new row, no status change, no
// post-scan follow-up. Any other reason (syn-ack, arp-response, echo-reply,
// ...) is a real reply and nmap's state is kept.
func hostStatusFromNmap(h *nmap.Host) string {
	if h.Status.State != db.HostStatusUp || h.Status.Reason != nmapReasonUserSet {
		return h.Status.State
	}
	if hostAnswered(h) {
		return db.HostStatusUp
	}
	return db.HostStatusUnknown
}

// hostAnswered reports whether any port result proves the target replied:
//   - a listed port that is open, closed or unfiltered (ACK scan RST);
//   - a filtered port whose ICMP reject (port-unreach, admin-, host- or
//     net-prohibited) came from the target itself, as iptables/firewalld
//     REJECT rules send; nmap sets reason_ip only when another address
//     (a router) sent the ICMP, so an empty reason_ip means the target;
//   - nmap's <extraports> summary of collapsed ports (more than ~25 in one
//     state) with closed or unfiltered ports.
//
// Filtered and open|filtered ports otherwise prove nothing: an unused address
// gives exactly that. Collapsed filtered extraports are not counted even when
// their reason is an ICMP reject, because the summary does not say who sent it.
//
// Known limits:
//   - The ICMP-reject rule applies to SYN and other raw scans. Under a
//     connect scan (-sT) Linux maps ICMP codes 10/13 (e.g. firewalld's
//     icmp-host-prohibited) to EHOSTUNREACH, which nmap reports as
//     host-unreach with no reason_ip, so such a host stays unknown.
//   - An upstream firewall that answers for an unused address with
//     "REJECT --reject-with tcp-reset" (or similar) produces closed ports
//     that look like they come from the target, so that address counts as
//     up. ICMP rejects a router forwards carry its reason_ip and are excluded.
func hostAnswered(h *nmap.Host) bool {
	for i := range h.Ports {
		st := &h.Ports[i].State
		switch st.State {
		case portStateOpen, portStateClosed, portStateUnfiltered:
			return true
		case portStateFiltered:
			if targetRejectReasons[st.Reason] && (st.ReasonIP == "" || isTargetAddress(h, st.ReasonIP)) {
				return true
			}
		}
	}
	for _, ep := range h.ExtraPorts {
		if ep.Count > 0 && (ep.State == portStateClosed || ep.State == portStateUnfiltered) {
			return true
		}
	}
	return false
}

// targetRejectReasons are the nmap port reasons for an ICMP reject that a
// firewall on the host itself sends. host-unreach and net-unreach are left
// out: the local kernel reports host-unreach for an address nothing answers
// ARP for, and routers send both for unused addresses.
var targetRejectReasons = map[string]bool{
	"port-unreach":     true,
	"admin-prohibited": true,
	"host-prohibited":  true,
	"net-prohibited":   true,
}

// isTargetAddress reports whether ip is one of the host's own addresses.
func isTargetAddress(h *nmap.Host, ip string) bool {
	address := net.ParseIP(ip)
	for _, a := range h.Addresses {
		if address != nil && address.Equal(net.ParseIP(a.Addr)) {
			return true
		}
	}
	return false
}

// canonicalAddress writes an IPv4-mapped IPv6 address as the IPv4 address it is,
// so that all that a scan stores of a host is of one address.
func canonicalAddress(address string) string {
	if ip := net.ParseIP(address); ip != nil {
		return ip.String()
	}
	return address
}

// convertNmapHost converts a single nmap host to our format. folded are the
// ports nmap summarized for it (see foldedPortsByAddress).
func convertNmapHost(h *nmap.Host, folded ...foldedPorts) *Host {
	if len(h.Addresses) == 0 {
		return nil
	}

	host := &Host{
		Address:  canonicalAddress(h.Addresses[0].Addr),
		Status:   hostStatusFromNmap(h),
		Ports:    make([]Port, 0, len(h.Ports)),
		folded:   folded,
		timedOut: h.TimedOut,
	}

	// Capture the DNS name used as the scan target (type="user") or the
	// PTR record (type="PTR") from nmap's <hostnames> element.
	// Prefer "user" so the name the operator typed is preserved over reverse DNS.
	for _, hn := range h.Hostnames {
		if hn.Type == hostnameTypeUser {
			host.targetName = hn.Name
			host.Hostname, host.hostnameFromPTR = hn.Name, false
			break
		}
		if hn.Type == hostnameTypePTR && host.Hostname == "" {
			host.Hostname, host.hostnameFromPTR = hn.Name, true
		}
	}
	// A reverse lookup answered over mDNS ends in .local, which is no domain.
	host.Hostname = enrichment.StripMDNSSuffix(host.Hostname)

	for _, a := range h.Addresses {
		if a.AddrType == addrTypeMAC {
			host.MACAddress = a.Addr
		}
	}

	for j := range h.Ports {
		p := &h.Ports[j]
		port := Port{
			Number:         p.ID,
			Protocol:       p.Protocol,
			State:          normalizePortState(p.State.State),
			Service:        p.Service.Name,
			serviceTLS:     p.Service.Tunnel == "ssl",
			Version:        p.Service.Version,
			ServiceInfo:    p.Service.Product,
			NSE:            parsePortScripts(p.Scripts),
			openOrFiltered: p.State.State == portStateOpenOrFiltered,
		}
		port.nmapDetails = nmapServiceDetails(&p.Service, port.State == db.PortStateOpen)
		host.Ports = append(host.Ports, port)
	}
	dropForeignTitles(host)

	applyNmapMatches(host, h, folded)
	parseHostScripts(h.HostScripts, host)

	setHostTimes(host, h)
	host.PortCount = len(h.Ports)
	for _, extra := range h.ExtraPorts {
		host.PortCount += extra.Count
	}

	return host
}

// setHostTimes sets when nmap started and finished the host and how long it took.
// nmap.Timestamp is an alias for time.Time, so a zero value means the attribute
// was absent in the XML (host was down or timing not reported).
func setHostTimes(host *Host, h *nmap.Host) {
	start := time.Time(h.StartTime)
	end := time.Time(h.EndTime)
	if end.Unix() > 0 { // An endtime of 0 is no time either.
		host.observedAt = end
	}
	if start.Unix() > 0 {
		host.startedAt = start
	}
	if start.Unix() > 0 && !end.Before(start) {
		// nmap reports whole seconds, so a fast host starts and ends in the same one.
		ms := int(max(end.Sub(start), time.Second).Milliseconds())
		host.ScanDurationMs = &ms
	}
}

// normalizePortState maps nmap compound states to the four values allowed by
// the port_scans_state_check DB constraint: open, closed, filtered, unknown.
//
// Neither compound state confirms a reply from an open port. Store both as
// filtered so unanswered probes do not count as open services.
// Any other unrecognized value falls back to "unknown".
func normalizePortState(state string) string {
	switch state {
	case portStateOpen, portStateClosed, portStateFiltered, portStateUnknown:
		return state
	case portStateOpenOrFiltered, "closed|filtered":
		return portStateFiltered
	default:
		return portStateUnknown
	}
}

// validateScanConfig verifies that all scan parameters are valid.
// It checks target specification, port ranges, and scan type.
func validateScanConfig(config *ScanConfig) error {
	err := config.Validate()
	if err != nil && !errors.IsCode(err, errors.CodeValidation) {
		return errors.WrapScanError(errors.CodeValidation, "invalid configuration", err)
	}
	return err
}

// PrintResults displays scan results in a human-readable format on stdout.
// The output includes host status, open ports, and detected services.
func PrintResults(result *ScanResult) {
	if result == nil {
		fmt.Println("No results available")
		return
	}

	fmt.Println("Scan Results:")
	fmt.Println("=============")
	fmt.Printf("Scan started: %s\n", result.StartTime.Format(time.RFC3339))
	fmt.Printf("Scan duration: %v\n", result.Duration)
	fmt.Printf("Total hosts: %d, Up: %d, Down: %d\n\n",
		result.Stats.Total, result.Stats.Up, result.Stats.Down)

	for i := range result.Hosts {
		host := &result.Hosts[i]
		fmt.Printf("Host: %s (%s)\n", host.Address, host.Status)
		if host.Status != "up" {
			continue
		}

		if len(host.Ports) == 0 {
			fmt.Println("No open ports found")
			continue
		}

		fmt.Println("Open Ports:")
		fmt.Printf("%-6s %-10s %-15s %-20s %s\n",
			"Port", "Protocol", "State", "Service", "Version")
		fmt.Printf("%s\n", strings.Repeat("-", outputSeparatorLength))

		for _, port := range host.Ports {
			version := port.Version
			if identity.IgnoreNmapProduct(port.ServiceInfo) {
				version = ""
			} else if port.ServiceInfo != "" {
				if version != "" {
					version += " "
				}
				version += port.ServiceInfo
			}
			fmt.Printf("%-6d %-10s %-15s %-20s %s\n",
				port.Number, port.Protocol, port.State,
				port.Service, version)
		}
		fmt.Println()
	}
}

// scanNeedsPrivileged reports whether the scan configuration requires raw
// socket access (CAP_NET_RAW / SUID root). Used to decide whether to pass
// --privileged to nmap so it does not abort its own EUID pre-check when
// running via SUID or Linux capabilities.
func scanNeedsPrivileged(config *ScanConfig, hasUDP bool) bool {
	return config.OSDetection ||
		hasUDP ||
		config.ScanType == scanTypeSYN ||
		config.ScanType == scanTypeACK ||
		config.ScanType == scanTypeUDP ||
		config.ScanType == scanTypeAggressive ||
		config.ScanType == scanTypeComprehensive
}

// privilegeErrorMessage returns an actionable error string explaining which
// nmap feature triggered the raw-socket requirement and how to resolve it.
// Three distinct cases in priority order:
//  1. OS detection (-O) — can be disabled in the profile.
//  2. UDP ports in the port list — UDP always needs CAP_NET_RAW.
//  3. A privileged TCP scan type (syn, ack, …) — suggest 'connect'.
func privilegeErrorMessage(config *ScanConfig) string {
	switch {
	case config.OSDetection:
		return "OS detection (-O) requires root privileges (CAP_NET_RAW); " +
			"disable OS detection in the scan profile or run the daemon as root"
	case strings.Contains(config.Ports, "U:"):
		return "UDP port scanning requires root privileges (CAP_NET_RAW); " +
			"remove UDP ports from the port list or run the daemon as root"
	default:
		return "scan type '" + config.ScanType + "' requires root privileges (CAP_NET_RAW); " +
			"switch to scan type 'connect' or run the daemon as root"
	}
}

// storeScanResults persists the results of a scan run.
// When scanID is non-nil it is reused as the scan_jobs row ID so that
// GetScanResults (which queries port_scans by job_id) can find the data.
// When scanID is nil a fresh UUID is generated (legacy / CLI path); when that
// scan's results cannot be stored, RunScanWithContext marks its job failed.
// What follows the stored results (see followStoredResults) runs in the
// background.
func storeScanResults(
	ctx context.Context, database *db.DB, config *ScanConfig, result *ScanResult, scanID *uuid.UUID,
) error {
	followUp, err := storeResults(ctx, database, config, result, scanID)
	if config.smartRunID != nil {
		followUp()
	} else {
		go followUp()
	}
	return err
}

// storeResults is storeScanResults without the follow-up, which it returns
// for the caller to run: followUp is never nil, and returns when all that
// follows the stored results is done.
func storeResults(
	ctx context.Context, database *db.DB, config *ScanConfig, result *ScanResult, scanID *uuid.UUID,
) (followUp func(), err error) {
	logging.Debug("Storing scan results", "targets", config.Targets)

	statsJSON, err := scanStatsJSON(result)
	if err != nil {
		return func() {}, err
	}

	jobRepo := db.NewScanJobRepository(database)

	var jobID uuid.UUID
	var statsErr error

	if scanID != nil {
		// The scan_job row was already created by CreateScan/StartScan.
		// Updating stats on the existing row avoids a PK conflict on insert.
		jobID = *scanID
		logging.Debug("Updating existing scan job stats", "job_id", jobID)
		if err := jobRepo.UpdateStats(ctx, jobID, db.JSONB(statsJSON)); err != nil {
			// Continue so port results can still be stored.
			statsErr = fmt.Errorf("failed to update scan job stats: %w", err)
		}
	} else {
		jobID, err = createAdhocScanJob(ctx, database, jobRepo, config, result, statsJSON)
		if err != nil {
			return func() {}, err
		}
	}

	// Store host and port scan results.
	logging.Debug("Storing host results", "host_count", len(result.Hosts))
	started := result.StartTime
	if result.timeUnknown {
		started = time.Time{}
	}
	markAnswerTimes(result.Hosts, started, time.Now())
	bindScanOwners(result, config.TargetHostIDs)
	pluginPorts := config.Probes.Endpoints()
	for i := range result.Hosts {
		host := &result.Hosts[i]
		host.pluginPorts = pluginPorts
		host.storeCoverage = !host.timedOut
		host.recordOSAttempt(config.OSDetection)
	}
	storedHosts, observations, err := storeHostResults(ctx, database, jobID, result.Hosts)
	recordRunPortTally(ctx, database, config, storedHosts, result.Hosts)
	err = stderrors.Join(statsErr, err)
	if scanID == nil && err == nil && result.Error == nil {
		if err = db.NewScanRepository(database).CompleteScan(ctx, jobID); err != nil {
			err = fmt.Errorf("failed to mark ad-hoc scan completed: %w", err)
		}
	}
	// Hosts whose results were stored are followed up even after a partial failure.
	followConfig := *config
	if config.Source == db.ScanSourceRemote || !hasProbeCandidates(observations, pluginPorts) {
		followConfig.Probes = nil
	} else if config.NetworkID == nil {
		// Ad hoc jobs infer their network while storing the job. Use the
		// saved scope instead of inferring it again during enrichment.
		job, lookupErr := jobRepo.GetByID(ctx, jobID)
		if lookupErr != nil {
			logging.Warn("skipping plugins without scan scope", "error", lookupErr)
			followConfig.Probes = nil
		} else {
			followConfig.NetworkID = job.NetworkID
		}
	}
	return func() { followResults(ctx, database, &followConfig, storedHosts, observations) }, err
}

// adhocRecordTimeout bounds the write of a failed scan's record: the queue
// worker, and with it a shutdown, waits for it.
const adhocRecordTimeout = 5 * time.Second

// recordAdhocFailure stores a scan without a ScanID that ended with scanErr as
// a failed scan job, so the failure shows up among the scans. When its results
// were being stored, that ends the job created for them. It does nothing for a
// scan with a ScanID, whose caller marks the existing scan job failed. A
// record that cannot be written is logged; the scan still ends with scanErr.
func recordAdhocFailure(
	ctx context.Context, database *db.DB, config *ScanConfig, result *ScanResult, scanErr error,
) {
	if database == nil || config.ScanID != nil {
		return
	}
	scanErr = withCause(scanErr)
	message := adhocFailureMessage(ctx, scanErr)
	// The run's own context may be what ended the scan.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), adhocRecordTimeout)
	defer cancel()

	// A failed lookup is logged; the record is worth more than its network.
	networkID, _ := adhocScanNetwork(ctx, database, config)
	job, err := newAdhocScanJob(config, result, networkID)
	if err == nil {
		job.CompletedAt = &result.EndTime
		job.ErrorMessage = &message
		err = db.NewScanJobRepository(database).RecordFailed(ctx, job)
	}
	if err != nil {
		logging.Error("Failed to record failed scan",
			"targets", config.Targets, "scan_error", scanErr, "error", err)
	}
}

// withCause adds the cause of a ScanError to its text, which leaves it out:
// "scanner execution failed" alone does not say why. A cause that only repeats
// the message is left out. Only the direct cause is added, so a sanitized
// database error stays sanitized.
func withCause(err error) error {
	var scanErr *errors.ScanError
	if !stderrors.As(err, &scanErr) || scanErr.Cause == nil ||
		strings.Contains(scanErr.Cause.Error(), scanErr.Message) {
		return err
	}
	return fmt.Errorf("%w: %w", err, scanErr.Cause)
}

// adhocFailureMessage is the error_message stored for a scan without a ScanID
// that ended with err under ctx. As for an API scan, one a shutdown cut off
// gets db.ScanShutdownMessage. Only a shutdown cancels such a scan: it has no
// scan job to stop while it runs.
func adhocFailureMessage(ctx context.Context, err error) string {
	if runCancelled(ctx) || stderrors.Is(err, nmapexec.ErrHalted) {
		return db.ScanShutdownMessage
	}
	return err.Error()
}

// scanStats is the scan_stats JSON stored on a scan job.
type scanStats struct {
	HostsUp         int     `json:"hosts_up"`
	HostsDown       int     `json:"hosts_down"`
	TotalHosts      int     `json:"total_hosts"`
	DurationSeconds float64 `json:"duration_seconds"`
	NmapVersion     string  `json:"nmap_version,omitempty"`
	// SkippedTargets lists targets skipped before or during the scan.
	// SkippedTargetCount counts all of them. ScanRepository reads both.
	SkippedTargets     []db.SkippedTarget `json:"skipped_targets,omitempty"`
	SkippedTargetCount int                `json:"skipped_target_count,omitempty"`
	BulkTCPRefusals    *bulkTCPRefusals   `json:"bulk_tcp_refusals,omitempty"`
}

// scanStatsJSON encodes result's summary for scan_jobs.scan_stats. It
// records the nmap version so a service or OS guess can be traced to the
// fingerprint databases that produced it.
func scanStatsJSON(result *ScanResult) (string, error) {
	// RunScanWithContext defers Complete until after storage. Capture elapsed
	// scan time here without including the database writes.
	duration := result.Duration
	if duration == 0 && !result.StartTime.IsZero() {
		duration = time.Since(result.StartTime)
	}

	skipped := make([]db.SkippedTarget, 0, len(result.SkippedTargets.Targets))
	for _, s := range result.SkippedTargets.Targets {
		skipped = append(skipped, db.SkippedTarget(s))
	}

	b, err := json.Marshal(scanStats{
		HostsUp:            result.Stats.Up,
		HostsDown:          result.Stats.Down,
		TotalHosts:         result.Stats.Total,
		DurationSeconds:    duration.Seconds(),
		NmapVersion:        result.NmapVersion,
		SkippedTargets:     skipped,
		SkippedTargetCount: result.SkippedTargets.Total,
		BulkTCPRefusals:    result.bulkTCPRefusals,
	})
	if err != nil {
		return "", fmt.Errorf("encode scan stats: %w", err)
	}
	return string(b), nil
}

func followResults(ctx context.Context, database *db.DB, config *ScanConfig, stored []*db.Host, observations []Host) {
	if config.smartRunID != nil {
		followStoredResults(ctx, database, config, stored, observations)
		return
	}
	followStoredResults(context.Background(), database, config, stored, observations)
}

// followStoredResults runs what follows a scan whose results are stored:
// alert evaluation, knowledge scores, enrichment and the post-scan hook. It
// returns when all of it is done.
//
// After a scan another machine ran (source remote) nothing here connects to
// the hosts, looks them up or queues a scan of them. This server may not
// reach that segment at all, and where the scanner's address range is also
// in use near the server, the same address is another device: its banners,
// SNMP data and names would be stored on the host the scanner saw, and a
// smart-scan stage would scan a device nobody asked about. Such a scan keeps
// what its report says, NSE output included, and refreshes device types.
func followStoredResults(
	ctx context.Context, database *db.DB, config *ScanConfig, stored []*db.Host, observations []Host,
) {
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(callAlertEvaluator)
	if config.smartRunID != nil {
		followSmartRun(ctx, database, config, stored, observations)
		return
	}

	remote := config.Source == db.ScanSourceRemote
	if len(stored) == 0 {
		if config.ProbeIdentitySNMP && !remote {
			runSNMPEnrichment(ctx, database, observations, config)
		}
		return
	}
	hostIDs := make([]uuid.UUID, 0, len(stored))
	for _, h := range stored {
		hostIDs = append(hostIDs, h.ID)
	}
	if remote {
		// Store NSE data before refreshing the device type.
		runNSEDataStorage(database, stored, observations)
		refreshScanDeviceTypes(database, hostIDs)
		return
	}

	// Refresh device types after storing scan results. The post-scan
	// hook waits for enrichment (see enrichThenReEvaluate).
	enrichThenReEvaluate(database, hostIDs, config.ScanID,
		func() []uuid.UUID {
			return runPluginEnrichment(ctx, database, config, stored, observations)
		},
		func() { refreshScanDeviceTypes(database, hostIDs) },
		func() { runBannerEnrichment(ctx, database, observations) },
		func() { runSNMPEnrichment(ctx, database, observations, config) },
		func() { runNSEDataStorage(database, stored, observations) },
		func() { runDNSEnrichment(ctx, database, stored) },
		func() { runMDNSEnrichment(ctx, database, stored) },
		func() { awaitScanEnd(database, config.ScanID) },
	)
}

const (
	scanEndTimeout  = 10 * time.Second
	scanEndInterval = 100 * time.Millisecond
)

// awaitScanEnd waits until the scan is no longer marked running. The caller of a
// scan with an ID does that right after the results are stored, while this
// follow-up runs. Until then, the timing of the scan does not count.
func awaitScanEnd(database *db.DB, scanID *uuid.UUID) {
	if scanID == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), scanEndTimeout)
	defer cancel()
	ticker := time.NewTicker(scanEndInterval)
	defer ticker.Stop()
	jobs := db.NewScanJobRepository(database)
	for {
		job, err := jobs.GetByID(ctx, *scanID)
		if err != nil {
			logging.Warn("Following up a scan without knowing that it ended", "scan_id", *scanID, "error", err)
			return
		}
		if job.Status != db.ScanJobStatusRunning {
			return
		}
		select {
		case <-ctx.Done():
			logging.Warn("Following up a scan that is still marked running", "scan_id", *scanID)
			return
		case <-ticker.C:
		}
	}
}

// enrichThenReEvaluate runs the enrichment tasks concurrently and, once all
// of them have returned, calls the post-scan hook for hostIDs. The hook
// decides a host's next smart-scan stage, so it must see what enrichment
// stored: run alongside it, it judged a host on the scan alone, so after an
// identity scan the name DNS enrichment found was not there yet, and nothing
// evaluated the host again until some other scan touched it (#1292).
func enrichThenReEvaluate(
	database *db.DB, hostIDs []uuid.UUID, scan *uuid.UUID, identify func() []uuid.UUID, tasks ...func(),
) {
	var wg sync.WaitGroup
	for _, task := range tasks {
		wg.Go(task)
	}
	changed := identify()
	wg.Wait()
	// Refresh the type after all collectors finish storing their observations.
	if len(changed) > 0 {
		refreshScanDeviceTypes(database, changed)
	}
	if len(hostIDs) > 0 {
		callPostScanHook(database, hostIDs, scan)
	}
}

// createAdhocScanJob handles the nil-scanID path in storeScanResults (the
// scheduler's per-host scans): it creates a running scan_job row and returns
// its UUID for storing results before setting the final status.
func createAdhocScanJob(
	ctx context.Context,
	database *db.DB,
	jobRepo *db.ScanJobRepository,
	config *ScanConfig,
	result *ScanResult,
	statsJSON string,
) (uuid.UUID, error) {
	if len(config.Targets) == 0 {
		return uuid.Nil, fmt.Errorf("cannot create ad-hoc scan job: no targets specified")
	}
	networkID, err := adhocScanNetwork(ctx, database, config)
	if err != nil {
		return uuid.Nil, err
	}
	return insertAdhocScanJob(ctx, jobRepo, config, result, statsJSON, networkID)
}

// insertAdhocScanJob creates the running scan_job row of an ad-hoc scan,
// linked to networkID unless that is uuid.Nil, and returns its ID.
func insertAdhocScanJob(
	ctx context.Context,
	jobRepo *db.ScanJobRepository,
	config *ScanConfig,
	result *ScanResult,
	statsJSON string,
	networkID uuid.UUID,
) (uuid.UUID, error) {
	scanJob, err := newAdhocScanJob(config, result, networkID)
	if err != nil {
		return uuid.Nil, err
	}
	scanJob.Status = db.ScanJobStatusRunning
	scanJob.ScanStats = db.JSONB(statsJSON)

	logging.Debug("Creating scan job", "job_id", scanJob.ID, "network_id", scanJob.NetworkID)
	if err := jobRepo.Create(ctx, scanJob); err != nil {
		logging.Error("Failed to create scan job", "error", err)
		return uuid.Nil, fmt.Errorf("failed to create scan job: %w", err)
	}
	logging.Debug("Successfully created scan job", "job_id", scanJob.ID)
	return scanJob.ID, nil
}

// newAdhocScanJob describes the scan_job row of a scan without a ScanID,
// without a status. It is linked to networkID unless that is uuid.Nil, and
// stores its own name, targets, ports and scan type in execution_details, as
// API scans do. Every job built for one result has the same ID: an insert that
// failed may still have been committed, and must not lead to a second row.
func newAdhocScanJob(config *ScanConfig, result *ScanResult, networkID uuid.UUID) (*db.ScanJob, error) {
	name := config.Name
	if name == "" {
		name = strings.Join(config.Targets, ", ")
	}
	details, err := db.RunDetails{
		Name:        name,
		Targets:     append([]string{}, config.Targets...), // stored as [] when nil
		Ports:       config.Ports,
		ScanType:    config.ScanType,
		OSDetection: config.OSDetection,
		RunOptions:  db.ScanRunOptions{ServiceDetection: config.ServiceDetection},
	}.JSON()
	if err != nil {
		return nil, err
	}

	if result.adhocJobID == uuid.Nil {
		result.adhocJobID = uuid.New()
	}
	scanJob := &db.ScanJob{
		ID:               result.adhocJobID,
		StartedAt:        &result.StartTime,
		ExecutionDetails: details,
	}
	if networkID != uuid.Nil {
		scanJob.NetworkID = &networkID
	}
	if config.Source != "" {
		scanJob.Source = &config.Source
	}
	return scanJob, nil
}

// adhocScanNetwork returns the network an ad-hoc scan job is linked to:
// config.NetworkID when set, else the most specific registered network
// containing the first target, or uuid.Nil when there is none or no target.
func adhocScanNetwork(ctx context.Context, database *db.DB, config *ScanConfig) (uuid.UUID, error) {
	if config.NetworkID != nil {
		return *config.NetworkID, nil
	}
	if len(config.Targets) == 0 {
		return uuid.Nil, nil
	}
	target := config.Targets[0]
	networkID, err := findContainingNetwork(ctx, database, normaliseToCIDR(ctx, target))
	if err != nil {
		logging.Error("Failed to look up containing network", "error", err)
		return uuid.Nil, fmt.Errorf("failed to look up containing network: %w", err)
	}
	if networkID == uuid.Nil {
		logging.Debug("Ad-hoc scan has no registered containing network", "target", target)
	}
	return networkID, nil
}

// normaliseToCIDR converts a raw scan target into a CIDR string suitable for
// host-route suffix.  Hostnames are resolved via DNS; if the first returned
// address is an IP, it is used.  Plain CIDR strings are returned unchanged.
// If no normalisation is possible, the original string is returned and the
// caller will receive a DB-level error.
func normaliseToCIDR(ctx context.Context, target string) string {
	if ip := net.ParseIP(target); ip != nil {
		if ip.To4() != nil {
			return ip.String() + "/32"
		}
		return ip.String() + "/128"
	}

	// Already a CIDR — pass through unchanged.
	if strings.Contains(target, "/") {
		return target
	}

	// Hostname — resolve and use the first address.
	addrs, err := net.DefaultResolver.LookupHost(ctx, target)
	if err != nil || len(addrs) == 0 {
		return target // fallback: DB will reject invalid inet values
	}
	if resolved := net.ParseIP(addrs[0]); resolved != nil {
		if resolved.To4() != nil {
			return resolved.String() + "/32"
		}
		return resolved.String() + "/128"
	}
	return target
}

// processHostForScan processes a single host for scanning, preserving discovery data.
// Uses transaction-safe approach to handle race conditions between discovery and scan.
//
// Only an up host is stored. For a down host, an existing row gets its status
// set to down and nothing else, and an unknown address gets no row. Any other
// state (unknown, skipped, or an -Pn host with no answering port, see
// hostStatusFromNmap) says nothing about the host, so nothing is written.
// In all of these cases it returns a nil host and no port scans.
//
// The report of a remote scan can be older than what is known of the host. Its ports
// and matching adapter sighting have their own observation times.
func processHostForScan(ctx context.Context, database *db.DB, hostRepo *db.HostRepository,
	host *Host, jobID uuid.UUID) (*db.Host, []*db.PortScan, error) {
	ipAddr := db.IPAddr{IP: net.ParseIP(host.Address)}
	if host.remote {
		hostRepo = hostRepo.ForRemoteScan(host.ownershipSnapshot, host.answeredAt)
	} else {
		hostRepo = hostRepo.ForScan(host.ownershipSnapshot, host.selectedHost)
		if host.localInterfaceMAC {
			hostRepo = hostRepo.WithLocalInterfaceMAC()
		}
	}

	switch host.Status {
	case db.HostStatusUp:
	case db.HostStatusDown:
		if err := hostRepo.MarkDownForScan(ctx, ipAddr); err != nil {
			return nil, nil, fmt.Errorf("failed to mark host %s down: %w", host.Address, err)
		}
		return nil, nil, nil
	default:
		logging.Debug("Skipping host with inconclusive scan state",
			"address", host.Address, "state", host.Status)
		return nil, nil, nil
	}

	dbHost, err := getOrCreateHostSafely(ctx, database, hostRepo, ipAddr, host)
	held := stderrors.Is(err, db.ErrHostHeld)
	if held {
		dbHost, err = ownerOfHeldResults(ctx, hostRepo, host)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get or create host %s: %w", host.Address, err)
	}
	if dbHost == nil {
		// The results may describe another device, so they are dropped.
		logging.Warn("Dropping scan results: address ownership is uncertain or another MAC answered",
			"address", host.Address)
		return nil, nil, nil
	}

	// Persist OS detection data when nmap returned results.
	host.late = held
	if held {
		logging.Info("Storing late scan evidence without replacing newer host data", "address", host.Address)
	} else if host.hasOSReport() {
		persistOSData(ctx, hostRepo, dbHost, host)
	}

	logging.Debug("Using host for scan",
		"address", host.Address,
		"id", dbHost.ID.String(),
		"discovery_method", func() string {
			if dbHost.DiscoveryMethod != nil {
				return *dbHost.DiscoveryMethod
			}
			return nullValue
		}())
	return hostPortScans(ctx, database, dbHost, host, jobID)
}

// ownerOfHeldResults returns the host whose ports a remote scan found although
// UpsertForScan held it, which means that the report is only late. It returns nil when
// the host was held because the results may be another device's (see
// db.HostRepository.RecordLateSighting), or have no time.
func ownerOfHeldResults(ctx context.Context, hostRepo *db.HostRepository, host *Host) (*db.Host, error) {
	if !host.remote {
		return nil, nil
	}
	owner, err := hostRepo.RecordLateSighting(ctx, host.Address, host.evidenceRead(host.answeredAt))
	if err != nil || owner == uuid.Nil {
		return nil, err
	}
	return &db.Host{ID: owner}, nil
}

// hostPortScans returns the records of the ports that a scan found on dbHost, which it
// returns too.
func hostPortScans(ctx context.Context, database *db.DB, dbHost *db.Host, host *Host, jobID uuid.UUID,
) (*db.Host, []*db.PortScan, error) {
	portScans := make([]*db.PortScan, 0, len(host.Ports))
	for _, port := range host.Ports {
		if host.dropsTCPRefusal(port.Protocol, port.State, int(port.Number)) {
			continue
		}
		portScan := &db.PortScan{
			ID:             uuid.New(),
			JobID:          jobID,
			HostID:         dbHost.ID,
			Port:           int(port.Number),
			Protocol:       port.Protocol,
			State:          port.State,
			ServiceName:    portServiceText(port.Service, portServiceNameLimit),
			ServiceMethod:  port.serviceMethod(),
			ServiceTLS:     port.serviceTLS,
			ServiceVersion: portServiceText(port.Version, portServiceDetailLimit),
			ServiceProduct: portServiceText(port.ServiceInfo, portServiceDetailLimit),
			ScanDurationMs: host.ScanDurationMs,
		}

		if details := port.nmapDetails; details != nil {
			portScan.ServiceOS, portScan.ServiceCPEs = details.os, details.cpes
		}
		portScans = append(portScans, portScan)
	}

	gone, err := foldedPortScans(ctx, database, dbHost.ID, jobID, host)
	if err != nil {
		return dbHost, portScans, fmt.Errorf("failed to read ports summarized for host %s: %w", host.Address, err)
	}

	return dbHost, append(portScans, gone...), nil
}

// Character limits of the port_scans service columns.
const (
	portServiceNameLimit   = 100
	portServiceDetailLimit = 255
)

// portServiceText fits scan text to a PostgreSQL varchar, keeping whole UTF-8 characters.
func portServiceText(value string, limit int) *string {
	value = strings.ToValidUTF8(strings.ReplaceAll(value, "\x00", ""), "\uFFFD")
	if value == "" {
		return nil
	}
	for offset := range value {
		if limit == 0 {
			value = value[:offset]
			break
		}
		limit--
	}
	return &value
}

// foldedPortScans records what nmap summarized, instead of listing it, for the
// ports that it says something about: any change of a port that was last seen open, and
// each closure of another known one (see db.PortScanRepository.KnownPorts). The rest of a
// summarized range is not expanded. So a closure is not recorded for a port whose first banner
// is still being read. The next scan does it, since the port is known by then.
func foldedPortScans(ctx context.Context, database *db.DB, hostID, jobID uuid.UUID,
	host *Host) ([]*db.PortScan, error) {
	if len(host.folded) == 0 {
		return nil, nil
	}
	known, err := db.NewPortScanRepository(database).KnownPorts(ctx, hostID)
	if err != nil {
		return nil, err
	}
	// The first reply of a plugin could still be in flight.
	for _, port := range host.pluginPorts {
		known = append(known, db.KnownPort{Port: int(port.Port), Protocol: port.Protocol})
	}
	// Explicit results take precedence. Store only one row per endpoint.
	type endpoint struct {
		port     int
		protocol string
	}
	seen := make(map[endpoint]bool, len(host.Ports))
	for _, p := range host.Ports {
		seen[endpoint{int(p.Number), p.Protocol}] = true
	}
	var scans []*db.PortScan
	for _, port := range known {
		if seen[endpoint{port.Port, port.Protocol}] {
			continue
		}
		seen[endpoint{port.Port, port.Protocol}] = true
		state, found := foldedState(host.folded, port.Protocol, port.Port)
		if !found || state == portStateOpen || state == portStateUnknown || (!port.Open && state != portStateClosed) {
			continue
		}
		if host.dropsTCPRefusal(port.Protocol, state, port.Port) {
			continue
		}
		scans = append(scans, &db.PortScan{
			ID: uuid.New(), JobID: jobID, HostID: hostID, Port: port.Port, Protocol: port.Protocol,
			State: state, ScanDurationMs: host.ScanDurationMs,
		})
	}
	return scans, nil
}

// persistOSData stores the OS a scan detected on the host it read as dbHost.
//
// dbHost only says which host that is. Its values are as UpsertForScan read
// them and may have changed since, so none of them is written back. An OS that
// a scan detected later stays, and so does any when the time of the scan is unknown.
func persistOSData(ctx context.Context, hostRepo *db.HostRepository, dbHost *db.Host, host *Host) {
	if host.answeredAt.IsZero() {
		return
	}
	detected := &db.Host{ID: dbHost.ID}
	applyOSData(detected, host)
	stored, err := hostRepo.UpdateDetectedOS(ctx, host.Address, host.evidenceRead(host.answeredAt), detected)
	if err != nil {
		logging.Warn("Failed to update OS detection data for host",
			"address", host.Address, "error", err)
		return
	}
	if !stored {
		logging.Debug("Detected OS not shown: a later detection is stored or the address changed hands",
			"address", host.Address, "id", dbHost.ID.String())
	}
}

// Record a completed attempt even if there was no matching fingerprint.
func (h *Host) recordOSAttempt(requested bool) {
	if !requested || h.Status != db.HostStatusUp || h.OSMethod == osMethodNmap {
		return
	}
	if h.OSMethod == osMethodSMB {
		// SMB answered but the requested fingerprint had no match.
		h.smbOS, h.smbFamily = h.OSName, h.OSFamily
		h.OSName, h.OSFamily, h.OSAccuracy = "", "", 0
	}
	h.OSMethod = osMethodNmap
}

// applyOSData copies the OS detection fields of a scan Host onto dbHost.
// A detection replaces the family, name and version together, so an empty one
// clears what the previous detection left: UpdateDetectedOS stores NULL for an
// empty string and protects manual overrides separately. Without a detection
// dbHost's values are left alone.
func applyOSData(dbHost *db.Host, host *Host) {
	if host.hasOSReport() {
		dbHost.OSFamily = &host.OSFamily
		dbHost.OSName = &host.OSName
		dbHost.OSVersion = &host.OSVersion
		dbHost.OSDetectedAt = &host.answeredAt
	}
	if host.OSAccuracy > 0 {
		dbHost.OSConfidence = &host.OSAccuracy
	}
	if host.OSMethod != "" {
		dbHost.OSMethod = &host.OSMethod
	}
	if details := marshalOSDetails(host); details != nil {
		dbHost.OSDetails = db.JSONB(details)
	}
}

// markAnswerTimes sets, for every host of a scan that started at started and
// is stored at now, the times that are stored as the observation of the host and
// with what scripts read from it. They have the precision of the database, so all
// that is stored of one answer has the same time.
//
// A start further in the future than a clock can be off is no time at all.
func markAnswerTimes(hosts []Host, started, now time.Time) {
	if started.After(now.Add(db.MaxClockSkew)) {
		started = time.Time{}
	}
	started, now = started.Truncate(time.Microsecond), now.Truncate(time.Microsecond)
	for i := range hosts {
		hosts[i].answeredAt = answerTime(hosts[i].observedAt, started, now)
		hosts[i].readAt = answerTime(hosts[i].startedAt, started, now)
	}
}

// evidenceRead is what the scan had from the host at a time. The snapshot was taken
// before nmap ran, by this server or by the remote scanner, so a device that came
// or went since is noticed.
func (h *Host) evidenceRead(at time.Time) db.EvidenceRead {
	return db.EvidenceRead{Snapshot: h.ownershipSnapshot, MAC: h.MACAddress, ObservedAt: at}
}

// answerTime is the time at which a scan is known to have had a host's answer:
// when nmap was done with the host, if nmap reports that and it lies within
// the run, and otherwise the start of the run. It is never the time the result
// is stored, which can be a day after the answer, and it is zero when the
// start of the run is unknown too.
//
// nmap's time is checked because the stored observation is only ever raised: a
// time in the future would stand for good. nmap reports whole seconds, so a
// host done in the second the run started is before started by a fraction.
func answerTime(nmapDone, started, now time.Time) time.Time {
	if nmapDone.IsZero() || started.IsZero() {
		return started
	}
	if nmapDone.Before(started.Truncate(time.Second)) || nmapDone.After(now) {
		return started
	}
	return nmapDone
}

// getOrCreateHostSafely atomically upserts a host by IP address, eliminating
// the TOCTOU race of the previous get-then-create pattern.
func getOrCreateHostSafely(ctx context.Context, _ *db.DB, hostRepo *db.HostRepository,
	ipAddr db.IPAddr, host *Host) (*db.Host, error) {
	upsert := hostRepo.UpsertForScan
	if host.hostnameFromPTR {
		upsert = hostRepo.UpsertForScanWithPTR
	}
	dbHost, err := upsert(ctx, ipAddr, host.Status, host.Hostname, host.MACAddress, host.answeredAt)
	if err != nil {
		return nil, fmt.Errorf("failed to upsert host %s: %w", ipAddr, err)
	}
	logging.Debug("Host upserted for scan",
		"ip", ipAddr.String(),
		"id", dbHost.ID.String())
	return dbHost, nil
}

// storeHostResults stores host and port scan results in the database,
// updating OS fields on the host record when OS detection data is present.
// Each host's port batch commits independently. It returns the stored hosts
// and their scan observations for enrichment, plus a summary of failures.
func storeHostResults(
	ctx context.Context, database *db.DB, jobID uuid.UUID, hosts []Host,
) (storedHosts []*db.Host, observations []Host, storeErr error) {
	hostRepo := db.NewHostRepository(database)
	portRepo := db.NewPortScanRepository(database)
	jobRepo := db.NewScanJobRepository(database)

	failedHosts := 0

	for i := range hosts {
		if ctx.Err() != nil {
			break
		}
		host := &hosts[i]
		dbHost, portScans, hostErr := processHostForScan(ctx, database, hostRepo, host, jobID)
		if dbHost != nil {
			read := host.evidenceRead(host.answeredAt)
			held, err := storeHostPortRead(ctx, portRepo, jobID, dbHost.ID, host, read, portScans)
			switch {
			case err != nil:
				hostErr = stderrors.Join(hostErr, fmt.Errorf("failed to store port scan results for host %s: %w",
					host.Address, err))
			case !held:
				logging.Warn("Dropping scan results: the address changed hands or another device answered",
					"address", host.Address, "host_id", dbHost.ID)
				dbHost = nil
			default:
				storeTCPRecheck(ctx, portRepo, dbHost.ID, host)
				storedHosts = append(storedHosts, dbHost)
				observations = append(observations, *host)
				recordPortScan(ctx, hostRepo, dbHost.ID, host)
			}
		}
		if hostErr != nil {
			failedHosts++
			if storeErr == nil {
				storeErr = hostErr
			}
		}
		if ms := host.ScanDurationMs; dbHost != nil && ms != nil && *ms > 0 && ctx.Err() == nil {
			if err := jobRepo.RecordHostTiming(ctx, jobID, dbHost.ID, *ms, host.PortCount); err != nil {
				logging.Warn("Could not store host timing", "error", err, "host_id", dbHost.ID)
			}
		}
	}

	if failedHosts > 1 {
		storeErr = fmt.Errorf("%d hosts had result storage failures. First failure: %w", failedHosts, storeErr)
	}
	if err := ctx.Err(); err != nil {
		storeErr = stderrors.Join(storeErr, fmt.Errorf("host result storage interrupted: %w", err))
	}
	return storedHosts, observations, storeErr
}

func storeHostPortRead(
	ctx context.Context, repo *db.PortScanRepository, job, id uuid.UUID, host *Host,
	read db.EvidenceRead, scans []*db.PortScan,
) (bool, error) {
	if host.storeCoverage {
		return repo.StoreRegularScan(ctx, id, host.Address, read, scans, job, host.PortCount)
	}
	return repo.CreateBatch(ctx, id, host.Address, read, scans)
}

// recordPortScan notes a host's port scan, unless it probed no ports: nmap
// then gave up on the host before it got to them. A late report leaves the host as
// it is. A failure does not fail the scan, whose results are stored.
func recordPortScan(ctx context.Context, hostRepo *db.HostRepository, hostID uuid.UUID, host *Host) {
	if host.PortCount == 0 || host.late || ctx.Err() != nil {
		return
	}
	if err := hostRepo.RecordPortScan(ctx, hostID, host.answeredAt, host.PortCount); err != nil {
		logging.Warn("Could not record host port scan", "error", err, "host_id", hostID)
	}
}

// runDNSEnrichment creates a short-lived DNS enricher and enriches the given
// hosts. It is intended to be called in a goroutine after scan results are
// stored. Any error is only logged, never returned.
func runDNSEnrichment(parent context.Context, database *db.DB, hosts []*db.Host) {
	defer func() {
		if r := recover(); r != nil {
			logging.Error("panic in DNS enrichment goroutine", "error", r)
		}
	}()

	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()

	resolver := internaldns.New(database)
	dnsRepo := db.NewDNSRepository(database)
	hostRepo := db.NewHostRepository(database)
	enricher := enrichment.NewDNSEnricher(resolver, dnsRepo, hostRepo)
	enricher.EnrichHosts(ctx, hosts)

	// Hostnames feed the device type classifier.
	ids := make([]uuid.UUID, 0, len(hosts))
	for _, h := range hosts {
		ids = append(ids, h.ID)
	}
	refreshDeviceTypes(ctx, hostRepo, ids...)
}

const (
	mdnsEnrichmentTimeout = 1 * time.Minute
	mdnsRefreshTimeout    = 30 * time.Second
)

type mdnsHostsEnricher interface {
	EnrichHosts(ctx context.Context, hosts []*db.Host, writer enrichment.MDNSWriter) []uuid.UUID
}

// runMDNSEnrichment saves mDNS names and model metadata, then refreshes
// device types for updated hosts. Runs concurrently with
// DNS, banner, and SNMP enrichment after scan results are stored.
func runMDNSEnrichment(parent context.Context, database *db.DB, hosts []*db.Host) {
	defer func() {
		if r := recover(); r != nil {
			logging.Error("panic in mDNS enrichment goroutine", "error", r)
		}
	}()

	ctx, cancel := context.WithTimeout(parent, mdnsEnrichmentTimeout)
	defer cancel()

	hostRepo := db.NewHostRepository(database)
	enrichHostsMDNS(ctx, hosts, enrichment.NewMDNSEnricher(), hostRepo, hostRepo)
}

func enrichHostsMDNS(
	ctx context.Context,
	hosts []*db.Host,
	enricher mdnsHostsEnricher,
	writer enrichment.MDNSWriter,
	refresher deviceTypeRefresher,
) {
	updatedIDs := enricher.EnrichHosts(ctx, hosts, writer)
	if len(updatedIDs) == 0 {
		return
	}
	// Use a dedicated refresh budget so a deadline hit during slow mDNS
	// lookups does not discard device-type refreshes for observations already saved.
	refreshCtx, cancel := context.WithTimeout(context.Background(), mdnsRefreshTimeout)
	defer cancel()
	refreshDeviceTypes(refreshCtx, refresher, updatedIDs...)
}

// bannerEnrichmentTimeout is the maximum wall-clock time allowed for a full
// banner-grabbing pass after a scan completes.
const bannerEnrichmentTimeout = 5 * time.Minute

func bannerPorts(ports []Port) []enrichment.PortInfo {
	var openPorts []enrichment.PortInfo
	for _, p := range ports {
		if p.State == portStateOpen && p.Protocol == db.ProtocolTCP {
			openPorts = append(openPorts, enrichment.PortInfo{
				Number: int(p.Number), Service: p.Service, ServiceMethod: p.serviceMethod(),
				ServiceTLS: p.serviceTLS,
			})
		}
	}
	return openPorts
}

// runBannerEnrichment looks up host IDs for all scanned hosts with open ports
// and runs banner grabbing asynchronously. Errors are logged, not propagated.
func runBannerEnrichment(parent context.Context, database *db.DB, hosts []Host) {
	defer func() {
		if r := recover(); r != nil {
			logging.Error("panic in banner enrichment goroutine", "error", r)
		}
	}()

	ctx, cancel := context.WithTimeout(parent, bannerEnrichmentTimeout)
	defer cancel()

	hostRepo := db.NewHostRepository(database)
	bannerRepo := db.NewBannerRepository(database)
	grabber := enrichment.NewBannerGrabber(bannerRepo, slog.Default(), "").
		WithServiceCatalog(db.NewPortCatalog(database))

	var targets []enrichment.BannerTarget
	for i := range hosts {
		h := &hosts[i]
		if h.Status != "up" {
			continue
		}

		openPorts := bannerPorts(h.Ports)
		if len(openPorts) == 0 {
			continue
		}

		ip := net.ParseIP(h.Address)
		if ip == nil {
			continue
		}
		dbHost, err := hostRepo.GetByIP(ctx, db.IPAddr{IP: ip})
		if err != nil {
			logging.Warn("banner enrichment: host not found by IP", "ip", h.Address, "error", err)
			continue
		}

		targets = append(targets, enrichment.BannerTarget{
			HostID: dbHost.ID,
			IP:     h.Address,
			Ports:  openPorts,
		})
	}

	if len(targets) > 0 {
		grabber.EnrichHosts(ctx, targets)
		// Names on the certificates just stored settle display names; they
		// get their own budget so a slow banner pass does not skip them.
		certCtx, cancelCerts := context.WithTimeout(context.Background(), certNameTimeout)
		if err := hostRepo.RefreshKubernetes(certCtx, time.Now()); err != nil {
			logging.Warn("Kubernetes inventory refresh failed", "error", err)
		}
		verifyCertNames(certCtx, enrichment.NewCertNameVerifier(bannerRepo), targets)
		cancelCerts()
		for _, t := range targets {
			refreshDeviceTypes(ctx, hostRepo, t.HostID)
		}
	}
}

// certNameTimeout bounds the DNS lookups of the certificate names found by
// one banner pass.
const certNameTimeout = 1 * time.Minute

type certNameHostVerifier interface {
	VerifyHost(ctx context.Context, hostID uuid.UUID, ip string) error
}

// verifyCertNames records, for each target, which of its certificate names
// resolve to it. A failure is logged and the next host is tried.
func verifyCertNames(ctx context.Context, verifier certNameHostVerifier, targets []enrichment.BannerTarget) {
	for _, t := range targets {
		if ctx.Err() != nil {
			return
		}
		if err := verifier.VerifyHost(ctx, t.HostID, t.IP); err != nil {
			logging.Warn("certificate name lookup failed", "host_id", t.HostID, "ip", t.IP, "error", err)
		}
	}
}

const (
	snmpEnrichmentTimeout = 5 * time.Minute
	snmpPort              = 161
)

// runSNMPEnrichment probes likely SNMP services or an explicit identity target.
// Runs in a goroutine; errors are logged but not propagated.
func runSNMPEnrichment(parent context.Context, database *db.DB, hosts []Host, config *ScanConfig) {
	defer func() {
		if r := recover(); r != nil {
			logging.Error("panic in SNMP enrichment goroutine", "error", r)
		}
	}()
	probes := snmpProbeTargets(hosts, config)
	if len(probes) == 0 {
		return
	}

	ctx, cancel := context.WithTimeout(parent, snmpEnrichmentTimeout)
	defer cancel()

	hostRepo := db.NewHostRepository(database)
	snmpRepo := db.NewSNMPRepository(database)
	enricher := enrichment.NewSNMPEnricher(snmpRepo, slog.Default())
	var configuredCommunity string
	// The addresses whose host this scan stored results for.
	stored := make(map[string]bool, len(hosts))
	for i := range hosts {
		stored[hosts[i].Address] = true
	}

	for _, probe := range probes {
		dbHost, err := hostRepo.GetByIP(ctx, db.IPAddr{IP: net.ParseIP(probe.address)})
		if err != nil {
			slog.Default().Warn("snmp enrichment: host lookup failed", "ip", probe.address, "err", err)
			continue
		}
		// An identity scan's target is probed even when nothing was stored for
		// it. A held address may be another device's: its reply must not be
		// stored on this host, nor the community sent to it.
		if !stored[probe.address] {
			held, err := hostRepo.HeldByMACConflict(ctx, dbHost.ID)
			if err != nil {
				slog.Default().Warn("snmp enrichment: conflict check failed", "ip", probe.address, "err", err)
				continue
			}
			if held {
				slog.Default().Warn("snmp enrichment: skipping an address with a pending MAC conflict",
					"ip", probe.address)
				continue
			}
		}
		community := publicSNMPCommunity
		if config.explicitIdentityRefresh || probe.confirmedOpen || hasStoredSNMPData(ctx, snmpRepo, dbHost.ID) {
			if configuredCommunity == "" {
				configuredCommunity = resolveSNMPCommunity(ctx, database, config.SNMPCommunity)
			}
			community = configuredCommunity
		}
		target := enrichment.SNMPTarget{
			HostID:    dbHost.ID,
			IP:        probe.address,
			Community: community,
			Port:      config.snmpPort,
		}
		if err := enricher.EnrichHost(ctx, target); err != nil {
			slog.Default().Warn("snmp enrichment failed", "ip", probe.address, "err", err)
			continue
		}
		refreshDeviceTypes(ctx, hostRepo, dbHost.ID)
	}
}

const publicSNMPCommunity = "public"

// resolveSNMPCommunity picks the per-scan override or the global credential.
func resolveSNMPCommunity(ctx context.Context, database *db.DB, override string) string {
	if override != "" {
		return override
	}
	community, err := db.NewSNMPCredentialsRepository(database).GetEffectiveCommunity(ctx, nil)
	if err != nil {
		slog.Default().Warn("snmp enrichment: failed to load credential from DB, using default", "err", err)
		return publicSNMPCommunity
	}
	return community
}

func hasStoredSNMPData(ctx context.Context, repo *db.SNMPRepository, hostID uuid.UUID) bool {
	data, err := repo.GetSNMPData(ctx, hostID)
	if err != nil && !errors.IsNotFound(err) {
		slog.Default().Warn("snmp enrichment: failed to check previous SNMP evidence", "host_id", hostID, "err", err)
	}
	return err == nil && data != nil
}

type snmpProbeTarget struct {
	address       string
	confirmedOpen bool
}

func snmpProbeTargets(hosts []Host, config *ScanConfig) []snmpProbeTarget {
	var probes []snmpProbeTarget
	for i := range hosts {
		if probe, confirmed := snmpPortObservation(&hosts[i]); probe {
			probes = append(probes, snmpProbeTarget{address: hosts[i].Address, confirmedOpen: confirmed})
		}
	}

	// The scan has already removed excluded targets. An identity scan is for
	// exactly one literal IP, even when it answers no TCP probes.
	if !config.ProbeIdentitySNMP || len(config.Targets) != 1 {
		return probes
	}
	target := snmpProbeTarget{address: config.Targets[0]}
	ip := net.ParseIP(target.address)
	if ip == nil {
		return probes
	}
	for _, probe := range probes {
		if probe.confirmedOpen && ip.Equal(net.ParseIP(probe.address)) {
			target.confirmedOpen = true
			break
		}
	}
	return []snmpProbeTarget{target}
}

// refreshScanDeviceTypes reclassifies hosts after storing scan evidence.
// Intended to be called in a goroutine after scan results are stored.
func refreshScanDeviceTypes(database *db.DB, hostIDs []uuid.UUID) {
	defer func() {
		if r := recover(); r != nil {
			logging.Error("panic refreshing scan device types", "error", r)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	hostRepo := db.NewHostRepository(database)
	refreshDeviceTypes(ctx, hostRepo, hostIDs...)
}

// deviceTypeRefresher is the part of db.HostRepository that re-runs the
// device type classifier for one host.
type deviceTypeRefresher interface {
	RefreshDeviceType(ctx context.Context, hostID uuid.UUID) error
}

// refreshDeviceTypes re-classifies hosts whose scan or enrichment data just
// changed. Manual types are left alone (RefreshDeviceType enforces that).
// Failures are logged, never returned: classification must not fail a scan.
// It stops once ctx is done rather than logging a failure per remaining host.
func refreshDeviceTypes(ctx context.Context, repo deviceTypeRefresher, hostIDs ...uuid.UUID) {
	for i, id := range hostIDs {
		if ctx.Err() != nil {
			logging.Warn("device type classification stopped early",
				"remaining", len(hostIDs)-i, "error", ctx.Err())
			return
		}
		if err := repo.RefreshDeviceType(ctx, id); err != nil {
			logging.Warn("device type classification failed", "host_id", id, "error", err)
		}
	}
}

// snmpPortObservation distinguishes a reply on UDP 161 from an unanswered
// probe. Both are candidates for enrichment when the host is known to be up.
func snmpPortObservation(h *Host) (probe, confirmed bool) {
	if h.Status != db.HostStatusUp {
		return false, false
	}
	for _, p := range h.Ports {
		if p.Number != snmpPort || p.Protocol != scanTypeUDP {
			continue
		}
		if p.openOrFiltered {
			probe = true
		} else if p.State == portStateOpen {
			return true, true
		}
	}
	return probe, false
}
