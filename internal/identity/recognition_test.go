package identity

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"

	"github.com/anstrom/scanorama/internal/productcatalog"
)

func TestRecognitionBoundEvidence(t *testing.T) {
	c, err := DefaultCatalog()
	require.NoError(t, err)
	o := Observation{
		ID: "obs-42", ObservedAt: time.Now(), Source: "inventory-import",
		Subject: Subject{Scope: "lab", HostID: "host-1", Address: "192.0.2.20",
			Port: 443, Transport: "tcp", VirtualHost: "git.example"},
		State: "open",
		Evidence: []Evidence{
			{Signal: "imported-application", Name: "GitLab"},
			{Signal: "imported-server", Name: " nginx ", Version: "1.26.2", PackageSource: "debian"},
			{Signal: "os", Name: "UniFi OS", Version: "4.0.1"},
			{Signal: "hardware", Name: "iPhone 6"},
			{Signal: "service", Name: "GitLab runner build 42"},
			{Signal: "service", Name: "https", Version: "1.2"},
		},
	}
	claims := c.Recognize(o)
	require.Len(t, claims, 2)
	require.Equal(t, claims, c.Recognize(o))
	require.NotEqual(t, claims[0].ID, claims[1].ID)
	require.Equal(t, "gitlab", claims[0].Product)
	require.Empty(t, claims[0].Version)
	require.Empty(t, claims[0].PackageSource)
	require.Equal(t, "nginx", claims[1].Product)
	require.Equal(t, "1.26.2", claims[1].Version)
	require.Equal(t, "debian", claims[1].PackageSource)
	for i := range claims {
		claim := &claims[i]
		require.Equal(t, o.ID, claim.ObservationID)
		require.Equal(t, o.Subject, claim.Subject)
		require.Equal(t, o.ObservedAt, claim.ObservedAt)
		require.Equal(t, o.Source, claim.Source)
		require.Equal(t, i, claim.EvidenceIndex)
		require.Equal(t, "software", claim.Kind)
		require.NotEmpty(t, claim.Rule)
	}
	o.ID = "obs-43"
	require.NotEqual(t, claims[0].ID, c.Recognize(o)[0].ID)
	o.State = "filtered"
	require.Empty(t, c.Recognize(o))
}

func TestRecognitionHostAndModelScope(t *testing.T) {
	c, err := DefaultCatalog()
	require.NoError(t, err)
	o := Observation{ID: "h", Source: "trusted", Subject: Subject{HostID: "host", Address: "192.0.2.3"},
		Evidence: []Evidence{
			{Signal: "hardware", Name: "Synology DiskStation"},
			{Signal: "hardware", Name: "DS923+"},
			{Signal: "software", Name: "Docker"},
			{Signal: "service", Name: "OpenSSH"},
		},
	}
	claims := c.Recognize(o)
	require.Len(t, claims, 2)
	require.Equal(t, "synology-ds923-plus", claims[0].Product)
	require.Equal(t, "hardware", claims[0].Component)
	require.Empty(t, claims[0].Subject.Address)
	require.Equal(t, "docker", claims[1].Product)
	// A bundle relationship is not evidence for the OS.
	o.Evidence = append(o.Evidence, Evidence{Signal: "os", Name: "Synology DSM", Version: "7.2-001"})
	require.Equal(t, "synology-dsm", c.Recognize(o)[2].Product)
	require.Equal(t, "7.2-001", c.Recognize(o)[2].Version)

	o.Evidence = []Evidence{{Signal: "hardware", Name: "iPhone 6"}, {Signal: "hardware", Name: "iPhone 13"}}
	claims = c.Recognize(o)
	require.Len(t, claims, 2)
	require.Equal(t, claims[0].Component, claims[1].Component)
}

func TestManualSelectionsAreNotObservations(t *testing.T) {
	c, err := DefaultCatalog()
	require.NoError(t, err)
	for _, source := range []string{"operator", "inventory-import"} {
		o := Observation{Source: source, Evidence: []Evidence{{Signal: "manual", Name: "gitlab"}}}
		require.Empty(t, c.Recognize(o))
		o.Subject.Port, o.State = 443, "open"
		require.Empty(t, c.Recognize(o))
	}
}

func TestRecognitionRules(t *testing.T) {
	const valid = `- id: example
  scope: listener
  signal: service
  match: {field: name, exact: example}
  outputs:
    - product: gitlab
      version_from: version
    - product: nginx
`
	root, err := fs.Sub(bundled, "assets/catalog")
	require.NoError(t, err)
	c, err := loadRecognitionCatalog(root, []byte(valid))
	require.NoError(t, err)
	o := Observation{Subject: Subject{Port: 443}, State: "open",
		Evidence: []Evidence{{Signal: "service", Name: "example", Version: "1.0"}}}
	claims := c.Recognize(o)
	require.Len(t, claims, 2)
	require.Equal(t, "1.0", claims[0].Version)
	require.Empty(t, claims[1].Version)
	o.Subject.VirtualHost = "git.example"
	require.Empty(t, c.Recognize(o))
	changed, err := loadRecognitionCatalog(root, []byte(strings.Replace(valid, "version_from: version", "", 1)))
	require.NoError(t, err)
	require.NotEqual(t, c.Revision(), changed.Revision())
	unchanged, err := loadRecognitionCatalog(root, []byte(valid+"# comment"))
	require.NoError(t, err)
	require.Equal(t, c.Revision(), unchanged.Revision())
	for _, bad := range []string{
		valid + valid,
		valid + "---\n[]",
		valid + "      unexpected: true",
		valid + "      build_from: build",
		strings.Replace(valid, "version_from: version", "version_from: other", 1),
		strings.Replace(valid, "listener", "host", 1),
		strings.Replace(valid, "gitlab", "missing", 1),
		strings.Replace(valid, "gitlab", "unifi-os", 1),
		strings.Replace(valid, "gitlab", "nginx", 1),
		strings.Replace(valid, "service", "probe", 1),
	} {
		_, err = loadRecognitionCatalog(root, []byte(bad))
		require.Error(t, err, bad)
	}
}

