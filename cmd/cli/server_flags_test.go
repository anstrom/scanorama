package cli

import (
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
)

// A --port the user gave is used or refused, never ignored, by both server
// commands and before they touch the database.
func TestServerCommands_RefuseAPortOutOfRange(t *testing.T) {
	for _, command := range [][]string{{"api"}, {"daemon", "start"}} {
		for _, port := range []string{"-1", "0", "65536", "99999"} {
			t.Run(command[0]+" "+port, func(t *testing.T) {
				dir, connections := fakeDatabaseDir(t)

				got := runCLI(t, dir, "", append(command, "--port", port)...)

				assert.NotZero(t, got.code)
				assert.Contains(t, got.stderr, "--port must be between 1 and 65535, got "+port)
				assert.Zero(t, connections.Load(), "refused before the database is used")
			})
		}
	}
}

func TestAPICommand_PortFlag(t *testing.T) {
	for name, tt := range map[string]struct {
		args []string
		want string
	}{
		"not given keeps the config": {nil, "Address: 127.0.0.1:7391"},
		"given overrides the config": {[]string{"--port", "7999"}, "Address: 127.0.0.1:7999"},
		"lowest port":                {[]string{"--port", "1"}, "Address: 127.0.0.1:1\n"},
		"highest port":               {[]string{"--port", "65535"}, "Address: 127.0.0.1:65535"},
		"host overrides the config":  {[]string{"--host", "::1"}, "Address: [::1]:7391"},
	} {
		t.Run(name, func(t *testing.T) {
			dir, _ := fakeDatabaseDir(t)

			got := runCLI(t, dir, "", append([]string{"api", "--verbose"}, tt.args...)...)

			assert.Contains(t, got.stdout, tt.want)
		})
	}
}

// Neither command has a port of its own to fall back on, so the help names the
// range and the config setting, not a default.
func TestServerCommands_PortHelp(t *testing.T) {
	for _, cmd := range []*cobra.Command{apiCmd, daemonStartCmd} {
		flag := cmd.Flags().Lookup("port")

		assert.Contains(t, flag.Usage, "1-65535 (default: api.port from the config)", cmd.CommandPath())
		assert.Equal(t, "0", flag.DefValue, "%s: cobra adds no default of its own", cmd.CommandPath())
	}
}

// An empty --host is not the same as no --host: it is refused like an empty
// api.host, not replaced by the config value.
func TestAPICommand_RefusesAnEmptyHost(t *testing.T) {
	dir, connections := fakeDatabaseDir(t)

	got := runCLI(t, dir, "", "api", "--host", "")

	assert.NotZero(t, got.code)
	assert.Contains(t, got.stderr, "API host address is required")
	assert.Zero(t, connections.Load())
}
