// Package azuredns reads public and private Azure DNS zones through ARM.
package azuredns

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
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

	// MaxRecords bounds the complete listing across pages. Zero leaves it uncapped.
	MaxRecords int `json:"-"`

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

// String redacts ClientSecret so %v / %+v formatting never leaks credentials.
func (cfg Config) String() string {
	return fmt.Sprintf(
		"azuredns.Config{ZoneName:%q ZoneType:%q ResourceGroup:%q "+
			"SubscriptionID:%q TenantID:%q ClientID:%q ClientSecret:[REDACTED]}",
		cfg.ZoneName, cfg.ZoneType, cfg.ResourceGroup, cfg.SubscriptionID, cfg.TenantID, cfg.ClientID,
	)
}

// LogValue redacts ClientSecret for structured slog output.
func (cfg Config) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("zone_name", cfg.ZoneName),
		slog.String("zone_type", cfg.ZoneType),
		slog.String("resource_group", cfg.ResourceGroup),
		slog.String("subscription_id", cfg.SubscriptionID),
		slog.String("tenant_id", cfg.TenantID),
		slog.String("client_id", cfg.ClientID),
		slog.String("client_secret", "[REDACTED]"),
	)
}

func validEndpoint(endpoint string) bool {
	if endpoint == "" {
		return true
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(endpoint, "?#") {
		return false
	}
	switch u.Scheme {
	case "https":
		return true
	case "http":
		// Plain HTTP is allowed only for loopback test servers.
		host := strings.ToLower(u.Hostname())
		if host == "localhost" {
			return true
		}
		ip := net.ParseIP(host)
		return ip != nil && ip.IsLoopback()
	default:
		return false
	}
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
