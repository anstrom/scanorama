package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"

	"github.com/anstrom/scanorama/internal/auth"
)

func TestPrintCreatedAPIKeyShowsKeyOnce(t *testing.T) {
	const key = "sk_synthetic0000000000000000000000"

	output := captureStdout(t, func() {
		printCreatedAPIKey(&auth.APIKeyInfo{
			ID:        "key-1",
			Name:      "example",
			KeyPrefix: "sk_synth...",
			CreatedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		}, key)
	})

	assert.Equal(t, 1, strings.Count(output, key))
	assert.Contains(t, output, "Full Key: "+key+"\n")
	assert.Contains(t, output, "SCANORAMA_API_KEY_FILE")
	assert.NotContains(t, output, "SCANORAMA_API_KEY=")
	assert.NotContains(t, output, ".bashrc")
}

func TestAPIKeyHelpHasNoKeyAssignments(t *testing.T) {
	for _, cmd := range []*cobra.Command{apiKeysCmd, apiKeysCreateCmd, mcpCmd} {
		help := cmd.Long + cmd.Example
		assert.NotContains(t, help, "SCANORAMA_API_KEY=", cmd.Name())
		assert.Contains(t, help, "SCANORAMA_API_KEY_FILE", cmd.Name())
	}
}
