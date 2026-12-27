// Package handlers — webhook management endpoints.
package handlers

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/metrics"
	"github.com/anstrom/scanorama/internal/services"
)

// webhookTestFailure is the 502 body for POST /api/v1/webhooks/{id}/test when
// the endpoint could not be reached or did not answer 2xx. StatusCode is the
// endpoint's HTTP status, omitted when no response was received.
type webhookTestFailure struct {
	ErrorResponse
	StatusCode int `json:"status_code,omitempty"`
}

const (
	entityTypeWebhook = "webhook"
	defaultLogLimit   = 50
	maxLogLimit       = 200
	queryParamLimit   = "limit"
)

// WebhookHandler handles HTTP requests for webhook management.
type WebhookHandler struct {
	svc     WebhookServicer
	logger  *slog.Logger
	metrics *metrics.Registry
}

// NewWebhookHandler creates a new WebhookHandler.
func NewWebhookHandler(svc WebhookServicer, logger *slog.Logger, m *metrics.Registry) *WebhookHandler {
	return &WebhookHandler{
		svc:     svc,
		logger:  logger.With("handler", "webhook"),
		metrics: m,
	}
}

// createWebhookRequest is the body for POST /api/v1/webhooks.
type createWebhookRequest struct {
	URL    string   `json:"url"`
	Secret string   `json:"secret"`
	Events []string `json:"events"`
}

// updateWebhookRequest is the body for PATCH /api/v1/webhooks/{id}.
type updateWebhookRequest struct {
	URL     *string  `json:"url"`
	Secret  *string  `json:"secret"`
	Events  []string `json:"events"`
	Enabled *bool    `json:"enabled"`
}

// ListWebhooks handles GET /api/v1/webhooks.
//
//	@Summary	List webhook endpoints
//	@Description	Returns all registered webhook delivery endpoints.
//	@Tags	Webhooks
//	@Produce	json
//	@Success	200 {object} WebhookListResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/webhooks [get]
//	@ID	listWebhooks
func (h *WebhookHandler) ListWebhooks(w http.ResponseWriter, r *http.Request) {
	endpoints, err := h.svc.ListWebhooks(r.Context())
	if err != nil {
		handleDatabaseError(w, r, err, "list", "webhooks", h.logger)
		return
	}
	resp := make([]*db.WebhookResponse, 0, len(endpoints))
	for _, ep := range endpoints {
		resp = append(resp, ep.ToResponse())
	}
	writeJSON(w, r, http.StatusOK, WebhookListResponse{Webhooks: resp})
}

// CreateWebhook handles POST /api/v1/webhooks.
//
//	@Summary	Create webhook endpoint
//	@Description	Registers a new webhook delivery endpoint. Each event is POSTed as JSON
//	@Description	{"type", "payload", "fired_at"}, signed with HMAC-SHA256 of the body in
//	@Description	X-Scanorama-Signature ("sha256=<hex>"). Events and payloads (the /ws message data):
//	@Description	scan.started and scan.completed carry a scan_update (scan_id is the queue job ID
//	@Description	for scheduled per-host scans); discovery.completed carries a discovery_update;
//	@Description	host.online and host.offline carry a host_status_change. scan.completed and
//	@Description	discovery.completed also fire when the job fails, or a running scan or a discovery is
//	@Description	stopped, with status "failed" and error; a waiting scan that is cancelled fires none.
//	@Description	The URL may not point to a link-local address (169.254.0.0/16, fe80::/10), which
//	@Description	includes cloud metadata services; loopback and private addresses are allowed.
//	@Tags	Webhooks
//	@Accept	json
//	@Produce	json
//	@Param	body body createWebhookRequest       true  "Webhook input"
//	@Success	201 {object} db.WebhookCreateResponse
//	@Failure	400   {object} ErrorResponse
//	@Failure	500   {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/webhooks [post]
//	@ID	createWebhook
func (h *WebhookHandler) CreateWebhook(w http.ResponseWriter, r *http.Request) {
	var req createWebhookRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid request body: %w", err))
		return
	}

	if err := validateWebhookURL(req.URL); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if err := validateWebhookEvents(req.Events); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	endpoint, err := h.svc.CreateWebhook(r.Context(), db.CreateWebhookInput{
		URL:    req.URL,
		Secret: req.Secret,
		Events: req.Events,
	})
	if err != nil {
		handleDatabaseError(w, r, err, "create", entityTypeWebhook, h.logger)
		return
	}
	writeJSON(w, r, http.StatusCreated, endpoint.ToCreateResponse())
}

