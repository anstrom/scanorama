package productrules

import (
	"fmt"
	"regexp"
	"strings"
)

// Fingerprint describes a single service identification rule.
// Rules are matched in order; the first match wins.
type Fingerprint struct {
	// Port restricts this rule to a specific port (0 = any port).
	Port int `json:"port,omitempty"`
	// Built-in rules must leave Protocol empty. The matcher only checks port and banner.
	Protocol string `json:"protocol,omitempty"`
	// Pattern is a regular expression matched against the raw banner text.
	// An empty pattern matches any banner (port-only rule).
	Pattern string `json:"pattern"`
	// Service is the application name returned on a match (e.g. "Redis").
	Service string `json:"service"`
	// VersionPattern is an optional regex whose first capture group extracts
	// the version string from the banner. Ignored when empty.
	VersionPattern string `json:"version_pattern,omitempty" yaml:"version_pattern"`
}

type serviceCatalog struct {
	Version      int
	Fingerprints []Fingerprint
}

// ServiceFingerprints returns fresh rules in first-match order.
func ServiceFingerprints() []Fingerprint {
	var c serviceCatalog
	if err := decode(serviceRules, &c); err != nil {
		panic(fmt.Errorf("services.yaml: %w", err))
	}
	if err := c.validate(); err != nil {
		panic(fmt.Errorf("services.yaml: %w", err))
	}
	return c.Fingerprints
}

func (c serviceCatalog) validate() error {
	if c.Version != 1 || len(c.Fingerprints) == 0 {
		return fmt.Errorf("unsupported or empty service catalog")
	}
	for i, f := range c.Fingerprints {
		if f.Protocol != "" {
			return fmt.Errorf("service rule %d: protocol matching is unsupported", i+1)
		}
		if strings.TrimSpace(f.Service) == "" || f.Port < 0 || f.Port > 65535 ||
			(f.Port == 0 && f.Pattern == "") {
			return fmt.Errorf("invalid service rule %d", i+1)
		}
		if _, err := regexp.Compile(f.Pattern); err != nil {
			return fmt.Errorf("%s pattern: %w", f.Service, err)
		}
		if f.VersionPattern != "" {
			re, err := regexp.Compile(f.VersionPattern)
			if err != nil || re.NumSubexp() == 0 {
				return fmt.Errorf("%s requires a valid version capture", f.Service)
			}
		}
	}
	return nil
}
