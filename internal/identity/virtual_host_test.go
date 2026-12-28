package identity

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCanonicalVirtualHost(t *testing.T) {
	label := strings.Repeat("a", 63)
	longest := strings.Repeat(label+".", 3) + strings.Repeat("a", 61)
	for name, want := range map[string]string{
		"App.Example.Test.": "app.example.test",
		"xn--bcher-kva":     "xn--bcher-kva",
		longest + ".":       longest,
	} {
		got, ok := CanonicalVirtualHost(name)
		assert.True(t, ok, name)
		assert.Equal(t, want, got)
	}
	for _, name := range []string{
		"", ".", "..", "a..example", "a.example..", ".example", "a\n", "a b", "-a", "a-", "a_b", "*.example",
		"\u212a.example", "a\x00", label + "a", longest + "a",
	} {
		got, ok := CanonicalVirtualHost(name)
		assert.False(t, ok, "%q", name)
		assert.Equal(t, name, got)
	}
}
