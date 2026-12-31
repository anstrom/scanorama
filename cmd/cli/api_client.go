// Package cli provides CLI authentication helpers for making API calls.
// This file implements HTTP client functionality with API key authentication
// for CLI commands that interact with the Scanorama API server.
package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/anstrom/scanorama/internal/api/requestid"
)

// HTTP status code constants
const (
	StatusBadRequest          = 400
	StatusUnauthorized        = 401
	StatusForbidden           = 403
	StatusNotFound            = 404
	StatusConflict            = 409
	StatusPayloadTooLarge     = 413
	StatusTooManyRequests     = 429
	StatusInternalServerError = 500
)

// How much of an error response is read, and how much of the server's text is
// printed.
const (
	maxErrorBodyBytes = 8 << 10
	maxPrintedLines   = 5
	maxPrintedRunes   = 500
)

const missingAPIKeyMessage = "no API key configured. Set SCANORAMA_API_KEY or SCANORAMA_API_KEY_FILE"

// APIClient provides HTTP client functionality for CLI commands.
type APIClient struct {
	baseURL     string
	apiKey      string
	httpClient  *http.Client
	userAgent   string
	localAPIUse string
}

// forLocalProbe adds connection guidance only to this command's requests.
func (c *APIClient) forLocalProbe(apiUse string) *APIClient {
	local := *c
	local.localAPIUse = apiUse
	return &local
}

func (c *APIClient) requestError(err error) error {
	var op *net.OpError
	if c.localAPIUse != "" && errors.As(err, &op) && op.Op == "dial" {
		return fmt.Errorf("HTTP request failed: %w\n"+
			"--local runs the probe on this machine but still needs the Scanorama API server for %s. "+
			"Check that the server is running at the address set by %s or, if unset, "+
			"the configured API address", err, c.localAPIUse, serverURLEnv)
	}
	return fmt.Errorf("HTTP request failed: %w", explainVerifyError(err))
}

// APIResponse represents a standard API response structure
type APIResponse struct {
	Data      interface{} `json:"data,omitempty"`
	Error     string      `json:"error,omitempty"`
	Message   string      `json:"message,omitempty"`
	RequestID string      `json:"request_id,omitempty"`
	Timestamp time.Time   `json:"timestamp,omitempty"`

	// Raw is the response body as received, for callers that decode it into
	// their own types (for example a paginated list with its page counts).
	Raw json.RawMessage `json:"-"`

	// The request's method and the response's status, for what is said about
	// a success body that cannot be used.
	method string
	status int
}

// responseError is a success response the CLI cannot use. The request was
// answered as done, so a change may have been made although the CLI cannot
// tell, and a command may say how to check.
type responseError struct{ err error }

func (e *responseError) Error() string { return e.err.Error() }

func (e *responseError) Unwrap() error { return e.err }

// APIError represents an API error response
type APIError struct {
	StatusCode int
	Message    string
	RequestID  string
	Response   *APIResponse

	// noAPIKey marks a 401 for a request sent without a key: Message then
	// says how to configure one, instead of repeating the server's reason.
	noAPIKey   bool
	retryAfter string
}

// Error implements the error interface
func (e *APIError) Error() string {
	if e.RequestID != "" {
		return fmt.Sprintf("API error (status %d, request %s): %s",
			e.StatusCode, printableErrorText(e.RequestID), printableErrorText(e.Message))
	}
	return fmt.Sprintf("API error (status %d): %s", e.StatusCode, printableErrorText(e.Message))
}

// printableErrorText makes error text that may come from the server safe and
// short enough for the terminal. Control characters other than newline and tab
// are replaced, so that no escape sequence reaches it, as are those that
// reorder text. Only the start of a long text is kept.
func printableErrorText(text string) string {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	text = strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)) {
			return unicode.ReplacementChar
		}
		return r
	}, text)

	cut := false
	if lines := strings.Split(text, "\n"); len(lines) > maxPrintedLines {
		text, cut = strings.Join(lines[:maxPrintedLines], "\n"), true
	}
	if runes := []rune(text); len(runes) > maxPrintedRunes {
		text, cut = string(runes[:maxPrintedRunes]), true
	}
	if cut {
		text += " [cut]"
	}
	return text
}

