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

func applyLayer(
	base catalogLayer, rules []LocalRule, source Source, stored []LocalRule,
) (catalogLayer, []Diagnostic, error) {
	prior := make(map[string]LocalRule, len(stored))
	for _, rule := range stored {
		prior[rule.ID] = rule
	}
	combined := maps.Clone(base)
	seen := make(map[string]bool)
	diagnostics := make([]Diagnostic, 0)
	for i := range rules {
		rule := &rules[i]
		if seen[rule.ID] {
			return nil, nil, &ruleConflict{rule.ID, "duplicate rule ID", errors.New("duplicate local rule ID")}
		}
		seen[rule.ID] = true
		if canRetainDisabled(rule, source, prior[rule.ID]) {
			continue
		}
		definition, err := localDefinition(rule, source)
		if err != nil {
			return nil, nil, definitionConflict(rule, err)
		}
		if rule.Disabled && source != SourcePrivate {
			return nil, nil, fmt.Errorf("only private rules can be disabled: %q", rule.ID)
		}
		if existing, ok := base[rule.ID]; source == SourcePrivate && ok && existing.entry.Source == SourceAdmin {
			return nil, nil, &ruleConflict{
				rule.ID, "ID conflicts with an administrator rule",
				errors.New("collides with an administrator definition"),
			}
		}
		current, exists := combined[definition.ID]
		if err := checkOverride(rule, &definition, current, exists); err != nil {
			return nil, nil, overrideConflict(rule, err)
		}
		if rule.Disabled {
			continue
		}
		entry, err := entryFor(&definition, source)
		if err != nil {
			return nil, nil, err
		}
		combined[definition.ID] = sourcedDefinition{definition: definition, entry: entry}
		if exists {
			diagnostics = append(diagnostics, Diagnostic{
				Source: source, Message: fmt.Sprintf("explicit override shadows embedded definition %q", definition.ID),
			})
		}
	}
	return combined, diagnostics, nil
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
