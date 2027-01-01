package identity

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"sync"

	"go.yaml.in/yaml/v3"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

//go:embed assets/device_hints.yaml
var deviceHintYAML []byte

type deviceRule struct {
	BrandID         string            `yaml:"brand_id"`
	DeviceID        string            `yaml:"device_id"`
	Brand           string            `yaml:"brand"`
	InferredType    devicetype.Type   `yaml:"inferred_type"`
	ModelHints      []string          `yaml:"model_hints"`
	AmbiguousModels []string          `yaml:"ambiguous_models"`
	Identifiers     *identifierConfig `yaml:"identifiers"`
	StructuredHints []structuredHint  `yaml:"structured_hints"`
	BrandHints      []struct {
		Product       string `yaml:"product"`
		Source        string `yaml:"source"`
		DeviceType    string `yaml:"device_type"`
		Pattern       string `yaml:"pattern"`
		ConfirmFamily bool   `yaml:"confirm_family"`
	} `yaml:"brand_hints"`
}

type brandHint struct {
	name           string // exact name, if supplied instead of a pattern
	adapterVendors []string
	deviceID       string
	confirmFamily  bool
	pattern        *regexp.Regexp
}

// DeviceRecognition binds name and structured hints to hardware IDs. The device ID is
// retained for the existing confirmation API, which stores a brand and model.
type DeviceRecognition struct {
	brandIDs     map[string]string
	families     []identifierFamily
	structured   []structuredModelRule
	byID         map[string]*productcatalog.Product
	models       map[string][]ModelMatch
	ambiguous    map[string]bool // model names shared with longer variants
	roles        map[string]devicetype.Type
	names        []nameHint
	modelCodes   []modelCodeRule
	brands       map[string][]brandHint
	issuers      map[string][]brandHint
	adapters     map[string][]brandHint
	corporations map[string]Corporation
	targets      map[ModelMatch]string
	choices      map[string][]string
	vendors      map[string]string
}

// Hardware is the descriptive data returned after resolving a hint.
type Hardware struct{ ID, Vendor, Model, Parent, Family string }

var defaultDeviceRules = sync.OnceValues(func() (*DeviceRecognition, error) {
	r, err := LoadDeviceRecognition(deviceHintYAML)
	if err != nil {
		return nil, err
	}
	if err := r.loadModelCodes(bundled); err != nil {
		return nil, err
	}
	return r, nil
})

// DefaultDeviceRecognition builds the hint index once, sharing the validated product snapshot.
func DefaultDeviceRecognition() (*DeviceRecognition, error) { return defaultDeviceRules() }

// LoadDeviceRecognition validates all hints against the same immutable catalog
// used for manual selection. No files are read while matching or resolving.
func LoadDeviceRecognition(data []byte) (*DeviceRecognition, error) {
	c, err := DefaultCatalog()
	if err != nil {
		return nil, err
	}
	return loadDeviceRecognition(data, c.byID)
}

// LoadDeviceRecognitionFS validates a standalone catalog and hints in isolation.
// It neither installs the result nor consults the bundled catalog.
func LoadDeviceRecognitionFS(data []byte, root fs.FS, modelTables ...[]byte) (*DeviceRecognition, error) {
	products, err := productcatalog.Load(root)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]*productcatalog.Product, len(products))
	for i := range products {
		byID[products[i].ID] = &products[i]
	}
	r, err := loadDeviceRecognition(data, byID)
	if err != nil {
		return nil, err
	}
	for _, table := range modelTables {
		if err := r.indexModelCodes(table); err != nil {
			return nil, err
		}
	}
	return r, nil
}

