package evidencerules

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/productcatalog"
)

func TestModelTableKeepsLocalProductWhenBundledCatalogAddsModel(t *testing.T) {
	family := productcatalog.Product{
		ID: "aster", Kind: productcatalog.Hardware, Vendor: "Aster Works", Name: "Aster readers",
	}
	bundledModel := productcatalog.Product{
		ID: "aster-r2", Kind: productcatalog.Hardware, Vendor: family.Vendor, Name: "Aster R2", Model: "Aster R2",
		Relations: productcatalog.Relations{Parent: family.ID},
	}
	entry := LocalRule{ID: "local-aster", ModelTable: &LocalModelTable{
		Input: modelMDNSDevice, Pattern: "^aster-(?P<code>[a-z0-9]+)$", FamilyID: family.ID,
		Rows: []ModelCodeRow{{Code: "r2", Model: "Aster R2"}},
	}}
	var keep string
	for _, products := range [][]productcatalog.Product{{family}, {family, bundledModel}} {
		b, err := bundleOf(products)
		require.NoError(t, err)
		b.complete()
		layer := applyLayer(b, nil, []LocalRule{entry}, SourcePrivate, nil)
		require.Empty(t, layer.rejected)
		require.Len(t, layer.definitions, 1)
		generated := layer.definitions[0].table.models
		require.Len(t, generated, 1)
		model := generated[0]
		if keep == "" {
			keep = model.ID
		}
		assert.Equal(t, keep, model.ID)
		catalog := newCatalog(b, layer.definitions)
		product, ok := catalog.Product(keep)
		require.True(t, ok)
		assert.Equal(t, family.ID, product.Product.Relations.Parent)
		assert.Equal(t, SourcePrivate, product.Source)
		assert.Equal(t, "Aster R2", product.Product.Name)
	}
}
