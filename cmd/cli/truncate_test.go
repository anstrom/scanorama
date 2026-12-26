package cli

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
)

// TestTruncateText checks that the limit counts characters and that a cut
// never splits one (#1910).
func TestTruncateText(t *testing.T) {
	tests := []struct {
		name  string
		text  string
		limit int
		want  string
	}{
		{"short", "abc", 10, "abc"},
		{"ASCII over the limit", "abcdefgh", 6, "abc..."},
		{"multi-byte at the limit", strings.Repeat("界", 6), 6, strings.Repeat("界", 6)},
		{"multi-byte over the limit", strings.Repeat("界", 8), 6, "界界界..."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := truncateText(tt.text, tt.limit)
			assert.Equal(t, tt.want, got)
			assert.True(t, utf8.ValidString(got))
		})
	}
}
