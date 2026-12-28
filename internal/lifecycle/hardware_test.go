package lifecycle

import (
	"os"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/productcatalog"
)

func TestHardwareMappings(t *testing.T) {
	for id, mapping := range hardware {
		data, err := os.ReadFile("../identity/assets/catalog/hardware/" + id + ".yaml")
		require.NoError(t, err)
		p, err := productcatalog.Decode(data)
		require.NoError(t, err)
		require.Equal(t, productcatalog.Hardware, p.Kind)
		require.Equal(t, id, p.ID)
		require.NotEmpty(t, p.Model, "a family is not a model")

		s := Bundled()
		got := Evaluate(s, Input{Product: id}, s.FetchedAt, 0)
		require.Equal(t, mapping.product, got.ProviderProduct)
		require.Equal(t, mapping.cycle, got.Cycle)
		require.Equal(t, device, got.Milestone)

		s.Releases = slices.DeleteFunc(s.Releases, func(r Release) bool {
			return r.Product == mapping.product && r.Cycle == mapping.cycle
		})
		require.ErrorContains(t, s.validate(), "incomplete lifecycle snapshot")
	}
}

func TestHardwareRequiresExplicitMappings(t *testing.T) {
	for _, id := range []string{"apple-iphone", "apple-iphone-15-pro", "apple-tv", "apple-tv-6"} {
		s := Bundled()
		got := Evaluate(s, Input{Product: id, Version: "6"}, s.FetchedAt, 0)
		require.Equal(t, Unknown, got.Status)
		require.Equal(t, "unmapped-product", got.Reason)
		require.Empty(t, got.Cycle)
	}
	for _, data := range []string{
		"{}", "[]", "bad id: iphone/6", "gitlab: iphone/6", "speaker: gitlab/17.8",
		"speaker: unknown/6", "speaker: iphone/", "speaker: iphone/1/2",
		"speaker: iphone/6\nspeaker: iphone/13", "speaker: iphone/6\n---\nother: iphone/15",
	} {
		_, err := decodeHardware([]byte(data))
		require.Error(t, err, data)
	}
}