// NewAPIClient creates an API client and uses an API key when configured.
func NewAPIClient() (*APIClient, error) {
	server, err := apiServerURL()
	if err != nil {
		return nil, err
	}

	serverURL, err := parseServerURL(server)
	if err != nil {
		return nil, err
	}
	tlsConfig, err := clientTLSConfig(serverURL)
	if err != nil {
		return nil, err
	}

	// Create HTTP client with reasonable timeouts
	httpClient := &http.Client{
		Timeout:       apiRequestTimeout,
		CheckRedirect: refuseRedirect,
		Transport: &http.Transport{
			TLSClientConfig:     tlsConfig,
			TLSHandshakeTimeout: tlsHandshakeTimeout,
			ForceAttemptHTTP2:   true, // off by default with a TLSClientConfig
			MaxIdleConns:        10,
			IdleConnTimeout:     30 * time.Second,
			DisableCompression:  false,
			DisableKeepAlives:   false,
		},
	}

	return &APIClient{
		baseURL:    apiBaseURL(serverURL),
		apiKey:     getAPIKeyFromSources(),
		httpClient: httpClient,
		userAgent:  "scanorama-cli/1.0",
	}, nil
}

// withTimeout returns a client like c whose requests may take up to timeout.
func (c *APIClient) withTimeout(timeout time.Duration) *APIClient {
	slow := *c
	httpClient := *c.httpClient
	httpClient.Timeout = timeout
	slow.httpClient = &httpClient
	return &slow
}

// getAPIKeyFromSources retrieves API key from environment variables only
func getAPIKeyFromSources() string {
	// 1. Environment variable (highest priority)
	if key := os.Getenv("SCANORAMA_API_KEY"); key != "" {
		return key
	}

	// 2. CLI-specific environment variable
	if key := os.Getenv("SCANORAMA_CLI_API_KEY"); key != "" {
		return key
	}

	// 3. Check for API key file (for security)
	if keyFile := os.Getenv(apiKeyFileEnv); keyFile != "" {
		// Only accept absolute, cleaned paths to prevent path traversal (G703)
		cleanPath := filepath.Clean(keyFile)
		if filepath.IsAbs(cleanPath) {
			if keyData, err := os.ReadFile(cleanPath); err == nil {
				return strings.TrimSpace(string(keyData))
			}
		}
	}

	return ""
}

// missingAPIKeyReason says why a request went out without a key. A key file
// that is set but cannot be used is named with its problem.
func missingAPIKeyReason() string {
	path := os.Getenv(apiKeyFileEnv)
	if path == "" {
		return missingAPIKeyMessage
	}
	clean := filepath.Clean(path)
	if !filepath.IsAbs(clean) {
		return fmt.Sprintf("no API key: %s must be an absolute path to the API key file", apiKeyFileEnv)
	}
	if _, err := os.ReadFile(clean); err != nil {
		return fmt.Sprintf("no API key: %s: %v", apiKeyFileEnv, err)
	}
	return fmt.Sprintf("no API key: %s: %s is empty", apiKeyFileEnv, clean)
}

// endpointWithID checks the raw segment because the server routes decoded paths.
func endpointWithID(base, id string) (string, error) {
	if id == "" || id == "." || id == ".." || strings.Contains(id, "/") {
		return "", errors.New(`ID must be nonempty, contain no slashes, and differ from "." and ".."`)
	}
	return base + "/" + url.PathEscape(id), nil
}

// Get performs a GET request to the specified endpoint
func (c *APIClient) Get(endpoint string) (*APIResponse, error) {
	return c.request("GET", endpoint, nil)
}

// Post performs a POST request with JSON payload
func (c *APIClient) Post(endpoint string, payload interface{}) (*APIResponse, error) {
	return c.request("POST", endpoint, payload)
}

