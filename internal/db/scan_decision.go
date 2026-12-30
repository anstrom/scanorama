package db

import (
	"strings"
	"time"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/enrichment/plugins"
	"github.com/anstrom/scanorama/internal/hostname"
)

const (
	StageOS       = "os_detection"
	StageIdentity = "identity_enrichment"
	StagePorts    = "port_expansion"
	StageServices = "service_scan"
	StageIdentify = "device_identification"
	StageRefresh  = "refresh"
	StageFullTCP  = "full_tcp"
	StageSample   = "timing_sample"
	StageSkip     = "skip"
	VariantFull   = "full"

	ReasonExcluded          = "network exclusion covers this address"
	ReasonVacated           = "host address has been taken over by another host"
	ReasonIgnored           = "host is gone or excluded from scanning"
	ReasonScheduled         = "host is excluded from scheduled scans"
	ReasonSlow              = "this batch excludes slow targets"
	ReasonDown              = "host is not up"
	ReasonInFlight          = "scan already queued or running"
	ReasonComplete          = "nothing left to check"
	ReasonNoTimingSample    = "no completed scan timing sample yet"
	ReasonSmallTimingSample = "latest scan timing sample has too few ports"
)

type ScanIntent string

const (
	IntentAuto      ScanIntent = "auto"
	IntentRefresh   ScanIntent = "refresh"
	IntentScheduled ScanIntent = "scheduled"
	IntentExplicit  ScanIntent = "explicit"
	IntentFullTCP   ScanIntent = "full_tcp"
)

// ScanRequest separates a specifically requested stage from an ordinary
// next-step request. A batch filter alone does not force a stage.
type ScanRequest struct {
	Intent                           ScanIntent
	Stage                            string
	Now                              time.Time
	RequireUp, ExcludeSlow, FillGaps bool
	FullTCPBlock                     string
	Window                           time.Duration
}

type ScanDecision struct {
	Stage, Variant, Reason string
}

func (r ScanRequest) exclusion(h *Host, excluded bool) string {
	switch {
	case h.IPVacated:
		return ReasonVacated
	case r.Intent == IntentScheduled && h.ExcludeScheduledScans:
		return ReasonScheduled
	case r.ExcludeSlow && h.SlowScan:
		return ReasonSlow
	case h.Status == HostStatusGone || h.IgnoreScanning:
		return ReasonIgnored
	case excluded:
		return ReasonExcluded
	// Only a direct "Refresh identity now" request can target a down host.
	case h.Status != HostStatusUp && (r.Stage != StageIdentity || r.RequireUp):
		return ReasonDown
	}
	return ""
}

func (k ScanKnowledge) identificationVariants(h *Host) []string {
	roleDecided := h.DeviceTypeSource != nil && devicetype.UserDecided(*h.DeviceTypeSource)
	e := k.Evidence
	if h.DeviceType != nil {
		e.Role = *h.DeviceType
	}
	if e.Vendor == "" && h.Vendor != nil {
		e.Vendor = *h.Vendor
	}
	var variants []string
	if !roleDecided && (e.Role == "" || e.Role == string(devicetype.Unknown) ||
		h.DeviceTypeConfidence == nil || *h.DeviceTypeConfidence < UncertainTypeConfidence) {
		variants = append(variants, VariantFull)
	}
	for plugin := range plugins.All() {
		if plugin.Matches(e) {
			variants = append(variants, plugin.ID)
		}
	}
	return variants
}

func HasUsableHostName(h *Host) bool {
	if h.CustomName != nil && strings.TrimSpace(*h.CustomName) != "" ||
		h.MDNSName != nil && strings.HasSuffix(strings.ToLower(strings.TrimSpace(*h.MDNSName)), ".local") {
		return true
	}
	if h.Hostname == nil {
		return false
	}
	name := strings.TrimSpace(*h.Hostname)
	manual := h.HostnameSource != nil && *h.HostnameSource == HostnameSourceManual
	return name != "" && (manual || hostname.DNSNameIsUsable(name))
}

