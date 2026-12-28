package products

import (
	"slices"
	"time"

	"github.com/anstrom/scanorama/internal/capability"
)

// Summary contains only descriptive catalog fields, never observations or patterns.
type Summary struct {
	SchemaVersion  int                `json:"schema_version" validate:"required"`
	CatalogVersion string             `json:"catalog_version" validate:"required"`
	Products       []SupportedProduct `json:"products" validate:"required"`
}

// SupportedProduct describes one product, platform or generic pack.
type SupportedProduct struct {
	ID           string   `json:"id" validate:"required"`
	Name         string   `json:"name" validate:"required"`
	Kind         Kind     `json:"kind" validate:"required"`
	Manufacturer string   `json:"manufacturer" validate:"required"`
	Aliases      []string `json:"aliases" validate:"required"`
	Signals      []string `json:"signals" validate:"required"`
	Capabilities []string `json:"capabilities" validate:"required"`
	// Models are suggestions for an operator confirming the product.
	Models []string `json:"models,omitempty"`
}

// Summary projects the same immutable catalog for the API and documentation.
func (c *Catalog) Summary() Summary {
	defs := c.definitions
	result := Summary{SchemaVersion: SchemaVersion, CatalogVersion: c.RulesHash(),
		Products: make([]SupportedProduct, 0, len(defs))}
	ids := capability.IDs()
	for i := range defs {
		d := &defs[i]
		row := SupportedProduct{ID: d.ID, Name: d.Name, Kind: d.Kind, Manufacturer: d.Manufacturer,
			Aliases: append([]string{}, d.Aliases...), Models: slices.Clone(d.Models),
			Signals: make([]string, 0, len(d.Rules)), Capabilities: []string{}}
		for _, rule := range d.Rules {
			row.Signals = append(row.Signals, rule.Signal)
		}
		slices.Sort(row.Signals)
		row.Signals = slices.Compact(row.Signals)
		for _, id := range ids {
			if output, ok := capability.Lookup(id); ok && slices.Contains(row.Signals, output.Signal) {
				row.Capabilities = append(row.Capabilities, id)
			}
		}
		result.Products = append(result.Products, row)
	}
	return result
}

// HostMatches deliberately excludes raw observations and rule definitions.
type HostMatches struct {
	ProductID  string        `json:"product_id" validate:"required"`
	Ambiguous  bool          `json:"ambiguous" validate:"required"`
	Candidates []SignalMatch `json:"candidates" validate:"required"`
	Platforms  []SignalMatch `json:"platforms" validate:"required"`
	// PlatformCandidates lists products the catalog associates with a matched
	// platform while no product is resolved. They carry no evidence of their own.
	PlatformCandidates []ProductRef `json:"platform_candidates" validate:"required"`
	// UserProduct is what a user says the host is, absent until they answer.
	// It never changes the fields above.
	UserProduct *UserProduct `json:"user_product,omitempty"`
}

// UserProduct is a user-supplied answer about a host's product. ProductID,
// ProductName and Manufacturer are empty unless Status is "confirmed"; the
// names are also empty when the catalog no longer has the product.
type UserProduct struct {
	Status       string     `json:"status" enums:"confirmed,none,unknown" validate:"required"`
	ProductID    string     `json:"product_id" validate:"required"`
	ProductName  string     `json:"product_name" validate:"required"`
	Manufacturer string     `json:"manufacturer" validate:"required"`
	Reason       string     `json:"reason" validate:"required"`
	ConfirmedAt  *time.Time `json:"confirmed_at,omitempty"`
	// Model is the model supplied by the user when confirming the product.
	Model string `json:"model,omitempty" maxLength:"120"`
}

// ProductRef names a product that references a matched platform.
type ProductRef struct {
	ID           string   `json:"id" validate:"required"`
	Name         string   `json:"name" validate:"required"`
	Manufacturer string   `json:"manufacturer" validate:"required"`
	Platforms    []string `json:"platforms" validate:"required"`
}

// SignalMatch identifies the types of evidence for one candidate.
type SignalMatch struct {
	ID      string   `json:"id" validate:"required"`
	Name    string   `json:"name" validate:"required"`
	Signals []string `json:"signals" validate:"required"`
}

// MatchSummary evaluates only the supplied host's observations.
func (c *Catalog) MatchSummary(signals Signals) HostMatches {
	result := c.Evaluate(signals)
	names := make(map[string]string, len(c.definitions))
	for i := range c.definitions {
		d := &c.definitions[i]
		names[d.ID] = d.Name
	}
	return HostMatches{ProductID: result.ProductID, Ambiguous: result.Ambiguous,
		Candidates:         signalMatches(names, result.ProductCandidates),
		Platforms:          signalMatches(names, result.PlatformMatches),
		PlatformCandidates: c.platformCandidates(&result)}
}

// platformCandidates lists products that reference a matched platform when no
// product is resolved. Products already backed by their own evidence are
// reported as candidates and left out here.
func (c *Catalog) platformCandidates(result *Evaluation) []ProductRef {
	refs := make([]ProductRef, 0)
	if result.ProductID != "" || len(result.PlatformMatches) == 0 {
		return refs
	}
	matched := make(map[string]bool, len(result.PlatformMatches))
	for _, m := range result.PlatformMatches {
		matched[m.ID] = true
	}
	evidenced := make(map[string]bool, len(result.ProductCandidates))
	for _, m := range result.ProductCandidates {
		evidenced[m.ID] = true
	}
	for i := range c.definitions {
		d := &c.definitions[i]
		if d.Kind != KindProduct || evidenced[d.ID] {
			continue
		}
		via := make([]string, 0, len(d.Platforms))
		for _, id := range d.Platforms {
			if matched[id] {
				via = append(via, id)
			}
		}
		if len(via) > 0 {
			refs = append(refs, ProductRef{ID: d.ID, Name: d.Name, Manufacturer: d.Manufacturer, Platforms: via})
		}
	}
	return refs
}

// FindProduct returns the product with this ID. Platforms and generic packs
// are not products.
func (c *Catalog) FindProduct(id string) (ProductRef, bool) {
	for i := range c.definitions {
		d := &c.definitions[i]
		if d.ID == id && d.Kind == KindProduct {
			return ProductRef{ID: d.ID, Name: d.Name, Manufacturer: d.Manufacturer,
				Platforms: append([]string{}, d.Platforms...)}, true
		}
	}
	return ProductRef{}, false
}

func signalMatches(names map[string]string, matches []Match) []SignalMatch {
	rows := make([]SignalMatch, 0, len(matches))
	for _, match := range matches {
		row := SignalMatch{ID: match.ID, Name: names[match.ID],
			Signals: make([]string, 0, len(match.Evidence))}
		for _, e := range match.Evidence {
			row.Signals = append(row.Signals, e.Rule.Signal)
		}
		slices.Sort(row.Signals)
		row.Signals = slices.Compact(row.Signals)
		rows = append(rows, row)
	}
	return rows
}
