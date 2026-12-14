// Package handlers provides HTTP request handlers for the Scanorama API.
// This package implements REST endpoint handlers for scanning, discovery,
// host management, and administrative operations.
package handlers

import (
	"log/slog"
	"net/http"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/logging"
	"github.com/anstrom/scanorama/internal/metrics"
	"github.com/anstrom/scanorama/internal/scanning"
	"github.com/anstrom/scanorama/internal/services"
)

// HandlerManager manages all API handlers and their dependencies.
type HandlerManager struct {
	// Individual handler groups
	health    *HealthHandler
	scan      *ScanHandler
	host      *HostHandler
	discovery *DiscoveryHandler
	profile   *ProfileHandler
	schedule  *ScheduleHandler
	admin     *AdminHandler
	websocket *WebSocketHandler
}

// New creates a new handler manager with all handler groups initialized.
func New(database *db.DB, logger *slog.Logger, metricsManager *metrics.Registry) *HandlerManager {
	hm := &HandlerManager{}

	// Initialize individual handler groups
	hm.health = NewHealthHandler(database, logger, metricsManager)
	hm.scan = NewScanHandler(services.NewScanService(db.NewScanRepository(database), logger), logger, metricsManager)
	hm.host = NewHostHandler(services.NewHostService(db.NewHostRepository(database), logger), logger, metricsManager).
		WithDNSRepository(db.NewDNSRepository(database))
	hm.discovery = NewDiscoveryHandler(db.NewDiscoveryRepository(database), logger, metricsManager)
	hm.profile = NewProfileHandler(
		services.NewProfileService(db.NewProfileRepository(database), logger), logger, metricsManager)
	hm.schedule = NewScheduleHandler(
		services.NewScheduleService(db.NewScheduleRepository(database), logger), logger, metricsManager)
	hm.admin = NewAdminHandler(logger, metricsManager)
	hm.websocket = NewWebSocketHandler(logger, metricsManager)

	return hm
}

// GetWorkerStatus retrieves the status of workers.
func (hm *HandlerManager) GetWorkerStatus(w http.ResponseWriter, r *http.Request) {
	hm.admin.GetWorkerStatus(w, r)
}

// GetLogs retrieves system logs.
func (hm *HandlerManager) GetLogs(w http.ResponseWriter, r *http.Request) {
	hm.admin.GetLogs(w, r)
}

// WithRingBuffer sets the ring buffer for log access on both the admin and
// websocket handlers and returns the HandlerManager for method chaining.
func (hm *HandlerManager) WithRingBuffer(rb *logging.RingBuffer) *HandlerManager {
	hm.admin = hm.admin.WithRingBuffer(rb)
	hm.websocket = hm.websocket.WithRingBuffer(rb)
	return hm
}

// WebSocket returns the shared WebSocket hub that live updates are broadcast through.
func (hm *HandlerManager) WebSocket() *WebSocketHandler {
	return hm.websocket
}

// ScanWebSocket handles WebSocket connections for scan updates.
func (hm *HandlerManager) ScanWebSocket(w http.ResponseWriter, r *http.Request) {
	hm.websocket.ScanWebSocket(w, r)
}

// GeneralWebSocket handles general WebSocket connections for all updates.
func (hm *HandlerManager) GeneralWebSocket(w http.ResponseWriter, r *http.Request) {
	hm.websocket.GeneralWebSocket(w, r)
}

// LogsWebSocket handles WebSocket connections for real-time log streaming.
func (hm *HandlerManager) LogsWebSocket(w http.ResponseWriter, r *http.Request) {
	hm.websocket.LogsWebSocket(w, r)
}

// SetScanQueue configures the scan execution queue and propagates it to the
// health, admin and discovery handlers. Pass nil to revert to the default
// fire-and-forget behavior.
func (hm *HandlerManager) SetScanQueue(q *scanning.ScanQueue) {
	hm.health.SetScanQueue(q)
	hm.admin = hm.admin.WithScanQueue(q)
	hm.discovery = hm.discovery.WithScanQueue(q)
}
