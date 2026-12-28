// Package enrichment — service fingerprint library.
// Maps (port, banner) → (application, version) using ordered regex rules.
package enrichment

import (
	"encoding/json"
	"os"
	"regexp"

	"github.com/anstrom/scanorama/internal/productrules"
)

// Fingerprint describes a single service identification rule.
type Fingerprint = productrules.Fingerprint

// compiledFingerprint is a Fingerprint with its regexes pre-compiled.
type compiledFingerprint struct {
	Fingerprint
	re    *regexp.Regexp // may be nil when Pattern is empty
	verRe *regexp.Regexp // may be nil when VersionPattern is empty
}

// Fingerprinter matches banners against a loaded set of fingerprint rules.
type Fingerprinter struct {
	rules []compiledFingerprint
}

var builtinFingerprints = productrules.ServiceFingerprints()

// NewFingerprinter builds a Fingerprinter from the bundled rules plus an optional
// user-supplied JSON file (extraPath). If extraPath is empty or does not exist,
// only the built-in rules are loaded. User rules are prepended before built-ins so
// they take priority and can override any built-in match.
func NewFingerprinter(extraPath string) *Fingerprinter {
	rules := make([]Fingerprint, len(builtinFingerprints))
	copy(rules, builtinFingerprints)

	if extraPath != "" {
		if extra, err := loadFingerprintFile(extraPath); err == nil {
			rules = append(extra, rules...)
		}
	}

	compiled := make([]compiledFingerprint, 0, len(rules))
	for _, r := range rules {
		cf := compiledFingerprint{Fingerprint: r}
		if r.Pattern != "" {
			if re, err := regexp.Compile(r.Pattern); err == nil {
				cf.re = re
			}
		}
		if r.VersionPattern != "" {
			if re, err := regexp.Compile(r.VersionPattern); err == nil {
				cf.verRe = re
			}
		}
		compiled = append(compiled, cf)
	}

	return &Fingerprinter{rules: compiled}
}

// Match returns the service name and version string for the given port and banner.
// Returns empty strings when no rule matches. guessed is true when the rule has no
// pattern: the name says what usually listens on the port, whatever the banner is.
func (f *Fingerprinter) Match(port int, banner string) (service, version string, guessed bool) {
	for _, r := range f.rules {
		if r.Port != 0 && r.Port != port {
			continue
		}
		// Empty pattern = port-only match (always matches when port matches above).
		if r.re != nil && !r.re.MatchString(banner) {
			continue
		}
		// Pattern matched (or port-only rule reached).
		service = r.Service
		if r.verRe != nil {
			if m := r.verRe.FindStringSubmatch(banner); len(m) > 1 {
				version = m[1]
			}
		}
		return service, version, r.re == nil
	}
	return "", "", false
}

// loadFingerprintFile reads a JSON array of Fingerprint rules from disk.
func loadFingerprintFile(path string) ([]Fingerprint, error) {
	data, err := os.ReadFile(path) //nolint:gosec // user-configured path
	if err != nil {
		return nil, err
	}
	var rules []Fingerprint
	if err := json.Unmarshal(data, &rules); err != nil {
		return nil, err
	}
	return rules, nil
}