// DecideScan evaluates in priority order. An inconclusive attempt can let
// the next question through, but running work always stops progression.
func DecideScan(r ScanRequest, h *Host, k ScanKnowledge, history StageHistory, excluded bool) ScanDecision {
	if reason := r.exclusion(h, excluded); reason != "" {
		return ScanDecision{Stage: StageSkip, Reason: reason}
	}
	// Identification variants share the host while running. Check even
	// variants that no longer match the latest evidence.
	for _, attempt := range history {
		if attempt.Stage == StageIdentify && attempt.Active {
			return ScanDecision{Stage: StageSkip, Reason: ReasonInFlight}
		}
	}
	if r.Stage == StageFullTCP && r.FullTCPBlock != "" {
		needsSample := r.FullTCPBlock == ReasonNoTimingSample || r.FullTCPBlock == ReasonSmallTimingSample
		if r.Intent != IntentAuto || !needsSample {
			return ScanDecision{Stage: StageSkip, Reason: r.FullTCPBlock}
		}
		r.Stage = StageSample
	}
	return r.choose(history, k.candidates(r, h))
}

type scanCandidate struct {
	stage, variant  string
	needed, advance bool
}

func (k ScanKnowledge) candidates(r ScanRequest, h *Host) []scanCandidate {
	variants := k.identificationVariants(h)
	identify := len(variants) > 0
	candidates := []scanCandidate{
		{StageOS, "", k.OSDue, true},
		{StageIdentity, "", !HasUsableHostName(h), identify},
		{StagePorts, "", (!k.OSDue || k.HasOS()) && !k.HasOpenPorts, identify},
		{StageServices, "", k.HasOpenPorts && !k.HasServices, identify},
	}
	for _, variant := range variants {
		candidates = append(candidates, scanCandidate{StageIdentify, variant, true, true})
	}
	return append(candidates, []scanCandidate{
		{StageRefresh, "", r.Now.Sub(h.LastSeen) > SmartStaleDays*24*time.Hour, r.FillGaps},
		{StageFullTCP, "", false, false},
		{StageSample, "", false, false},
	}...)
}

func (r ScanRequest) choose(history StageHistory, candidates []scanCandidate) ScanDecision {
	var last time.Time
	for _, c := range candidates {
		if r.Stage != "" && r.Stage != c.stage {
			continue
		}
		force := r.Stage != "" && c.stage != StageIdentify
		if !force && !c.needed {
			continue
		}
		at, active := history.Last(c.stage, c.variant)
		if active {
			return ScanDecision{Stage: StageSkip, Reason: ReasonInFlight}
		}
		if c.advance && !force && r.Now.Sub(at) <= IdentificationRetryInterval {
			last = at
			continue
		}
		if r.Window > 0 && r.Now.Sub(at) <= r.Window {
			last = at
			break
		}
		return ScanDecision{Stage: c.stage, Variant: c.variant}
	}
	if !last.IsZero() {
		return ScanDecision{Stage: StageSkip, Reason: "tried recently on " + last.UTC().Format("2006-01-02 15:04 UTC")}
	}
	return ScanDecision{Stage: StageSkip, Reason: ReasonComplete}
}

// StageHistory contains only attempts from the current address period.
type StageHistory []StageAttempt

type StageAttempt struct {
	Stage, Variant, Ports string
	At                    time.Time
	Active                bool
}

// Last reports the newest covering attempt. Completed attempts only delay the matching variant.
func (history StageHistory) Last(stage, variant string) (time.Time, bool) {
	var last time.Time
	for _, a := range history {
		if a.Stage != stage || stage == StageIdentify && a.Variant != variant {
			continue
		}
		if a.Active {
			return last, true
		}
		if a.At.After(last) && (stage != StageIdentify || a.covers(variant)) {
			last = a.At
		}
	}
	return last, false
}

// A full scan may use a different set of ports as classification rules evolve.
// Plugin IDs identify one fixed request, even if other plugins share its port.
func (a StageAttempt) covers(variant string) bool {
	if variant != VariantFull {
		return a.Variant == variant
	}
	want := devicetype.IdentificationPortSpec()
	if a.Ports == want {
		return true
	}
	ports := make(map[string]bool)
	for _, spec := range []string{a.Ports, want} {
		transport := "T:"
		for item := range strings.SplitSeq(spec, ",") {
			if strings.HasPrefix(item, "T:") || strings.HasPrefix(item, "U:") {
				transport, item = item[:2], item[2:]
			}
			if spec == want && !ports[transport+item] {
				return false
			}
			ports[transport+item] = true
		}
	}
	return true
}