// GetWebhook handles GET /api/v1/webhooks/{id}.
//
//	@Summary	Get webhook endpoint
//	@Description	Returns a single webhook endpoint by ID.
//	@Tags	Webhooks
//	@Produce	json
//	@Param	id   path      string  true  "Webhook UUID" format(uuid)
//	@Success	200 {object} db.WebhookResponse
//	@Failure	400  {object} ErrorResponse
//	@Failure	404  {object} ErrorResponse
//	@Failure	500  {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/webhooks/{id} [get]
//	@ID	getWebhook
func (h *WebhookHandler) GetWebhook(w http.ResponseWriter, r *http.Request) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid webhook ID: %w", err))
		return
	}
	endpoint, err := h.svc.GetWebhook(r.Context(), id)
	if err != nil {
		handleDatabaseError(w, r, err, "get", entityTypeWebhook, h.logger)
		return
	}
	writeJSON(w, r, http.StatusOK, endpoint.ToResponse())
}

// UpdateWebhook handles PATCH /api/v1/webhooks/{id}.
//
//	@Summary	Update webhook endpoint
//	@Description	Applies partial updates to a webhook endpoint.
//	@Tags	Webhooks
//	@Accept	json
//	@Produce	json
//	@Param	id    path      string                   true  "Webhook UUID" format(uuid)
//	@Param	body body updateWebhookRequest  true  "Update fields"
//	@Success	200 {object} db.WebhookResponse
//	@Failure	400   {object} ErrorResponse
//	@Failure	404   {object} ErrorResponse
//	@Failure	500   {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/webhooks/{id} [patch]
//	@ID	updateWebhook
func (h *WebhookHandler) UpdateWebhook(w http.ResponseWriter, r *http.Request) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid webhook ID: %w", err))
		return
	}

	var req updateWebhookRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid request body: %w", err))
		return
	}

	if req.URL != nil {
		if err := validateWebhookURL(*req.URL); err != nil {
			writeError(w, r, http.StatusBadRequest, err)
			return
		}
	}
	if len(req.Events) > 0 {
		if err := validateWebhookEvents(req.Events); err != nil {
			writeError(w, r, http.StatusBadRequest, err)
			return
		}
	}

	endpoint, err := h.svc.UpdateWebhook(r.Context(), id, db.UpdateWebhookInput{
		URL:     req.URL,
		Secret:  req.Secret,
		Events:  req.Events,
		Enabled: req.Enabled,
	})
	if err != nil {
		handleDatabaseError(w, r, err, "update", entityTypeWebhook, h.logger)
		return
	}
	writeJSON(w, r, http.StatusOK, endpoint.ToResponse())
}

// DeleteWebhook handles DELETE /api/v1/webhooks/{id}.
//
//	@Summary	Delete webhook endpoint
//	@Description	Removes a webhook endpoint and its delivery log.
//	@Tags	Webhooks
//	@Param	id  path  string  true  "Webhook UUID" format(uuid)
//	@Success	204 "Successfully deleted"
//	@Failure	400 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/webhooks/{id} [delete]
//	@ID	deleteWebhook
func (h *WebhookHandler) DeleteWebhook(w http.ResponseWriter, r *http.Request) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid webhook ID: %w", err))
		return
	}
	if err := h.svc.DeleteWebhook(r.Context(), id); err != nil {
		handleDatabaseError(w, r, err, "delete", entityTypeWebhook, h.logger)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// TestWebhook handles POST /api/v1/webhooks/{id}/test.
//
//	@Summary	Send test delivery
//	@Description	Sends a sample webhook.test event to the endpoint URL and records the attempt in the
//	@Description	delivery log. When the endpoint is unreachable or does not answer 2xx, responds 502 with
//	@Description	the delivery error and the endpoint's HTTP status (omitted when there was no response).
//	@Description	A disabled webhook is refused with 409 and nothing is sent.
//	@Tags	Webhooks
//	@Param	id  path  string  true  "Webhook UUID" format(uuid)
//	@Success	200 {object} WebhookTestResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	409 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Failure	502 {object} webhookTestFailure
//	@Security	ApiKeyAuth
//	@Router	/webhooks/{id}/test [post]
//	@ID	testWebhook
func (h *WebhookHandler) TestWebhook(w http.ResponseWriter, r *http.Request) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid webhook ID: %w", err))
		return
	}
	if err := h.svc.SendTestDelivery(r.Context(), id); err != nil {
		if errors.Is(err, services.ErrWebhookDisabled) {
			writeError(w, r, http.StatusConflict, err)
			return
		}
		var deliveryErr *services.WebhookDeliveryError
		if errors.As(err, &deliveryErr) {
			h.writeTestFailure(w, r, id.String(), deliveryErr)
			return
		}
		handleDatabaseError(w, r, err, "test", entityTypeWebhook, h.logger)
		return
	}
	writeJSON(w, r, http.StatusOK, WebhookTestResponse{Status: statusDelivered})
}

