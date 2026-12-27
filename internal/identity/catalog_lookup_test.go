package identity

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/productcatalog"
)

func TestCatalogProductReturnsDetachedCopy(t *testing.T) {
	product := productcatalog.Product{
		ID: "example-device", Aliases: []string{"Example"},
		Relations: productcatalog.Relations{ShipsWith: []string{"example-os"}, RunsOn: []string{"example-platform"}},
	}
	catalog := Catalog{byID: map[string]*productcatalog.Product{product.ID: &product}}

	found, ok := catalog.Product(product.ID)
	require.True(t, ok)
	require.Equal(t, product, found)
	found.Aliases[0] = "edited"
	found.Relations.ShipsWith[0] = "edited"
	found.Relations.RunsOn[0] = "edited"

	found, ok = catalog.Product(product.ID)
	require.True(t, ok)
	require.Equal(t, []string{"Example"}, found.Aliases)
	require.Equal(t, []string{"example-os"}, found.Relations.ShipsWith)
	require.Equal(t, []string{"example-platform"}, found.Relations.RunsOn)

	missing, ok := catalog.Product("missing")
	require.False(t, ok)
	require.Equal(t, productcatalog.Product{}, missing)
}
