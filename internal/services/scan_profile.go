package services

import (
	"encoding/json"
	"time"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/scanning"
)

// Profile option keys, as the profile API stores them in scan_profiles.options.
const (
	profileOptOSDetection      = "os_detection"
	profileOptServiceDetection = "service_detection"
	profileOptScriptScan       = "script_scan"
	profileOptUDPScan          = "udp_scan"
	profileOptMaxRetries       = "max_retries"
	profileOptMaxRatePPS       = "max_rate_pps"
	profileOptHostTimeout      = "host_timeout"
	profileOptScanDelay        = "scan_delay"
)

// hasProfile reports whether input references a profile.
func hasProfile(input db.CreateScanInput) bool {
	return input.ProfileID != nil && *input.ProfileID != ""
}

// applyProfileDefaults fills the fields input leaves empty from profile and
// attaches the profile's run options. Values set on input always win.
func applyProfileDefaults(input db.CreateScanInput, profile *db.ScanProfile) db.CreateScanInput {
	opts := parseProfileOptions(profile.Options)

	if input.ScanType == "" {
		input.ScanType = profile.ScanType
	}
	if input.ScanType == "" {
		input.ScanType = scanTypeConnect
	}
	if input.Ports == "" {
		// A profile saved before empty entries were rejected may hold one.
		input.Ports = scanning.CompactPortList(profile.Ports)
	}
	if !input.OSDetectionSet {
		input.OSDetection = profileOSDetection(profile, opts)
	}
	input.RunOptions = runOptionsFromProfile(profile, opts)
	return input
}

// ProfileScanConfig returns the nmap configuration for scanning target with
// profile: the same one a scan created from the profile through the API gets.
// It has no ScanID; the caller decides which job row the scan is stored under.
func ProfileScanConfig(profile *db.ScanProfile, target string) *scanning.ScanConfig {
	input := applyProfileDefaults(db.CreateScanInput{}, profile)
	cfg := scanning.ConfigFromScan(&db.Scan{
		Targets:    []string{target},
		Ports:      input.Ports,
		ScanType:   input.ScanType,
		ProfileID:  &profile.ID,
		Options:    map[string]interface{}{profileOptOSDetection: input.OSDetection},
		RunOptions: input.RunOptions,
	}, "")
	cfg.ScanID = nil
	return cfg
}

// profileOSDetection returns the profile's os_detection option. A profile
// without one uses OS detection for the aggressive and comprehensive scan
// types, as the profile API reports it.
func profileOSDetection(profile *db.ScanProfile, opts map[string]interface{}) bool {
	if v, ok := opts[profileOptOSDetection].(bool); ok {
		return v
	}
	return profile.ScanType == scanTypeAggressive || profile.ScanType == scanTypeComprehensive
}

// runOptionsFromProfile collects the nmap tuning a profile carries beyond
// scan type, ports and OS detection. Zero-valued options are left out: the
// profile API stores 0 for a retry count, rate or delay that was not set.
func runOptionsFromProfile(profile *db.ScanProfile, opts map[string]interface{}) *db.ScanRunOptions {
	ro := &db.ScanRunOptions{Timing: profile.Timing}
	if len(profile.Scripts) > 0 {
		ro.Scripts = append([]string(nil), profile.Scripts...)
	}
	ro.ServiceDetection, _ = opts[profileOptServiceDetection].(bool)
	ro.DefaultScripts, _ = opts[profileOptScriptScan].(bool)
	ro.UDPScan, _ = opts[profileOptUDPScan].(bool)
	if n, ok := opts[profileOptMaxRetries].(float64); ok && n > 0 {
		retries := int(n)
		ro.MaxRetries = &retries
	}
	if n, ok := opts[profileOptMaxRatePPS].(float64); ok && n > 0 {
		ro.MaxRatePPS = int(n)
	}
	ro.HostTimeout = OptionDuration(opts[profileOptHostTimeout])
	if d := OptionDuration(opts[profileOptScanDelay]); d > 0 {
		ro.ScanDelay = d.String()
	}
	if ro.IsZero() {
		return nil
	}
	return ro
}

// OptionDuration reads a profile duration option stored either as
// nanoseconds (how the profile API marshals time.Duration) or as a Go
// duration string. Anything else reads as zero.
func OptionDuration(v interface{}) time.Duration {
	switch d := v.(type) {
	case float64:
		return time.Duration(int64(d))
	case string:
		parsed, err := time.ParseDuration(d)
		if err != nil {
			return 0
		}
		return parsed
	default:
		return 0
	}
}

// parseProfileOptions decodes a profile's options JSON; malformed or empty
// options yield an empty map.
func parseProfileOptions(raw db.JSONB) map[string]interface{} {
	opts := make(map[string]interface{})
	if len(raw) == 0 {
		return opts
	}
	if err := json.Unmarshal([]byte(raw), &opts); err != nil {
		return make(map[string]interface{})
	}
	return opts
}
