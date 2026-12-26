package logging

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The logger itself reads the value: neither of these may open a file.
func TestNew_NormalizesOutput(t *testing.T) {
	for _, value := range []string{"STDERR", ""} {
		t.Run(value, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)

			_, err := New(Config{Output: value})
			require.NoError(t, err)

			entries, err := os.ReadDir(dir)
			require.NoError(t, err)
			assert.Empty(t, entries)
		})
	}
}

func TestNormalizeOutput(t *testing.T) {
	for value, want := range map[string]string{
		"stdout":       OutputStdout,
		"STDOUT":       OutputStdout,
		"stderr":       OutputStderr,
		"Stderr":       OutputStderr,
		" stderr ":     OutputStderr,
		"":             OutputStdout,
		"   ":          OutputStdout,
		"/var/Log/A":   "/var/Log/A",
		" /var/log/a ": "/var/log/a",
		"./stderr":     "./stderr",
		"STDERR.log":   "STDERR.log",
		"/tmp/stdout":  "/tmp/stdout",
	} {
		assert.Equal(t, want, NormalizeOutput(value), "value %q", value)
	}
}
