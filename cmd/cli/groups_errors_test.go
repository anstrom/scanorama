package cli

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// The one line printed for a 404 says what the server did not find: the group,
// or the host IDs that belong to no host. Nothing was changed, so it has no
// hint that the request may have been applied.
func TestGroupsCommands_NotFoundKeepsTheServersReason(t *testing.T) {
	const reason = "host with ID 00000000-0000-4000-8000-000000000001 not found"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeTestError(w, http.StatusNotFound, reason)
	}))
	t.Cleanup(server.Close)

	for command, operation := range map[string]string{
		"add-member":    "add hosts to group",
		"remove-member": "remove hosts from group",
	} {
		t.Run(command, func(t *testing.T) {
			got := runCLI(t, t.TempDir(), server.URL, "groups", command, "g1", "--hosts", "h1")

			assert.Equal(t, 1, got.code)
			assert.Equal(t, "Error: Resource not found for "+operation+": "+reason+"\n", got.stderr)
			assert.Empty(t, got.stdout)
		})
	}
}

// The one block printed for an API error carries the server's message, the hint
// for the status and the request ID, whatever the status.
func TestGroupsCommands_APIErrorOutput(t *testing.T) {
	const reason, requestID = "rejected-by-server", "req-42"

	for status, want := range map[int]string{
		http.StatusBadRequest: "Error: list groups failed: rejected-by-server\n" +
			"Request ID: req-42\n",
		http.StatusUnauthorized: "Error: Authentication failed for list groups: rejected-by-server\n" +
			"Please check your API key configuration.\n" +
			"Request ID: req-42\n",
		http.StatusForbidden: "Error: Insufficient permissions for list groups: rejected-by-server\n" +
			"Your API key does not have the required permissions.\n" +
			"Request ID: req-42\n",
		http.StatusNotFound: "Error: Resource not found for list groups: rejected-by-server\n" +
			"Request ID: req-42\n",
		http.StatusTooManyRequests: "Error: Rate limit exceeded for list groups: rejected-by-server\n" +
			"Please wait a moment and try again.\n" +
			"Request ID: req-42\n",
		http.StatusInternalServerError: "Error: Server error during list groups: rejected-by-server\n" +
			"Please report this issue with request ID: req-42\n",
	} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				writeTestJSON(w, status, map[string]string{"message": reason, "request_id": requestID})
			}))
			t.Cleanup(server.Close)

			got := runCLI(t, t.TempDir(), server.URL, "groups", "list")

			assert.Equal(t, 1, got.code)
			assert.Equal(t, want, got.stderr)
			assert.Empty(t, got.stdout)
		})
	}
}

// An error from the API, or from the command itself, is printed once.
func TestGroupsCommands_PrintAnErrorOnce(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeTestError(w, http.StatusBadRequest, "rejected-by-server")
	}))
	t.Cleanup(server.Close)

	for name, tt := range map[string]struct {
		args []string
		want string
	}{
		"list":          {[]string{"list"}, "rejected-by-server"},
		"show":          {[]string{"show", "g1"}, "rejected-by-server"},
		"create":        {[]string{"create", "lab"}, "rejected-by-server"},
		"update":        {[]string{"update", "g1", "--name", "lab"}, "rejected-by-server"},
		"delete":        {[]string{"delete", "g1"}, "rejected-by-server"},
		"members":       {[]string{"members", "g1"}, "rejected-by-server"},
		"add-member":    {[]string{"add-member", "g1", "--hosts", "h1"}, "rejected-by-server"},
		"remove-member": {[]string{"remove-member", "g1", "--hosts", "h1"}, "rejected-by-server"},

		"update without a change": {[]string{"update", "g1"}, "at least one of --name"},
		"add-member without hosts": {
			[]string{"add-member", "g1", "--hosts", ""}, "--hosts flag is required",
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := runCLI(t, t.TempDir(), server.URL, append([]string{"groups"}, tt.args...)...)

			assert.Equal(t, 1, got.code)
			assert.Equal(t, 1, strings.Count(got.stderr, tt.want), got.stderr)
			assert.Equal(t, 1, strings.Count(got.stderr, "Error:"), got.stderr)
			assert.Empty(t, got.stdout)
		})
	}
}
