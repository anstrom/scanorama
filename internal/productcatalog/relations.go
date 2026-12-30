package productcatalog

import "fmt"

// Relations describe catalog knowledge. They never imply an installation.
type Relations struct {
	Parent    string   `yaml:"parent,omitempty" json:"parent,omitempty"`
	ShipsWith []string `yaml:"ships_with,omitempty" json:"ships_with,omitempty"`
	RunsOn    []string `yaml:"runs_on,omitempty" json:"runs_on,omitempty"`
}

func checkReferences(products []Product, kinds map[string]Kind) error {
	vendors := make(map[string]string)
	for i := range products {
		vendors[products[i].ID] = products[i].Vendor
	}
	parents := make(map[string]string)
	for i := range products {
		p := &products[i]
		if p.OSProduct != "" && (p.Kind != Hardware || kinds[p.OSProduct] != OS) {
			return fmt.Errorf("%s: os_product %q must link hardware to an existing OS product", p.Path(), p.OSProduct)
		}
		if parent := p.Relations.Parent; parent != "" {
			if kinds[parent] != p.Kind {
				return fmt.Errorf("%s: relations.parent %q must name an existing %s product", p.Path(), parent, p.Kind)
			}
			if p.Kind == Hardware && p.Vendor != vendors[parent] {
				return fmt.Errorf("%s: hardware parent %q has a different vendor", p.Path(), parent)
			}
			parents[p.ID] = parent
		}
		for _, group := range []struct {
			name string
			ids  []string
		}{{"ships_with", p.Relations.ShipsWith}, {"runs_on", p.Relations.RunsOn}} {
			for j, id := range group.ids {
				if _, ok := kinds[id]; !ok || id == p.ID {
					return fmt.Errorf("%s: relations.%s[%d] %q must name another product", p.Path(), group.name, j, id)
				}
			}
		}
	}
	return checkParentCycles(products, parents)
}

func checkParentCycles(products []Product, parents map[string]string) error {
	// Only parents form a hierarchy. A device can ship with an OS that
	// in turn runs on the same device.
	done := make(map[string]bool)
	for i := range products {
		id := products[i].ID
		var path []string
		for id != "" && !done[id] {
			done[id] = true
			path = append(path, id)
			id = parents[id]
		}
		for _, ancestor := range path {
			if id == ancestor {
				return fmt.Errorf("%s: relations.parent cycle through %q", products[i].Path(), id)
			}
		}
	}
	return nil
}
