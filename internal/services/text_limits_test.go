package services

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

// TestTextLimits_CountCharacters checks that each limit on user text accepts
// that many multi-byte characters and refuses one more.
func TestTextLimits_CountCharacters(t *testing.T) {
	// Three bytes in UTF-8.
	const cjk = "界"
	search := newTestSearchService(&mockSearchHostRepo{}, &mockSearchScanRepo{},
		&mockSearchProfileRepo{}, &mockSearchNetworkRepo{})

	cases := []struct {
		name  string
		limit int
		check func(text string) error
	}{
		{"scan name", MaxScanNameLength, func(s string) error {
			return validateScanInput(db.CreateScanInput{
				Name: s, Targets: []string{"192.0.2.1"}, ScanType: "connect", Ports: "22",
			})
		}},
		{"scan update name", MaxScanNameLength, func(s string) error {
			return validateScanUpdate(db.UpdateScanInput{Name: &s})
		}},
		{"DNS zone name", maxDNSZoneNameLength, func(s string) error {
			return normalizeZone(&db.DNSZoneInput{Name: s, ZoneName: "home.example.com"})
		}},
		{"search query", searchMaxQueryLen, func(s string) error {
			_, err := search.Search(context.Background(), s, 1)
			return err
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.NoError(t, tc.check(strings.Repeat(cjk, tc.limit)), "%d characters", tc.limit)
			assert.Error(t, tc.check(strings.Repeat(cjk, tc.limit+1)), "%d characters", tc.limit+1)
		})
	}

	t.Run("search query minimum", func(t *testing.T) {
		_, err := search.Search(context.Background(), cjk, 1)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "at least 2 characters")
	})
}
