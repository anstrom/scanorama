package identity

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

//go:embed assets/device_hints.yaml
var deviceHintYAML []byte

type deviceRule struct {
	DeviceID   string `yaml:"device_id"`
	Brand      string `yaml:"brand"`
	ModelHints []struct {
		Label   string `yaml:"label"`
		Product string `yaml:"product"`
	} `yaml:"model_hints"`
	Identifiers     *identifierConfig `yaml:"identifiers"`
	StructuredHints []structuredHint  `yaml:"structured_hints"`
	BrandHints      []struct {
		Product    string `yaml:"product"`
		DeviceType string `yaml:"device_type"`
		Pattern    string `yaml:"pattern"`
	} `yaml:"brand_hints"`
}

type brandHint struct {
	deviceID string
	pattern  *regexp.Regexp
}

// DeviceRecognition binds name and structured hints to hardware IDs. The device ID is
// retained for the existing confirmation API, which stores a brand and model.
type DeviceRecognition struct {
	families   []identifierFamily
	structured []structuredModelRule
	readFile   func(string) ([]byte, error)
	models     map[string][]ModelMatch
	brands     map[string][]brandHint
	targets    map[ModelMatch]string
	lookup     map[string]func() (Hardware, error)
	choices    map[string][]string
	vendors    map[string]string
}

// Hardware is the descriptive data returned after resolving a hint.
type Hardware struct{ ID, Vendor, Model, Parent, Family string }

var defaultDeviceRules = sync.OnceValues(func() (*DeviceRecognition, error) {
	return LoadDeviceRecognition(deviceHintYAML)
})

// DefaultDeviceRecognition builds the hint index once, reading only structured targets.
func DefaultDeviceRecognition() (*DeviceRecognition, error) { return defaultDeviceRules() }

// LoadDeviceRecognition validates structured targets at load time. Name-only
// targets stay lazy so a lookup still reads only the matching catalog file.
func LoadDeviceRecognition(data []byte) (*DeviceRecognition, error) {
	return loadDeviceRecognition(data, bundled.ReadFile)
}

func loadDeviceRecognition(data []byte, read func(string) ([]byte, error)) (*DeviceRecognition, error) {
	var config struct {
		Version int          `yaml:"version"`
		Devices []deviceRule `yaml:"devices"`
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&config); err != nil {
		return nil, fmt.Errorf("decode device hints: %w", err)
	}
	if config.Version != 1 || len(config.Devices) == 0 || !errors.Is(decoder.Decode(new(any)), io.EOF) {
		return nil, errors.New("expected one version 1 device hint set")
	}
	r := &DeviceRecognition{
		readFile: read, lookup: make(map[string]func() (Hardware, error)),
		models: make(map[string][]ModelMatch), brands: make(map[string][]brandHint),
		targets: make(map[ModelMatch]string), choices: make(map[string][]string), vendors: make(map[string]string),
	}
	for _, rule := range config.Devices {
		if !recognitionID.MatchString(rule.DeviceID) || r.vendors[rule.DeviceID] != "" ||
			strings.TrimSpace(rule.Brand) == "" ||
			len(rule.ModelHints)+len(rule.BrandHints)+len(rule.StructuredHints) == 0 && rule.Identifiers == nil {
			return nil, fmt.Errorf("invalid, empty or duplicate device rule %q", rule.DeviceID)
		}
		if err := r.addRule(rule); err != nil {
			return nil, fmt.Errorf("device rule %s: %w", rule.DeviceID, err)
		}
	}
	return r, nil
}

