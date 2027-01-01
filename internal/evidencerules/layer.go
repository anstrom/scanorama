package evidencerules

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/anstrom/scanorama/internal/productcatalog"
)

// rejectedRule is a local entry that cannot take effect, and why.
type rejectedRule struct {
	rule LocalRule
	err  error
}

// layerResult is a list of local definitions with one layer applied. The
// rejected entries have no effect on it.
type layerResult struct {
	definitions []definition
	rejected    []rejectedRule
}

// Only an unchanged stored entry may be suspended without decoding its YAML.
// This lets an operator retain entries that this version cannot read, and switch
// off entries whose ID is malformed or used twice.
func canRetainDisabled(rule *LocalRule, source Source, stored []LocalRule) bool {
	return rule.Disabled && source == SourcePrivate && slices.ContainsFunc(stored, func(prior LocalRule) bool {
		prior.Disabled = true
		return prior.Equal(rule)
	})
}

// layerEntry is one entry while its layer is put together.
type layerEntry struct {
	rule    *LocalRule
	def     definition
	err     error // set once the entry cannot take effect
	applied bool

	broken, recovered bool // see rejectBroken and recoverBroken
}

func (e *layerEntry) reject(reason string, cause error) {
	if cause == nil {
		cause = errors.New(reason)
	}
	e.err = &ruleConflict{e.rule.ID, reason, cause}
}

// applyLayer adds the entries that can take effect to base, which holds the
// definitions of the layers above, and reports the rest. The stored entries
// decide which disabled ones canRetainDisabled may keep.
//
// Whether an entry refers to something missing only shows once all are applied.
// Without it, others may no longer conflict or be replaced, so it starts over.
func applyLayer(b *bundle, base []definition, rules []LocalRule, source Source, stored []LocalRule) layerResult {
	entries := b.decodeLayer(rules, source, stored)
	for {
		result := b.combine(base, entries)
		if !b.rejectBroken(entries, result.definitions) && !b.recoverBroken(entries, result.definitions) {
			return result
		}
	}
}

// decodeLayer checks each entry on its own.
func (b *bundle) decodeLayer(rules []LocalRule, source Source, stored []LocalRule) []layerEntry {
	entries := make([]layerEntry, 0, len(rules))
	seen := make(map[string]bool)
	for i := range rules {
		entry := layerEntry{rule: &rules[i]}
		duplicate := seen[entry.rule.ID]
		seen[entry.rule.ID] = true
		if canRetainDisabled(entry.rule, source, stored) {
			continue
		}
		var err error
		if duplicate {
			entry.reject("duplicate rule ID", nil)
		} else if entry.def, err = b.decodeEntry(entry.rule, source); err != nil {
			entry.reject(entryReason(err), err)
		} else if entry.rule.Disabled && source != SourcePrivate {
			entry.reject("only private rules can be disabled", nil)
		}
		entries = append(entries, entry)
	}
	return entries
}

// combine applies the entries in order, apart from those already rejected.
func (b *bundle) combine(base []definition, entries []layerEntry) layerResult {
	result := layerResult{definitions: slices.Clone(base)}
	names := maps.Clone(b.names)
	for i := range base {
		base[i].indexNames(names)
	}
	expressions := 0
	for i := range entries {
		// A conflict can disappear, so it is not kept in the entry.
		entry := entries[i]
		if entry.err == nil {
			if reason := b.conflict(&entry.def, entry.rule, base, result.definitions, names); reason != "" {
				entry.reject(reason, nil)
			} else if err := entry.def.modelNameConflict(names, b.modelNames); err != nil {
				entry.reject(err.Error(), err)
			}
		}
		// Only the expressions that take effect cost time.
		count := entry.def.expressions()
		if entry.err == nil && !entry.rule.Disabled && count > 0 {
			if expressions+count > maxExpressions {
				entry.reject(errExpressions.Error(), errExpressions)
			} else {
				expressions += count
			}
		}
		entries[i].applied = entry.err == nil && !entry.rule.Disabled
		switch {
		case entry.err != nil:
			result.rejected = append(result.rejected, rejectedRule{*entry.rule, entry.err})
		case entries[i].applied:
			result.definitions = append(result.definitions, entry.def)
			entry.def.indexNames(names)
		}
	}
	return result
}

