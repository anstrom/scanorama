package deploy

import (
	"os"
	"strings"
	"testing"
	"text/template"

	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

// A pre-release may publish only its own version tag. The other image tags
// move, and installations that follow them must stay on full releases.
func TestReleaseImageTags(t *testing.T) {
	data, err := os.ReadFile("../.goreleaser.yml")
	require.NoError(t, err)
	var config struct {
		Git struct {
			PrereleaseSuffix string `yaml:"prerelease_suffix"`
		} `yaml:"git"`
		Dockers []struct {
			ImageTemplates []string `yaml:"image_templates"`
		} `yaml:"dockers"`
		Manifests []struct {
			NameTemplate string `yaml:"name_template"`
		} `yaml:"docker_manifests"`
	}
	require.NoError(t, yaml.Unmarshal(data, &config))
	require.Equal(t, "-", config.Git.PrereleaseSuffix, "a full release sorts after its pre-releases")

	type release struct {
		Tag, Prerelease string
		Major           int
	}
	// GoReleaser skips names that render empty.
	render := func(r release, templates ...string) []string {
		t.Helper()
		tags := make([]string, 0, len(templates))
		for _, text := range templates {
			var out strings.Builder
			require.NoError(t, template.Must(template.New("").Parse(text)).Execute(&out, r))
			if out.Len() != 0 {
				tags = append(tags, strings.TrimPrefix(out.String(), "ghcr.io/anstrom/scanorama:"))
			}
		}
		return tags
	}
	var images []string
	manifests := make([]string, 0, len(config.Manifests))
	for _, docker := range config.Dockers {
		images = append(images, docker.ImageTemplates...)
	}
	for _, manifest := range config.Manifests {
		manifests = append(manifests, manifest.NameTemplate)
	}

	alpha := release{Tag: "v1.0.0-alpha.1", Prerelease: "alpha.1", Major: 1}
	require.ElementsMatch(t, []string{"v1.0.0-alpha.1", "v1.0.0-alpha.1-arm64"}, render(alpha, images...))
	require.Equal(t, []string{"v1.0.0-alpha.1"}, render(alpha, manifests...))

	full := release{Tag: "v1.0.0", Major: 1}
	require.ElementsMatch(t, []string{"latest", "v1.0.0", "v1", "latest-arm64", "v1.0.0-arm64"},
		render(full, images...))
	require.ElementsMatch(t, []string{"latest", "v1.0.0"}, render(full, manifests...))
}
