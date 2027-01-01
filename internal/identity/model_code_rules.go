package identity

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

type modelCodeRule struct {
	VendorAliases []string `yaml:"vendor_aliases"`
	vendor        string
	Input         string                        `yaml:"input"`
	DeviceType    string                        `yaml:"device_type"`
	Table         productcatalog.ModelCodeTable `yaml:"table"`
}

func (r *DeviceRecognition) loadModelCodes(root fs.FS) error {
	files, err := fs.Glob(root, "assets/model-codes-*.yaml")
	if err != nil {
		return err
	}
	for _, file := range files {
		data, err := fs.ReadFile(root, file)
		if err != nil {
			return err
		}
		if err := r.indexModelCodes(data); err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
	}
	return nil
}

func (r *DeviceRecognition) indexModelCodes(data []byte) error {
	var config struct {
		Version int             `yaml:"version"`
		Rules   []modelCodeRule `yaml:"model_codes"`
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&config); err != nil {
		return fmt.Errorf("decode model code rules: %w", err)
	}
	if config.Version != 1 || len(config.Rules) == 0 || !errors.Is(decoder.Decode(new(any)), io.EOF) {
		return errors.New("expected one version 1 model code rule set")
	}
	for i := range config.Rules {
		rule := &config.Rules[i]
		if err := rule.validateInput(); err != nil {
			return fmt.Errorf("model code table %q: %w", rule.Table.ID, err)
		}
		sameID := func(other modelCodeRule) bool { return other.Table.ID == rule.Table.ID }
		if slices.ContainsFunc(r.modelCodes, sameID) {
			return fmt.Errorf("duplicate model code table ID %q", rule.Table.ID)
		}
		if err := rule.Table.Compile(r.byID); err != nil {
			return err
		}
		if rule.Table.AdapterBrand == "" {
			if err := r.addReportedCodes(rule); err != nil {
				return fmt.Errorf("model code table %q: %w", rule.Table.ID, err)
			}
		}
		r.modelCodes = append(r.modelCodes, *rule)
	}
	return nil
}

func (r *modelCodeRule) validateInput() error {
	if r.VendorAliases != nil && (r.Input != mdnsDeviceSource || r.Table.AdapterBrand != "") {
		return errors.New("vendor aliases require mDNS model input without a required adapter brand")
	}
	switch r.Input {
	case networkName:
		if r.Table.AdapterBrand == "" {
			return errors.New("network name input needs an adapter brand")
		}
		if !devicetype.Valid(r.DeviceType) || r.DeviceType == string(devicetype.Unknown) {
			return fmt.Errorf("network name input needs a valid device type, got %q", r.DeviceType)
		}
	case mdnsDeviceSource:
		if r.DeviceType != "" {
			return errors.New("mDNS model input does not use a device type")
		}
	default:
		return fmt.Errorf("input %q must be network_name or mdns.device", r.Input)
	}
	return nil
}

// An adapter-free mDNS table is a reported identifier family. Reuse the
// same matching, conflict and vendor checks as other reported identifiers.
func (r *DeviceRecognition) addReportedCodes(rule *modelCodeRule) error {
	family := rule.Table.Fallback
	rule.vendor = r.byID[family].Vendor
	for _, other := range r.families {
		if other.deviceID == family {
			return fmt.Errorf("duplicate reported identifier family %q", family)
		}
	}
	if err := r.validateVendorAliases(rule.VendorAliases); err != nil {
		return err
	}
	r.families = append(r.families, identifierFamily{
		deviceID: family, source: mdnsDeviceSource, field: modelField,
		// An empty, non-nil list still rejects unrelated known vendors.
		vendorAliases: append([]string{}, rule.VendorAliases...),
		matchCode: func(value string) (ModelMatch, bool) {
			id := rule.Table.Lookup(value)
			if id == "" {
				return ModelMatch{}, false
			}
			return ModelMatch{DeviceID: family, Model: r.byID[id].Model}, true
		},
	})
	return nil
}

// ReportedCodeFamily returns the reported-code table's fallback for a
// catalog product or family. The caller still has to match a reviewed code.
func (r *DeviceRecognition) ReportedCodeFamily(id string) string {
	for p := r.byID[id]; p != nil; p = r.byID[p.Relations.Parent] {
		if slices.ContainsFunc(r.families, func(f identifierFamily) bool {
			return f.deviceID == p.ID && f.matchCode != nil
		}) {
			return p.ID
		}
	}
	return ""
}

