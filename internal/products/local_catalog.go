package products

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Source identifies the owner of an effective definition.
type Source string

const (
	SourceEmbedded Source = "embedded"
	SourceAdmin    Source = "administrator"
	SourcePrivate  Source = "private"
)

// Override authorizes full replacement of one exact embedded definition.
type Override struct {
	TargetID      string `json:"target_id"`
	TargetVersion string `json:"target_version"`
}

// LocalRule pairs portable v1 YAML with local storage metadata. Private rule
// IDs use the local- namespace, including when the YAML replaces a built-in.
type LocalRule struct {
	ID       string    `json:"id"`
	YAML     string    `json:"yaml"`
	Override *Override `json:"override,omitempty"`
	Disabled bool      `json:"disabled,omitempty"`
}

// Equal reports whether both rules have the same content and state.
func (r *LocalRule) Equal(other *LocalRule) bool {
	if r.ID != other.ID || r.YAML != other.YAML || r.Disabled != other.Disabled {
		return false
	}
	if r.Override == nil || other.Override == nil {
		return r.Override == other.Override
	}
	return *r.Override == *other.Override
}

// CatalogEntry describes the effective source and version of a definition.
type CatalogEntry struct {
	Source  Source
	Version string
}

// Diagnostic reports a local conflict, recovery action, or intentional shadow.
type Diagnostic struct {
	Source   Source
	Message  string
	Recovery string
	reason   string
	// layer marks a whole layer that was rejected, not a single rule.
	layer bool
}

type sourcedDefinition struct {
	definition Definition
	entry      CatalogEntry
}

type catalogLayer map[string]sourcedDefinition

func embeddedLayer() (catalogLayer, error) {
	catalog, err := LoadEmbedded()
	if err != nil {
		return nil, err
	}
	layer := make(catalogLayer, len(catalog.definitions))
	for i := range catalog.definitions {
		definition := &catalog.definitions[i]
		entry, err := entryFor(definition, SourceEmbedded)
		if err != nil {
			return nil, err
		}
		layer[definition.ID] = sourcedDefinition{definition: *definition, entry: entry}
	}
	return layer, nil
}

