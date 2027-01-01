// Package handlers provides HTTP request handlers for the Scanorama API.
// This file contains common utilities shared across all handlers to reduce
// code duplication and provide consistent patterns.
package handlers

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"

	"github.com/anstrom/scanorama/internal/api/requestid"
	appcrypto "github.com/anstrom/scanorama/internal/crypto"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/evidencerules"
	"github.com/anstrom/scanorama/internal/metrics"
)

const (
	responseKeyStatus  = "status"
	responseKeyMessage = "message"
	responseKeyTS      = "timestamp"
	responseKeyID      = "id"
	responseKeyReqID   = "request_id"
	responseKeyTotal   = "total"
	statusDelivered    = "delivered"
	statusStarted      = "started"
	statusStopped      = "stopped"
	statusSuccess      = "success"
	statusUnknown      = "unknown"
)

// statusClientClosedRequest is nginx's 499: the client went away before the
// answer. Below 500, so it is not counted as a server error.
const statusClientClosedRequest = 499

// PaginationParams holds pagination parameters.
type PaginationParams struct {
	Page     int `json:"page"`
	PageSize int `json:"page_size"`
	Offset   int `json:"offset"`
}

// PaginatedResponse represents a paginated API response.
type PaginatedResponse struct {
	Data       interface{}    `json:"data"`
	Pagination PaginationInfo `json:"pagination"`
}

// PaginationInfo locates a page within the full result.
type PaginationInfo struct {
	Page       int   `json:"page" example:"1"`
	PageSize   int   `json:"page_size" example:"50"`
	TotalItems int64 `json:"total_items" example:"150"`
	TotalPages int   `json:"total_pages" example:"3"`
	// On the host list, the number of addresses across all matching devices.
	TotalAddresses *int64 `json:"total_addresses,omitempty" example:"161"`
}

// JobStoppedResponse confirms that a scan or discovery job was stopped.
type JobStoppedResponse struct {
	ID        uuid.UUID `json:"id"`
	Status    string    `json:"status" example:"stopped"`
	Message   string    `json:"message"`
	Timestamp time.Time `json:"timestamp"`
	RequestID string    `json:"request_id"`
}

// ErrorResponse represents an API error response.
type ErrorResponse struct {
	Error     string                        `json:"error"`
	Message   string                        `json:"message"`
	Timestamp time.Time                     `json:"timestamp"`
	RequestID string                        `json:"request_id,omitempty"`
	RuleError *evidencerules.RuleValidation `json:"rule_error,omitempty"`
}

// BaseHandler provides common functionality for all handlers.
type BaseHandler struct {
	logger  *slog.Logger
	metrics metrics.MetricsRegistry
}

// NewBaseHandler creates a new base handler.
func NewBaseHandler(logger *slog.Logger, metricsRegistry metrics.MetricsRegistry) *BaseHandler {
	return &BaseHandler{
		logger:  logger,
		metrics: metricsRegistry,
	}
}

// Common utility functions

// getRequestIDFromContext returns the request ID that requestid.Middleware
// stored in ctx, or "unknown".
func getRequestIDFromContext(ctx context.Context) string {
	return requestid.FromContext(ctx)
}

// getQueryParamInt extracts integer query parameter with default value.
func getQueryParamInt(r *http.Request, key string, defaultValue int) (int, error) {
	if value := r.URL.Query().Get(key); value != "" {
		return strconv.Atoi(value)
	}
	return defaultValue, nil
}

// extractUUIDFromPath extracts UUID from URL path parameter.
func extractUUIDFromPath(r *http.Request) (uuid.UUID, error) {
	vars := mux.Vars(r)
	idStr, exists := vars["id"]
	if !exists {
		return uuid.Nil, fmt.Errorf("id not provided")
	}

	id, err := uuid.Parse(idStr)
	if err != nil {
		return uuid.Nil, fmt.Errorf("invalid id: %s", idStr)
	}

	return id, nil
}

