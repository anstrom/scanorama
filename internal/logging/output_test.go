package logging

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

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