func TestCatalogProductsDetached(t *testing.T) {
	c, err := DefaultCatalog()
	require.NoError(t, err)
	products := c.Products()
	seen := make(map[productcatalog.Kind]bool)
	for i := range products {
		p := &products[i]
		seen[p.Kind] = true
		if len(p.Aliases) > 0 {
			p.Aliases[0] = "mutated"
			require.NotEqual(t, p.Aliases, c.Products()[i].Aliases)
		}
		if len(p.Relations.ShipsWith) > 0 {
			p.Relations.ShipsWith[0] = "mutated"
			require.NotEqual(t, p.Relations, c.Products()[i].Relations)
		}
	}
	require.Len(t, seen, 3)
}

func TestBundledRecognitionCoverage(t *testing.T) {
	c, err := DefaultCatalog()
	require.NoError(t, err)
	// services.TestCatalogRecognitionPaths checks all products, including the
	// historical ports and entries with no structured name rule.
	manual := manualPorts(t)
	products := c.Products()
	for i := range products {
		p := &products[i]
		// Ported aliases alone must never turn role evidence into an
		// accepted identity. Independent service evidence is allowed.
		if manual[p.ID] {
			checkManualPort(t, c, p)
			continue
		}
		// A contributed product comes with a text rule, which only suggests it.
		if p.Source.Provider == "contribution" {
			checkContribution(t, p.ID)
			continue
		}
		if !slices.ContainsFunc(c.ProductRules(p.ID), func(rule ProductRule) bool {
			return rule.Signal == string(p.Kind) || rule.Signal == signalService
		}) {
			continue
		}
		t.Run(p.ID, func(t *testing.T) {
			for _, name := range append([]string{p.Name}, p.Aliases...) {
				e := Evidence{Signal: string(p.Kind), Name: name, Version: "v1.0+build", Edition: "EE", Build: "2025"}
				o := Observation{ID: "host", Source: "inventory", Evidence: []Evidence{e}}
				claims := c.Recognize(o)
				require.Len(t, claims, 1, name)
				require.Equal(t, p.ID, claims[0].Product)
				require.Equal(t, e.Version, claims[0].Version)
				require.Equal(t, e.Edition, claims[0].Edition)
				require.Equal(t, e.Build, claims[0].Build)
				if p.Kind == productcatalog.Software {
					o.Subject = Subject{Address: "192.0.2.20", Transport: "tcp", Port: 443}
					o.State = "open"
					o.Evidence[0].Signal = "service"
					claims = c.Recognize(o)
					require.Len(t, claims, 1, name)
					require.Equal(t, p.ID, claims[0].Product)
					require.Equal(t, e.Version, claims[0].Version)
				}
			}
		})
	}
}

// checkContribution requires an example that suggests the product and one that
// does not. TestContributedProductsAreReachable evaluates them.
func checkContribution(t *testing.T, id string) {
	t.Helper()
	paths, err := filepath.Glob("../evidencerules/fixtures/contributions/" + id + "-http-*.yaml")
	require.NoError(t, err)
	positives, counterexamples := 0, 0
	for _, name := range paths {
		data, err := os.ReadFile(name)
		require.NoError(t, err)
		var fixtures []struct {
			Observations []map[string]any `yaml:"observations"`
			Suggested    []string         `yaml:"suggested"`
		}
		require.NoError(t, yaml.Unmarshal(data, &fixtures))
		for _, f := range fixtures {
			if slices.Contains(f.Suggested, id) {
				positives++
			} else if len(f.Observations) > 0 {
				counterexamples++
			}
		}
	}
	require.Positive(t, positives, "%s has no example that suggests it", id)
	require.Positive(t, counterexamples, "%s has no counterexample", id)
}

func TestUDPDiscoveryRecognitionRequiresReplyEndpoint(t *testing.T) {
	c, err := DefaultCatalog()
	require.NoError(t, err)
	const source = "roon.discovery"
	for _, tt := range []struct {
		name, source, transport, state string
		port                           int
		want                           int
	}{
		{"verified UDP reply", source, udpTransport, "open", 9003, 1},
		{"wrong source", "port-scan", udpTransport, "open", 9003, 0},
		{"wrong transport", source, "tcp", "open", 9003, 0},
		{"wrong port", source, udpTransport, "open", 9330, 0},
		{"no reply", source, udpTransport, "open|filtered", 9003, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			o := Observation{Source: tt.source, State: tt.state,
				Subject:  Subject{Address: "192.0.2.59", Transport: tt.transport, Port: tt.port},
				Evidence: []Evidence{{Signal: source, Name: "9003"}},
			}
			claims := c.Recognize(o)
			require.Len(t, claims, tt.want)
			if tt.want == 1 {
				require.Equal(t, "roon-server", claims[0].Product)
				require.Empty(t, claims[0].Version)
			}
		})
	}
}
