package identity

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/anstrom/scanorama/internal/capability"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

const (
	scopeHost         = "host"
	scopeRoute        = "route"
	scopeListener     = "listener"
	scopeEndpoint     = "endpoint"
	signalService     = "service"
	signalMDNSService = "mdns-service"
)

var recognitionID = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

type recognitionRule struct {
	ID     string
	Scope  string
	Signal string
	Match  struct {
		Field string
		Exact string
	}
	Outputs []recognitionOutput
}

type recognitionOutput struct {
	Product     string
	Component   string
	VersionFrom string `yaml:"version_from"`
	EditionFrom string `yaml:"edition_from"`
	BuildFrom   string `yaml:"build_from"`
}

func decodeRecognitionRules(data []byte, products []productcatalog.Product) ([]recognitionRule, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	var rules []recognitionRule
	if err := decoder.Decode(&rules); err != nil {
		return nil, err
	}
	if len(rules) == 0 || !errors.Is(decoder.Decode(new(any)), io.EOF) {
		return nil, errors.New("expected one nonempty list of rules")
	}
	kinds := make(map[string]productcatalog.Kind, len(products))
	for i := range products {
		kinds[products[i].ID] = products[i].Kind
	}
	seen := make(map[string]bool, len(rules))
	for i := range rules {
		r := &rules[i]
		if !recognitionID.MatchString(r.ID) || seen[r.ID] {
			return nil, fmt.Errorf("invalid or duplicate rule ID %q", r.ID)
		}
		seen[r.ID] = true
		if err := r.validate(kinds); err != nil {
			return nil, fmt.Errorf("rule %s: %w", r.ID, err)
		}
	}
	return rules, nil
}

// Structured input signals have a fixed meaning. In particular, a service
// report cannot assert the hardware or OS of the host that answered.
func (r *recognitionRule) targetKind() productcatalog.Kind {
	switch r.Scope {
	case scopeHost:
		switch r.Signal {
		case "hardware":
			return productcatalog.Hardware
		case "os":
			return productcatalog.OS
		case "software":
			return productcatalog.Software
		}
	case scopeEndpoint, scopeListener, scopeRoute:
		if r.Scope == scopeListener && (r.Signal == signalMDNSService || capability.ReportsUDPSoftware(r.Signal)) {
			return productcatalog.Software
		}
		switch r.Signal {
		case signalService, "software", "imported-application", "imported-server":
			return productcatalog.Software
		}
	}
	return ""
}

func (r *recognitionRule) validate(kinds map[string]productcatalog.Kind) error {
	kind := r.targetKind()
	if kind == "" || r.Match.Field != "name" || strings.TrimSpace(r.Match.Exact) == "" || len(r.Outputs) == 0 {
		return errors.New("expected a reviewed scope and signal, exact name and outputs")
	}
	seen := make(map[string]bool)
	bound := false
	for _, output := range r.Outputs {
		if kinds[output.Product] != kind || seen[output.Product] {
			return fmt.Errorf("expected a distinct %s product, got %q", kind, output.Product)
		}
		seen[output.Product] = true
		if output.Component != "" && (kind != productcatalog.Software || !recognitionID.MatchString(output.Component)) {
			return fmt.Errorf("invalid software component %q", output.Component)
		}
		if err := output.validateBindings(); err != nil {
			return err
		}
		// A structured input contains one product's release details. Additional
		// products identified by that rule must not inherit the same version.
		if output.bindsRelease() {
			if bound {
				return errors.New("only one output can bind release fields")
			}
			bound = true
		}
	}
	return nil
}

func (out recognitionOutput) bindsRelease() bool {
	return out.VersionFrom != "" || out.EditionFrom != "" || out.BuildFrom != ""
}

func (out recognitionOutput) validateBindings() error {
	if out.VersionFrom != "" && out.VersionFrom != "version" ||
		out.EditionFrom != "" && out.EditionFrom != "edition" ||
		out.BuildFrom != "" && out.BuildFrom != "build" {
		return fmt.Errorf("unsupported release binding for %s", out.Product)
	}
	return nil
}
