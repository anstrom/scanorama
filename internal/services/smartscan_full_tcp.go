package services

import (
	"context"
	"time"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
	apierrors "github.com/anstrom/scanorama/internal/errors"
)

// Conditional Full TCP Smart Scan settings keys and defaults.
const (
	SettingAutoFullTCP           = "smartscan.auto_full_tcp"
	SettingFullTCPMaxMsPerPort   = "smartscan.full_tcp_max_ms_per_port"
	SettingFullTCPMinSamplePorts = "smartscan.full_tcp_min_sample_ports"
	SettingFullTCPCooldownDays   = "smartscan.full_tcp_cooldown_days"

	DefaultFullTCPMaxMsPerPort   = 20
	DefaultFullTCPMinSamplePorts = 20
	DefaultFullTCPCooldownDays   = 30
	MaxFullTCPCooldownDays       = 3650
	// MaxFullTCPMinSamplePorts is the size of refreshPorts, which a sample scans.
	MaxFullTCPMinSamplePorts = 1024

	fullTCPPortSpec           = "1-65535"
	fullTCPMaxRetries         = 1
	timingResolutionMs        = 1000 // nmap reports whole seconds
	fullTCPMaxFilteredPercent = 50
	fullTCPPercentScale       = 100
	fullTCPTimingTimeout      = 3 * time.Second

	reasonNoTimingSample    = "no completed scan timing sample yet"
	reasonSmallTimingSample = "latest scan timing sample has too few ports"
)

// fragileFullTCPDeviceTypes lists embedded/appliance device types that should
// not receive an automatic 65,535-port SYN sweep once confidently classified.
var fragileFullTCPDeviceTypes = map[devicetype.Type]bool{
	devicetype.Printer:   true,
	devicetype.Camera:    true,
	devicetype.IoT:       true,
	devicetype.SmartHome: true,
	devicetype.Appliance: true,
	devicetype.Climate:   true,
	devicetype.Energy:    true,
	devicetype.VoIP:      true,
}

// maybeAutoQueueFullTCP queues a full TCP scan for an eligible host. A host that
// lacks a usable timing sample gets a plain port scan first, once per cooldown:
// OS and service detection give none, so it would otherwise never qualify.
func (s *SmartScanService) maybeAutoQueueFullTCP(
	ctx context.Context, host *db.Host, excluded db.ExclusionList,
) {
	if !s.readBoolSetting(ctx, SettingAutoFullTCP, false) {
		return
	}
	stage := s.evaluateFullTCP(ctx, host, excluded)
	if stage.Reason == reasonNoTimingSample || stage.Reason == reasonSmallTimingSample {
		stage = timingSampleStage()
	} else if stage.Stage != stageFullTCP {
		return
	}
	cooldown := s.fullTCPCooldown(ctx)
	s.autoQueueStageWithWindow(ctx, host, stage, cooldown)
}

// timingSampleStage returns a small port scan with fixed settings. A profile
// could scan every port, or detect services or the OS, which gives no sample.
func timingSampleStage() *ScanStage {
	return &ScanStage{
		Stage:    stageTimingSample,
		ScanType: scanTypeConnect,
		Ports:    refreshPorts,
		Reason:   "no usable timing sample — measuring how fast the host answers",
	}
}

// evaluateFullTCP checks whether host is eligible for a conditional 1-65535
// TCP scan: up, not excluded/ignored, not a fragile embedded device, with a
// fast non-filtered timing sample and no recent full_tcp scan within cooldown.
func (s *SmartScanService) evaluateFullTCP(
	ctx context.Context, host *db.Host, excluded db.ExclusionList,
) *ScanStage {
	if reason := skipReason(host, excluded); reason != "" {
		return &ScanStage{Stage: stageSkip, Reason: reason}
	}
	if host.Status != db.HostStatusUp {
		return &ScanStage{Stage: stageSkip, Reason: "host is not up"}
	}
	if isFragileForFullTCP(host) {
		return &ScanStage{Stage: stageSkip, Reason: "fragile device class skipped for automatic full TCP"}
	}
	if reason := s.checkFullTCPTiming(ctx, host); reason != "" {
		return &ScanStage{Stage: stageSkip, Reason: reason}
	}
	if s.stageTakenWithin(ctx, host.IPAddress.String(), stageFullTCP, s.fullTCPCooldown(ctx)) {
		return &ScanStage{Stage: stageSkip, Reason: "full TCP scan already queued or ran within cooldown"}
	}
	return s.stageFullTCP(ctx)
}

