package products

import (
	"io/fs"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"
)

func TestValidateUnchangedCatalog(t *testing.T) {
	_, err := ValidateContribution(os.DirFS("../.."))
	require.ErrorContains(t, err, "no contribution found")
}

func TestValidateContribution(t *testing.T) {
	for _, tc := range []struct{ manufacturer, product, id string }{
		{"Mill", "Mill heaters", "mill-heaters"},
		{"Synology", "DSM", "synology-dsm"},
		{"Northstar", "WaveBox", "northstar-wavebox"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			repo, _, _ := candidateRepository(t, tc.manufacturer, tc.product)
			summary, err := isolatedContributionSource().validateContribution(repo)
			require.NoError(t, err)
			require.Contains(t, summary, "unresolved -> "+tc.id)
		})
	}
}

func candidateRepository(t *testing.T, manufacturer, product string) (repo fstest.MapFS, definition, fixtures string) {
	t.Helper()
	source := isolatedContributionSource()
	repo = fstest.MapFS{contributionRoot + "schema.json": {Data: schemaJSON}}
	for _, files := range []fs.FS{source.definitions, source.fixtures} {
		require.NoError(t, fs.WalkDir(files, ".", func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			data, err := fs.ReadFile(files, path)
			repo[contributionRoot+path] = &fstest.MapFile{Data: data}
			return err
		}))
	}
	draft, err := source.draft(confirmedContributionTitle(manufacturer, product))
	require.NoError(t, err)
	require.NotNil(t, draft.Patch)
	for _, file := range draft.Patch.Files {
		repo[file.Path] = &fstest.MapFile{Data: []byte(file.Content)}
	}
	return repo, draft.Patch.Files[0].Path, draft.Patch.Files[1].Path
}

func TestRejectContribution(t *testing.T) {
	const private = "private-192.168.1.22"
	for _, tc := range []struct{ name, old, replacement string }{
		{"broad", "operator: exact", "operator: contains"},
		{"privacy", "Mill heaters", "# " + private},
		{"comment", "kind: product", "kind: product # " + private},
		{"schema", "schema_version: 1", "schema_version: 99"},
		{"weight", "strength: strong", "weight: 100"},
		{"parser", "signal: http_title", "parser: shell"},
		{"request", "signal: http_title", "request: /"},
		{"provenance", "provenance:", "provenance: forged "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, def, _ := candidateRepository(t, "Mill", "Mill heaters")
			data := string(repo[def].Data)
			require.Contains(t, data, tc.old)
			repo[def].Data = []byte(strings.Replace(data, tc.old, tc.replacement, 1))
			summary, err := isolatedContributionSource().validateContribution(repo)
			require.Error(t, err)
			require.NotContains(t, summary+err.Error(), private)
		})
	}
	for _, mode := range []string{
		"definition only", "fixture only", "spoof", "delete", "link", "rename", "duplicate", "baseline"} {
		t.Run(mode, func(t *testing.T) {
			repo, def, fixture := candidateRepository(t, "Northstar", "WaveBox")
			const corpus = contributionRoot + "testdata/catalog-fixtures.yaml"
			switch mode {
			case "definition only":
				delete(repo, fixture)
			case "fixture only":
				delete(repo, def)
			case "spoof":
				repo[fixture].Data = append(repo[fixture].Data, []byte("# "+private)...)
			case "delete":
				delete(repo, corpus)
			case "link":
				repo[def].Mode = fs.ModeSymlink
			case "rename":
				repo[def+private] = repo[def]
				delete(repo, def)
			case "duplicate":
				repo[def+private] = repo[def]
			case "baseline":
				repo[corpus].Data = repo[fixture].Data
			}
			summary, err := isolatedContributionSource().validateContribution(repo)
			require.Error(t, err)
			require.NotContains(t, summary+err.Error(), private)
		})
	}
}
