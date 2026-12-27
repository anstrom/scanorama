package services

import (
	"context"
	"slices"

	"github.com/anstrom/scanorama/internal/db"
)

// selectableStages are the stages a batch for selected hosts may run.
var selectableStages = []string{
	stageOSDetection, stagePortExpansion, stageServiceScan,
	stageIdentityEnrichment, stageDeviceIdentification, stageRefresh,
}

const (
	reasonSelected      = "requested for the selected hosts"
	reasonHostNotUp     = "host is not up"
	reasonStageNotKnown = "unknown stage"
)

// IsSelectableStage reports whether a batch for selected hosts can run stage.
func IsSelectableStage(stage string) bool {
	return slices.Contains(selectableStages, stage)
}

// evaluateSelectedStage returns stage for a host the user picked, whether or
// not it is the host's next gap. A host that may not be scanned is skipped;
// evaluateBatchHost has already left out the ones that are not up. Device
// identification keeps its own rule: it only probes hosts whose type is
// unknown or uncertain and was not probed recently.
func (s *SmartScanService) evaluateSelectedStage(
	ctx context.Context, host *db.Host, excluded db.ExclusionList, stage string,
) *ScanStage {
	if stage == stageDeviceIdentification {
		return s.evaluateDeviceIdentification(ctx, host, excluded)
	}
	if reason := skipReason(host, excluded); reason != "" {
		return &ScanStage{Stage: stageSkip, Reason: reason}
	}
	var out *ScanStage
	switch stage {
	case stageOSDetection:
		out = s.stageOSDetection(ctx, host)
	case stageIdentityEnrichment:
		out = s.stageIdentityEnrichment(ctx, host)
	case stagePortExpansion, stageServiceScan:
		out = s.stageWithProfile(ctx, host, stage)
	case stageRefresh:
		out = s.stageRefresh(ctx, host)
	default:
		return &ScanStage{Stage: stageSkip, Reason: reasonStageNotKnown}
	}
	out.Reason = reasonSelected
	return out
}