func (s *SmartScanService) checkFullTCPTiming(ctx context.Context, host *db.Host) string {
	if s.fullTCPTimingFn == nil {
		return "no timing data available for full TCP eligibility"
	}
	tCtx, cancel := context.WithTimeout(ctx, fullTCPTimingTimeout)
	defer cancel()

	timing, err := s.fullTCPTimingFn(tCtx, host.ID)
	if err != nil {
		s.logger.Warn("Full TCP eligibility check failed", "host_id", host.ID, "error", err)
		return "failed to load host scan timing"
	}
	if !timing.HasTiming {
		return reasonNoTimingSample
	}
	if timing.Slow || host.SlowScan {
		return "host is flagged slow"
	}

	minPorts := min(s.readIntSetting(ctx, SettingFullTCPMinSamplePorts, DefaultFullTCPMinSamplePorts),
		MaxFullTCPMinSamplePorts)
	if timing.PortCount < minPorts {
		return reasonSmallTimingSample
	}

	maxMs := s.readIntSetting(ctx, SettingFullTCPMaxMsPerPort, DefaultFullTCPMaxMsPerPort)
	if timing.MsPerPort > float64(maxMs) {
		if timing.DurationMs <= timingResolutionMs {
			return reasonSmallTimingSample // over the limit only because nmap rounds
		}
		return "latest scan timing exceeds full TCP ms/port threshold"
	}

	if isPredominantlyFiltered(timing) {
		return "host filters most probed TCP ports"
	}
	return ""
}

func isFragileForFullTCP(host *db.Host) bool {
	if host.DeviceType == nil || *host.DeviceType == "" {
		return false
	}
	if !fragileFullTCPDeviceTypes[devicetype.Type(*host.DeviceType)] {
		return false
	}
	if host.DeviceTypeSource != nil && devicetype.UserDecided(*host.DeviceTypeSource) {
		return true
	}
	return host.DeviceTypeConfidence != nil && *host.DeviceTypeConfidence >= deviceTypeLowConfidence
}

// isPredominantlyFiltered checks recorded TCP port states in port_scans.
// Note that nmap collapses >~25 ports sharing one state into <extraports>,
// which are counted in PortCount and stored as port_scans rows only for ports
// that were open before; this check catches non-collapsed filtered probes while ms_per_port and slow
// protect against larger default-deny firewalls.
func isPredominantlyFiltered(t db.HostFullTCPTiming) bool {
	total := t.OpenCount + t.ClosedCount + t.FilteredCount
	if total == 0 || t.FilteredCount == 0 {
		return false
	}
	return t.FilteredCount*fullTCPPercentScale > total*fullTCPMaxFilteredPercent
}

func (s *SmartScanService) stageFullTCP(ctx context.Context) *ScanStage {
	retries := fullTCPMaxRetries
	// Aggressive timing and a single retry deliberately override the built-in
	// profile's conservative normal timing because evaluateFullTCP only queues
	// hosts already verified to be fast and responsive.
	stage := &ScanStage{
		Stage:    stageFullTCP,
		ScanType: scanTypeSYN,
		Ports:    fullTCPPortSpec,
		Reason:   "fast non-filtered host — running full TCP port discovery",
		runOptions: &db.ScanRunOptions{
			Timing:     "aggressive",
			MaxRetries: &retries,
		},
	}
	if s.profileManager == nil {
		return stage
	}
	profile, err := s.profileManager.GetByID(ctx, db.FullTCPProfileID)
	if err != nil || profile == nil || !profile.BuiltIn {
		return stage
	}
	profileID := profile.ID
	stage.ProfileID = &profileID
	if profile.ScanType != "" {
		stage.ScanType = profile.ScanType
	}
	if profile.Ports != "" {
		stage.Ports = profile.Ports
	}
	return stage
}

func (s *SmartScanService) fullTCPCooldown(ctx context.Context) time.Duration {
	days := min(s.readIntSetting(ctx, SettingFullTCPCooldownDays, DefaultFullTCPCooldownDays), MaxFullTCPCooldownDays)
	return time.Duration(days) * hoursPerDay * time.Hour
}

func (s *SmartScanService) readIntSetting(ctx context.Context, key string, fallback int) int {
	if s.settingsRepo == nil {
		return fallback
	}
	qCtx, cancel := context.WithTimeout(ctx, postDiscoverySettingTimeout)
	defer cancel()
	n, err := s.settingsRepo.GetIntSetting(qCtx, key)
	if err != nil {
		if !apierrors.IsNotFound(err) {
			s.logger.Warn("Failed to read integer setting; using default",
				"key", key, "default", fallback, "error", err)
		}
		return fallback
	}
	if n <= 0 {
		return fallback
	}
	return n
}