func entryFor(definition *Definition, source Source) (CatalogEntry, error) {
	data, err := json.Marshal(definition)
	if err != nil {
		return CatalogEntry{}, fmt.Errorf("encode definition %q: %w", definition.ID, err)
	}
	return CatalogEntry{Source: source, Version: digest(data)}, nil
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Only an unchanged stored rule may be suspended without decoding its YAML.
// This lets an operator retain unsupported definitions across upgrades.
func canRetainDisabled(rule *LocalRule, source Source, prior LocalRule) bool {
	if !rule.Disabled || source != SourcePrivate {
		return false
	}
	if !localIDPattern.MatchString(rule.ID) ||
		prior.ID != rule.ID || prior.YAML != rule.YAML {
		return false
	}
	if rule.Override == nil || prior.Override == nil {
		return rule.Override == prior.Override
	}
	return *rule.Override == *prior.Override
}

// rejectedRule is a local rule that cannot take effect, and why.
type rejectedRule struct {
	rule LocalRule
	err  error
}

// layerResult is a catalog with one local layer applied. The rejected rules
// have no effect on it.
type layerResult struct {
	layer    catalogLayer
	rejected []rejectedRule
}

// applyLayer adds the rules that can take effect to base and reports the rest.
// The stored rules decide which disabled rules canRetainDisabled may keep.
func applyLayer(base catalogLayer, rules []LocalRule, source Source, stored []LocalRule) layerResult {
	prior := make(map[string]LocalRule, len(stored))
	for _, rule := range stored {
		prior[rule.ID] = rule
	}
	combined := maps.Clone(base)
	seen := make(map[string]bool)
	owners := make(map[string]*LocalRule)
	var rejected []rejectedRule
	for i := range rules {
		rule := &rules[i]
		if seen[rule.ID] {
			err := &ruleConflict{rule.ID, "duplicate rule ID", errors.New("duplicate local rule ID")}
			rejected = append(rejected, rejectedRule{*rule, err})
			continue
		}
		seen[rule.ID] = true
		if canRetainDisabled(rule, source, prior[rule.ID]) {
			continue
		}
		item, err := resolveRule(base, combined, rule, source)
		if err != nil {
			rejected = append(rejected, rejectedRule{*rule, err})
			continue
		}
		if !rule.Disabled {
			combined[item.definition.ID] = item
			owners[item.definition.ID] = rule
		}
	}
	return layerResult{combined, append(rejected, dropBrokenReferences(base, combined, owners)...)}
}

// resolveRule validates one local rule against the definitions applied so far.
func resolveRule(base, combined catalogLayer, rule *LocalRule, source Source) (sourcedDefinition, error) {
	definition, err := localDefinition(rule, source)
	if err != nil {
		return sourcedDefinition{}, definitionConflict(rule, err)
	}
	if rule.Disabled && source != SourcePrivate {
		return sourcedDefinition{}, fmt.Errorf("only private rules can be disabled: %q", rule.ID)
	}
	if existing, ok := base[rule.ID]; source == SourcePrivate && ok && existing.entry.Source == SourceAdmin {
		return sourcedDefinition{}, &ruleConflict{
			rule.ID, "ID conflicts with an administrator rule",
			errors.New("collides with an administrator definition"),
		}
	}
	current, exists := combined[definition.ID]
	if err := checkOverride(rule, &definition, current, exists); err != nil {
		return sourcedDefinition{}, overrideConflict(rule, err)
	}
	entry, err := entryFor(&definition, source)
	if err != nil {
		return sourcedDefinition{}, err
	}
	return sourcedDefinition{definition: definition, entry: entry}, nil
}

// dropBrokenReferences takes out the local products whose platforms are not in
// the layer, for example because the rule that defines one was rejected. An
// override gives way to the definition it replaced. Only products reference
// other definitions, so dropping one cannot break another.
func dropBrokenReferences(base, combined catalogLayer, owners map[string]*LocalRule) []rejectedRule {
	var rejected []rejectedRule
	for _, id := range slices.Sorted(maps.Keys(owners)) {
		platforms := combined[id].definition.Platforms
		missing := slices.IndexFunc(platforms, func(platform string) bool {
			return combined[platform].definition.Kind != KindPlatform
		})
		if missing < 0 {
			continue
		}
		rejected = append(rejected, rejectedRule{*owners[id], &ruleConflict{
			owners[id].ID, "references a platform that is not available",
			fmt.Errorf("platform %q must reference an existing platform", platforms[missing]),
		}})
		if original, ok := base[id]; ok {
			combined[id] = original
		} else {
			delete(combined, id)
		}
	}
	return rejected
}

// overrideNotices reports the embedded definitions a local layer replaces.
func (l catalogLayer) overrideNotices(base catalogLayer, source Source) []Diagnostic {
	notices := make([]Diagnostic, 0)
	for _, id := range slices.Sorted(maps.Keys(l)) {
		if _, replaced := base[id]; replaced && l[id].entry.Source == source {
			notices = append(notices, Diagnostic{
				Source: source, Message: fmt.Sprintf("explicit override shadows embedded definition %q", id),
			})
		}
	}
	return notices
}

func localDefinition(rule *LocalRule, source Source) (Definition, error) {
	definition, err := decodeDefinition([]byte(rule.YAML))
	if err != nil {
		return Definition{}, err
	}
	if err := validateValues(&definition); err != nil {
		return Definition{}, err
	}
	if source == SourcePrivate {
		suffix, namespaced := strings.CutPrefix(rule.ID, "local-")
		if !namespaced || suffix == "" || (rule.Override == nil && rule.ID != definition.ID) {
			return Definition{}, fmt.Errorf("private rule ID must use local- namespace and match the added definition")
		}
		if !localIDPattern.MatchString(rule.ID) {
			return Definition{}, fmt.Errorf("private rule ID must be a lowercase hyphenated identifier")
		}
		if slices.ContainsFunc(definition.Rules, func(r Rule) bool { return !matchesStoredToken(r) }) {
			return Definition{}, errUnmatchableSignal
		}
	} else if rule.ID != definition.ID {
		return Definition{}, fmt.Errorf("administrator rule ID must match its definition ID")
	}
	slices.SortFunc(definition.Rules, compareRules)
	return definition, nil
}

func checkOverride(rule *LocalRule, definition *Definition, current sourcedDefinition, exists bool) error {
	if rule.Override == nil {
		if exists {
			return fmt.Errorf("definition ID %q collides with %s source", definition.ID, current.entry.Source)
		}
		return nil
	}
	if rule.Override.TargetID != definition.ID || !exists {
		return fmt.Errorf("override must target an existing embedded definition with the same ID")
	}
	if current.entry.Source != SourceEmbedded {
		return fmt.Errorf("override target %q is protected by %s source", definition.ID, current.entry.Source)
	}
	if current.definition.Kind != definition.Kind || current.entry.Version != rule.Override.TargetVersion {
		return fmt.Errorf("embedded override target %q changed; review and pin its new version", definition.ID)
	}
	return nil
}

func (l catalogLayer) catalog() (*Catalog, map[string]CatalogEntry, error) {
	definitions := make([]Definition, 0, len(l))
	entries := make(map[string]CatalogEntry, len(l))
	sources := make(map[string]Source, len(l))
	for id := range l {
		item := l[id]
		definitions = append(definitions, item.definition)
		entries[id] = item.entry
		sources[id] = item.entry.Source
	}
	slices.SortFunc(definitions, func(a, b Definition) int {
		return cmp.Compare(a.canonicalPath(), b.canonicalPath())
	})
	catalog, err := buildCatalog(definitions, sources)
	return catalog, entries, err
}