// Put performs a PUT request with JSON payload
func (c *APIClient) Put(endpoint string, payload interface{}) (*APIResponse, error) {
	return c.request("PUT", endpoint, payload)
}

// Delete performs a DELETE request
func (c *APIClient) Delete(endpoint string) (*APIResponse, error) {
	return c.request("DELETE", endpoint, nil)
}

// DeleteWithBody performs a DELETE request with a JSON payload.
// Some APIs require a request body on DELETE (e.g. bulk-remove operations).
func (c *APIClient) DeleteWithBody(endpoint string, payload interface{}) (*APIResponse, error) {
	return c.request("DELETE", endpoint, payload)
}

// request performs the actual HTTP request with authentication
func (c *APIClient) request(method, endpoint string, payload interface{}) (*APIResponse, error) {
	return c.requestWithContext(context.Background(), method, endpoint, payload)
}

func (c *APIClient) requestWithContext(
	ctx context.Context, method, endpoint string, payload interface{},
) (*APIResponse, error) {
	reqURL := c.baseURL + endpoint

	// Validate URL scheme to prevent SSRF against unexpected protocols (G704)
	parsed, err := url.Parse(reqURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, fmt.Errorf("invalid or disallowed URL scheme in %q", reqURL)
	}

	// Prepare request body
	var requestBody io.Reader
	if payload != nil {
		var body bytes.Buffer
		encoder := json.NewEncoder(&body)
		// No \u003c for "<": it would grow an nmap XML report by a quarter.
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(payload); err != nil {
			return nil, fmt.Errorf("failed to marshal request payload: %w", err)
		}
		requestBody = &body
	}

	// Create HTTP request
	req, err := http.NewRequestWithContext(ctx, method, reqURL, requestBody)
	if err != nil {
		return nil, fmt.Errorf("failed to create HTTP request: %w", err)
	}

	// Set headers
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)
	if c.apiKey != "" {
		req.Header.Set("X-API-Key", c.apiKey)
		req.Header.Set("Authorization", fmt.Sprintf("Bearer %s", c.apiKey))
	}

	// Add request ID for tracking
	req.Header.Set("X-Request-Source", "cli")

	// Perform request
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, c.requestError(err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= http.StatusMultipleChoices && resp.StatusCode < StatusBadRequest {
		return nil, redirectStatusError(resp)
	}

	bodyBytes, err := readBody(method, resp)
	if err != nil {
		return nil, err
	}

	// Parse JSON response
	apiResp := parseAPIResponse(bodyBytes)
	apiResp.Raw = bodyBytes
	apiResp.method, apiResp.status = method, resp.StatusCode

	if resp.StatusCode >= StatusBadRequest {
		return nil, c.apiError(resp, &apiResp)
	}
	if err := checkSuccessBody(&apiResp); err != nil {
		return nil, err
	}

	return &apiResp, nil
}

// readBody reads the body of resp. An error body is only shown to the user, so
// no more of it is read than could be of use: a proxy's error page can be large.
func readBody(method string, resp *http.Response) ([]byte, error) {
	var body io.Reader = resp.Body
	if resp.StatusCode >= StatusBadRequest {
		body = io.LimitReader(body, maxErrorBodyBytes)
	}
	data, err := io.ReadAll(body)
	switch {
	case err == nil:
		return data, nil
	case resp.StatusCode >= StatusBadRequest:
		return nil, fmt.Errorf("failed to read response body (HTTP status %d): %w", resp.StatusCode, err)
	default:
		return nil, &responseError{fmt.Errorf("failed to read response body (HTTP status %d)%s: %w",
			resp.StatusCode, unknownEffect(method), err)}
	}
}