func loadDeviceRecognition(data []byte, byID map[string]*productcatalog.Product) (*DeviceRecognition, error) {
	var config struct {
		NameHints    []nameHint    `yaml:"name_hints"`
		Corporations []Corporation `yaml:"corporations"`
		Version      int           `yaml:"version"`
		Devices      []deviceRule  `yaml:"devices"`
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
		brandIDs:  make(map[string]string),
		byID:      byID,
		ambiguous: make(map[string]bool), roles: make(map[string]devicetype.Type),
		models: make(map[string][]ModelMatch), brands: make(map[string][]brandHint),
		issuers: make(map[string][]brandHint), adapters: make(map[string][]brandHint),
		targets: make(map[ModelMatch]string), choices: make(map[string][]string), vendors: make(map[string]string),
	}
	for i := range config.Devices {
		rule := &config.Devices[i]
		if !r.validRule(rule) {
			return nil, fmt.Errorf("invalid, empty or duplicate device rule %q", rule.DeviceID)
		}
		if err := r.addRule(rule); err != nil {
			return nil, fmt.Errorf("device rule %s: %w", rule.DeviceID, err)
		}
	}
	if err := r.indexNames(config.NameHints); err != nil {
		return nil, err
	}
	if err := r.linkBrands(); err != nil {
		return nil, err
	}
	if err := r.indexCorporations(config.Corporations); err != nil {
		return nil, err
	}
	if err := r.indexChoices(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *DeviceRecognition) validRule(rule *deviceRule) bool {
	return recognitionID.MatchString(rule.DeviceID) && r.vendors[rule.DeviceID] == "" &&
		strings.TrimSpace(rule.Brand) != "" &&
		(len(rule.ModelHints)+len(rule.BrandHints)+len(rule.StructuredHints) > 0 || rule.Identifiers != nil)
}

func (r *DeviceRecognition) addRule(rule *deviceRule) error {
	id := rule.DeviceID
	r.vendors[id] = rule.Brand
	if err := r.addProductRole(id, rule.InferredType); err != nil {
		return err
	}
	if rule.BrandID != "" {
		r.brandIDs[id] = rule.BrandID
	}
	if err := r.addBrandHints(rule); err != nil {
		return err
	}
	for _, product := range rule.AmbiguousModels {
		if !slices.Contains(rule.ModelHints, product) {
			return fmt.Errorf("unknown ambiguous model hint %q", product)
		}
		r.ambiguous[product] = true
	}
	for _, product := range rule.ModelHints {
		match, err := r.bindModel(id, product)
		if err != nil {
			return err
		}
		r.indexModel(match, rule.Brand)
	}
	if rule.Identifiers != nil {
		if err := r.addIdentifiers(id, rule.Identifiers); err != nil {
			return err
		}
	}
	for i := range rule.StructuredHints {
		hint := &rule.StructuredHints[i]
		if err := r.addStructuredHint(id, hint, rule.StructuredHints); err != nil {
			return fmt.Errorf("structured hint %q: %w", hint.ID.Value, err)
		}
	}
	return nil
}

func (r *DeviceRecognition) addProductRole(id string, role devicetype.Type) error {
	if role == "" {
		return nil
	}
	p := r.byID[id]
	if p == nil || p.Kind != productcatalog.Hardware || !devicetype.Valid(string(role)) || role == devicetype.Unknown {
		return fmt.Errorf("invalid inferred type %q for hardware", role)
	}
	r.roles[id] = role
	return nil
}

func (r *DeviceRecognition) addBrandHints(rule *deviceRule) error {
	id := rule.DeviceID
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
		index := r.brands
		switch hint.Source {
		case "", "hostname":
		case "cert_issuer":
			index = r.issuers
		case "adapter_vendor":
			index = r.adapters
		default:
			return fmt.Errorf("invalid brand source %q", hint.Source)
		}
		index[hint.DeviceType] = append(index[hint.DeviceType], brandHint{
			deviceID: id, pattern: pattern, confirmFamily: hint.ConfirmFamily,
		})
	}
	return nil
}

