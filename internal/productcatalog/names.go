package productcatalog

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
)

type nameKey struct {
	kind Kind // empty for IDs, and for aliases that could be taken for one
	name string
}

type nameOwner struct {
	id, vendor string
	alias      bool
}

// Names indexes the products of a catalog by name, alias and ID.
type Names map[nameKey][]nameOwner

// Add enters a product. It never changes what a clone of the index holds.
func (x Names) Add(p *Product) {
	put := func(key nameKey, alias bool) {
		x[key] = append(slices.Clip(x[key]), nameOwner{p.ID, foldName(p.Vendor), alias})
	}
	put(nameKey{name: p.ID}, false)
	put(nameKey{p.Kind, foldName(p.Name)}, false)
	for _, alias := range p.Aliases {
		put(nameKey{p.Kind, foldName(alias)}, true)
		put(nameKey{name: foldName(alias)}, true)
	}
}

// Conflict reports whether an alias would make a name ambiguous. Names can
// coincide across vendors, but an alias must never redirect an ID or shadow a
// name or another alias of the same kind. The product may share names with the
// one that it replaces, if any.
func (x Names) Conflict(p *Product, replaces string) bool {
	isAlias := func(o nameOwner) bool { return o.alias }
	isID := func(o nameOwner) bool { return !o.alias }
	other := func(o nameOwner) bool { return o.id != replaces }
	name := foldName(p.Name)
	if slices.ContainsFunc(x[nameKey{name: p.ID}], isAlias) ||
		slices.ContainsFunc(x[nameKey{p.Kind, name}], func(o nameOwner) bool { return isAlias(o) && other(o) }) {
		return true
	}
	own := []string{name}
	for _, alias := range p.Aliases {
		alias = foldName(alias)
		if slices.Contains(own, alias) || slices.ContainsFunc(x[nameKey{name: alias}], isID) ||
			slices.ContainsFunc(x[nameKey{p.Kind, alias}], other) {
			return true
		}
		own = append(own, alias)
	}
	return false
}

// Repeated reports whether the vendor already has another product of this name.
func (x Names) Repeated(p *Product, replaces string) bool {
	return slices.ContainsFunc(x[nameKey{p.Kind, foldName(p.Name)}], func(o nameOwner) bool {
		return o.id != replaces && o.vendor == foldName(p.Vendor)
	})
}

func checkNames(products []Product) error {
	names := make(Names)
	for i := range products {
		if names.Conflict(&products[i], "") {
			return fmt.Errorf("%s: a name or alias already belongs to another product", products[i].Path())
		}
		names.Add(&products[i])
	}
	return nil
}

func foldName(name string) string { return strings.ToLower(strings.TrimSpace(name)) }

// JoinedName is the form for recognizing other spellings of a name: its letters
// and digits, in lowercase.
func JoinedName(name string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, name)
}

// HasID reports whether a product already uses the ID.
func (x Names) HasID(id string) bool {
	return slices.ContainsFunc(x[nameKey{name: id}], func(o nameOwner) bool { return !o.alias })
}
