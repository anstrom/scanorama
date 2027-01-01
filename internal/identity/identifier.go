package identity

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/anstrom/scanorama/internal/capability"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/oui"
	"github.com/anstrom/scanorama/internal/productcatalog"
	"github.com/anstrom/scanorama/internal/structured"
)

// Identifier families group multiple reported codes under one catalog model.
// Unknown codes can suggest the family only when the whole value matches.
type identifierConfig struct {
	Source        string
	Field         string
	Pattern       string
	VendorAliases []string `yaml:"vendor_aliases"`
	Models        []struct {
		Product string
		Values  []string
	}
}

type identifierModel struct {
	ModelMatch
	code string // preserve the catalog spelling alongside the normalized lookup key
}

type identifierFamily struct {
	deviceID, source, field string
	pattern                 *regexp.Regexp
	models                  map[string]identifierModel
	vendorAliases           []string
	matchCode               func(string) (ModelMatch, bool)
}

func (f *identifierFamily) match(reply structured.Reply) (ModelMatch, bool) {
	value := reply.Fields[f.field]
	if reply.Source != f.source || value == "" {
		return ModelMatch{}, false
	}
	if f.matchCode != nil {
		return f.matchCode(devicetype.MDNSModelName(value))
	}
	if model, found := f.models[f.key(value)]; found {
		return model.ModelMatch, true
	}
	return ModelMatch{DeviceID: f.deviceID}, f.pattern.MatchString(value)
}

func (f *identifierFamily) key(value string) string {
	if f.source == mdnsDeviceSource {
		return strings.ToLower(value)
	}
	return value
}

func (r *DeviceRecognition) addIdentifiers(id string, c *identifierConfig) error {
	_, ok := capability.Field(c.Source, c.Field)
	if !ok || !capability.ReportsHardware(c.Source) {
		return fmt.Errorf("expected reviewed hardware field")
	}
	pattern, err := regexp.Compile(`\A(?:` + c.Pattern + `)\z`)
	if err != nil || pattern.MatchString("") {
		return fmt.Errorf("invalid identifier pattern %q", c.Pattern)
	}
	family := identifierFamily{
		deviceID: id, source: c.Source, field: c.Field, pattern: pattern,
		models: make(map[string]identifierModel), vendorAliases: c.VendorAliases,
	}
	base := ModelMatch{DeviceID: id}
	if err := r.bind(base, id); err != nil {
		return err
	}
	if err := r.validateVendorAliases(c.VendorAliases); err != nil {
		return err
	}
	if err := r.bindIdentifiers(&family, c); err != nil {
		return err
	}
	r.families = append(r.families, family)
	return nil
}

func (r *DeviceRecognition) validateVendorAliases(aliases []string) error {
	if len(aliases) == 0 {
		return nil
	}
	seen := make(map[string]bool)
	for _, p := range r.byID {
		if p.Kind == productcatalog.Hardware {
			seen[strings.ToLower(p.Vendor)] = true
		}
	}
	for _, alias := range aliases {
		key := strings.ToLower(strings.TrimSpace(alias))
		if key == "" || seen[key] || alias != strings.TrimSpace(alias) {
			return fmt.Errorf("invalid vendor alias %q", alias)
		}
		seen[key] = true
	}
	return nil
}

// ReportedFamily suggests a family without replacing a device's more
// specific model label. An exact catalog model has its own answer.
func (r *DeviceRecognition) ReportedFamily(reply structured.Reply, vendor string) string {
	if !reply.ReportsHardware() {
		return ""
	}
	match, _, ok := r.StructuredModel([]structured.Reply{reply})
	if !ok || match.Model != "" || !r.AcceptsVendor(match.DeviceID, vendor) {
		return ""
	}
	return r.HardwareID(match)
}

// IsFamily distinguishes product families from manufacturer-only hints.
func (r *DeviceRecognition) IsFamily(id string) bool {
	for i := range r.families {
		if r.families[i].deviceID == id {
			return true
		}
	}
	return false
}

func (r *DeviceRecognition) bindIdentifiers(family *identifierFamily, c *identifierConfig) error {
	id := family.deviceID
	for _, row := range c.Models {
		model, err := r.bindModel(id, row.Product)
		if err != nil {
			return err
		}
		if r.byID[row.Product].Relations.Parent != id || len(row.Values) == 0 {
			return fmt.Errorf("invalid identifier target %q", row.Product)
		}
		for _, code := range row.Values {
			if !family.pattern.MatchString(code) || family.models[family.key(code)].DeviceID != "" {
				return fmt.Errorf("invalid or duplicate identifier %q", code)
			}
			family.models[family.key(code)] = identifierModel{model, code}
		}
	}
	return nil
}

// AcceptsVendor guards against software advertising another manufacturer's
// model code. A private MAC can leave the vendor unknown.
func (r *DeviceRecognition) AcceptsVendor(id, vendor string) bool {
	vendor = strings.TrimSpace(vendor)
	if vendor == "" || oui.IsPlaceholder(vendor) || strings.EqualFold(vendor, "unknown") ||
		strings.EqualFold(vendor, r.Vendor(id)) {
		return true
	}
	for _, f := range r.families {
		if f.deviceID != id || f.vendorAliases == nil {
			continue
		}
		for _, alias := range f.vendorAliases {
			if strings.EqualFold(vendor, alias) {
				return true
			}
		}
		return false
	}
	return true
}