// apiError describes a response with an error status.
func (c *APIClient) apiError(resp *http.Response, body *APIResponse) *APIError {
	// The server puts the HTTP status text in "error" and the reason in
	// "message"; the reason is what the user needs.
	errorMsg := body.Message
	if errorMsg == "" {
		errorMsg = body.Error
	}
	if errorMsg == "" {
		errorMsg = fmt.Sprintf("HTTP %d error", resp.StatusCode)
	}
	noAPIKey := resp.StatusCode == StatusUnauthorized && c.apiKey == ""
	if noAPIKey {
		errorMsg = missingAPIKeyReason()
	}
	// A body that is not the server's JSON has no request ID; the header may.
	requestID := body.RequestID
	if requestID == "" {
		requestID = resp.Header.Get(requestid.Header)
	}

	return &APIError{
		StatusCode: resp.StatusCode,
		Message:    errorMsg,
		RequestID:  requestID,
		Response:   body,
		noAPIKey:   noAPIKey,
		retryAfter: resp.Header.Get("Retry-After"),
	}
}

// redirectStatusError describes a 3xx response that reached the client: one it
// does not follow, such as a redirect without a Location header. The request
// was not carried out as asked, so it is no success.
func redirectStatusError(resp *http.Response) *APIError {
	return &APIError{
		StatusCode: resp.StatusCode,
		Message:    fmt.Sprintf("the server answered with HTTP status %d, which is not a success", resp.StatusCode),
		RequestID:  resp.Header.Get(requestid.Header),
	}
}

// parseAPIResponse decodes raw response bytes into an APIResponse.
// When the server doesn't use a {"data": ...} envelope (Data==nil after decode),
// the entire body is stored as json.RawMessage so callers can unmarshal it into
// their target types regardless of the server's envelope style.
func parseAPIResponse(bodyBytes []byte) APIResponse {
	var apiResp APIResponse
	if len(bodyBytes) == 0 {
		return apiResp
	}
	if err := json.Unmarshal(bodyBytes, &apiResp); err != nil {
		apiResp.Error = string(bodyBytes)
		return apiResp
	}
	if apiResp.Data == nil && apiResp.Error == "" {
		apiResp.Data = json.RawMessage(bodyBytes)
	}
	return apiResp
}

// checkSuccessBody makes sure that a successful response whose body carries no
// answer, or one parseAPIResponse could not decode, does not look like an empty
// result. Both are a *responseError. Only a 204 may come without a body: the
// server writes the status before the body, so an empty body with another
// status is a reply that got lost. A body that is not JSON wraps the
// *json.SyntaxError: it may be a proxy's page or the server's answer damaged on
// the way. JSON of another shape, such as a bare list, becomes Data, as an
// object without an envelope does.
func checkSuccessBody(resp *APIResponse) error {
	if len(resp.Raw) == 0 {
		if resp.status == http.StatusNoContent {
			return nil
		}
		return resp.unusable("is empty", nil)
	}
	var body json.RawMessage
	if err := json.Unmarshal(resp.Raw, &body); err != nil {
		return resp.unusable("is not JSON", err)
	}
	// parseAPIResponse puts a body it could not decode in Error.
	if resp.Data == nil && resp.Error == string(resp.Raw) {
		resp.Data, resp.Error = body, ""
	}
	return nil
}

// unusable is the error for a success body the CLI cannot use. problem says
// what is wrong with it; cause may be nil.
func (r *APIResponse) unusable(problem string, cause error) error {
	err := fmt.Errorf("failed to decode API response: the body (HTTP status %d) %s%s",
		r.status, problem, unknownEffect(r.method))
	if cause != nil {
		err = fmt.Errorf("%w: %w", err, cause)
	}
	return &responseError{err}
}

// unknownEffect is what a message about an unusable success response adds for a
// write: the request may or may not have taken effect. A read has none to take.
func unknownEffect(method string) string {
	if method == http.MethodGet || method == http.MethodHead {
		return ""
	}
	return ", so whether the request took effect is unknown"
}

