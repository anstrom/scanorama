package evidencerules

import (
	"errors"
	"reflect"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/anstrom/scanorama/internal/productcatalog"
)

// Override replaces the suggestions for one bundled product with those of the
// local product in the same entry. TargetVersion pins the bundled product and
// rules that the author reviewed.
type Override struct {
	TargetID      string `json:"target_id" validate:"required"`
	TargetVersion string `json:"target_version" validate:"required"`
}

// LocalRule is one stored entry of an administrator or a private catalog. The
// YAML defines a product, extends an existing one or describes shared evidence.
// See docs/LOCAL_RULES.md.
type LocalRule struct {
	ID         string           `json:"id" validate:"required"`
	YAML       string           `json:"yaml,omitempty"`
	ModelTable *LocalModelTable `json:"model_table,omitempty"`
	Override   *Override        `json:"override,omitempty"`
	Disabled   bool             `json:"disabled,omitempty"`
}

// Equal reports whether both entries have the same content and state.
func (r *LocalRule) Equal(other *LocalRule) bool {
	if r.ID != other.ID || r.YAML != other.YAML || r.Disabled != other.Disabled ||
		!reflect.DeepEqual(r.ModelTable, other.ModelTable) {
		return false
	}
	if r.Override == nil || other.Override == nil {
		return r.Override == other.Override
	}
	return *r.Override == *other.Override
}

func (r *LocalRule) size() int {
	size := len(r.ID) + len(r.YAML)
	if r.Override != nil {
		size += len(r.Override.TargetID) + len(r.Override.TargetVersion)
	}
	return size
}

func cloneLocalRules(rules []LocalRule) []LocalRule {
	copied := make([]LocalRule, len(rules))
	for i := range rules {
		copied[i] = rules[i]
		copied[i].ModelTable = rules[i].ModelTable.clone()
		if rules[i].Override != nil {
			override := *rules[i].Override
			copied[i].Override = &override
		}
	}
	return copied
}

var localIDPattern = regexp.MustCompile(`^` + LocalPrefix + `[a-z0-9]+(-[a-z0-9]+)*$`)

// Reasons that are safe to show. They never quote the entry.
var (
	errOldDefinition = errors.New("uses the previous private rule format, which is no longer read; " +
		"rewrite it as described in docs/LOCAL_RULES.md")
	errEntrySize  = errors.New("an entry can have at most 16 KiB")
	errLocalID    = errors.New("the ID must start with local- and use lowercase letters, digits and hyphens")
	errEntryBody  = errors.New("needs exactly one of product, target, platform and generic")
	errEntryRules = errors.New("needs at least one rule")
	errModels     = errors.New("models needs a hardware product without a model, and at most 100 different names " +
		"of up to 120 characters")
	errPlatforms     = errors.New("platforms needs a product")
	errProductID     = errors.New("the ID of a local product, platform or generic rule must be the ID of its entry")
	errProductFields = errors.New("a local product cannot set source, relations or os_product")
	errOverrideBody  = errors.New("an override must define its own local product")
)

const (
	maxEntryBytes  = 16 << 10
	maxModels      = 100
	maxModelLength = 120
)

// entryBody is the YAML of a local entry.
type entryBody struct {
	Product  map[string]any `yaml:"product"`
	Target   string         `yaml:"target"`
	Platform *entryShared   `yaml:"platform"`
	Generic  *entryShared   `yaml:"generic"`
	// Models are the choices when an operator selects the product.
	Models []string `yaml:"models"`
	// Platforms are bundled or local platforms that the product uses.
	Platforms []string `yaml:"platforms"`
	Rules     []Rule   `yaml:"rules"`
	// SchemaVersion is what every definition of the previous format had.
	SchemaVersion any `yaml:"schema_version"`
}

type entryShared struct {
	ID       string   `yaml:"id"`
	Name     string   `yaml:"name"`
	Products []string `yaml:"products"`
}

