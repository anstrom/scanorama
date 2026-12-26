package cli

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
)

// commandsWithOutputFlag returns the path of every command below cmd that has
// an --output flag, without the root command's name.
func commandsWithOutputFlag(cmd *cobra.Command) []string {
	found := make([]string, 0)
	for _, sub := range cmd.Commands() {
		if sub.Flags().Lookup("output") != nil {
			found = append(found, strings.TrimPrefix(sub.CommandPath(), appName+" "))
		}
		found = append(found, commandsWithOutputFlag(sub)...)
	}
	return found
}

// Every command with an --output flag refuses a format it does not have before
// it calls the API or opens the database.
func TestOutputFlag_UnsupportedFormatIsRefusedBeforeAnyWork(t *testing.T) {
	commands := commandsWithOutputFlag(rootCmd)
	assert.ElementsMatch(t, []string{
		"apikeys list",
		"groups create", "groups list", "groups members", "groups show",
		"schedule list", "schedule show",
		"settings get",
		"smart-scan profile-recommendations", "smart-scan stage", "smart-scan suggestions", "smart-scan trigger-batch",
	}, commands)

	requests := &atomic.Int32{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		writeTestJSON(w, http.StatusOK, map[string]any{})
	}))
	t.Cleanup(server.Close)

	for _, command := range commands {
		t.Run(command, func(t *testing.T) {
			dir, connections := fakeDatabaseDir(t)

			got := runCLI(t, dir, server.URL, append(strings.Fields(command), "x", "-o", "xml")...)

			assert.NotZero(t, got.code)
			assert.Contains(t, got.stderr, `unsupported output format "xml" (supported: table, json)`)
			assert.Zero(t, requests.Load(), "no API call")
			assert.Zero(t, connections.Load(), "no database access")
		})
	}
}

func TestOutputFlag_Values(t *testing.T) {
	for _, command := range commandsWithOutputFlag(rootCmd) {
		cmd, _, err := rootCmd.Find(strings.Fields(command))
		assert.NoError(t, err)
		flag := cmd.Flags().Lookup("output")
		original := flag.Value.String()

		for _, value := range []string{"json", "table"} {
			assert.NoError(t, flag.Value.Set(value), "%s: %s", command, value)
			assert.Equal(t, value, flag.Value.String())
		}
		for _, value := range []string{"xml", "jsno", "JSON", ""} {
			assert.Error(t, flag.Value.Set(value), "%s: %q", command, value)
		}
		assert.NoError(t, flag.Value.Set(original))
		assert.Equal(t, "table", flag.DefValue, command)
	}
}
