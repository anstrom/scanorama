package products

import "slices"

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
}

// Summary projects the same immutable catalog for the API and documentation.
func (c *Catalog) Summary() Summary {
	defs := c.definitions
	result := Summary{SchemaVersion: SchemaVersion, CatalogVersion: c.RulesHash(),
		Products: make([]SupportedProduct, 0, len(defs))}
	ids := SupportedCapabilityIDs()
	for i := range defs {
		d := &defs[i]
		row := SupportedProduct{ID: d.ID, Name: d.Name, Kind: d.Kind, Manufacturer: d.Manufacturer,
			Aliases: append([]string{}, d.Aliases...),
			Signals: make([]string, 0, len(d.Rules)), Capabilities: []string{}}
		for _, rule := range d.Rules {
			row.Signals = append(row.Signals, rule.Signal)
		}
		slices.Sort(row.Signals)
		row.Signals = slices.Compact(row.Signals)
		for _, id := range ids {
			if capability, ok := LookupCapability(id); ok && slices.Contains(row.Signals, capability.Signal) {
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
		Candidates: signalMatches(names, result.ProductCandidates),
		Platforms:  signalMatches(names, result.PlatformMatches)}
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
