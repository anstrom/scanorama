package scanning

import (
	"time"

	"github.com/anstrom/scanorama/internal/db"
)

// optionOSDetection is the scan Options key GetScan sets for OS detection.
const optionOSDetection = "os_detection"

// ConfigFromScan builds the nmap configuration for a stored scan: its
// targets, ports, scan type and OS detection, plus the run options the scan
// took from its profile (timing, scripts, service detection, retries, rate,
// delay). fallbackScanType is used when the scan has no scan type; "connect"
// is used when both are empty.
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
		Targets:     scan.Targets,
		Ports:       scan.Ports,
		ScanType:    scanType,
		OSDetection: osDetection,
		ScanID:      &scanID,
	}
	applyRunOptions(cfg, scan.RunOptions)

	// Scripts and service detection make a scan as slow as the scripted
	// scan types, so give it the same timeout budget.
	timeoutType := scanType
	if cfg.ServiceDetection || cfg.DefaultScripts || len(cfg.Scripts) > 0 {
		timeoutType = scanTypeComprehensive
	}
	cfg.TimeoutSec = pacedTimeout(cfg, CalculateTimeout(cfg.Ports, len(cfg.Targets), timeoutType))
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

// pacedTimeout raises base so a scan whose probes are spaced out by its
// timing template or scan delay can finish: the slow templates send probes
// one at a time, so the scan needs about interval × ports × targets.
func pacedTimeout(cfg *ScanConfig, base int) int {
	interval := timingProbeDelay[cfg.Timing]
	if cfg.ScanDelay > interval {
		interval = cfg.ScanDelay
	}
	if interval <= 0 {
		return base
	}
	ports := countPorts(cfg.Ports)
	if ports <= 0 {
		ports = nmapDefaultPortCount
	}
	targets := max(len(cfg.Targets), 1)
	paced := base + int(interval.Seconds()*float64(ports*targets))
	return max(base, min(paced, maxPacedTimeoutSeconds))
}

// applyRunOptions copies a scan's profile run options onto cfg.
func applyRunOptions(cfg *ScanConfig, opts *db.ScanRunOptions) {
	if opts == nil {
		return
	}
	cfg.Exclusions = opts.ExcludedIPs
	cfg.Timing = opts.Timing
	cfg.Scripts = opts.Scripts
	cfg.ServiceDetection = opts.ServiceDetection
	cfg.DefaultScripts = opts.DefaultScripts
	cfg.UDPScan = opts.UDPScan
	cfg.MaxRetries = opts.MaxRetries
	cfg.MaxRatePPS = opts.MaxRatePPS
	if d, err := time.ParseDuration(opts.ScanDelay); err == nil && d > 0 {
		cfg.ScanDelay = d
	}
}
