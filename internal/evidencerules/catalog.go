// Package evidencerules suggests products from stored text evidence, such as a
// page title or a certificate name. It combines the reviewed rules shipped with
// Scanorama with the rules of an administrator and private rules, and drafts
// public contributions from the reviewed ones.
//
// Rules bind to product IDs of the scoped catalog in internal/productcatalog, or
// to products that only this installation knows. The ID of such a product starts
// with "local-", so no lookup by ID can give it bundled metadata, a lifecycle
// or the weight of a device type rule.
//
// Every match is a suggestion. This package accepts nothing, assesses no support
// and reads neither the inventory nor the network. The projection of
// internal/identity decides what becomes of a suggestion.
package evidencerules

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"
	"sync"

	"go.yaml.in/yaml/v3"

	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

//go:embed rules/*.yaml shared/*.yaml
var bundledRules embed.FS

// Source is the owner of a definition.
type Source string

const (
	SourceBundled       Source = "bundled"
	SourceAdministrator Source = "administrator"
	SourcePrivate       Source = "private"
)

// LocalPrefix starts every ID that an installation assigns itself. No bundled
// product uses it, so an upgrade cannot collide with a local product.
const LocalPrefix = "local-"

// SharedKind says why evidence cannot tell products apart.
type SharedKind string

const (
	SharedPlatform SharedKind = "platform"
	SharedGeneric  SharedKind = "generic" // such as the banner of a common service
)

// Shared describes a platform or generic text that many products have in common.
// Evidence of it is reported on its own and never suggests a product.
type Shared struct {
	ID       string     `json:"id" yaml:"id" validate:"required"`
	Kind     SharedKind `json:"kind" yaml:"kind" validate:"required"`
	Name     string     `json:"name" yaml:"name" validate:"required"`
	Source   Source     `json:"source" yaml:"-" validate:"required"`
	Products []string   `json:"products" yaml:"products" validate:"required"` // known to use it
}

// ProductEntry is a product that rules can suggest.
type ProductEntry struct {
	Product productcatalog.Product `json:"product" validate:"required"`
	Source  Source                 `json:"source" validate:"required"`
	// Models are the choices of a local product. A selected one is a private
	// label of this product, never a bundled model.
	Models []string `json:"models,omitempty"`
	// Version covers the product, its models and its rules in this package. An
	// override names the version it was written for. It does not cover how
	// internal/identity recognizes the product or its device hints, which an
	// override leaves alone.
	Version string `json:"version" validate:"required"`
	// OverriddenBy is the owner of the local product that takes the place of the
	// suggestions for this one.
	OverriddenBy Source `json:"overridden_by,omitempty"`
}

// definition is one validated rule file or local entry. It suggests a product,
// or it describes shared evidence.
type definition struct {
	id        string // the entry, or the product or shared evidence of a bundled file
	source    Source
	productID string
	product   *productcatalog.Product // defined by this entry
	models    []string
	platforms []string // that the product uses
	overrides string
	shared    *Shared
	rules     []compiledRule
	table     *compiledModelTable
}

// Catalog is an immutable set of products and rules.
type Catalog struct {
	bundle      *bundle
	products    map[string]ProductEntry
	definitions []definition
	rulesHash   string
	localCodes  map[string][]localCodeRecognition
}

// bundle is the reviewed part of a catalog.
type bundle struct {
	products    []productcatalog.Product
	entries     map[string]ProductEntry
	names       productcatalog.Names
	modelNames  map[familyModel]string
	definitions []definition
	version     string
	catalog     *Catalog // without local rules
}

var loadBundle = sync.OnceValues(func() (*bundle, error) {
	scoped, err := identity.DefaultCatalog()
	if err != nil {
		return nil, err
	}
	return newBundle(scoped.Products(), bundledRules)
})

// LoadBundled returns the reviewed rules without any local ones.
func LoadBundled() (*Catalog, error) {
	b, err := loadBundle()
	if err != nil {
		return nil, fmt.Errorf("load bundled evidence rules: %w", err)
	}
	return b.catalog, nil
}

type ruleFile struct {
	Target     string `yaml:"target"`
	Provenance string `yaml:"provenance"`
	Rules      []Rule `yaml:"rules"`
}

