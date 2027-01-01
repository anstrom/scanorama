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
	Input      string                        `yaml:"input"`
	DeviceType string                        `yaml:"device_type"`
	Table      productcatalog.ModelCodeTable `yaml:"table"`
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
		r.modelCodes = append(r.modelCodes, *rule)
	}
	return nil
}

func (r *modelCodeRule) validateInput() error {
	switch r.Input {
	case networkName:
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

// NameCodeProduct reads the first DNS label and requires the role and adapter
// maker to agree. The resolver must still check the adapter's eligibility.
func (r *DeviceRecognition) NameCodeProduct(role, name, vendor string) (product, fallback string) {
	label, _, _ := strings.Cut(strings.TrimSpace(name), ".")
	return r.codeProduct(networkName, role, label, vendor)
}

// MDNSCodeProduct reads a model reported by the device over mDNS. A returned
// family can support the reported label when no exact model is mapped.
func (r *DeviceRecognition) MDNSCodeProduct(model, vendor string) (product, fallback string) {
	return r.codeProduct(mdnsDeviceSource, "", model, vendor)
}

func (r *DeviceRecognition) codeProduct(input, role, value, vendor string) (product, fallback string) {
	if !KnownVendor(vendor) {
		return "", ""
	}
	for i := range r.modelCodes {
		rule := &r.modelCodes[i]
		if input != rule.Input || role != rule.DeviceType {
			continue
		}
		id := rule.Table.Lookup(value)
		p := r.byID[id]
		if p == nil || !r.corroboratesAdapter(role, vendor, id, p.Relations.Parent, rule.Table.AdapterBrand) {
			continue
		}
		if product != "" && (product != id || fallback != rule.Table.Fallback) {
			return "", ""
		}
		product, fallback = id, rule.Table.Fallback
	}
	return product, fallback
}

// codes lists the table's codes for one product in order.
func (r *modelCodeRule) codes(id string) []string {
	codes := slices.Sorted(maps.Keys(r.Table.Codes))
	return slices.DeleteFunc(codes, func(code string) bool { return r.Table.Codes[code] != id })
}

func (r *modelCodeRule) paths(id string) []RecognitionPath {
	var paths []RecognitionPath
	if id == r.Table.Fallback {
		all := slices.Sorted(maps.Keys(r.Table.Codes))
		paths = append(paths, r.path(condition("model_code", "unmapped", all...), true))
	}
	if codes := r.codes(id); len(codes) > 0 {
		mapped := r.path(condition("model_code", exactMatch, codes...), id == r.Table.Fallback)
		mapped.ModelTable.Example = r.Table.Example(codes[0])
		paths = append(paths, mapped)
	}
	return paths
}

func (r *modelCodeRule) path(code RecognitionCondition, family bool) RecognitionPath {
	maker := condition(adapterMaker, "brand", r.Table.AdapterBrand)
	var p RecognitionPath
	if r.Input == mdnsDeviceSource {
		p = path(reportedModel, family, condition(modelField, "regex", r.Table.Pattern), code, maker)
		p.Signal = r.Input
	} else {
		p = path("name", false, condition(networkName, "regex", r.Table.Pattern), code,
			condition(deviceRole, exactMatch, r.DeviceType), maker)
	}
	p.ModelTable = &RecognitionTable{Fallback: r.Table.Fallback, Source: r.Table.Source, License: r.Table.License}
	return p
}