// extractStringFromPath extracts string ID from URL path parameter.
func extractStringFromPath(r *http.Request) (string, error) {
	vars := mux.Vars(r)
	idStr, exists := vars["id"]
	if !exists {
		return "", fmt.Errorf("id not provided")
	}

	if strings.TrimSpace(idStr) == "" {
		return "", fmt.Errorf("id cannot be empty")
	}

	return idStr, nil
}

// Pagination utilities

// getPaginationParams extracts pagination parameters from request.
//
// A negative page or page_size is rejected. Zero, like leaving the
// parameter out, selects the default (page 1, 50 items), and a page_size
// above 100 is capped at 100.
func getPaginationParams(r *http.Request) (PaginationParams, error) {
	const (
		defaultPage     = 1
		defaultPageSize = 50
		maxPageSize     = 100
	)

	page, err := getQueryParamInt(r, "page", defaultPage)
	if err != nil {
		return PaginationParams{}, fmt.Errorf("invalid page parameter: %w", err)
	}

	pageSize, err := getQueryParamInt(r, "page_size", defaultPageSize)
	if err != nil {
		return PaginationParams{}, fmt.Errorf("invalid page_size parameter: %w", err)
	}

	if page < 0 {
		return PaginationParams{}, fmt.Errorf("invalid page parameter: must not be negative")
	}

	if pageSize < 0 {
		return PaginationParams{}, fmt.Errorf("invalid page_size parameter: must not be negative")
	}

	if page == 0 {
		page = defaultPage
	}

	if pageSize == 0 {
		pageSize = defaultPageSize
	}

	if pageSize > maxPageSize {
		pageSize = maxPageSize
	}

	offset := (page - 1) * pageSize

	return PaginationParams{
		Page:     page,
		PageSize: pageSize,
		Offset:   offset,
	}, nil
}

// Response utilities

// writeJSON writes a JSON response with the given status code. See SendJSON
// for what the client gets when data cannot be encoded.
func writeJSON(w http.ResponseWriter, r *http.Request, statusCode int, data interface{}) {
	if err := SendJSON(w, r, statusCode, data); err != nil {
		slog.Error("Failed to write JSON response",
			"request_id", getRequestIDFromContext(r.Context()),
			"method", r.Method,
			"path", r.URL.Path,
			"error", err)
	}
}

// errResponseNotEncodable is all a client is told about a response that could
// not be encoded; the cause is for the log.
var errResponseNotEncodable = stderrors.New("the response could not be encoded")