func (r *DeviceRecognition) addRule(rule deviceRule) error {
	id := rule.DeviceID
	r.vendors[id] = rule.Brand
	for _, hint := range rule.ModelHints {
		match := ModelMatch{DeviceID: id, Model: hint.Label}
		if strings.TrimSpace(hint.Label) == "" {
			return errors.New("empty model hint")
		}
		if err := r.bind(match, hint.Product); err != nil {
			return err
		}
		r.choices[id] = append(r.choices[id], hint.Label)
		r.indexModel(match, rule.Brand)
	}
	if rule.Identifiers != nil {
		if err := r.addIdentifiers(id, rule.Identifiers); err != nil {
			return err
		}
	}
	for i := range rule.StructuredHints {
		hint := &rule.StructuredHints[i]
		if err := r.addStructuredHint(id, hint); err != nil {
			return fmt.Errorf("structured hint %q: %w", hint.ID.Value, err)
		}
	}
	for _, hint := range rule.BrandHints {
		if err := r.bind(ModelMatch{DeviceID: id}, hint.Product); err != nil {
			return err
		}
		if !devicetype.Valid(hint.DeviceType) || hint.DeviceType == string(devicetype.Unknown) {
			return fmt.Errorf("invalid type %q", hint.DeviceType)
		}
		if _, err := regexp.Compile(hint.Pattern); err != nil || strings.TrimSpace(hint.Pattern) == "" {
			return fmt.Errorf("invalid label pattern %q", hint.Pattern)
		}
		pattern, err := regexp.Compile(`\A(?i:` + hint.Pattern + `)\z`)
		if err != nil {
			return fmt.Errorf("compile device label: %w", err)
		}
		r.brands[hint.DeviceType] = append(r.brands[hint.DeviceType], brandHint{id, pattern})
	}
	return nil
}

func (r *DeviceRecognition) bind(m ModelMatch, id string) error {
	if prior := r.targets[m]; prior != "" && (prior != id || m.Model != "") {
		return fmt.Errorf("conflicting target %q", id)
	}
	r.targets[m] = id
	return r.registerHardware(id)
}

func (r *DeviceRecognition) registerHardware(id string) error {
	if !recognitionID.MatchString(id) {
		return fmt.Errorf("invalid hardware ID %q", id)
	}
	if r.lookup[id] == nil {
		r.lookup[id] = sync.OnceValues(func() (Hardware, error) {
			raw, err := r.readFile("assets/catalog/hardware/" + id + ".yaml")
			if err != nil {
				return Hardware{}, err
			}
			p, err := productcatalog.Decode(raw)
			if err != nil {
				return Hardware{}, err
			}
			if p.Kind != productcatalog.Hardware || p.ID != id {
				return Hardware{}, fmt.Errorf("wrong hardware target %q", id)
			}
			return Hardware{
				ID: id, Vendor: p.Vendor, Model: p.Model, Parent: p.Relations.Parent, Family: p.Family,
			}, nil
		})
	}
	return nil
}

// HardwareID returns the stable target without fetching its descriptive data.
func (r *DeviceRecognition) HardwareID(m ModelMatch) string { return r.targets[m] }

// Resolve reads and caches only the matched hardware file. The build tests
// validate every bundled reference, including the brand-only family targets.
func (r *DeviceRecognition) Resolve(m ModelMatch) (Hardware, error) {
	load := r.lookup[r.HardwareID(m)]
	if load == nil {
		return Hardware{}, errors.New("unknown device hint")
	}
	p, err := load()
	if err != nil {
		return Hardware{}, err
	}
	if p.Vendor != r.vendors[m.DeviceID] || (m.Model == "") != (p.Model == "") {
		return Hardware{}, fmt.Errorf("inconsistent device target %q", p.ID)
	}
	return p, nil
}

// Models returns model names for the picker in recognition configuration order.
func (r *DeviceRecognition) Models(id string) []string { return slices.Clone(r.choices[id]) }

// Vendor returns the manufacturer of the referenced hardware.
func (r *DeviceRecognition) Vendor(id string) string { return r.vendors[id] }

// MatchBrandName requires the appropriate device type and a unique whole-label match.
func (r *DeviceRecognition) MatchBrandName(deviceType, name string) string {
	label, _, _ := strings.Cut(strings.TrimSpace(name), ".")
	if label == "" {
		return ""
	}
	var id string
	for _, hint := range r.brands[deviceType] {
		if !hint.pattern.MatchString(label) {
			continue
		}
		if id != "" && id != hint.deviceID {
			return ""
		}
		id = hint.deviceID
	}
	return id
}
