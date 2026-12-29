// Package importguard keeps a retired package from gaining users. #2166 deletes
// it together with internal/products.
package importguard

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// retired is the product matcher that #2154 replaces.
const retired = "github.com/anstrom/scanorama/internal/products"

// productImporters are the non-test files that already imported the retired
// package. The list only shrinks: delete a line when its file drops the import,
// never add one. It is empty by #2166.
var productImporters = []string{
	"internal/api/handlers/host_products.go",
	"internal/api/handlers/private_catalog.go",
	"internal/api/handlers/private_catalog_types.go",
	"internal/api/handlers/products.go",
	"internal/api/routes_private_catalog.go",
	"internal/services/contribution.go",
	"internal/services/contribution_report.go",
	"internal/services/private_catalog.go",
	"internal/services/private_catalog_impact.go",
	"internal/services/products.go",
}

func TestNoNewImportsOfRetiredProducts(t *testing.T) {
	root := filepath.Join("..", "..")
	require.FileExists(t, filepath.Join(root, "go.mod"))
	found, err := importers(root)
	require.NoError(t, err)

	for _, file := range found {
		if !slices.Contains(productImporters, file) {
			t.Errorf("%s imports the retired internal/products (#2154): "+
				"use internal/productcatalog or internal/lifecycle", file)
		}
	}
	for _, file := range productImporters {
		if !slices.Contains(found, file) {
			t.Errorf("%s no longer imports internal/products: delete its line from productImporters", file)
		}
	}
}

func TestImporters(t *testing.T) {
	importing := func(spec string) string { return "package p\n\nimport " + spec + "\n" }
	plain := importing(`"` + retired + `"`)
	root := t.TempDir()
	for name, content := range map[string]string{
		"internal/frontend/a.go":                 plain,
		"tagged.go":                              "//go:build !integration\n\n" + plain,
		"aliased.go":                             importing(`old "` + retired + `"`),
		"blank.go":                               importing(`_ "` + retired + `"`),
		"subpackage.go":                          importing(`"` + retired + `/generic"`),
		"cmd/productdocs/main_test.go":           plain,
		"cmd/validate-contribution/main_test.go": plain,
		"cmd/cli/contribution_impact_test.go":    plain,
		"internal/mcpserver/catalog_test.go":     plain,
		// None of the following count.
		"sibling.go":               importing(`"` + retired + `x"`),
		"a_test.go":                plain,
		"internal/products/a.go":   plain,
		"vendor/v/a.go":            plain,
		"web/node_modules/n/a.go":  plain,
		".git/a.go":                plain,
		"nested-worktree/.git":     "gitdir: elsewhere\n",
		"nested-worktree/a.go":     plain,
		"nested-module/go.mod":     "module nested\n",
		"nested-module/pkg/a.go":   plain,
		"internal/unrelated/a.go":  importing(`"strings"`),
		"internal/products_doc.md": "not Go",
	} {
		path := filepath.Join(root, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	}

	found, err := importers(root)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{
		"internal/frontend/a.go", "tagged.go", "aliased.go", "blank.go", "subpackage.go",
		"cmd/productdocs/main_test.go", "cmd/validate-contribution/main_test.go",
		"cmd/cli/contribution_impact_test.go", "internal/mcpserver/catalog_test.go",
	}, found)
}

// importers includes tests for the CLI, MCP server and offline tools.
// It parses files directly to include every build tag.
func importers(root string) ([]string, error) {
	var found []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		relative = filepath.ToSlash(relative)
		if entry.IsDir() {
			if relative == "internal/products" || (path != root && outsideModule(path, entry.Name())) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(relative, ".go") || strings.HasSuffix(relative, "_test.go") &&
			!strings.HasPrefix(relative, "cmd/cli/") &&
			!strings.HasPrefix(relative, "internal/mcpserver/") &&
			!strings.HasPrefix(relative, "cmd/productdocs/") &&
			!strings.HasPrefix(relative, "cmd/validate-contribution/") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(file.Imports, func(spec *ast.ImportSpec) bool {
			imported, err := strconv.Unquote(spec.Path.Value)
			return err == nil && (imported == retired || strings.HasPrefix(imported, retired+"/"))
		}) {
			found = append(found, relative)
		}
		return nil
	})
	return found, err
}

// outsideModule reports whether a directory holds code that is not this
// module's: dependencies, git data, a nested module or another worktree.
func outsideModule(path, name string) bool {
	if name == "vendor" || name == "node_modules" || name == ".git" {
		return true
	}
	return slices.ContainsFunc([]string{".git", "go.mod"}, func(marker string) bool {
		_, err := os.Stat(filepath.Join(path, marker))
		return err == nil
	})
}
