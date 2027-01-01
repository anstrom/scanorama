// Package productcatalog validates descriptive product identities independently
// of recognition rules and inventory.
package productcatalog

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"sync"

	"github.com/google/jsonschema-go/jsonschema"
	"go.yaml.in/yaml/v3"
)

type Kind string

const (
	Hardware Kind = "hardware"
	OS       Kind = "os"
	Software Kind = "software"
)

const Firmware = "firmware"

// Product describes a reusable identity. ID is assigned once and survives
// display name changes, vendor changes and new source revisions.
type Product struct {
	OSProduct       string    `yaml:"os_product,omitempty" json:"os_product,omitempty"`
	OSApplicability string    `yaml:"os_applicability,omitempty" json:"os_applicability,omitempty"`
	OSPlatform      string    `yaml:"os_platform,omitempty" json:"os_platform,omitempty"`
	FirmwareVersion bool      `yaml:"firmware_version,omitempty" json:"firmware_version,omitempty"`
	Kind            Kind      `yaml:"kind" json:"kind"`
	ID              string    `yaml:"id" json:"id"`
	Name            string    `yaml:"name" json:"name"`
	Vendor          string    `yaml:"vendor" json:"vendor"`
	Family          string    `yaml:"family,omitempty" json:"family,omitempty"`
	Model           string    `yaml:"model,omitempty" json:"model,omitempty"`
	Subtype         string    `yaml:"subtype,omitempty" json:"subtype,omitempty"`
	Aliases         []string  `yaml:"aliases,omitempty" json:"aliases,omitempty"`
	Description     string    `yaml:"description,omitempty" json:"description,omitempty"`
	Relations       Relations `yaml:"relations,omitempty" json:"relations,omitzero"`
	Source          Source    `yaml:"source" json:"source"`
}

type Source struct {
	Provider string `yaml:"provider" json:"provider"`
	Revision string `yaml:"revision,omitempty" json:"revision,omitempty"`
}

// Path returns the canonical path relative to the catalog root.
func (p Product) Path() string { return string(p.Kind) + "/" + p.ID + ".yaml" }

//go:embed schema.json
var schemaJSON []byte

var schema = sync.OnceValues(func() (*jsonschema.Resolved, error) {
	var s jsonschema.Schema
	if err := json.Unmarshal(schemaJSON, &s); err != nil {
		return nil, err
	}
	return s.Resolve(nil)
})

// Decode validates a single document before conversion. Decoding directly
// into strings would silently accept numeric model numbers and IDs.
func Decode(data []byte) (Product, error) {
	var raw map[string]any
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&raw); err != nil {
		return Product{}, err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return Product{}, errors.New("expected one YAML document")
	}
	return DecodeFields(raw)
}

// DecodeFields validates fields that are part of another document.
func DecodeFields(fields map[string]any) (Product, error) {
	s, err := schema()
	if err != nil {
		return Product{}, err
	}
	if err := s.Validate(fields); err != nil {
		return Product{}, err
	}
	encoded, err := json.Marshal(fields)
	if err != nil {
		return Product{}, err
	}
	var p Product
	if err := json.Unmarshal(encoded, &p); err != nil {
		return Product{}, err
	}
	return p, nil
}

// Load reads a complete catalog in canonical path order. It never reads
// the embedded recognition definitions or installs the resulting entries.
func Load(root fs.FS) ([]Product, error) {
	var entries []Product
	err := fs.WalkDir(root, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !d.Type().IsRegular() || path.Ext(name) != ".yaml" {
			return fmt.Errorf("%s: expected a regular .yaml file", name)
		}
		data, err := fs.ReadFile(root, name)
		if err != nil {
			return err
		}
		p, err := Decode(data)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if name != p.Path() {
			return fmt.Errorf("%s: expected %s", name, p.Path())
		}
		entries = append(entries, p)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, errors.New("empty product catalog")
	}
	if err := Validate(entries); err != nil {
		return nil, err
	}
	return entries, nil
}

// Validate checks entries against each other. Decode has checked each one alone.
func Validate(entries []Product) error {
	byID := make(map[string]Kind, len(entries))
	for i := range entries {
		p := &entries[i]
		if kind, ok := byID[p.ID]; ok {
			return fmt.Errorf("%s: duplicate ID already used by %s", p.Path(), kind)
		}
		byID[p.ID] = p.Kind
	}
	if err := checkReferences(entries, byID); err != nil {
		return err
	}
	if err := checkNames(entries); err != nil {
		return err
	}
	return checkExcluded(entries)
}
