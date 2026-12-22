package azuredns

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

const (
	maxPages          = 500
	maxPageBytes      = 16 << 20
	maxErrorBodyBytes = 64 << 10
)

// ErrTooManyRecords indicates a listing exceeded the configured record limit.
var ErrTooManyRecords = errors.New("exceeded Azure DNS record limit")

var safeErrorCode = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

// Client reads one Azure DNS zone.
type Client struct {
	cfg  Config
	http *http.Client
}

// String redacts embedded credentials.
func (c *Client) String() string {
	return fmt.Sprintf("azuredns.Client{%s}", c.cfg.String())
}

// Result contains a complete listing and the SOA serial, when available.
// Note: Azure DNS does not automatically increment the SOA serial when records
// change, so Serial is informational only and must not be used to skip a sync.
type Result struct {
	Records []Record
	Serial  *int64
}

type page struct {
	Value    []recordSet `json:"value"`
	NextLink string      `json:"nextLink"`
}

func (c *Client) listingURL() string {
	resource, action, version := "dnsZones", "all", "2018-05-01"
	if c.cfg.ZoneType == ZoneTypePrivate {
		resource, action, version = "privateDnsZones", "ALL", "2024-06-01"
	}
	return fmt.Sprintf("%s/subscriptions/%s/resourceGroups/%s/providers/Microsoft.Network/%s/%s/%s?api-version=%s",
		strings.TrimRight(c.cfg.ARMEndpoint, "/"), c.cfg.SubscriptionID, c.cfg.ResourceGroup,
		resource, c.cfg.ZoneName, action, version)
}

// Sync fetches a fresh token and lists every record set. A failed page discards
// the entire listing so callers cannot mistake partial results for deletions.
func (c *Client) Sync(ctx context.Context) (Result, error) {
	token, err := c.token(ctx)
	if err != nil {
		return Result{}, err
	}

	origin, err := url.Parse(c.cfg.ARMEndpoint)
	if err != nil {
		return Result{}, errors.New("invalid ARM endpoint")
	}
	result := Result{Records: make([]Record, 0)}
	next := c.listingURL()
	for i := range maxPages {
		p, err := c.fetchPage(ctx, origin, next, token)
		if err != nil {
			return Result{}, fmt.Errorf("list Azure DNS page %d: %w", i+1, err)
		}
		for j := range p.Value {
			result.appendSet(c.cfg.ZoneName, &p.Value[j])
			if c.cfg.MaxRecords > 0 && len(result.Records) > c.cfg.MaxRecords {
				return Result{}, ErrTooManyRecords
			}
		}
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		if p.NextLink == "" {
			return result, nil
		}
		next = p.NextLink
	}
	return Result{}, fmt.Errorf("listing Azure DNS zone exceeds %d pages", maxPages)
}

func (c *Client) fetchPage(ctx context.Context, origin *url.URL, link, token string) (page, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, http.NoBody)
	if err != nil || req.URL.User != nil || !sameOrigin(req.URL, origin) {
		return page{}, errors.New("invalid or cross-origin ARM link")
	}
	req.Header.Set("Authorization", "Bearer "+token)

	var p page
	if err := c.doJSON(req, maxPageBytes, &p); err != nil {
		return page{}, err
	}
	if p.Value == nil {
		return page{}, errors.New("missing ARM record set list")
	}
	return p, nil
}

func sameOrigin(a, b *url.URL) bool {
	if !strings.EqualFold(a.Scheme, b.Scheme) {
		return false
	}
	if !strings.EqualFold(a.Hostname(), b.Hostname()) {
		return false
	}
	return effectivePort(a) == effectivePort(b)
}

func effectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if strings.EqualFold(u.Scheme, "https") {
		return "443"
	}
	if strings.EqualFold(u.Scheme, "http") {
		return "80"
	}
	return ""
}

// Never surface free-text response messages, redirect URLs or credential-bearing
// fields. Preserve cancellation, timeout, safe transport causes, and validated
// short ARM/Entra error codes.
func (c *Client) doJSON(req *http.Request, limit int64, dst any) error {
	resp, err := c.http.Do(req)
	if err != nil {
		return requestError(req.Context(), err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		if ctxErr := req.Context().Err(); ctxErr != nil {
			return ctxErr
		}
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
		// A reflected client secret can itself match the error code grammar.
		if code := extractSafeErrorCode(errBody); code != "" && !strings.Contains(code, c.cfg.ClientSecret) {
			return fmt.Errorf("HTTP %d (%s)", resp.StatusCode, code)
		}
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return requestError(req.Context(), err)
	}
	if int64(len(body)) > limit {
		return fmt.Errorf("response exceeds %d bytes", limit)
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return errors.New("invalid JSON response")
	}
	return nil
}

// extractSafeErrorCode parses only validated short ARM error.code or Entra
// error / AADSTS error_codes from a non-200 JSON body, never free-text prose.
func extractSafeErrorCode(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	var payload struct {
		Error      json.RawMessage `json:"error"`
		ErrorCodes []int           `json:"error_codes"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || len(payload.Error) == 0 {
		return ""
	}
	var entraErr string
	if json.Unmarshal(payload.Error, &entraErr) == nil && safeErrorCode.MatchString(entraErr) {
		if len(payload.ErrorCodes) > 0 && payload.ErrorCodes[0] > 0 {
			return fmt.Sprintf("%s:AADSTS%d", entraErr, payload.ErrorCodes[0])
		}
		return entraErr
	}
	var armErr struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(payload.Error, &armErr) == nil && safeErrorCode.MatchString(armErr.Code) {
		return armErr.Code
	}
	return ""
}

func requestError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return context.DeadlineExceeded
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Err != nil {
		if cause := safeTransportCause(urlErr.Err); cause != nil {
			return fmt.Errorf("azure HTTP request failed: %w", cause)
		}
	}
	return errors.New("failed to complete Azure HTTP request")
}

// safeTransportCause returns err only when it is a known low-level network or
// TLS error, avoiding free-text HTTP client errors that can quote redirect
// Location headers or request URLs.
func safeTransportCause(err error) error {
	var (
		opErr       *net.OpError
		dnsErr      *net.DNSError
		certInvErr  x509.CertificateInvalidError
		unkAuthErr  x509.UnknownAuthorityError
		hostErr     x509.HostnameError
		sysRootsErr x509.SystemRootsError
		recHdrErr   tls.RecordHeaderError
		certVerErr  *tls.CertificateVerificationError
	)
	switch {
	case errors.As(err, &opErr):
		return opErr
	case errors.As(err, &dnsErr):
		return dnsErr
	case errors.As(err, &certInvErr):
		return certInvErr
	case errors.As(err, &unkAuthErr):
		return unkAuthErr
	case errors.As(err, &hostErr):
		return hostErr
	case errors.As(err, &sysRootsErr):
		return sysRootsErr
	case errors.As(err, &recHdrErr):
		return recHdrErr
	case errors.As(err, &certVerErr):
		return certVerErr
	case errors.Is(err, io.EOF):
		return io.EOF
	case errors.Is(err, io.ErrUnexpectedEOF):
		return io.ErrUnexpectedEOF
	default:
		return nil
	}
}
