package lifecycle

import (
	"os"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/productcatalog"
)

func TestHardwareMappings(t *testing.T) {
	// A valid cycle belonging to another model would pass snapshot validation.
	// Review the exact bindings here before widening lifecycle coverage.
	require.Equal(t, map[string]hardwareMapping{
		"apple-iphone-6":  {"iphone", "6"},
		"apple-iphone-13": {"iphone", "13"},
		"apple-iphone-15": {"iphone", "15"},
	}, hardware)
	for id, mapping := range hardware {
		data, err := os.ReadFile("../identity/assets/catalog/hardware/" + id + ".yaml")
		require.NoError(t, err)
		p, err := productcatalog.Decode(data)
		require.NoError(t, err)
		require.Equal(t, productcatalog.Hardware, p.Kind)
		require.Equal(t, id, p.ID)
		require.Equal(t, "apple-iphone", p.Relations.Parent)
		require.Equal(t, "Apple", p.Vendor)
		require.Equal(t, mapping.cycle, p.Model)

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
