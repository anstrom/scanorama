package cli

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
)

// TestTruncateText checks that the limit counts characters, the "..." included,
// and that a cut never splits one (#1910, #1981).
func TestTruncateText(t *testing.T) {
	const twoByte, fourByte = "ø", "🙂"
	tests := []struct {
		name  string
		text  string
		limit int
		want  string
	}{
		{"empty", "", 6, ""},
		{"ASCII under the limit", "abcde", 6, "abcde"},
		{"ASCII at the limit", "abcdef", 6, "abcdef"},
		{"ASCII over the limit", "abcdefg", 6, "abc..."},
		{"two-byte at the limit", strings.Repeat(twoByte, 6), 6, strings.Repeat(twoByte, 6)},
		{"two-byte over the limit", strings.Repeat(twoByte, 7), 6, "øøø..."},
		{"four-byte at the limit", strings.Repeat(fourByte, 6), 6, strings.Repeat(fourByte, 6)},
		{"four-byte over the limit", strings.Repeat(fourByte, 7), 6, "🙂🙂🙂..."},
		{"byte cut would split a character", "aøøøøøø", 6, "aøø..."},
		{"limit of the ellipsis alone", "abcd", 3, "..."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := truncateText(tt.text, tt.limit)
			assert.Equal(t, tt.want, got)
			assert.True(t, utf8.ValidString(got))
			assert.Equal(t, min(utf8.RuneCountInString(tt.text), tt.limit), utf8.RuneCountInString(got))
		})
	}
}

// TestCutText checks the form where the "..." comes on top of the limit.
func TestCutText(t *testing.T) {
	tests := []struct {
		name string
		text string
		want string
	}{
		{"empty", "", ""},
		{"at the limit", "øøøøøø", "øøøøøø"},
		{"one over the limit", "øøøøøøø", "øøøøøø..."},
		{"four-byte over the limit", "🙂🙂🙂🙂🙂🙂🙂🙂🙂🙂", "🙂🙂🙂🙂🙂🙂..."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := cutText(tt.text, 6, 6)
			assert.Equal(t, tt.want, got)
			assert.True(t, utf8.ValidString(got))
		})
	}
}

// TestTablesShortenByCharacters covers the tables that cut by bytes: a
// two-byte text within the limit stays whole (#1981).
func TestTablesShortenByCharacters(t *testing.T) {
	t.Run("settings value", func(t *testing.T) {
		value := strings.Repeat("ø", settingsMaxValueLen)
		out := captureStdout(t, func() {
			displaySettingsTable([]Setting{{Key: "some.key", Value: value}})
		})
		assert.True(t, utf8.ValidString(out))
		assert.Contains(t, out, " "+value+" ")
	})

	t.Run("scheduled job name", func(t *testing.T) {
		name := strings.Repeat("ø", maxJobNameLength)
		out := captureStdout(t, func() {
			displayScheduledJobs([]ScheduledJob{{Name: name}})
		})
		assert.True(t, utf8.ValidString(out))
		assert.Contains(t, out, name+" ")
	})
}
