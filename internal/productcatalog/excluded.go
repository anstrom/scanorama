package productcatalog

import (
	_ "embed"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"go.yaml.in/yaml/v3"
)

// ErrExcluded marks a name or ID that review keeps out of the catalog.
var ErrExcluded = errors.New("review excluded this name")

//go:embed excluded.yaml
var excludedYAML []byte

type exclusions struct {
	IDs          []string `yaml:"ids"`
	Technologies []string `yaml:"technologies"`
	Names        []string `yaml:"names"`

	joined map[string]bool // the names, and those that the IDs spell
}

var excluded = sync.OnceValues(func() (exclusions, error) {
	list := exclusions{joined: make(map[string]bool)}
	if err := yaml.Unmarshal(excludedYAML, &list); err != nil {
		return list, fmt.Errorf("decode excluded names: %w", err)
	}
	for _, name := range slices.Concat(list.IDs, list.Technologies, list.Names) {
		list.joined[JoinedName(name)] = true
	}
	return list, nil
})

// checkExcluded recognizes a name in any spelling, with or without its vendor.
func checkExcluded(entries []Product) error {
	list, err := excluded()
	if err != nil {
		return err
	}
	for i := range entries {
		p := &entries[i]
		vendor := JoinedName(p.Vendor)
		if slices.Contains(list.IDs, p.ID) || slices.ContainsFunc(append([]string{p.Name}, p.Aliases...),
			func(name string) bool {
				name = JoinedName(name)
				return list.joined[name] || list.joined[strings.TrimPrefix(name, vendor)] || list.joined[vendor+name]
			}) {
			return fmt.Errorf("%s: %w", p.Path(), ErrExcluded)
		}
	}
	return nil
}