func (r *DeviceRecognition) bind(m ModelMatch, id string) error {
	p := r.byID[id]
	if p == nil || p.Kind != productcatalog.Hardware || p.Vendor != r.Vendor(m.DeviceID) || p.Model != m.Model {
		return fmt.Errorf("invalid hardware target %q for %q", id, m.DeviceID)
	}
	if prior := r.targets[m]; prior != "" && (prior != id || m.Model != "") {
		return fmt.Errorf("conflicting target %q", id)
	}
	r.targets[m] = id
	return nil
}

func (r *DeviceRecognition) bindModel(device, id string) (ModelMatch, error) {
	p := r.byID[id]
	if p == nil || p.Model == "" {
		return ModelMatch{}, fmt.Errorf("expected a hardware model %q", id)
	}
	m := ModelMatch{DeviceID: device, Model: p.Model}
	if err := r.bind(m, id); err != nil {
		return ModelMatch{}, err
	}
	r.choices[device] = append(r.choices[device], p.Model)
	return m, nil
}

// HardwareID resolves an exact picker label or a reviewed hint, never fuzzy text.
func (r *DeviceRecognition) HardwareID(m ModelMatch) string { return r.targets[m] }

func (r *DeviceRecognition) Resolve(m ModelMatch) (Hardware, error) {
	p := r.byID[r.HardwareID(m)]
	if p == nil {
		return Hardware{}, errors.New("unknown device hint")
	}
	return Hardware{ID: p.ID, Vendor: p.Vendor, Model: p.Model, Parent: p.Relations.Parent, Family: p.Family}, nil
}

// Models lists picker labels in hint order followed by manual-only entries.
func (r *DeviceRecognition) Models(id string) []string { return slices.Clone(r.choices[id]) }

// Vendor returns the manufacturer of the referenced hardware.
func (r *DeviceRecognition) Vendor(id string) string { return r.vendors[id] }

// ProductRole describes the configured role of a model or its family.
func (r *DeviceRecognition) ProductRole(id string) devicetype.Type {
	for p := r.byID[id]; p != nil; p = r.byID[p.Relations.Parent] {
		if role := r.roles[p.ID]; role != "" {
			return role
		}
	}
	return ""
}

// MatchBrandName requires the appropriate device type and a unique whole-label match.
func (r *DeviceRecognition) MatchBrandName(deviceType, name string) string {
	return r.matchBrandName(deviceType, name, "")
}

func (h brandHint) matchesName(label, vendor string) bool {
	return h.pattern.MatchString(label) && (len(h.adapterVendors) == 0 || matchesVendor(h.adapterVendors, vendor))
}

func (r *DeviceRecognition) matchBrandName(deviceType, name, vendor string) string {
	label, _, _ := strings.Cut(strings.TrimSpace(name), ".")
	if label == "" {
		return ""
	}
	var id string
	for _, hint := range r.brands[deviceType] {
		if !hint.matchesName(label, vendor) {
			continue
		}
		if id != "" && id != hint.deviceID {
			return ""
		}
		id = hint.deviceID
	}
	return id
}

// IssuerBrand compares entire issuer common names against reviewed patterns.
// A certificate can describe a service, so a compatible device role is required.
// A match constrains model selection but never supplies a hostname or a model.
func (r *DeviceRecognition) IssuerBrand(deviceType string, issuers []string) (string, bool) {
	var id string
	for _, issuer := range issuers {
		for _, hint := range r.issuers[deviceType] {
			if !hint.pattern.MatchString(strings.TrimSpace(issuer)) {
				continue
			}
			if id != "" && id != hint.deviceID {
				return "", false
			}
			id = hint.deviceID
		}
	}
	return id, true
}

// linkBrands permits refinement across distinct product IDs only for an
// explicit brand and its direct children. Sharing a manufacturer is insufficient.
func (r *DeviceRecognition) linkBrands() error {
	for child, parent := range r.brandIDs {
		if r.brandIDs[parent] != "" || r.Vendor(child) != r.Vendor(parent) ||
			r.HardwareID(ModelMatch{DeviceID: parent}) == "" {
			return fmt.Errorf("invalid brand %q for %q", parent, child)
		}
	}
	return nil
}
