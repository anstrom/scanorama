package cli

import (
	"os"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

func TestServerSecretKeyValidation(t *testing.T) {
	const name = "SCANORAMA_SECRET_KEY"
	for _, cmd := range []*cobra.Command{apiCmd, daemonStartCmd} {
		require.NotNil(t, cmd.PreRunE)
		t.Setenv(name, "invalid")
		require.ErrorContains(t, cmd.PreRunE(cmd, nil), name)
		t.Setenv(name, strings.Repeat("ab", 32))
		require.NoError(t, cmd.PreRunE(cmd, nil))
		require.NoError(t, os.Unsetenv(name))
		require.NoError(t, cmd.PreRunE(cmd, nil))
	}
}
