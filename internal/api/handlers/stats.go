// Package handlers provides HTTP request handlers for the Scanorama API.
// This file implements the StatsHandler for summary statistics endpoints.
package handlers

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/anstrom/scanorama/internal/db"
)

// StatsStore supplies the aggregates behind the statistics summary.
// *db.StatsRepository implements it.
type StatsStore interface {
	HostsByStatus(ctx context.Context) (map[string]int, error)
	HostsByOSFamily(ctx context.Context) ([]db.OSFamilyCount, error)
	TopOpenPorts(ctx context.Context) ([]db.PortCount, error)
	MACConflictCounts(ctx context.Context) (int, int, error)
	StaleHostCount(ctx context.Context) (int, error)
	AvgScanDurationSeconds(ctx context.Context) (float64, error)
	KnowledgeScoreStats(ctx context.Context) (db.KnowledgeScoreStats, error)
	HostsByDeviceType(ctx context.Context) ([]db.DeviceTypeCount, error)
}

// StatsHandler handles statistics API endpoints.
type StatsHandler struct {
	store  StatsStore
	logger *slog.Logger
}

// NewStatsHandler creates a new StatsHandler.
func NewStatsHandler(store StatsStore, logger *slog.Logger) *StatsHandler {
	return &StatsHandler{
		store:  store,
		logger: logger.With("handler", "stats"),
	}
}

// KnowledgeScoreDistribution holds host counts across four score bands.
type KnowledgeScoreDistribution struct {
	Band0to25   int `json:"0_25"`
	Band25to50  int `json:"25_50"`
	Band50to75  int `json:"50_75"`
	Band75to100 int `json:"75_100"`
}

// StatsSummaryResponse holds the aggregated statistics summary.
type StatsSummaryResponse struct {
	HostsByStatus map[string]int `json:"hosts_by_status"`
	// HostsByOSFamily groups hosts by family or named platform. Only general
	// hosts without an OS count as "Unknown".
	HostsByOSFamily            []OSFamilyCount            `json:"hosts_by_os_family"`
	TopPorts                   []PortCount                `json:"top_ports"`
	PendingMACConflicts        int                        `json:"pending_mac_conflicts"`
	HostsWithMACConflicts      int                        `json:"hosts_with_mac_conflicts"`
	StaleHostCount             int                        `json:"stale_host_count"`
	AvgScanDurationS           float64                    `json:"avg_scan_duration_s"`
	AvgKnowledgeScore          float64                    `json:"avg_knowledge_score"`
	KnowledgeScoreDistribution KnowledgeScoreDistribution `json:"knowledge_score_distribution"`
	// HostsByDeviceType counts hosts per device type, largest first.
	// Unclassified hosts count as "unknown".
	HostsByDeviceType []DeviceTypeCount `json:"hosts_by_device_type"`
}

// DeviceTypeCount holds a count for a given device type.
type DeviceTypeCount struct {
	DeviceType string `json:"device_type"`
	Count      int    `json:"count"`
}

// OSFamilyCount holds a count for a given OS family.
type OSFamilyCount struct {
	Family string `json:"family"`
	Count  int    `json:"count"`
}

// PortCount holds a count for a given port.
type PortCount struct {
	Port  int `json:"port"`
	Count int `json:"count"`
}

// GetStatsSummary handles GET /api/v1/stats/summary.
//
//	@Summary		Get statistics summary
//	@Description	Returns aggregated statistics including host counts by status, OS family and
//	@Description	device type, top open ports, stale host count, average scan duration, average
//	@Description	knowledge score, and the distribution of knowledge scores across four bands.
//	@Description	OS groups include named platforms. Only general hosts without an OS count as "Unknown".
//	@Tags			Stats
//	@Produce		json
//	@Success		200	{object}	StatsSummaryResponse
//	@Failure		401	{object}	ErrorResponse
//	@Failure		500	{object}	ErrorResponse
//	@Security		ApiKeyAuth
//	@Router			/stats/summary [get]
//	@ID				getStatsSummary
func (h *StatsHandler) GetStatsSummary(w http.ResponseWriter, r *http.Request) {
	response, err := h.summary(r.Context())
	if err != nil {
		handleInternalError(w, r, h.logger, err, "failed to get stats summary")
		return
	}
	writeJSON(w, r, http.StatusOK, response)
}

// summary collects every aggregate, stopping at the first one that fails.
func (h *StatsHandler) summary(ctx context.Context) (*StatsSummaryResponse, error) {
	byStatus, err := h.store.HostsByStatus(ctx)
	if err != nil {
		return nil, err
	}
	osFamilies, err := h.store.HostsByOSFamily(ctx)
	if err != nil {
		return nil, err
	}
	topPorts, err := h.store.TopOpenPorts(ctx)
	if err != nil {
		return nil, err
	}
	reports, affected, err := h.store.MACConflictCounts(ctx)
	if err != nil {
		return nil, err
	}
	staleCount, err := h.store.StaleHostCount(ctx)
	if err != nil {
		return nil, err
	}
	avgDuration, err := h.store.AvgScanDurationSeconds(ctx)
	if err != nil {
		return nil, err
	}
	scores, err := h.store.KnowledgeScoreStats(ctx)
	if err != nil {
		return nil, err
	}
	deviceTypes, err := h.store.HostsByDeviceType(ctx)
	if err != nil {
		return nil, err
	}

	response := &StatsSummaryResponse{
		HostsByStatus:         byStatus,
		HostsByOSFamily:       make([]OSFamilyCount, 0, len(osFamilies)),
		TopPorts:              make([]PortCount, 0, len(topPorts)),
		StaleHostCount:        staleCount,
		PendingMACConflicts:   reports,
		HostsWithMACConflicts: affected,
		AvgScanDurationS:      avgDuration,
		AvgKnowledgeScore:     scores.Average,
		KnowledgeScoreDistribution: KnowledgeScoreDistribution{
			Band0to25:   scores.Band0to25,
			Band25to50:  scores.Band25to50,
			Band50to75:  scores.Band50to75,
			Band75to100: scores.Band75to100,
		},
		HostsByDeviceType: make([]DeviceTypeCount, 0, len(deviceTypes)),
	}
	if response.HostsByStatus == nil {
		response.HostsByStatus = make(map[string]int)
	}
	for _, f := range osFamilies {
		response.HostsByOSFamily = append(response.HostsByOSFamily, OSFamilyCount(f))
	}
	for _, p := range topPorts {
		response.TopPorts = append(response.TopPorts, PortCount(p))
	}
	for _, d := range deviceTypes {
		response.HostsByDeviceType = append(response.HostsByDeviceType, DeviceTypeCount(d))
	}
	return response, nil
}