// SendJSON encodes data before it commits the status, so that a response which
// cannot be encoded is answered with a 500 and the standard error body instead
// of statusCode and an empty one. The returned error, an encode or a write
// failure, is for the caller to log: a response has been committed by then and
// nothing more may be written.
func SendJSON(w http.ResponseWriter, r *http.Request, statusCode int, data interface{}) error {
	var body bytes.Buffer
	encodeErr := json.NewEncoder(&body).Encode(data)
	if encodeErr != nil {
		encodeErr = fmt.Errorf("encode response: %w", encodeErr)
		statusCode = http.StatusInternalServerError
		body.Reset()
		// ErrorResponse holds only strings and a current time, which always encode.
		if err := json.NewEncoder(&body).Encode(ErrorResponse{
			Error:     http.StatusText(statusCode),
			Message:   errResponseNotEncodable.Error(),
			Timestamp: time.Now().UTC(),
			RequestID: getRequestIDFromContext(r.Context()),
		}); err != nil {
			return stderrors.Join(encodeErr, err)
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)

	if _, err := w.Write(body.Bytes()); err != nil {
		return stderrors.Join(encodeErr, fmt.Errorf("write response: %w", err))
	}
	return encodeErr
}

// writeError writes an error response. An error that wraps
// errRequestBodyTooLarge is sent as 413 whatever statusCode says, so every
// handler that reports a parseJSON failure as 400 answers an oversized body
// correctly.
func writeError(w http.ResponseWriter, r *http.Request, statusCode int, err error) {
	if stderrors.Is(err, errRequestBodyTooLarge) {
		statusCode = http.StatusRequestEntityTooLarge
	}

	writeJSON(w, r, statusCode, errorResponse(r, statusCode, err))
}

func errorResponse(r *http.Request, statusCode int, err error) ErrorResponse {
	return ErrorResponse{
		Error:     http.StatusText(statusCode),
		Message:   userMessage(err),
		Timestamp: time.Now().UTC(),
		RequestID: getRequestIDFromContext(r.Context()),
	}
}

// errorCodePrefix matches the "[CODE] " prefix apierrors types put in front of
// their message, at its start or after the ": " of a wrapping error. Text a
// user supplied, such as "[DMZ] office", is left alone.
var errorCodePrefix = regexp.MustCompile(`(^|: )\[[A-Z][A-Z_]*\] `)

// userMessage returns err's text without the internal "[CODE] " prefixes, which
// are for logs and carry no meaning for an API client.
func userMessage(err error) string {
	return errorCodePrefix.ReplaceAllString(err.Error(), "$1")
}

// WriteError writes the standard error body, {"error": status text,
// "message": err}, for code outside this package: the server's own 405, 415
// and panic responses share the shape the handlers use.
func WriteError(w http.ResponseWriter, r *http.Request, statusCode int, err error) {
	writeError(w, r, statusCode, err)
}

// writePaginatedResponse writes a paginated response.
func writePaginatedResponse(
	w http.ResponseWriter,
	r *http.Request,
	data interface{},
	params PaginationParams,
	totalItems int64,
) {
	response := PaginatedResponse{
		Data:       data,
		Pagination: newPaginationInfo(params, totalItems),
	}

	writeJSON(w, r, http.StatusOK, response)
}

// newPaginationInfo describes the page params selects out of totalItems.
func newPaginationInfo(params PaginationParams, totalItems int64) PaginationInfo {
	return PaginationInfo{
		Page:       params.Page,
		PageSize:   params.PageSize,
		TotalItems: totalItems,
		TotalPages: int((totalItems + int64(params.PageSize) - 1) / int64(params.PageSize)),
	}
}

// Request parsing utilities

// errRequestBodyTooLarge marks a request body over the limit of
// LimitRequestBody.
var errRequestBodyTooLarge = stderrors.New("request body too large")

// requestBodyTooLarge returns an errRequestBodyTooLarge that names limit.
func requestBodyTooLarge(limit int64) error {
	const mb = 1024 * 1024
	if limit%mb == 0 {
		return fmt.Errorf("%w (max %dMB)", errRequestBodyTooLarge, limit/mb)
	}
	return fmt.Errorf("%w (max %d bytes)", errRequestBodyTooLarge, limit)
}

// parseJSON parses JSON request body into the provided destination with security constraints.
// The body must hold exactly one JSON value: anything but whitespace after it is an error.
func parseJSON(r *http.Request, dest interface{}) error {
	if r.Body == nil {
		return fmt.Errorf("request body is empty")
	}

	limit := maxRequestBodySize(r)
	r.Body = http.MaxBytesReader(nil, r.Body, limit)

	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()

	// Use strict number handling to prevent precision issues
	decoder.UseNumber()

	var tooLarge *http.MaxBytesError
	if err := decoder.Decode(dest); err != nil {
		if stderrors.As(err, &tooLarge) {
			return requestBodyTooLarge(limit)
		}
		return fmt.Errorf("invalid JSON: %w", err)
	}

	if err := decoder.Decode(&struct{}{}); !stderrors.Is(err, io.EOF) {
		if stderrors.As(err, &tooLarge) {
			return requestBodyTooLarge(limit)
		}
		return fmt.Errorf("invalid JSON: unexpected data after the JSON value")
	}

	return nil
}

// parseOptionalJSON parses the request body like parseJSON, but leaves dest as it
// is when the request has none. It reads the body to find out: the length of a
// chunked one is not known.
func parseOptionalJSON(r *http.Request, dest interface{}) error {
	if r.Body == nil {
		return nil
	}
	body := bufio.NewReader(r.Body)
	if _, err := body.Peek(1); stderrors.Is(err, io.EOF) {
		return nil
	}
	r.Body = struct {
		io.Reader
		io.Closer
	}{body, r.Body}
	return parseJSON(r, dest)
}

// parseJSONWithFields parses the request body like parseJSON and also returns
// the body's top-level keys, so a partial update can tell a field the client
// omitted from one it set to its zero value.
func parseJSONWithFields(r *http.Request, dest interface{}) (map[string]json.RawMessage, error) {
	if r.Body == nil {
		return nil, fmt.Errorf("request body is empty")
	}
	limit := maxRequestBodySize(r)
	body, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, limit))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if stderrors.As(err, &tooLarge) {
			return nil, requestBodyTooLarge(limit)
		}
		return nil, fmt.Errorf("failed to read request body: %w", err)
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	if err := parseJSON(r, dest); err != nil {
		return nil, err
	}
	// parseJSON accepts an object or null; null leaves fields nil.
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil || fields == nil {
		return nil, fmt.Errorf("invalid JSON: request body must be an object")
	}
	return fields, nil
}

