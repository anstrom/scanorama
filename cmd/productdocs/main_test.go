package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/products"
)

// A public draft changes only a definition and its fixtures. Check the generated
// content against this build, independently of the last published reference.
func TestReferenceMatchesEmbeddedCatalog(t *testing.T) {
	catalog, err := products.LoadEmbedded()
	require.NoError(t, err)
	summary := catalog.Summary()
	doc, err := reference()
	require.NoError(t, err)
	again, err := reference()
	require.NoError(t, err)
	require.Equal(t, doc, again)
	require.Contains(t, doc, fmt.Sprintf("%d entries · Schema %d · Catalog %#q",
		len(summary.Products), summary.SchemaVersion, summary.CatalogVersion))

	rules, hints, found := strings.Cut(doc, "## Device type hints only")
	require.True(t, found)
	for i := range summary.Products {
		p := &summary.Products[i]
		section := hints
		fields := []string{cell(p.Name), p.ID, string(p.Kind), cell(p.Manufacturer),
			cell(strings.Join(p.Aliases, ", "))}
		if len(p.Signals) > 0 {
			section = rules
			fields = append(fields, cell(strings.Join(p.Signals, ", ")), cell(strings.Join(p.Capabilities, ", ")))
		}
		row := "| " + strings.Join(fields, " | ") + " |\n"
		require.Contains(t, section, row, p.ID)
		require.Equal(t, 1, strings.Count(doc, row), p.ID)
	}
}
