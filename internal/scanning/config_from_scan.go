package scanning

import (
	"time"

	"github.com/anstrom/scanorama/internal/db"
)

// MaxProfileHostTimeout also bounds profiles saved before validation.
const MaxProfileHostTimeout = 30 * time.Minute

// optionOSDetection is the scan Options key GetScan sets for OS detection.
const optionOSDetection = "os_detection"

// ConfigFromScan builds the nmap configuration for a stored scan: its
// targets, ports, scan type and OS detection, plus the run options the scan
// took from its profile (timing, scripts, service detection, retries, rate,
// host timeout and delay). A missing scan type uses fallbackScanType,
// or "connect" when both are empty.
func ConfigFromScan(scan *db.Scan, fallbackScanType string) *ScanConfig {
	scanType := scan.ScanType
	if scanType == "" {
		scanType = fallbackScanType
	}
	if scanType == "" {
		scanType = scanTypeConnect
	}
	osDetection, _ := scan.Options[optionOSDetection].(bool)
	scanID := scan.ID

	cfg := &ScanConfig{
		smart:         scan.Smart,
		Targets:       scan.Targets,
		TargetHostIDs: scan.TargetHostIDs,
		Ports:         scan.Ports,
		ScanType:      scanType,
		OSDetection:   osDetection,
		ScanID:        &scanID,
		NetworkID:     scan.NetworkID,
	}
	if scan.Source != nil {
		cfg.Source = *scan.Source
	}
	applyRunOptions(cfg, scan.RunOptions)

	// Scripts and service detection make a scan as slow as the scripted
	// scan types, so give it the same timeout budget.
	timeoutType := scanType
	if cfg.ServiceDetection || cfg.DefaultScripts || len(cfg.Scripts) > 0 {
		timeoutType = scanTypeComprehensive
	}
	ports := portsForScan(scanType, cfg.Ports)
	cfg.TimeoutSec = pacedTimeout(cfg, CalculateTimeout(ports, len(cfg.Targets), timeoutType))
	if (scan.RunOptions != nil && !cfg.ProbeIdentitySNMP) || (scan.ProfileID != nil && *scan.ProfileID != "") {
		cfg.TimeoutSec = max(cfg.TimeoutSec, int(timingTimeoutFloor[cfg.Timing].Seconds()))
	}
	return cfg
}

// maxPacedTimeoutSeconds caps the timeout of scans slowed by their timing
// template or scan delay. A paranoid scan of many ports can still exceed it.
const maxPacedTimeoutSeconds = 24 * 60 * 60

// timingProbeDelay is the minimum wait between probes that nmap's slow
// timing templates enforce (-T0, -T1, -T2).
var timingProbeDelay = map[string]time.Duration{
	timingParanoid: 5 * time.Minute,
	timingSneaky:   15 * time.Second,
	timingPolite:   400 * time.Millisecond,
}

// Keep the per-profile timeout floors previously used only by scheduled scans.
var timingTimeoutFloor = map[string]time.Duration{
	"":                 15 * time.Minute,
	timingParanoid:     time.Hour,
	timingSneaky:       15 * time.Minute,
	timingPolite:       30 * time.Minute,
	timingNormal:       15 * time.Minute,
	scanTypeAggressive: 10 * time.Minute,
	timingInsane:       5 * time.Minute,
}

// Nmap's cap on retransmissions varies by timing template. A profile can
// override it with --max-retries, including zero.
const defaultMaxRetries = 10

var timingMaxRetries = map[string]int{scanTypeAggressive: 6, timingInsane: 2}

// pacedTimeout raises base so a scan whose probes are spaced out by its
// timing template or scan delay can finish: the slow templates send probes
// one at a time, so budget for the initial probe and possible retransmissions.
func pacedTimeout(cfg *ScanConfig, base int) int {
	interval := timingProbeDelay[cfg.Timing]
	if cfg.ScanDelay > interval {
		interval = cfg.ScanDelay
	}
	if interval <= 0 {
		return base
	}
	ports := countPorts(portsForScan(cfg.ScanType, cfg.Ports))
	if ports <= 0 {
		ports = nmapDefaultPortCount
	}
	retries, configured := timingMaxRetries[cfg.Timing]
	if !configured {
		retries = defaultMaxRetries
	}
	if cfg.MaxRetries != nil && *cfg.MaxRetries >= 0 {
		retries = *cfg.MaxRetries
	}
	targets := max(len(cfg.Targets), 1)
	paced := float64(base) + interval.Seconds()*float64(ports)*float64(targets)*(float64(retries)+1)
	return max(base, int(min(paced, maxPacedTimeoutSeconds)))
}

// applyRunOptions copies a scan's profile run options onto cfg.
func applyRunOptions(cfg *ScanConfig, opts *db.ScanRunOptions) {
	if opts == nil {
		return
	}
	cfg.smartRunID, cfg.smartRunStage, cfg.smartRunPlugin = opts.SmartRunID, opts.SmartRunStage, opts.SmartRunPlugin
	cfg.Exclusions = opts.ExcludedIPs
	cfg.Timing = opts.Timing
	cfg.Scripts = opts.Scripts
	cfg.ServiceDetection = opts.ServiceDetection
	cfg.DefaultScripts = opts.DefaultScripts
	cfg.UDPScan = opts.UDPScan
	cfg.ProbeIdentitySNMP = opts.ProbeIdentitySNMP
	cfg.explicitIdentityRefresh = opts.ProbeIdentitySNMP && opts.ExplicitIdentityRefresh
	cfg.MaxRetries = opts.MaxRetries
	cfg.MaxRatePPS = opts.MaxRatePPS
	if opts.HostTimeout > 0 {
		// nmap counts in milliseconds. Never turn a positive timeout from an
		// older profile into 0 (no timeout).
		cfg.HostTimeout = min(max(opts.HostTimeout, time.Millisecond), MaxProfileHostTimeout)
	}
	if d, err := time.ParseDuration(opts.ScanDelay); err == nil && d > 0 {
		cfg.ScanDelay = d
	}
}
