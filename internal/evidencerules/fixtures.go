package evidencerules

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"time"

	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

//go:embed all:fixtures
var fixtureFiles embed.FS

// fixture is a synthetic host and what the bundled rules make of it.
type fixture struct {
	Name         string        `yaml:"name"`
	Observations []fixtureData `yaml:"observations"`
	Suggested    []string      `yaml:"suggested"`
	Conflicting  bool          `yaml:"conflicting,omitempty"`
	Platforms    []string      `yaml:"platforms,omitempty"`
}

// fixtureData is one observation. Without a port it describes the host.
type fixtureData struct {
	Port    int     `yaml:"port,omitempty"`
	Signals Signals `yaml:"signals"`
}

func readFixtures(files fs.FS) ([]fixture, error) {
	paths, err := fs.Glob(files, "fixtures/contributions/*.yaml")
	if err != nil {
		return nil, err
	}
	var fixtures []fixture
	for _, name := range append([]string{"fixtures/bundled.yaml"}, paths...) {
		data, err := fs.ReadFile(files, name)
		if err != nil {
			return nil, err
		}
		var group []fixture
		if err := decodeYAML(data, &group); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if len(group) == 0 {
			return nil, fmt.Errorf("%s: %w", name, errors.New("empty fixture list"))
		}
		fixtures = append(fixtures, group...)
	}
	return fixtures, nil
}

func (f *fixture) observations() []Observation {
	observations := make([]Observation, 0, len(f.Observations))
	for i, data := range f.Observations {
		subject := identity.Subject{Scope: "local", HostID: "fixture"}
		if data.Port != 0 {
			subject.Address, subject.Transport, subject.Port = "192.0.2.10", transportTCP, data.Port
		}
		observations = append(observations, Observation{
			ID: fmt.Sprintf("fixture-%d", i), Subject: subject, Source: "fixture",
			ObservedAt: time.Date(2026, time.January, 2, 12, 0, 0, 0, time.UTC), Signals: data.Signals,
		})
	}
	return observations
}

func (f *fixture) matches(catalog *Catalog) bool {
	result, err := catalog.Evaluate(f.observations())
	if err != nil {
		return false
	}
	var suggested, platforms []string
	conflicting := false
	answers := result.Answers()
	for i := range answers {
		conflicting = conflicting || answers[i].State == AnswerConflicting
		if id := answers[i].ProductID(); id != "" {
			suggested = append(suggested, id)
		}
	}
	for i := range result.Shared {
		if result.Shared[i].Kind == SharedPlatform {
			platforms = append(platforms, result.Shared[i].ID)
		}
	}
	return conflicting == f.Conflicting && slices.Equal(suggested, f.Suggested) && slices.Equal(platforms, f.Platforms)
}

// checkFixtures reports whether the catalog gives every fixture its outcome.
func checkFixtures(catalog *Catalog, fixtures []fixture) bool {
	return !slices.ContainsFunc(fixtures, func(f fixture) bool { return !f.matches(catalog) })
}

func contributionFixtureID(id, title string) string {
	sum := sha256.Sum256([]byte(title))
	return id + "-http-" + hex.EncodeToString(sum[:])
}

func contributionFixturePath(id, title string) string {
	return "fixtures/contributions/" + contributionFixtureID(id, title) + ".yaml"
}

func contributionFixtures(product *productcatalog.Product, title string) []fixture {
	base := contributionFixtureID(product.ID, title)
	const port = 80
	page := func(title string) []fixtureData {
		return []fixtureData{{Port: port, Signals: Signals{SignalHTTPTitle: {title}}}}
	}
	return []fixture{
		{Name: base + "-positive", Observations: page(title), Suggested: []string{product.ID}},
		{Name: base + "-near-miss", Observations: page(title + " Setup"), Suggested: []string{}},
		{Name: base + "-insufficient-evidence", Observations: []fixtureData{}, Suggested: []string{}},
	}
}