// check requires exactly one kind of entry, with the parts that it needs. A
// product or a platform without rules is valid: an operator can select the
// product, and other products can name the platform.
func (b *entryBody) check(override *Override) error {
	bodies, definesProduct := 0, b.Product != nil
	for _, present := range []bool{definesProduct, b.Target != "", b.Platform != nil, b.Generic != nil} {
		if present {
			bodies++
		}
	}
	switch {
	case bodies != 1:
		return errEntryBody
	case override != nil && !definesProduct:
		return errOverrideBody
	case len(b.Rules) == 0 && (b.Target != "" || b.Generic != nil):
		return errEntryRules
	case len(b.Platforms) > 0 && !definesProduct:
		return errPlatforms
	case len(b.Models) > 0 && !definesProduct:
		return errModels
	}
	return nil
}

// decodeEntry validates an entry on its own, without looking at other entries.
func (b *bundle) decodeEntry(entry *LocalRule, source Source) (definition, error) {
	if !localIDPattern.MatchString(entry.ID) {
		return definition{}, errLocalID
	}
	if entry.ModelTable != nil {
		return b.decodeModelTable(entry, source)
	}
	return decodeEntry(entry, source)
}

func decodeEntry(entry *LocalRule, source Source) (definition, error) {
	if entry.size() > maxEntryBytes {
		return definition{}, errEntrySize
	}
	if !localIDPattern.MatchString(entry.ID) {
		return definition{}, errLocalID
	}
	var body entryBody
	// Unknown fields are an error, but the known ones are still decoded.
	err := decodeYAML([]byte(entry.YAML), &body)
	if body.SchemaVersion != nil {
		return definition{}, errOldDefinition
	}
	if err != nil {
		return definition{}, err
	}
	if err := body.check(entry.Override); err != nil {
		return definition{}, err
	}
	def, err := body.definition(source)
	if err != nil {
		return definition{}, err
	}
	if body.Target == "" && def.id != entry.ID {
		return definition{}, errProductID
	}
	def.id, def.source = entry.ID, source
	if entry.Override != nil {
		def.overrides = entry.Override.TargetID
	}
	def.rules, err = compileRules(body.Rules, source, def.shared != nil)
	return def, err
}

// definition returns the content of an entry. Its ID is the one in the YAML,
// which an entry for a target does not have.
func (b *entryBody) definition(source Source) (definition, error) {
	shared, kind := b.Platform, SharedPlatform
	if b.Generic != nil {
		shared, kind = b.Generic, SharedGeneric
	}
	if shared != nil {
		if strings.TrimSpace(shared.Name) == "" || kind == SharedGeneric && len(shared.Products) > 0 {
			return definition{}, errors.New("a platform or generic rule needs a name, and only a platform has products")
		}
		return definition{id: shared.ID, shared: &Shared{
			ID: shared.ID, Kind: kind, Name: shared.Name, Source: source, Products: shared.Products,
		}}, nil
	}
	if b.Target != "" {
		return definition{productID: b.Target}, nil
	}
	product, err := decodeLocalProduct(b.Product, source)
	if err != nil {
		return definition{}, err
	}
	if !validModels(&product, b.Models) {
		return definition{}, errModels
	}
	return definition{
		id: product.ID, productID: product.ID, product: &product, models: b.Models, platforms: b.Platforms,
	}, nil
}

func validModels(product *productcatalog.Product, models []string) bool {
	if len(models) == 0 {
		return true
	}
	if product.Kind != productcatalog.Hardware || product.Model != "" || len(models) > maxModels {
		return false
	}
	seen := make(map[string]bool, len(models))
	for _, model := range models {
		name := strings.ToLower(model)
		if name == "" || seen[name] || strings.TrimSpace(model) != model ||
			utf8.RuneCountInString(model) > maxModelLength {
			return false
		}
		seen[name] = true
	}
	return true
}

// decodeLocalProduct uses the schema of the scoped catalog. The layer sets the
// source, so a local file cannot claim reviewed metadata, and relations are
// left out, so it cannot join a bundled family.
func decodeLocalProduct(fields map[string]any, source Source) (productcatalog.Product, error) {
	for _, field := range []string{"source", "relations", "os_product"} {
		if _, ok := fields[field]; ok {
			return productcatalog.Product{}, errProductFields
		}
	}
	fields["source"] = map[string]any{"provider": string(source)}
	return productcatalog.DecodeFields(fields)
}
