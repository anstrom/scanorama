// Package products loads and validates recognition definitions.
package products

// SchemaVersion is the supported definition format version.
const SchemaVersion = 1

// Kind determines what a definition describes.
type Kind string

const (
	KindProduct  Kind = "product"
	KindPlatform Kind = "platform"
	KindGeneric  Kind = "generic"
)

// Strength is the named strength of a contribution's evidence.
type Strength string

const (
	StrengthWeak     Strength = "weak"
	StrengthModerate Strength = "moderate"
	StrengthStrong   Strength = "strong"
)

// Operator describes how a rule's pattern is matched.
type Operator string

const (
	OperatorExact    Operator = "exact"
	OperatorContains Operator = "contains"
	OperatorPrefix   Operator = "prefix"
	OperatorRegex    Operator = "regex"
)

// Rule describes one match against a stored signal.
type Rule struct {
	Signal   string   `json:"signal" yaml:"signal"`
	Operator Operator `json:"operator" yaml:"operator"`
	Pattern  string   `json:"pattern" yaml:"pattern"`
	Strength Strength `json:"strength" yaml:"strength"`
}

// BrandHint recognizes a product family from a device label and its known type.
type BrandHint struct {
	DeviceType string `json:"device_type" yaml:"device_type"`
	Pattern    string `json:"pattern" yaml:"pattern"`
}

// Definition describes a product line, shared platform, or generic rule pack.
type Definition struct {
	SchemaVersion int         `json:"schema_version" yaml:"schema_version"`
	Kind          Kind        `json:"kind" yaml:"kind"`
	ID            string      `json:"id" yaml:"id"`
	Name          string      `json:"name" yaml:"name"`
	Manufacturer  string      `json:"manufacturer,omitempty" yaml:"manufacturer,omitempty"`
	Aliases       []string    `json:"aliases,omitempty" yaml:"aliases,omitempty"`
	Models        []string    `json:"models,omitempty" yaml:"models,omitempty"`
	BrandHints    []BrandHint `json:"brand_hints,omitempty" yaml:"brand_hints,omitempty"`
	Provenance    string      `json:"provenance" yaml:"provenance"`
	Documentation []string    `json:"documentation,omitempty" yaml:"documentation,omitempty"`
	Notes         string      `json:"notes,omitempty" yaml:"notes,omitempty"`
	Platforms     []string    `json:"platforms,omitempty" yaml:"platforms,omitempty"`
	Rules         []Rule      `json:"rules,omitempty" yaml:"rules,omitempty"`
}

func (d Definition) canonicalPath() string {
	dir := string(d.Kind)
	if d.Kind != KindGeneric {
		dir += "s"
	}
	return dir + "/" + d.ID + ".yaml"
}
