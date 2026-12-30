package services

import (
	"slices"
)

// selectableStages are the stages a batch for selected hosts may run.
var selectableStages = []string{
	stageOSDetection, stagePortExpansion, stageServiceScan,
	stageIdentityEnrichment, stageDeviceIdentification, stageRefresh,
}

const (
	reasonSelected = "requested for the selected hosts"

	reasonStageNotKnown = "unknown stage"
)

// IsSelectableStage reports whether a batch for selected hosts can run stage.
func IsSelectableStage(stage string) bool {
	return slices.Contains(selectableStages, stage)
}
