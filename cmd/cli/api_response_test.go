package cli

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// A success response the command cannot read must not look like an empty result.
func TestCommands_UnreadableSuccessResponseIsAnError(t *testing.T) {
	commands := map[string][]string{
		"groups list":         {"groups", "list"},
		"settings get":        {"settings", "get"},
		"smart-scan suggest":  {"smart-scan", "suggestions"},
		"smart-scan trigger":  {"smart-scan", "trigger", "h1"},
		"smart-scan batch":    {"smart-scan", "trigger-batch"},
		"groups delete (200)": {"groups", "delete", "g1"},
	}
	for name, body := range map[string]string{
		"proxy page": "<html>sign in</html>",
		"empty body": "",
	} {
		for command, args := range commands {
			t.Run(command+"/"+name, func(t *testing.T) {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					writeTestBody(w, http.StatusOK, body)
				}))
				t.Cleanup(server.Close)

				got := runCLI(t, t.TempDir(), server.URL, args...)

				assert.Equal(t, 1, got.code)
				assert.Empty(t, got.stdout)
				assert.Contains(t, got.stderr, "cannot read the server's response (status 200)")
			})
		}
	}
}

// JSON of another shape than the command expects is just as unreadable.
func TestCommands_ListWhereAnObjectIsExpectedIsAnError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(w, http.StatusOK, []string{"unexpected"})
	}))
	t.Cleanup(server.Close)

	for name, args := range map[string][]string{
		"groups list":        {"groups", "list"},
		"settings get":       {"settings", "get"},
		"smart-scan suggest": {"smart-scan", "suggestions"},
		"smart-scan trigger": {"smart-scan", "trigger", "h1"},
		"smart-scan batch":   {"smart-scan", "trigger-batch"},
	} {
		t.Run(name, func(t *testing.T) {
			got := runCLI(t, t.TempDir(), server.URL, args...)

			assert.Equal(t, 1, got.code)
			assert.Empty(t, got.stdout)
			assert.Contains(t, got.stderr, "failed: ")
		})
	}
}

// The text that could not be read is shown, cut and made safe like an error body.
func TestCommands_UnreadableSuccessResponseShowsTheBody(t *testing.T) {
	got := runGroupsListAgainst(t, func(w http.ResponseWriter, _ *http.Request) {
		writeTestBody(w, http.StatusOK, "<html>\x1b[2J"+strings.Repeat("x", 1<<16))
	})

	assert.Equal(t, 1, got.code)
	assert.Contains(t, got.stderr, "<html>\ufffd[2J")
	assert.Contains(t, got.stderr, "[cut]")
	assert.Less(t, len(got.stderr), 1000)
}
