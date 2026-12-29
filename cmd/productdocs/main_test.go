package main

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReferenceIsCurrent(t *testing.T) {
	doc, err := reference()
	require.NoError(t, err)
	committed, err := os.ReadFile("../../docs/PRODUCTS.md")
	require.NoError(t, err)
	require.True(t, doc == string(committed), "docs/PRODUCTS.md is stale, run make product-docs")
}

func TestReferenceShowsScopedCatalogAndSupport(t *testing.T) {
	doc, err := reference()
	require.NoError(t, err)
	require.Contains(t, doc, "not that the product is supported")
	require.Contains(t, doc, "[local rules](LOCAL_RULES.md)")
	require.Contains(t, doc, "## Hardware\n\n| Name | ID | Vendor | Aliases | Model | End of support |")
	require.Contains(t, doc, "| iPhone 6 | apple-iphone-6 | Apple | Apple iPhone 6 | 6 | 2023-01-23 |")
	require.Contains(t, doc, "## Operating systems\n\n| Name | ID | Vendor | Aliases |")
	require.Contains(t, doc, "| synology-dsm |")
	require.Contains(t, doc, "## Software\n\n| Name | ID | Vendor | Aliases |")
	require.Contains(t, doc, "| gitlab |")
	require.Contains(t, doc, "| 17.8 | 2025-04-17 |")
}

func TestCellEscapesMarkdown(t *testing.T) {
	require.Equal(t, "a&#124;b &#91;c&#93; &lt;d&gt;", cell("a|b\n[c] <d>"))
}
