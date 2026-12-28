package productcatalog

import (
	"fmt"
	"strings"
)

// Names can coincide across vendors. An alias must never redirect a
// canonical ID or shadow a name or another alias of the same kind.
func checkAliases(products []Product, kinds map[string]Kind) error {
	type key struct {
		kind Kind
		name string
	}
	names := make(map[key]string)
	for i := range products {
		p := &products[i]
		names[key{p.Kind, strings.ToLower(strings.TrimSpace(p.Name))}] = p.ID
	}
	for i := range products {
		p := &products[i]
		for _, alias := range p.Aliases {
			name := strings.ToLower(strings.TrimSpace(alias))
			k := key{p.Kind, name}
			if id := names[k]; id != "" {
				return fmt.Errorf("%s: alias %q conflicts with %q", p.Path(), alias, id)
			}
			if _, ok := kinds[name]; ok && name != p.ID {
				return fmt.Errorf("%s: alias %q shadows a product ID", p.Path(), alias)
			}
			names[k] = p.ID
		}
	}
	return nil
}
