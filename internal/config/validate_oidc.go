// Package config — validation of the api.oidc section.
package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"slices"
	"strings"
)

// OIDCCallbackPath is the API path of the OIDC callback; redirect_url must
// point at it.
const OIDCCallbackPath = "/api/v1/auth/oidc/callback"

// oidcMultiTenantSegments are Entra's multi-tenant issuer paths. The issuer
// must name one tenant, or any Entra user could sign in.
var oidcMultiTenantSegments = []string{"common", "organizations", "consumers"}

var oidcRoles = []string{"admin", "operator", "readonly"}

const (
	schemeHTTP  = "http"
	schemeHTTPS = "https"

	// secretFileOthersRead are the group and world read bits.
	secretFileOthersRead = 0o044
)

// validateAPIOIDC validates api.oidc when it is enabled.
func validateAPIOIDC(cfg *APIConfig, section string, result *ValidationResult) {
	o := &cfg.OIDC
	if !o.Enabled {
		return
	}
	if !cfg.AuthEnabled {
		result.addError(section, "oidc.enabled", "OIDC sign-in needs auth_enabled: true")
	}
	validateOIDCIssuer(o.Issuer, section, result)
	if strings.TrimSpace(o.ClientID) == "" {
		result.addError(section, "oidc.client_id", "OIDC client_id is required")
	}
	validateOIDCSecret(o, section, result)
	validateOIDCRedirectURL(o.RedirectURL, section, result)
	if len(o.Scopes) > 0 && !slices.Contains(o.Scopes, "openid") {
		result.addError(section, "oidc.scopes", "OIDC scopes must include openid")
	}
	for claim, role := range o.RoleMap {
		if strings.TrimSpace(claim) == "" {
			result.addError(section, "oidc.role_map", "OIDC role_map keys must not be empty")
		}
		if !slices.Contains(oidcRoles, role) {
			result.addError(section, "oidc.role_map",
				fmt.Sprintf("OIDC role_map %q maps to %q; use admin, operator or readonly", claim, role))
		}
	}
}

func validateOIDCIssuer(issuer, section string, result *ValidationResult) {
	const field = "oidc.issuer"
	if strings.TrimSpace(issuer) == "" {
		result.addError(section, field, "OIDC issuer is required")
		return
	}
	u, err := url.Parse(issuer)
	if err != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
		result.addError(section, field, "OIDC issuer must be an absolute URL without query or fragment")
		return
	}
	if u.User != nil {
		result.addError(section, field, "OIDC issuer must not contain credentials")
		return
	}
	if u.Scheme != schemeHTTPS && (u.Scheme != schemeHTTP || !isLoopbackHostname(u.Hostname())) {
		result.addError(section, field, "OIDC issuer must use https")
	}
	for _, seg := range strings.Split(strings.Trim(u.Path, "/"), "/") {
		if slices.Contains(oidcMultiTenantSegments, strings.ToLower(seg)) {
			result.addError(section, field,
				"OIDC issuer must name one tenant, not the multi-tenant "+seg+" endpoint")
		}
	}
}

func validateOIDCSecret(o *OIDCConfig, section string, result *ValidationResult) {
	switch {
	case o.ClientSecret != "" && o.ClientSecretFile != "":
		result.addError(section, "oidc.client_secret", "set client_secret or client_secret_file, not both")
	case o.ClientSecret == "" && o.ClientSecretFile == "":
		result.addError(section, "oidc.client_secret", "OIDC needs client_secret or client_secret_file")
	case o.ClientSecretFile != "":
		info, err := os.Stat(o.ClientSecretFile)
		if err != nil {
			result.addError(section, "oidc.client_secret_file", "OIDC client_secret_file is not readable")
			return
		}
		if info.Mode().Perm()&secretFileOthersRead != 0 {
			result.addWarning(section, "oidc.client_secret_file",
				fmt.Sprintf("OIDC client_secret_file is readable by group or others (mode %04o);"+
					" chmod 600 it", info.Mode().Perm()))
		}
	}
}

func validateOIDCRedirectURL(redirect, section string, result *ValidationResult) {
	const field = "oidc.redirect_url"
	if strings.TrimSpace(redirect) == "" {
		result.addError(section, field, "OIDC redirect_url is required")
		return
	}
	u, err := url.Parse(redirect)
	if err != nil || u.Host == "" || (u.Scheme != schemeHTTPS && u.Scheme != schemeHTTP) {
		result.addError(section, field, "OIDC redirect_url must be an absolute http(s) URL")
		return
	}
	if u.Path != OIDCCallbackPath {
		result.addError(section, field, "OIDC redirect_url must end in "+OIDCCallbackPath)
	}
	// The OIDC cookies are always Secure, and plain http would expose the
	// authorization code and session cookie on the network; only loopback
	// (which browsers treat as a secure context) may use http, for local dev.
	if u.Scheme == schemeHTTP && !isLoopbackHostname(u.Hostname()) {
		result.addError(section, field, "OIDC redirect_url must use https (http only for localhost)")
	}
}

func isLoopbackHostname(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
