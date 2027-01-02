package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const oidcKeyFetch = "key fetch"

// Provider errors can contain entire HTTP bodies or token claims.
// For log security, keep the step, status and recognized error code.
// Only wrap diagnostics built here, never the original library error.
type oidcDiagnostic struct {
	step   string
	status int
	code   string
}

func (d *oidcDiagnostic) Error() string {
	message := d.step
	if d.status != 0 {
		message += fmt.Sprintf(" HTTP %d", d.status)
	}
	if d.code != "" {
		message += " " + d.code
	}
	return message
}

// OIDCDiagnostic keeps provider text out of security logs even when the
// caller wraps a sign-in error with additional context.
func OIDCDiagnostic(err error) string {
	var d *oidcDiagnostic
	switch {
	case errors.As(err, &d):
		return d.Error()
	case errors.Is(err, ErrOIDCNotReady):
		return "provider unavailable"
	case errors.Is(err, ErrOIDCNoRole):
		return "role mapping"
	case errors.Is(err, ErrOIDCBadState):
		return "login state"
	default:
		return "verification"
	}
}

// For security, record the HTTP status separately from discovery and token
// decoding errors. Each wrapper serves one call, including its retries.
type statusTransport struct {
	base   http.RoundTripper
	status int
}

func (t *statusTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(r)
	t.status = 0
	if resp != nil {
		t.status = resp.StatusCode
	}
	return resp, err
}

func statusContext(ctx context.Context, original *http.Client) (context.Context, *statusTransport) {
	client := *original
	t := &statusTransport{base: client.Transport}
	if t.base == nil {
		t.base = http.DefaultTransport
	}
	client.Transport = t
	return oidc.ClientContext(ctx, &client), t
}

// go-oidc flattens key fetch errors into the signature error. For security,
// recognize only its fixed prefixes and parse only a numeric HTTP status.
func verificationDiagnostic(err error) *oidcDiagnostic {
	const prefix = "failed to verify signature: fetching keys "
	detail, ok := strings.CutPrefix(err.Error(), prefix)
	if !ok {
		return &oidcDiagnostic{step: "verification"}
	}
	d := &oidcDiagnostic{step: oidcKeyFetch}
	if rest, found := strings.CutPrefix(detail, "oidc: get keys failed: "); found {
		const statusDigits = 3
		if len(rest) >= statusDigits {
			d.status, _ = strconv.Atoi(rest[:statusDigits])
		}
	} else if strings.HasPrefix(detail, "oidc: failed to decode keys:") {
		d.status = http.StatusOK
	}
	return d
}

// For security, retain only the OAuth status and recognized error code.
func sanitizeExchangeError(err error) *oidcDiagnostic {
	d := &oidcDiagnostic{step: "token exchange"}
	var re *oauth2.RetrieveError
	if errors.As(err, &re) {
		if re.Response != nil {
			d.status = re.Response.StatusCode
		}
		if re.ErrorCode != "" {
			d.code = OIDCErrorCode(re.ErrorCode)
		}
	}
	return d
}

// OIDCErrorCode limits security-sensitive logs and error pages to the
// OAuth and OpenID Connect codes used during sign-in.
func OIDCErrorCode(code string) string {
	switch code {
	case "invalid_request", "invalid_client", "invalid_grant", "unauthorized_client", "unsupported_grant_type",
		"invalid_scope", "access_denied", "unsupported_response_type", "server_error", "temporarily_unavailable",
		"interaction_required", "login_required", "account_selection_required", "consent_required",
		"invalid_request_uri", "invalid_request_object", "request_not_supported", "request_uri_not_supported",
		"registration_not_supported":
		return code
	default:
		return "unknown_error"
	}
}
