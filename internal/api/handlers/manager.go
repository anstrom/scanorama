// Package handlers provides HTTP request handlers for the Scanorama API.
// This package implements REST endpoint handlers for scanning, discovery,
// host management, and administrative operations.
package handlers

import (
	"log/slog"
	"net/http"

	"github.com/anstrom/scanorama/internal/logging"
	"github.com/anstrom/scanorama/internal/metrics"
	"github.com/anstrom/scanorama/internal/scanning"
)

// HandlerManager groups the handlers that share the log ring buffer and the
// scan queue: the admin endpoints and the WebSocket hub. Every other handler
// is built in the api package's route setup.
type HandlerManager struct {
	admin     *AdminHandler
	websocket *WebSocketHandler
}

// New creates the admin handler and the WebSocket hub.
func New(logger *slog.Logger, metricsManager *metrics.Registry) *HandlerManager {
	return &HandlerManager{
		admin:     NewAdminHandler(logger, metricsManager),
		websocket: NewWebSocketHandler(logger, metricsManager),
	}
}

// GetWorkerStatus retrieves the status of workers.
//
//	@Summary	Get worker status
//	@Description	Returns the scan queue workers and what each is doing.
//	@Tags	Admin
//	@Produce	json
//	@Success	200 {object} WorkerStatusResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/admin/workers [get]
//	@ID	getAdminWorkers
func (hm *HandlerManager) GetWorkerStatus(w http.ResponseWriter, r *http.Request) {
	hm.admin.GetWorkerStatus(w, r)
}

// GetLogs retrieves system logs.
//
//	@Summary	List recent log entries
//	@Description	Returns entries from the in-memory log buffer, newest first.
//	@Tags	Admin
//	@Produce	json
//	@Param	page query int false "Page number" default(1)
//	@Param	page_size query int false "Items per page" default(50) maximum(100)
//	@Param	level query string false "Only entries at this level or above" Enums(debug,info,warn,error)
//	@Param	levels query []string false "Only entries at one of these levels" Enums(debug,info,warn,error) collectionFormat(multi)
//	@Param	component query string false "Only entries from this component"
//	@Param	search query string false "Only entries whose message contains this text"
//	@Param	since query string false "Only entries at or after this time; ignored when malformed" format(date-time)
//	@Param	until query string false "Only entries at or before this time; ignored when malformed" format(date-time)
//	@Success	200 {object} LogsResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/admin/logs [get]
//	@ID	getAdminLogs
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

// SetScanQueue gives the admin handler the scan queue whose workers it reports.
func (hm *HandlerManager) SetScanQueue(q *scanning.ScanQueue) {
	hm.admin = hm.admin.WithScanQueue(q)
}

// SetWaitingJobs gives the admin handler what counts the waiting jobs it reports.
func (hm *HandlerManager) SetWaitingJobs(c waitingJobCounter) {
	hm.admin = hm.admin.WithWaitingJobs(c)
}