// requireFields makes sure that the body is a JSON object with a value for each
// of the named fields. Without them null, {} or {"error": ...} would decode as
// an empty result.
func requireFields(resp *APIResponse, names ...string) error {
	if len(resp.Raw) == 0 {
		return resp.unusable("is empty", nil)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(resp.Raw, &fields); err != nil {
		return resp.unusable("is not a JSON object", err)
	}
	for _, name := range names {
		if value := fields[name]; value == nil || string(value) == "null" {
			return resp.unusable(fmt.Sprintf("has no %q value", name), nil)
		}
	}
	return nil
}

// decodeBody unmarshals the whole response body into v.
func decodeBody(resp *APIResponse, v interface{}) error {
	if err := json.Unmarshal(resp.Raw, v); err != nil {
		return fmt.Errorf("failed to decode API response: %w", err)
	}
	return nil
}

// isAPIStatus reports whether err is an API error with the given HTTP status.
func isAPIStatus(err error, status int) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == status
}

// Helper functions for common CLI operations

// mustCreateAPIClient creates an API client or exits with error
func mustCreateAPIClient() *APIClient {
	client, err := NewAPIClient()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	return client
}

// handleAPIError prints an error for the user, once. For an API error that is
// the server's reason, a hint for the status and the request ID.
func handleAPIError(err error, operation string) {
	// Each failure of a joined error is printed with its own hint.
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		for _, failure := range joined.Unwrap() {
			handleAPIError(failure, operation)
		}
		return
	}

	var apiErr *APIError
	prefix, found := "", errors.As(err, &apiErr)
	if found {
		// What a command put before the API error, such as the ID of a scan
		// it could not start.
		prefix, found = strings.CutSuffix(err.Error(), apiErr.Error())
	}
	if !found {
		fmt.Fprintf(os.Stderr, "Error: %s failed: %s\n", operation, printableErrorText(err.Error()))
		return
	}

	summary, hint, requestIDLabel := operation+" failed", "", "Request ID"
	switch apiErr.StatusCode {
	case StatusUnauthorized:
		summary = "Authentication failed for " + operation
		hint = "Please check your API key configuration."
	case StatusForbidden:
		summary = "Insufficient permissions for " + operation
		hint = "Your API key does not have the required permissions."
	case StatusNotFound:
		summary = "Resource not found for " + operation
	case StatusTooManyRequests:
		summary = "Rate limit exceeded for " + operation
		hint = "Please wait a moment and try again."
	case StatusInternalServerError:
		summary = "Server error during " + operation
		requestIDLabel = "Please report this issue with request ID"
	}
	detail := prefix + apiErr.Message
	// Without a key the message says how to configure one, so it is the hint.
	if apiErr.noAPIKey {
		hint, detail = apiErr.Message, strings.TrimSuffix(prefix, ": ")
	}
	if detail != "" {
		summary += ": " + printableErrorText(detail)
	}

	fmt.Fprintf(os.Stderr, "Error: %s\n", summary)
	if hint != "" {
		fmt.Fprintln(os.Stderr, hint)
	}
	if apiErr.RequestID != "" {
		fmt.Fprintf(os.Stderr, "%s: %s\n", requestIDLabel, printableErrorText(apiErr.RequestID))
	}
}

// WithAPIClient is a helper for commands that need API access
func WithAPIClient(operation string, fn func(*APIClient) error) error {
	client := mustCreateAPIClient()

	if err := fn(client); err != nil {
		handleAPIError(err, operation)
		return err
	}

	return nil
}

// printAPIKeyUsageHelp prints help text for API key configuration

// decodePage checks the fields list commands need before returning any rows.
// An empty array ends pagination even when the server omits the page count.
func decodePage[T any](resp *APIResponse) (items []T, totalPages int, err error) {
	var body struct {
		Data       []T `json:"data"`
		Pagination struct {
			TotalPages *int `json:"total_pages"`
		} `json:"pagination"`
	}
	if err := json.Unmarshal(resp.Raw, &body); err != nil {
		return nil, 0, resp.unusable("is not a list page", err)
	}
	if body.Data == nil {
		return nil, 0, resp.unusable("has no \"data\" value", nil)
	}
	if len(body.Data) == 0 {
		return body.Data, 0, nil
	}
	if body.Pagination.TotalPages == nil {
		return nil, 0, resp.unusable("has no \"pagination.total_pages\" value", nil)
	}
	return body.Data, *body.Pagination.TotalPages, nil
}
