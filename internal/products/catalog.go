package products

import (
	"cmp"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"slices"
)

//go:embed products/*.yaml platforms/*.yaml generic/*.yaml
var embedded embed.FS

// Catalog is an immutable snapshot of validated definitions.
type Catalog struct {
	definitions []Definition
	rulesHash   string
	matchers    []compiledDefinition
}

// LoadEmbedded loads the built-in definitions.
func LoadEmbedded() (*Catalog, error) {
	files := make(map[string][]byte)
	err := fs.WalkDir(embedded, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := embedded.ReadFile(path)
		if err == nil {
			files[path] = data
		}
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("read embedded catalog: %w", err)
	}
	return Load(files)
}

// Load validates a complete catalog keyed by canonical relative paths.
// The returned catalog retains no references to the caller's map or bytes.
func Load(files map[string][]byte) (*Catalog, error) {
	definitions := make([]Definition, 0, len(files))
	for _, path := range slices.Sorted(maps.Keys(files)) {
		definition, err := ValidateDefinition(path, files[path])
		if err != nil {
			return nil, err
		}
		slices.SortFunc(definition.Rules, compareRules)
		definitions = append(definitions, definition)
	}
	return buildCatalog(definitions)
}

// WithDefinition returns a new catalog with one proposed addition or replacement.
// A replacement must use the same canonical path as the existing definition.
func (c *Catalog) WithDefinition(path string, data []byte) (*Catalog, error) {
	proposal, err := ValidateDefinition(path, data)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(proposal.Rules, compareRules)
	definitions := slices.Clone(c.definitions)
	index, replaces := slices.BinarySearchFunc(definitions, path, func(definition Definition, target string) int {
		return cmp.Compare(definition.canonicalPath(), target)
	})
	if replaces {
		definitions[index] = proposal
	} else {
		definitions = slices.Insert(definitions, index, proposal)
	}
	return buildCatalog(definitions)
}

func buildCatalog(definitions []Definition) (*Catalog, error) {
	byID := make(map[string]Definition, len(definitions))
	for i := range definitions {
		definition := &definitions[i]
		path := definition.canonicalPath()
		if previous, ok := byID[definition.ID]; ok {
			return nil, fmt.Errorf("%s: duplicate ID %q already defined in %s",
				path, definition.ID, previous.canonicalPath())
		}
		byID[definition.ID] = *definition
	}
	if err := validateReferences(definitions, byID); err != nil {
		return nil, err
	}
	hash, err := hashRules(definitions)
	if err != nil {
		return nil, err
	}
	return &Catalog{definitions: definitions, rulesHash: hash, matchers: compileDefinitions(definitions)}, nil
}

func validateReferences(definitions []Definition, byID map[string]Definition) error {
	for i := range definitions {
		definition := &definitions[i]
		for i, id := range definition.Platforms {
			platform, ok := byID[id]
			if !ok || platform.Kind != KindPlatform {
				return fmt.Errorf("%s: platforms[%d]: %q must reference an existing platform",
					definition.canonicalPath(), i, id)
			}
		}
	}
	return nil
}

// Definitions returns independent copies in canonical path order. Rules are
// ordered by signal, operator, pattern, and strength.
func (c *Catalog) Definitions() []Definition {
	definitions := make([]Definition, len(c.definitions))
	for i := range c.definitions {
		definition := c.definitions[i]
		definition.Aliases = slices.Clone(definition.Aliases)
		definition.Documentation = slices.Clone(definition.Documentation)
		definition.Platforms = slices.Clone(definition.Platforms)
		definition.Rules = slices.Clone(definition.Rules)
		definitions[i] = definition
	}
	return definitions
}

// RulesHash returns the SHA-256 digest of the effective rule data. The format
// version, metadata, and definitions without rules do not contribute.
func (c *Catalog) RulesHash() string {
	return c.rulesHash
}

func hashRules(definitions []Definition) (string, error) {
	type ruleGroup struct {
		Kind  Kind   `json:"kind"`
		ID    string `json:"id"`
		Rules []Rule `json:"rules"`
	}
	groups := make([]ruleGroup, 0, len(definitions))
	for i := range definitions {
		definition := &definitions[i]
		if len(definition.Rules) == 0 {
			continue
		}
		groups = append(groups, ruleGroup{Kind: definition.Kind, ID: definition.ID, Rules: definition.Rules})
	}
	encoded, err := json.Marshal(groups)
	if err != nil {
		return "", fmt.Errorf("encode effective rules: %w", err)
	}
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:]), nil
}

func compareRules(a, b Rule) int {
	return cmp.Or(cmp.Compare(a.Signal, b.Signal), cmp.Compare(a.Operator, b.Operator),
		cmp.Compare(a.Pattern, b.Pattern), cmp.Compare(a.Strength, b.Strength))
}