// ReportedCodeMapping distinguishes a mapped code from the unknown-code
// fallback after reported identifier and vendor checks have picked a family.
func (r *DeviceRecognition) ReportedCodeMapping(family, model string) (matched, mapped bool) {
	if family == "" {
		return false, false
	}
	for i := range r.modelCodes {
		table := &r.modelCodes[i].Table
		if table.Fallback == family && table.AdapterBrand == "" {
			id, mapped := table.Match(devicetype.MDNSModelName(model))
			return id != "", mapped
		}
	}
	return false, false
}

// NameCodeProduct reads the first DNS label and requires the role and adapter
// maker to agree. Mapped distinguishes an explicit family mapping from an
// unknown code. The resolver must still check the adapter's eligibility.
func (r *DeviceRecognition) NameCodeProduct(role, name, vendor string) (product, fallback string, mapped bool) {
	return r.codeProduct(networkName, role, ModelCodeDNSLabel(name), vendor)
}

// ModelCodeDNSLabel is the first label in the observed network name.
func ModelCodeDNSLabel(name string) string {
	label, _, _ := strings.Cut(strings.TrimSpace(name), ".")
	return label
}

// MDNSCodeProduct reads a model reported by the device over mDNS. A returned
// family can support the reported label when no exact model is mapped.
func (r *DeviceRecognition) MDNSCodeProduct(model, vendor string) (product, fallback string, mapped bool) {
	return r.codeProduct(mdnsDeviceSource, "", model, vendor)
}

func (r *DeviceRecognition) codeProduct(input, role, value, vendor string) (product, fallback string, mapped bool) {
	if !KnownVendor(vendor) {
		return "", "", false
	}
	for i := range r.modelCodes {
		rule := &r.modelCodes[i]
		if input != rule.Input || role != rule.DeviceType || rule.Table.AdapterBrand == "" {
			continue
		}
		id, codeMapped := rule.Table.Match(value)
		p := r.byID[id]
		if p == nil || !r.corroboratesAdapter(role, vendor, id, p.Relations.Parent, rule.Table.AdapterBrand) {
			continue
		}
		if product != "" && (product != id || fallback != rule.Table.Fallback) {
			return "", "", false
		}
		product, fallback, mapped = id, rule.Table.Fallback, mapped || codeMapped
	}
	return product, fallback, mapped
}

// codes lists the table's codes for one product in order.
func (r *modelCodeRule) codes(id string) []string {
	var codes []string
	for code, target := range r.Table.Codes {
		if target == id {
			codes = append(codes, code)
		}
	}
	slices.Sort(codes)
	return codes
}

func (r *modelCodeRule) paths(id string) []RecognitionPath {
	var paths []RecognitionPath
	if id == r.Table.Fallback {
		all := slices.Sorted(maps.Keys(r.Table.Codes))
		paths = append(paths, r.path(condition("model_code", "unmapped", all...), true))
	}
	if codes := r.codes(id); len(codes) > 0 {
		paths = append(paths, r.path(condition("model_code", exactMatch, codes...), id == r.Table.Fallback))
	}
	return paths
}

func (r *modelCodeRule) path(code RecognitionCondition, family bool) RecognitionPath {
	p := ModelCodePath(&r.Table, r.Input, r.DeviceType, code, r.Input == mdnsDeviceSource && family)
	if r.Input == mdnsDeviceSource && r.Table.AdapterBrand == "" {
		p.Conditions[0].Values[0] = "(?i)" + r.Table.Pattern
		p.Conditions = append(p.Conditions,
			condition(adapterMaker, "if_known_brand", append([]string{r.vendor}, r.VendorAliases...)...))
	}
	return p
}

// ModelCodePath describes the conditions that a bundled or local table checks.
func ModelCodePath(
	table *productcatalog.ModelCodeTable, input, role string, code RecognitionCondition, suggestionOnly bool,
) RecognitionPath {
	p := path("name", suggestionOnly, condition(networkName, "regex", table.Pattern), code)
	if input == mdnsDeviceSource {
		p.Source, p.Signal = reportedModel, input
		p.Conditions[0].Field = modelField
	}
	if role != "" {
		p.Conditions = append(p.Conditions, condition(deviceRole, exactMatch, role))
	}
	if table.AdapterBrand != "" {
		p.Conditions = append(p.Conditions, condition(adapterMaker, "brand", table.AdapterBrand))
	}
	p.ModelTable = &RecognitionTable{Fallback: table.Fallback, Source: table.Source, License: table.License}
	if code.Operator == exactMatch && len(code.Values) > 0 {
		p.ModelTable.Example = table.Example(code.Values[0])
	}
	return p
}
