package identity

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"slices"
	"sync"

	"github.com/anstrom/scanorama/internal/productcatalog"
)

//go:embed assets/catalog assets/rules.yaml
var bundled embed.FS

// Catalog keeps a validated set of recognition rules alongside its product
// targets. Neither loading nor matching consults inventory or external services.
type Catalog struct {
	products []productcatalog.Product
	byID     map[string]*productcatalog.Product
	rules    []recognitionRule
	revision string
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
	return loadRecognitionCatalog(products, rules)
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

func detachProduct(p *productcatalog.Product) {
	p.Aliases = slices.Clone(p.Aliases)
	p.Relations.ShipsWith = slices.Clone(p.Relations.ShipsWith)
	p.Relations.RunsOn = slices.Clone(p.Relations.RunsOn)
}