type sharedFile struct {
	Shared     `yaml:",inline"`
	Provenance string `yaml:"provenance"`
	Rules      []Rule `yaml:"rules"`
}

func newBundle(products []productcatalog.Product, rules fs.FS) (*bundle, error) {
	b, err := bundleOf(products)
	if err != nil {
		return nil, err
	}
	files, err := fs.Glob(rules, "*/*.yaml")
	if err != nil {
		return nil, err
	}
	for _, name := range files {
		data, err := fs.ReadFile(rules, name)
		if err != nil {
			return nil, err
		}
		def, err := b.decodeFile(name, data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		b.definitions = append(b.definitions, def)
	}
	b.complete()
	return b, nil
}

type familyModel struct{ family, name string }

func bundleOf(products []productcatalog.Product) (*bundle, error) {
	b := &bundle{
		products: products, entries: make(map[string]ProductEntry, len(products)), names: make(productcatalog.Names),
		modelNames: make(map[familyModel]string),
	}
	for i := range products {
		if strings.HasPrefix(products[i].ID, LocalPrefix) {
			return nil, fmt.Errorf("bundled product %q uses the local prefix", products[i].ID)
		}
		b.entries[products[i].ID] = ProductEntry{Product: products[i], Source: SourceBundled}
		b.names.Add(&products[i])
		if p := &products[i]; p.Model != "" && p.Relations.Parent != "" {
			b.modelNames[familyModel{p.Relations.Parent, strings.ToLower(p.Name)}] = p.ID
		}
	}
	return b, nil
}

func (b *bundle) decodeFile(name string, data []byte) (definition, error) {
	var def definition
	var rules []Rule
	var provenance string
	switch path.Dir(name) {
	case "rules":
		var file ruleFile
		if err := decodeYAML(data, &file); err != nil {
			return def, err
		}
		if _, ok := b.entries[file.Target]; !ok {
			return def, fmt.Errorf("target %q is not in the product catalog", file.Target)
		}
		def = definition{id: file.Target, productID: file.Target}
		rules, provenance = file.Rules, file.Provenance
	case "shared":
		var file sharedFile
		if err := decodeYAML(data, &file); err != nil {
			return def, err
		}
		for _, id := range file.Products {
			if _, ok := b.entries[id]; !ok {
				return def, fmt.Errorf("product %q is not in the product catalog", id)
			}
		}
		if file.Name == "" || file.Kind != SharedPlatform && file.Kind != SharedGeneric {
			return def, errors.New("shared evidence requires a name and a kind")
		}
		def = definition{id: file.ID, shared: &file.Shared}
		def.shared.Source = SourceBundled
		rules, provenance = file.Rules, file.Provenance
	default:
		return def, errors.New("expected a file in rules or shared")
	}
	if path.Base(name) != def.id+".yaml" {
		return def, errors.New("the file name must match the ID")
	}
	if strings.TrimSpace(provenance) == "" || len(rules) == 0 {
		return def, errors.New("provenance and at least one rule are required")
	}
	def.source = SourceBundled
	compiled, err := compileRules(rules, SourceBundled, def.shared != nil)
	def.rules = compiled
	return def, err
}

// complete derives the versions and the catalog from the definitions.
func (b *bundle) complete() {
	rules := make(map[string][]Rule)
	for i := range b.definitions {
		if def := &b.definitions[i]; def.productID != "" {
			rules[def.productID] = plainRules(def.rules)
		}
	}
	versions := make([]string, 0, len(b.entries))
	for _, id := range slices.Sorted(maps.Keys(b.entries)) {
		entry := b.entries[id]
		entry.Version = digestJSON(entry.Product, rules[id])
		b.entries[id] = entry
		versions = append(versions, entry.Version)
	}
	b.catalog = newCatalog(b, nil)
	b.version = digestJSON(versions, b.catalog.rulesHash)
}

// newCatalog adds validated local definitions to the bundle.
func newCatalog(b *bundle, local []definition) *Catalog {
	c := &Catalog{bundle: b, products: maps.Clone(b.entries)}
	for i := range local {
		def := &local[i]
		if def.product != nil {
			c.products[def.productID] = ProductEntry{
				Product: *def.product, Source: def.source, Models: def.models,
				Version: digestJSON(def.product, def.models, plainRules(def.rules)),
			}
		}
		if def.table != nil {
			c.indexLocalCodes(def.table)
			for _, model := range def.table.models {
				c.products[model.ID] = ProductEntry{
					Product: *model, Source: def.source, Version: digestJSON(model),
				}
			}
		}
		if def.overrides != "" {
			replaced := c.products[def.overrides]
			replaced.OverriddenBy = def.source
			c.products[def.overrides] = replaced
		}
	}
	c.definitions = slices.DeleteFunc(slices.Concat(b.definitions, local), func(def definition) bool {
		return def.source == SourceBundled && c.products[def.productID].OverriddenBy != ""
	})
	c.rulesHash = c.hashRules()
	return c
}

// Product returns a bundled or local product.
func (c *Catalog) Product(id string) (ProductEntry, bool) {
	entry, ok := c.products[id]
	return detachEntry(entry), ok
}

// Products lists all products by ID.
func (c *Catalog) Products() []ProductEntry {
	entries := make([]ProductEntry, 0, len(c.products))
	for _, id := range slices.Sorted(maps.Keys(c.products)) {
		entries = append(entries, detachEntry(c.products[id]))
	}
	return entries
}

func detachEntry(entry ProductEntry) ProductEntry {
	entry.Models = slices.Clone(entry.Models)
	entry.Product.Aliases = slices.Clone(entry.Product.Aliases)
	entry.Product.Relations.ShipsWith = slices.Clone(entry.Product.Relations.ShipsWith)
	entry.Product.Relations.RunsOn = slices.Clone(entry.Product.Relations.RunsOn)
	return entry
}

// BundledRules returns only the reviewed text rules for this product, even
// when a local override suppresses their suggestions.
func (c *Catalog) BundledRules(id string) []Rule {
	for i := range c.bundle.definitions {
		def := &c.bundle.definitions[i]
		if def.productID == id && def.shared == nil {
			return plainRules(def.rules)
		}
	}
	return []Rule{}
}

// BundledRevision covers both the reviewed rules and the product metadata.
func (c *Catalog) BundledRevision() string { return c.bundle.version }

// RulesHash identifies the effective rules, the kind of product or shared text
// that they stand for and the platform links. Names and other metadata don't
// count.
func (c *Catalog) RulesHash() string { return c.rulesHash }

func (c *Catalog) hashRules() string {
	type group struct {
		Source      Source
		ID          string
		Target      string
		Kind        productcatalog.Kind
		Platforms   []string
		Shared      SharedKind
		Products    []string
		Rules       []Rule
		Table       *productcatalog.ModelCodeTable `json:",omitempty"`
		TableSignal Signal                         `json:",omitempty"`
	}
	groups := make([]group, 0, len(c.definitions))
	for i := range c.definitions {
		def := &c.definitions[i]
		g := group{
			Source: def.source, ID: def.id, Target: def.productID, Kind: c.products[def.productID].Product.Kind,
			Platforms: def.platforms, Rules: plainRules(def.rules),
		}
		if def.table != nil {
			g.Table, g.TableSignal = &def.table.Table, def.table.Signal
		}
		if def.shared != nil {
			g.Shared, g.Products = def.shared.Kind, def.shared.Products
		}
		groups = append(groups, g)
	}
	slices.SortFunc(groups, func(a, b group) int {
		return cmp.Or(cmp.Compare(a.Source, b.Source), cmp.Compare(a.Target, b.Target), cmp.Compare(a.ID, b.ID))
	})
	return digestJSON(groups)
}

// digestJSON hashes values that always encode.
func digestJSON(values ...any) string {
	h := sha256.New()
	encoder := json.NewEncoder(h)
	for _, value := range values {
		if err := encoder.Encode(value); err != nil {
			panic(fmt.Errorf("encode rule data: %w", err))
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func decodeYAML(data []byte, target any) error {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("decode YAML: %w", err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return errors.New("expected one YAML document")
	}
	return nil
}
