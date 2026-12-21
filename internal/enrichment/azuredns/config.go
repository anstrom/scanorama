// Package azuredns reads public and private Azure DNS zones through ARM.
package azuredns

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	ZoneTypePublic  = "public"
	ZoneTypePrivate = "private"

	defaultTokenEndpoint = "https://login.microsoftonline.com"
	defaultARMEndpoint   = "https://management.azure.com"
	defaultTimeout       = 30 * time.Second
)

// Config identifies a single zone and the service principal used to read it.
type Config struct {
	TenantID       string
	ClientID       string
	ClientSecret   string `json:"-"`
	SubscriptionID string
	ResourceGroup  string
	ZoneName       string
	ZoneType       string

	// Trusted test overrides. Leave unset for Azure.
	TokenEndpoint string       `json:"-"`
	ARMEndpoint   string       `json:"-"`
	HTTPClient    *http.Client `json:"-"`
}

var safeSegment = regexp.MustCompile(`^[a-zA-Z0-9_().-]+$`)

// Validate checks the credentials and path segments and canonicalizes ZoneName.
func (cfg *Config) Validate() error {
	if strings.TrimSpace(cfg.ClientID) == "" || strings.TrimSpace(cfg.ClientSecret) == "" {
		return errors.New("missing Azure DNS credentials, expected a client ID and secret")
	}
	if cfg.ZoneType != ZoneTypePublic && cfg.ZoneType != ZoneTypePrivate {
		return errors.New("expected Azure DNS zone type public or private")
	}

	zone := strings.TrimSpace(cfg.ZoneName)
	for _, field := range []struct{ name, value string }{
		{"tenant ID", cfg.TenantID},
		{"subscription ID", cfg.SubscriptionID},
		{"resource group", cfg.ResourceGroup},
		{"zone name", zone},
	} {
		if !safeSegment.MatchString(field.value) || field.value == "." || strings.Contains(field.value, "..") {
			return fmt.Errorf("invalid Azure DNS %s", field.name)
		}
	}
	if strings.HasPrefix(zone, ".") || strings.ContainsAny(zone, "()") {
		return errors.New("invalid Azure DNS zone name")
	}
	if !validEndpoint(cfg.TokenEndpoint) || !validEndpoint(cfg.ARMEndpoint) {
		return errors.New("invalid Azure DNS endpoint")
	}
	cfg.ZoneName = normalizeName(zone)
	return nil
}

func validEndpoint(endpoint string) bool {
	if endpoint == "" {
		return true
	}
	u, err := url.Parse(endpoint)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" &&
		u.User == nil && !strings.ContainsAny(endpoint, "?#")
}

// NewClient validates a copy of cfg. The caller's HTTP client is never modified.
func NewClient(cfg Config) (*Client, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if cfg.TokenEndpoint == "" {
		cfg.TokenEndpoint = defaultTokenEndpoint
	}
	if cfg.ARMEndpoint == "" {
		cfg.ARMEndpoint = defaultARMEndpoint
	}

	var hc http.Client
	if cfg.HTTPClient != nil {
		hc = *cfg.HTTPClient
	}
	if hc.Timeout <= 0 {
		hc.Timeout = defaultTimeout
	}
	// A 307/308 could forward the credential form as well as request headers.
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	return &Client{cfg: cfg, http: &hc}, nil
}
