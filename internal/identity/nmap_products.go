package identity

import (
	_ "embed"
	"fmt"
	"maps"
	"slices"
	"sync"

	"go.yaml.in/yaml/v3"
)

//go:embed assets/ignored-nmap-products.yaml
var ignoredNmapProductData []byte

var ignoredNmapProducts = sync.OnceValue(func() map[string]string {
	var products map[string]string
	if err := yaml.Unmarshal(ignoredNmapProductData, &products); err != nil {
		panic(fmt.Errorf("load ignored nmap products: %w", err))
	}
	return products
})

// IgnoredNmapProducts returns the exact product names to bind in inventory queries.
func IgnoredNmapProducts() []string {
	return slices.Sorted(maps.Keys(ignoredNmapProducts()))
}

// IgnoreNmapProduct reports whether an nmap match only counts as a service name.
func IgnoreNmapProduct(product string) bool {
	_, ignored := ignoredNmapProducts()[product]
	return ignored
}
