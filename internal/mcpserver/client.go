// Package mcpserver serves scanorama's inventory to MCP clients (Claude
// Desktop, Claude Code and others) as tools. It talks to a scanorama server
// through the REST API with an API key, like the other CLI commands, so it
// adds no listener to the server. Read tools are always on; write tools and
// scans are only registered when the operator allows them.
package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// apiPrefix is the path of scanorama's REST API under the server URL.
const apiPrefix = "/api/v1"

// schemeHTTPS is the https URL scheme.
const schemeHTTPS = "https"

// defaultHTTPTimeout bounds one API request.
const defaultHTTPTimeout = 30 * time.Second

// maxResponseBytes caps how much of an API response is read.
const maxResponseBytes = 16 << 20

// missingAPIKeyMessage names every way the CLI can be given the API key.
const missingAPIKeyMessage = "an API key is required " +
	"(set SCANORAMA_API_KEY, SCANORAMA_CLI_API_KEY or SCANORAMA_API_KEY_FILE)"

// Client calls scanorama's REST API with an API key.
type Client struct {
	baseURL   string
	apiKey    string
	userAgent string
	http      *http.Client
}

// NewClient returns a client for the scanorama server at server, an http or
// https URL with or without the /api/v1 path. hc may be nil.
func NewClient(server, apiKey, version string, hc *http.Client) (*Client, error) {
	if strings.TrimSpace(apiKey) == "" {
		return nil, errors.New(missingAPIKeyMessage)
	}
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(server), "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != schemeHTTPS) || u.Host == "" {
		return nil, fmt.Errorf("server %q is not an http or https URL", server)
	}
	if !strings.HasSuffix(u.Path, apiPrefix) {
		u.Path += apiPrefix
	}
	if hc == nil {
		hc = &http.Client{Timeout: defaultHTTPTimeout}
	}
	// Go keeps custom headers such as X-API-Key on a redirect to another
	// host, so the key would leak there: follow redirects only on the same
	// host, and never from https to http.
	guarded := *hc
	guarded.CheckRedirect = checkRedirect
	return &Client{
		baseURL:   u.String(),
		apiKey:    strings.TrimSpace(apiKey),
		userAgent: "scanorama-mcp/" + version,
		http:      &guarded,
	}, nil
}

// maxRedirects bounds how many same-host redirects a request follows.
const maxRedirects = 5

// checkRedirect refuses a redirect to another host or from https to http,
// which would carry the API key there. It also refuses one that changes the
// method: Go repeats a write as a GET without its body after a 301, 302 or
// 303, and the GET's answer would pass for the write's.
func checkRedirect(req *http.Request, via []*http.Request) error {
	first := via[0].URL
	if req.URL.Host != first.Host || (first.Scheme == schemeHTTPS && req.URL.Scheme != schemeHTTPS) {
		return fmt.Errorf("refusing to follow a redirect from %s to %s: it would send the API key there; "+
			"set --server to the final URL", first.Host, req.URL.Host)
	}
	if req.Method != via[0].Method {
		advice := ""
		if server := serverURL(req.URL); server != "" {
			advice = "; set --server to " + server
		}
		return fmt.Errorf("the server redirects to %s, which drops the %s request%s",
			req.URL.Redacted(), via[0].Method, advice)
	}
	if len(via) >= maxRedirects {
		return errors.New("stopped after too many redirects")
	}
	return nil
}

// serverURL returns the --server value that reaches the API URL u directly,
// or "" when u is not an API URL, such as a login page. The path under which
// a proxy serves scanorama may contain apiPrefix too, so the last one counts.
func serverURL(u *url.URL) string {
	i := strings.LastIndex(u.Path, apiPrefix+"/")
	if i < 0 {
		return ""
	}
	server := url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path[:i]}
	return server.String()
}

// APIError is a non-2xx answer from the scanorama API.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("scanorama API answered %d %s: %s", e.Status, http.StatusText(e.Status), e.Message)
}

// isStatus reports whether err is an API error with the given status.
func isStatus(err error, status int) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Status == status
}

func (c *Client) get(ctx context.Context, path string, query url.Values, out any) error {
	return c.do(ctx, http.MethodGet, path, query, nil, out)
}

func (c *Client) send(ctx context.Context, method, path string, body, out any) error {
	return c.do(ctx, method, path, nil, body, out)
}

func (c *Client) do(ctx context.Context, method, path string, query url.Values, body, out any) error {
	target := c.baseURL + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encode request: %w", err)
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("X-API-Key", c.apiKey)

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return fmt.Errorf("%s %s: read response: %w", method, path, err)
	}
	// A redirect that was not followed (no Location header) did nothing.
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return &APIError{Status: resp.StatusCode, Message: errorMessage(raw)}
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%s %s: decode response: %w", method, path, err)
	}
	return nil
}

// errorMessage reads the reason from an API error body: the server puts
// the status text in "error" and the reason in "message". The text is cleaned
// for a tool result.
func errorMessage(raw []byte) string {
	var body struct {
		Error      string   `json:"error"`
		Message    string   `json:"message"`
		CurrentIDs []string `json:"current_decision_ids"`
	}
	if err := json.Unmarshal(raw, &body); err == nil {
		if body.CurrentIDs != nil {
			return cleanN(fmt.Sprintf("Review the host before retrying. Current decision IDs %q. %s",
				body.CurrentIDs, body.Message), maxErrorRunes)
		}
		if body.Message != "" {
			return cleanN(body.Message, maxErrorRunes)
		}
		if body.Error != "" {
			return cleanN(body.Error, maxErrorRunes)
		}
	}
	return cleanN(string(raw), maxErrorRunes)
}

// AuthEnabled asks the server whether it requires authentication. GET
// /auth/session is public and reports auth_enabled, so this works whatever
// the key.
func (c *Client) AuthEnabled(ctx context.Context) (bool, error) {
	var session struct {
		AuthEnabled bool `json:"auth_enabled"`
	}
	if err := c.get(ctx, "/auth/session", nil, &session); err != nil {
		return false, fmt.Errorf("check whether the server requires authentication: %w", err)
	}
	return session.AuthEnabled, nil
}
