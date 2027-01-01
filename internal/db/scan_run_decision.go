package db

import (
	"slices"
	"strings"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/enrichment/plugins"
)

const RunReasonKnownOS = "The operating system is already known directly or was set by a user."

func runConfirmedSilence(attempts []ScanDecision) bool {
	return slices.ContainsFunc(attempts, func(attempt ScanDecision) bool {
		return attempt.Reason == ReasonNoReply
	})
}

func (r ScanRequest) chooseRun(h *Host, k ScanKnowledge) ScanDecision {
	manualName := h.CustomName != nil && strings.TrimSpace(*h.CustomName) != "" ||
		h.HostnameSource != nil && *h.HostnameSource == HostnameSourceManual
	roleDecided := h.DeviceTypeSource != nil && devicetype.UserDecided(*h.DeviceTypeSource)
	osReason := "A recent check already found the operating system."
	switch k.NoOSScan {
	case ReasonFirmware:
		osReason = "This device runs its own firmware."
	case ReasonSharedAddress:
		osReason = "This shared address has no operating system of its own."
	case ReasonComplete:
		osReason = RunReasonKnownOS
	}
	checks := []runCandidate{
		{StagePorts, "", true, "This checks the common ports for open listeners."},
		{StageServices, "", k.HasOpenPorts, "There are no known open ports to check for services."},
		{StageIdentity, "", !manualName, "A user set the name for this host."},
		{StageIdentify, VariantFull, !roleDecided, "A user set the device type for this host."},
	}
	variants := k.identificationVariants(h, true)
	for plugin := range plugins.All() {
		checks = append(checks, runCandidate{StageIdentify, plugin.ID, slices.Contains(variants, plugin.ID),
			"The current evidence or a saved answer did not call for this check."})
	}
	checks = append(checks, runCandidate{StageOS, "", k.OSDue && k.NoOSScan == "", osReason})
	skipped := make([]ScanDecision, 0)
	for _, check := range checks {
		if slices.ContainsFunc(r.RunAttempts, func(attempt ScanDecision) bool {
			return attempt.Stage == check.stage && attempt.Variant == check.variant
		}) {
			continue
		}
		if check.applies {
			return ScanDecision{Stage: check.stage, Variant: check.variant, Skipped: skipped}
		}
		skipped = append(skipped, ScanDecision{Stage: check.stage, Variant: check.variant, Reason: check.skipReason})
	}
	return ScanDecision{Stage: StageSkip, Reason: ReasonComplete, Skipped: skipped}
}

type runCandidate struct {
	stage, variant string
	applies        bool
	skipReason     string
}
