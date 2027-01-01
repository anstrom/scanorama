package identity

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"sync"

	"go.yaml.in/yaml/v3"

	"github.com/anstrom/scanorama/internal/productcatalog"
)

//go:embed assets/catalog assets/rules.yaml assets/ubuntu-ssh.yaml
var bundled embed.FS

// Catalog keeps a validated set of recognition rules alongside its product
// targets. Neither loading nor matching consults inventory or external services.
type Catalog struct {
	products  []productcatalog.Product
	byID      map[string]*productcatalog.Product
	rules     []recognitionRule
	revision  string
	ubuntuSSH map[string]string
}

var builtIn = sync.OnceValues(func() (*Catalog, error) {
	products, err := CatalogFiles()
	if err != nil {
		return nil, err
	}
	rules, err := bundled.ReadFile("assets/rules.yaml")
	if err != nil {
		return nil, err
	}
	catalog, err := loadRecognitionCatalog(products, rules)
	if err != nil {
		return nil, err
	}
	packages, err := bundled.ReadFile("assets/ubuntu-ssh.yaml")
	if err != nil {
		return nil, err
	}
	if err := yaml.Unmarshal(packages, &catalog.ubuntuSSH); err != nil {
		return nil, fmt.Errorf("load Ubuntu SSH packages: %w", err)
	}
	hash := sha256.New()
	_, _ = io.WriteString(hash, catalog.revision)
	encoder := json.NewEncoder(hash)
	if err := encoder.Encode(catalog.ubuntuSSH); err != nil {
		return nil, fmt.Errorf("hash Ubuntu SSH packages: %w", err)
	}
	if err := encoder.Encode(ignoredNmapProducts()); err != nil {
		return nil, fmt.Errorf("hash ignored nmap products: %w", err)
	}
	catalog.revision = hex.EncodeToString(hash.Sum(nil))
	return catalog, nil
})

// CatalogFiles returns the bundled product files, for checking a public
// contribution against the exact originals.
func CatalogFiles() (fs.FS, error) { return fs.Sub(bundled, "assets/catalog") }

// DefaultCatalog returns the immutable, process-wide bundled catalog.
func DefaultCatalog() (*Catalog, error) {
	return builtIn()
}

func loadRecognitionCatalog(root fs.FS, data []byte) (*Catalog, error) {
	products, err := productcatalog.Load(root)
	if err != nil {
		return nil, fmt.Errorf("load identity catalog: %w", err)
	}
	rules, err := decodeRecognitionRules(data, products)
	if err != nil {
		return nil, fmt.Errorf("load identity rules: %w", err)
	}
	// Hash the decoded inputs in deterministic order, including bindings and
	// parent relationships. Whitespace and YAML comments do not affect the run.
	h := sha256.New()
	encoder := json.NewEncoder(h)
	if err := encoder.Encode(products); err != nil {
		return nil, err
	}
	if err := encoder.Encode(rules); err != nil {
		return nil, err
	}
	byID := make(map[string]*productcatalog.Product, len(products))
	for i := range products {
		byID[products[i].ID] = &products[i]
	}
	return &Catalog{products: products, byID: byID, rules: rules, revision: hex.EncodeToString(h.Sum(nil))}, nil
}

// Revision identifies the combined catalog and recognition snapshot.
func (c *Catalog) Revision() string { return c.revision }

// Product returns a detached copy of the product with the specified ID.
func (c *Catalog) Product(id string) (productcatalog.Product, bool) {
	p, ok := c.byID[id]
	if !ok {
		return productcatalog.Product{}, false
	}
	product := *p
	detachProduct(&product)
	return product, true
}

// Products returns a detached copy in canonical file order.
func (c *Catalog) Products() []productcatalog.Product {
	products := slices.Clone(c.products)
	for i := range products {
		detachProduct(&products[i])
	}
	return products
}

// ProductRule describes how a structured observation identifies one product.
// Only the release bindings of that product are included.
type ProductRule struct {
	Scope       string `json:"scope" validate:"required"`
	Signal      string `json:"signal" validate:"required"`
	Field       string `json:"field" validate:"required"`
	Exact       string `json:"exact" validate:"required"`
	Component   string `json:"component,omitempty"`
	VersionFrom string `json:"version_from,omitempty"`
	EditionFrom string `json:"edition_from,omitempty"`
	BuildFrom   string `json:"build_from,omitempty"`
}

// ProductRules lists the public structured matches for a catalog product.
func (c *Catalog) ProductRules(id string) []ProductRule {
	rules := make([]ProductRule, 0)
	for i := range c.rules {
		r := &c.rules[i]
		for _, out := range r.Outputs {
			if out.Product == id {
				rules = append(rules, ProductRule{
					Scope: r.Scope, Signal: r.Signal, Field: r.Match.Field, Exact: r.Match.Exact,
					Component: out.Component, VersionFrom: out.VersionFrom,
					EditionFrom: out.EditionFrom, BuildFrom: out.BuildFrom,
				})
			}
		}
	}
	return rules
}

func detachProduct(p *productcatalog.Product) {
	p.Aliases = slices.Clone(p.Aliases)
	p.Relations.ShipsWith = slices.Clone(p.Relations.ShipsWith)
	p.Relations.RunsOn = slices.Clone(p.Relations.RunsOn)
}