// conflict says why an entry cannot join the definitions applied so far. An
// administrator entry in base always wins.
func (b *bundle) conflict(
	def *definition, rule *LocalRule, base, applied []definition, names productcatalog.Names,
) string {
	if slices.ContainsFunc(base, func(other definition) bool { return other.id == def.id }) {
		return "ID conflicts with an administrator rule"
	}
	if p := def.product; p != nil && (names.HasID(p.ID) || names.Conflict(p, def.overrides) ||
		names.Repeated(p, def.overrides)) {
		return "a name or alias of the product already belongs to another product"
	}
	if rule.Override == nil {
		return ""
	}
	target, ok := b.entries[def.overrides]
	if !ok || target.Product.Kind != def.product.Kind || target.Version != rule.Override.TargetVersion {
		return "override target unavailable or changed, check its ID, kind and version"
	}
	if slices.ContainsFunc(base, func(other definition) bool {
		return other.overrides == def.overrides || other.productID == def.overrides
	}) {
		return "override target is protected by an administrator rule"
	}
	if slices.ContainsFunc(applied, func(other definition) bool { return other.overrides == def.overrides }) {
		return "another rule already overrides this product"
	}
	return ""
}

// rejectBroken rejects the applied entries that name a product or platform which
// is not available, for example because its entry was rejected. Only when there
// are none does an override count.
func (b *bundle) rejectBroken(entries []layerEntry, applied []definition) (found bool) {
	available := b.references(applied)
	for _, check := range []func(*definition) string{available.missing, available.replaced} {
		for i := range entries {
			if !entries[i].applied {
				continue
			}
			if reason := check(&entries[i].def); reason != "" {
				entries[i].reject(reason, nil)
				entries[i].broken, found = !entries[i].recovered, true
			}
		}
		if found {
			return true
		}
	}
	return false
}

// recoverBroken gives the entries that rejectBroken rejected another try when
// what they need is available after all: it conflicted with an entry that has been
// rejected since. Each gets one, so this ends.
func (b *bundle) recoverBroken(entries []layerEntry, applied []definition) (found bool) {
	available := b.references(applied)
	for i := range entries {
		e := &entries[i]
		if e.broken && available.missing(&e.def) == "" && available.replaced(&e.def) == "" {
			e.err, e.broken, e.recovered = nil, false, true
			found = true
		}
	}
	return found
}

// references holds what entries can refer to by ID.
type references struct{ products, platforms, overridden map[string]bool }

func (b *bundle) references(local []definition) references {
	found := references{make(map[string]bool), make(map[string]bool), make(map[string]bool)}
	for id := range b.entries {
		found.products[id] = true
	}
	for _, definitions := range [][]definition{b.definitions, local} {
		for i := range definitions {
			def := &definitions[i]
			if def.shared != nil {
				found.platforms[def.id] = def.shared.Kind == SharedPlatform
			}
			if def.product != nil {
				found.products[def.productID], found.overridden[def.overrides] = true, true
			}
			if def.table != nil {
				for _, model := range def.table.models {
					found.products[model.ID] = true
				}
			}
		}
	}
	return found
}

func (r *references) missing(def *definition) string {
	needed := []string{def.productID}
	if def.shared != nil {
		needed = def.shared.Products
	}
	if slices.ContainsFunc(needed, func(id string) bool { return !r.products[id] }) {
		return "references a product that is not available"
	}
	if slices.ContainsFunc(def.platforms, func(id string) bool { return !r.platforms[id] }) {
		return "references a platform that is not available"
	}
	return ""
}

func (r *references) replaced(def *definition) string {
	if def.shared == nil && def.product == nil && r.overridden[def.productID] {
		return "references a product that another rule overrides"
	}
	return ""
}

type ruleConflict struct {
	id, reason string
	cause      error
}

func (e *ruleConflict) Error() string { return fmt.Sprintf("local rule %q: %v", e.id, e.cause) }
func (e *ruleConflict) Unwrap() error { return e.cause }

// entryReason describes an invalid entry without quoting it.
func entryReason(err error) string {
	var table *RuleValidation
	if errors.As(err, &table) {
		return table.Error()
	}
	if reason := knownReason(err, errOldDefinition, errEntrySize, errLocalID, errEntryBody, errEntryRules,
		errModels, errPlatforms, errProductID, errProductFields, errOverrideBody, errUnmatchableSignal, errWeakSignal,
		errRuleLimits); reason != "" {
		return reason
	}
	return "invalid definition, check it against docs/LOCAL_RULES.md"
}

func knownReason(err error, known ...error) string {
	for _, reason := range known {
		if errors.Is(err, reason) {
			return reason.Error()
		}
	}
	return ""
}