// writeTestFailure reports a failed test delivery as 502 Bad Gateway: the
// request was valid, the upstream webhook endpoint is what failed.
func (h *WebhookHandler) writeTestFailure(
	w http.ResponseWriter, r *http.Request, id string, deliveryErr *services.WebhookDeliveryError,
) {
	h.logger.Info("webhook test delivery failed",
		"webhook_id", id, "status_code", deliveryErr.StatusCode, "error", deliveryErr)
	writeJSON(w, r, http.StatusBadGateway, webhookTestFailure{
		ErrorResponse: ErrorResponse{
			Error:     http.StatusText(http.StatusBadGateway),
			Message:   deliveryErr.Error(),
			Timestamp: time.Now().UTC(),
			RequestID: getRequestIDFromContext(r.Context()),
		},
		StatusCode: deliveryErr.StatusCode,
	})
}

// ListDeliveryLogs handles GET /api/v1/webhooks/{id}/logs.
//
//	@Summary	List delivery logs
//	@Description	Returns delivery logs for a webhook endpoint (newest first, max 200).
//	@Tags	Webhooks
//	@Produce	json
//	@Param	id     path      string  true   "Webhook UUID" format(uuid)
//	@Param	limit  query     int     false  "Maximum log entries (default 50, max 200)"
//	@Success	200 {object} WebhookDeliveryLogListResponse
//	@Failure	400    {object} ErrorResponse
//	@Failure	404    {object} ErrorResponse
//	@Failure	500    {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/webhooks/{id}/logs [get]
//	@ID	listWebhookDeliveryLogs
func (h *WebhookHandler) ListDeliveryLogs(w http.ResponseWriter, r *http.Request) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid webhook ID: %w", err))
		return
	}

	limit, err := getQueryParamInt(r, queryParamLimit, defaultLogLimit)
	if err != nil || limit < 1 {
		limit = defaultLogLimit
	}
	if limit > maxLogLimit {
		limit = maxLogLimit
	}

	logs, err := h.svc.ListDeliveryLogs(r.Context(), id, limit)
	if err != nil {
		handleDatabaseError(w, r, err, "list delivery logs for", "webhook", h.logger)
		return
	}
	if logs == nil {
		logs = make([]*db.WebhookDeliveryLog, 0)
	}
	writeJSON(w, r, http.StatusOK, WebhookDeliveryLogListResponse{Logs: logs})
}

// validateWebhookURL checks that the URL is non-empty, starts with http/https
// and does not name a link-local IP such as the cloud metadata service.
func validateWebhookURL(url string) error {
	if url == "" {
		return fmt.Errorf("url is required")
	}
	if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		return fmt.Errorf("url must start with http:// or https://")
	}
	return services.CheckWebhookURLAddress(url)
}

// validateWebhookEvents checks that all event types are from the allowed set
// and that there are no duplicates.
func validateWebhookEvents(events []string) error {
	if len(events) == 0 {
		return fmt.Errorf("at least one event type is required")
	}
	seen := make(map[string]struct{}, len(events))
	for _, e := range events {
		if _, ok := services.AllowedWebhookEvents[e]; !ok {
			return fmt.Errorf("unknown event type %q", e)
		}
		if _, dup := seen[e]; dup {
			return fmt.Errorf("duplicate event type %q", e)
		}
		seen[e] = struct{}{}
	}
	return nil
}

// WebhookListResponse is the body of GET /webhooks.
type WebhookListResponse struct {
	Webhooks []*db.WebhookResponse `json:"webhooks"`
}

// WebhookTestResponse is the body of a test delivery the endpoint accepted.
type WebhookTestResponse struct {
	Status string `json:"status"`
}

// WebhookDeliveryLogListResponse is the body of GET /webhooks/{id}/logs.
type WebhookDeliveryLogListResponse struct {
	Logs []*db.WebhookDeliveryLog `json:"logs"`
}
