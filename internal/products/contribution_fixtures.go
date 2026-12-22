package products

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"

	"gopkg.in/yaml.v3"
)

//go:embed testdata/catalog-fixtures.yaml all:testdata/contributions
var fixtureFiles embed.FS

type catalogFixture struct {
	Name        string    `yaml:"name"`
	Signals     Signals   `yaml:"signals"`
	TypeSignals yaml.Node `yaml:"type_signals,omitempty"`
	Product     string    `yaml:"product"`
	Platforms   []string  `yaml:"platforms,omitempty"`
	Type        string    `yaml:"type"`
}

func loadCatalogFixtures() ([]catalogFixture, error) {
	return readCatalogFixtureFiles(fixtureFiles)
}

func readCatalogFixtureFiles(files fs.FS) ([]catalogFixture, error) {
	paths, err := fs.Glob(files, "testdata/contributions/*.yaml")
	if err != nil {
		return nil, fmt.Errorf("list catalog contribution fixtures: %w", err)
	}
	var fixtures []catalogFixture
	for _, path := range append([]string{"testdata/catalog-fixtures.yaml"}, paths...) {
		data, err := fs.ReadFile(files, path)
		if err != nil {
			return nil, fmt.Errorf("read catalog fixtures: %w", err)
		}
		group, err := decodeCatalogFixtures(data)
		if err != nil {
			return nil, fmt.Errorf("invalid catalog fixtures at %s: %w", path, err)
		}
		fixtures = append(fixtures, group...)
	}
	return fixtures, nil
}

func decodeCatalogFixtures(data []byte) ([]catalogFixture, error) {
	var fixtures []catalogFixture
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&fixtures); err != nil {
		return nil, err
	}
	if len(fixtures) == 0 {
		return nil, errors.New("fixture list is empty")
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, errors.New("expected one fixture list")
	}
	return fixtures, nil
}

func (f *catalogFixture) match(result Evaluation) bool {
	if result.Ambiguous || f.Product != result.ProductID {
		return false
	}
	platforms := make([]string, 0, len(result.PlatformMatches))
	for _, match := range result.PlatformMatches {
		platforms = append(platforms, match.ID)
	}
	return slices.Equal(f.Platforms, platforms)
}

func checkCatalogFixtures(catalog *Catalog, fixtures []catalogFixture) bool {
	for i := range fixtures {
		fixture := &fixtures[i]
		if !fixture.match(catalog.Evaluate(fixture.Signals)) {
			return false
		}
	}
	return true
}