// CRUD operation patterns

// recordCRUDMetric records a CRUD operation metric.
func recordCRUDMetric(metricsRegistry metrics.MetricsRegistry, metricName string, labels map[string]string) {
	if metricsRegistry != nil {
		metricsRegistry.Counter(metricName, labels)
	}
}

// Operation result helpers

// handleDatabaseError handles common database errors and writes appropriate HTTP responses.
func handleDatabaseError(
	w http.ResponseWriter,
	r *http.Request,
	err error,
	operation, entityType string,
	logger *slog.Logger,
) {
	requestID := getRequestIDFromContext(r.Context())

	if clientCanceled(r.Context(), err) {
		logger.Debug(fmt.Sprintf("Client canceled request to %s %s", operation, entityType),
			"request_id", requestID,
			"error", err)
		w.WriteHeader(statusClientClosedRequest)
		return
	}

	if stderrors.Is(err, appcrypto.ErrMissingKey) {
		writeError(w, r, http.StatusServiceUnavailable, appcrypto.ErrMissingKey)
		return
	}

	if errors.IsNotFound(err) {
		writeError(w, r, http.StatusNotFound, fmt.Errorf("%s not found", entityType))
		return
	}

	if errors.IsConflict(err) {
		writeError(w, r, http.StatusConflict, err)
		return
	}

	if errors.IsCode(err, errors.CodeValidation) {
		// A constraint violation reported by the database may come from a value
		// the server wrote, not the client, so keep a record of it.
		var dbErr *errors.DatabaseError
		if stderrors.As(err, &dbErr) {
			logger.Warn(fmt.Sprintf("Database rejected %s %s", operation, entityType),
				"request_id", requestID,
				"error", err,
				"cause", dbErr.Cause)
		}
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	logger.Error(fmt.Sprintf("Failed to %s %s", operation, entityType),
		"request_id", requestID,
		"error", err,
		"cause", errorCause(err))
	writeError(w, r, http.StatusInternalServerError,
		fmt.Errorf("failed to %s %s: %w", operation, entityType, err))
}

// clientCanceled reports whether err is only the request's own cancellation:
// the client went away and the query was interrupted. A cancel while the client
// still waits, such as a statement timeout, is a server error.
func clientCanceled(ctx context.Context, err error) bool {
	return stderrors.Is(ctx.Err(), context.Canceled) && db.IsCanceled(err)
}

// errorCause returns the driver error a DatabaseError keeps out of its message,
// which goes to API clients, so a log line can say what failed. It is nil for
// other errors, whose message already says it.
func errorCause(err error) error {
	var dbErr *errors.DatabaseError
	if stderrors.As(err, &dbErr) {
		return dbErr.Cause
	}
	return nil
}

// ListOperation is a generic list operation pattern.
type ListOperation[T any, F any] struct {
	EntityType string
	MetricName string
	Logger     *slog.Logger
	Metrics    metrics.MetricsRegistry
	GetFilters func(*http.Request) F
	ListFromDB func(context.Context, F, int, int) ([]T, int64, error)
	ToResponse func(T) interface{}
}

// Execute performs a generic list operation.
func (op *ListOperation[T, F]) Execute(w http.ResponseWriter, r *http.Request) {
	requestID := getRequestIDFromContext(r.Context())
	op.Logger.Info(fmt.Sprintf("Listing %s", op.EntityType), "request_id", requestID)

	// Parse pagination parameters
	params, err := getPaginationParams(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	// Parse filter parameters
	filters := op.GetFilters(r)

	// Get items from database
	items, total, err := op.ListFromDB(r.Context(), filters, params.Offset, params.PageSize)
	if err != nil {
		handleDatabaseError(w, r, err, "list", op.EntityType, op.Logger)
		return
	}

	// Convert to response format
	responses := make([]interface{}, len(items))
	for i, item := range items {
		responses[i] = op.ToResponse(item)
	}

	// Write paginated response
	writePaginatedResponse(w, r, responses, params, total)

	// Record metrics
	recordCRUDMetric(op.Metrics, op.MetricName, map[string]string{
		responseKeyStatus: statusSuccess,
	})
}

// CRUDOperation is a generic CRUD operation pattern.
type CRUDOperation[T any] struct {
	EntityType string
	Logger     *slog.Logger
	Metrics    metrics.MetricsRegistry
}

// ExecuteGet performs a generic get operation.
func (op *CRUDOperation[T]) ExecuteGet(
	w http.ResponseWriter,
	r *http.Request,
	id uuid.UUID,
	getFromDB func(context.Context, uuid.UUID) (*T, error),
	toResponse func(*T) interface{},
	metricName string,
) {
	requestID := getRequestIDFromContext(r.Context())
	op.Logger.Info(fmt.Sprintf("Getting %s", op.EntityType), "request_id", requestID, "id", id)

	// Get item from database
	item, err := getFromDB(r.Context(), id)
	if err != nil {
		handleDatabaseError(w, r, err, "get", op.EntityType, op.Logger)
		return
	}

	response := toResponse(item)
	writeJSON(w, r, http.StatusOK, response)

	// Record metrics
	recordCRUDMetric(op.Metrics, metricName, nil)
}

// ExecuteDelete performs a generic delete operation.
func (op *CRUDOperation[T]) ExecuteDelete(
	w http.ResponseWriter,
	r *http.Request,
	id uuid.UUID,
	deleteFromDB func(context.Context, uuid.UUID) error,
	metricName string,
) {
	requestID := getRequestIDFromContext(r.Context())
	op.Logger.Info(fmt.Sprintf("Deleting %s", op.EntityType), "request_id", requestID, "id", id)

	// Delete item from database
	err := deleteFromDB(r.Context(), id)
	if err != nil {
		handleDatabaseError(w, r, err, "delete", op.EntityType, op.Logger)
		return
	}

	op.Logger.Info(fmt.Sprintf("%s deleted successfully", op.EntityType),
		"request_id", requestID,
		"id", id)

	w.WriteHeader(http.StatusNoContent)

	// Record metrics
	recordCRUDMetric(op.Metrics, metricName, map[string]string{
		responseKeyStatus: statusSuccess,
	})
}

// UpdateEntity is a generic helper to eliminate duplication in update operations.
// The type parameter I is the typed input struct passed to updateInDB (e.g. db.UpdateScanInput).
func UpdateEntity[T any, I any](
	w http.ResponseWriter,
	r *http.Request,
	entityType string,
	logger *slog.Logger,
	metricsRegistry metrics.MetricsRegistry,
	parseAndConvert func(*http.Request) (I, error),
	updateInDB func(context.Context, uuid.UUID, I) (*T, error),
	toResponse func(*T) interface{},
	metricName string,
) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	requestID := getRequestIDFromContext(r.Context())
	logger.Info(fmt.Sprintf("Updating %s", entityType), "request_id", requestID, "id", id)

	req, err := parseAndConvert(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	item, err := updateInDB(r.Context(), id, req)
	if err != nil {
		handleDatabaseError(w, r, err, "update", entityType, logger)
		return
	}

	response := toResponse(item)

	logger.Info(fmt.Sprintf("%s updated successfully", entityType),
		"request_id", requestID,
		"id", id)

	writeJSON(w, r, http.StatusOK, response)

	recordCRUDMetric(metricsRegistry, metricName, nil)
}

// CreateEntity is a generic helper to eliminate duplication in create operations.
// The type parameter I is the typed input struct passed to createInDB (e.g. db.CreateScanInput).
func CreateEntity[T any, I any](
	w http.ResponseWriter,
	r *http.Request,
	entityType string,
	logger *slog.Logger,
	metricsRegistry metrics.MetricsRegistry,
	parseAndConvert func(*http.Request) (I, error),
	createInDB func(context.Context, I) (*T, error),
	toResponse func(*T) interface{},
	metricName string,
) {
	requestID := getRequestIDFromContext(r.Context())
	logger.Info(fmt.Sprintf("Creating %s", entityType), "request_id", requestID)

	// Parse request body
	req, err := parseAndConvert(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}

	// Create item in database
	item, err := createInDB(r.Context(), req)
	if err != nil {
		handleDatabaseError(w, r, err, "create", entityType, logger)
		return
	}

	response := toResponse(item)

	logger.Info(fmt.Sprintf("%s created successfully", entityType),
		"request_id", requestID)

	writeJSON(w, r, http.StatusCreated, response)

	// Record metrics
	recordCRUDMetric(metricsRegistry, metricName, nil)
}

// JobControlOperation is a job control operation pattern for start/stop operations.
type JobControlOperation struct {
	EntityType string
	Logger     *slog.Logger
	Metrics    metrics.MetricsRegistry
}

// ExecuteStop performs a generic stop operation.
func (op *JobControlOperation) ExecuteStop(
	w http.ResponseWriter,
	r *http.Request,
	id uuid.UUID,
	stopInDB func(context.Context, uuid.UUID) error,
	metricName string,
) {
	requestID := getRequestIDFromContext(r.Context())
	op.Logger.Info(fmt.Sprintf("Stopping %s", op.EntityType), "request_id", requestID, "id", id)

	// Stop execution
	err := stopInDB(r.Context(), id)
	if err != nil {
		handleDatabaseError(w, r, err, "stop", op.EntityType, op.Logger)
		return
	}

	response := JobStoppedResponse{
		ID:        id,
		Status:    statusStopped,
		Message:   fmt.Sprintf("%s has been stopped", op.EntityType),
		Timestamp: time.Now().UTC(),
		RequestID: requestID,
	}

	op.Logger.Info(fmt.Sprintf("%s stopped successfully", op.EntityType),
		"request_id", requestID,
		"id", id)

	writeJSON(w, r, http.StatusOK, response)

	// Record metrics
	recordCRUDMetric(op.Metrics, metricName, nil)
}

// InventoryError handles failures before an inventory route can run.
func InventoryError(w http.ResponseWriter, r *http.Request, logger *slog.Logger, err error) {
	handleInternalError(w, r, logger, err, "inventory unavailable")
}

// handleInternalError keeps the underlying failure in the log and returns only
// the operation's public message.
func handleInternalError(
	w http.ResponseWriter, r *http.Request, logger *slog.Logger, err error, message string, attrs ...any,
) {
	if logRequestFailure(r.Context(), logger, err, message, attrs...) {
		w.WriteHeader(statusClientClosedRequest)
		return
	}
	writeError(w, r, http.StatusInternalServerError, stderrors.New(message))
}

// logRequestFailure reports whether the client canceled.
func logRequestFailure(ctx context.Context, logger *slog.Logger, err error, message string, attrs ...any) bool {
	attrs = append(attrs, "request_id", getRequestIDFromContext(ctx), "error", err)
	if clientCanceled(ctx, err) {
		logger.DebugContext(ctx, message, attrs...)
		return true
	}
	logger.ErrorContext(ctx, message, append(attrs, "cause", errorCause(err))...)
	return false
}
