package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
)

// The client refuses redirects it is asked to follow. A redirect status it is
// not asked to follow reaches it as a response, and is no success either.
func TestCommands_RedirectStatusIsAnError(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		args   []string
	}{
		"301 on a read":            {http.StatusMovedPermanently, []string{"groups", "list"}},
		"302 on a delete":          {http.StatusFound, []string{"groups", "delete", "g1"}},
		"307 on a write":           {http.StatusTemporaryRedirect, []string{"groups", "create", "lab"}},
		"304 on a read":            {http.StatusNotModified, []string{"settings", "get"}},
		"300 on a command trigger": {http.StatusMultipleChoices, []string{"smart-scan", "trigger-batch"}},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
			}))
			t.Cleanup(server.Close)

			got := runCLI(t, t.TempDir(), server.URL, tc.args...)

			assert.Equal(t, 1, got.code)
			assert.Contains(t, got.stderr, "Error: ")
			assert.Contains(t, got.stderr, "HTTP status "+strconv.Itoa(tc.status))
			assert.Empty(t, got.stdout)
		})
	}
}

// A read changes nothing, so its message does not wonder whether the request
// took effect. The one for a write still does.
func TestCommands_UnreadableBodyOfAReadHasNoEffectToTake(t *testing.T) {
	const notJSON = "failed to decode API response: the body (HTTP status 200) is not JSON"
	const unknown = ", so whether the request took effect is unknown"
	const cause = ": invalid character '<' looking for beginning of value\n"

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeTestBody(w, http.StatusOK, "<html>please sign in</html>")
	}))
	t.Cleanup(server.Close)

	read := runCLI(t, t.TempDir(), server.URL, "groups", "list")
	assert.Equal(t, 1, read.code)
	assert.Equal(t, "Error: list groups failed: "+notJSON+cause, read.stderr)

	write := runCLI(t, t.TempDir(), server.URL, "groups", "create", "lab")
	assert.Equal(t, 1, write.code)
	assert.Equal(t, "Error: create group failed: "+notJSON+unknown+cause, write.stderr)
}

// newCutOffServer answers every request with status and then closes the
// connection before the body it declared is complete.
func newCutOffServer(t *testing.T, status int) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, buf, err := http.NewResponseController(w).Hijack()
		if !assert.NoError(t, err) {
			return
		}
		defer func() { _ = conn.Close() }()
		_, err = fmt.Fprintf(buf, "HTTP/1.1 %d %s\r\nContent-Type: application/json\r\n"+
			"Content-Length: 100\r\n\r\n{\"added\":", status, http.StatusText(status))
		assert.NoError(t, err)
		assert.NoError(t, buf.Flush())
	}))
	t.Cleanup(server.Close)
	return server
}

// A member change whose reply is cut off may well have been made.
func TestGroupsMemberCommands_CutOffReplyGetsTheHint(t *testing.T) {
	for command, operation := range map[string]string{
		"add-member":    "add hosts to group",
		"remove-member": "remove hosts from group",
	} {
		t.Run(command, func(t *testing.T) {
			server := newCutOffServer(t, http.StatusOK)

			got := runCLI(t, t.TempDir(), server.URL, "groups", command, "g1", "--hosts", "h1")

			assert.Equal(t, 1, got.code)
			assert.Equal(t, "Error: "+operation+" failed: the request may have been applied, "+
				"but how many hosts changed is unknown, check with 'scanorama groups members g1': "+
				"failed to read response body (HTTP status 200), so whether the request took effect "+
				"is unknown: unexpected EOF\n", got.stderr)
			assert.Empty(t, got.stdout)
		})

		// An error status says the change was not made as asked.
		t.Run(command+" with an error status", func(t *testing.T) {
			server := newCutOffServer(t, http.StatusInternalServerError)

			got := runCLI(t, t.TempDir(), server.URL, "groups", command, "g1", "--hosts", "h1")

			assert.Equal(t, 1, got.code)
			assert.NotContains(t, got.stderr, "may have been applied")
			assert.Empty(t, got.stdout)
		})
	}
}

func TestCommands_CutOffReplyIsAnError(t *testing.T) {
	server := newCutOffServer(t, http.StatusOK)

	read := runCLI(t, t.TempDir(), server.URL, "groups", "list")
	assert.Equal(t, 1, read.code)
	assert.Equal(t, "Error: list groups failed: failed to read response body (HTTP status 200): "+
		"unexpected EOF\n", read.stderr)
	assert.Empty(t, read.stdout)

	write := runCLI(t, t.TempDir(), server.URL, "groups", "delete", "g1")
	assert.Equal(t, 1, write.code)
	assert.Equal(t, "Error: delete group failed: failed to read response body (HTTP status 200), "+
		"so whether the request took effect is unknown: unexpected EOF\n", write.stderr)
	assert.Empty(t, write.stdout)
}

// responseCommands are the commands that show what the server answered.
func responseCommands() map[string][]string {
	const hostID = "0b8f3c56-5a5e-4a39-9a3e-2f4b1f0f7a11"
	return map[string][]string{
		"smart-scan suggestions":   {"smart-scan", "suggestions"},
		"smart-scan stage":         {"smart-scan", "stage", hostID},
		"smart-scan trigger":       {"smart-scan", "trigger", hostID},
		"smart-scan trigger-batch": {"smart-scan", "trigger-batch"},
		"settings get":             {"settings", "get"},
		"settings update":          {"settings", "update", "--key", "k", "--value", "1"},
		"groups list":              {"groups", "list"},
		"groups show":              {"groups", "show", "g1"},
		"groups create":            {"groups", "create", "lab"},
		"groups update":            {"groups", "update", "g1", "--name", "lab"},
	}
}

// runCLIAgainstBody runs the CLI against a server that answers every request
// with status and body.
func runCLIAgainstBody(t *testing.T, status int, body string, args ...string) cliResult {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeTestBody(w, status, body)
	}))
	t.Cleanup(server.Close)
	return runCLI(t, t.TempDir(), server.URL, args...)
}

// Every success without a body that the server sends on purpose is a 204. An
// empty body with another status is an answer that got lost.
func TestCommands_EmptySuccessBodyIsAnError(t *testing.T) {
	commands := responseCommands()
	commands["groups delete"] = []string{"groups", "delete", "g1"}

	for name, args := range commands {
		t.Run(name, func(t *testing.T) {
			got := runCLIAgainstBody(t, http.StatusOK, "", args...)

			assert.Equal(t, 1, got.code)
			assert.Contains(t, got.stderr, "failed to decode API response: the body (HTTP status 200) is empty")
			assert.Empty(t, got.stdout)
		})
	}

	t.Run("groups add-member", func(t *testing.T) {
		got := runCLIAgainstBody(t, http.StatusOK, "", "groups", "add-member", "g1", "--hosts", "h1")

		assert.Equal(t, 1, got.code)
		assert.Contains(t, got.stderr, "check with 'scanorama groups members g1'")
		assert.Contains(t, got.stderr, "is empty, so whether the request took effect is unknown")
		assert.Empty(t, got.stdout)
	})
}

func TestCommands_NoContentIsStillASuccess(t *testing.T) {
	got := runCLIAgainstBody(t, http.StatusNoContent, "", "groups", "delete", "g1")

	assert.Equal(t, 0, got.code, got.stderr)
	assert.Equal(t, "Group g1 deleted successfully.\n", got.stdout)
}

// JSON that does not hold what the command asks for must not show as an empty
// result.
func TestCommands_SuccessBodyWithoutTheAnswerIsAnError(t *testing.T) {
	for bodyName, body := range map[string]string{
		"null":         "null",
		"empty object": "{}",
		"error object": `{"error":"session expired"}`,
		"null fields": `{"id":null,"groups":null,"settings":null,"updated":null,` +
			`"total_hosts":null,"stage":null,"queued":null,"skipped":null}`,
	} {
		for name, args := range responseCommands() {
			t.Run(name+" "+bodyName, func(t *testing.T) {
				got := runCLIAgainstBody(t, http.StatusOK, body, args...)

				assert.Equal(t, 1, got.code)
				assert.Contains(t, got.stderr, "failed to decode API response: the body (HTTP status 200) has no ")
				assert.Empty(t, got.stdout)
			})
		}
	}

	t.Run("no content", func(t *testing.T) {
		got := runCLIAgainstBody(t, http.StatusNoContent, "", "groups", "list")

		assert.Equal(t, 1, got.code)
		assert.Equal(t, "Error: list groups failed: failed to decode API response: "+
			"the body (HTTP status 204) is empty\n", got.stderr)
		assert.Empty(t, got.stdout)
	})
}

// An empty list and a count of zero are answers like any other.
func TestCommands_EmptyAnswerIsStillASuccess(t *testing.T) {
	const zero = `{"count":0,"description":"","action":""}`
	for name, tc := range map[string]struct {
		body, want string
		args       []string
	}{
		"groups list": {`{"groups":[],"total":0}`, "No groups found.", []string{"groups", "list"}},
		"settings get": {`{"settings":[]}`, `"count": 0`,
			[]string{"settings", "get", "--output", "json"}},
		"settings update": {`{"key":"k","updated":true}`, `Setting "k" updated successfully.`,
			[]string{"settings", "update", "--key", "k", "--value", "1"}},
		"suggestions": {`{"no_os_info":` + zero + `,"total_hosts":0,"generated_at":"2026-01-01T00:00:00Z"}`,
			"total hosts: 0", []string{"smart-scan", "suggestions"}},
		"trigger not queued": {`{"host_id":"h","queued":false,"message":"no scan needed"}`, "no scan needed",
			[]string{"smart-scan", "trigger", "h"}},
		"trigger-batch": {`{"queued":0,"skipped":0,"details":[]}`, "Queued:  0",
			[]string{"smart-scan", "trigger-batch"}},
	} {
		t.Run(name, func(t *testing.T) {
			got := runCLIAgainstBody(t, http.StatusOK, tc.body, tc.args...)

			assert.Equal(t, 0, got.code, got.stderr)
			assert.Contains(t, got.stdout, tc.want)
		})
	}
}

func TestCommands_ListPages(t *testing.T) {
	for _, args := range [][]string{
		{"hosts"}, {"networks", "list"}, {"groups", "members", "g1"}, {"profiles", "list"}, {"schedule", "list"},
	} {
		t.Run(args[0], func(t *testing.T) {
			for _, body := range []string{`{}`, `{"data":null}`, `{"data":[{}],"pagination":{}}`} {
				got := runCLIAgainstBody(t, http.StatusOK, body, args...)
				assert.Equal(t, 1, got.code)
				assert.Contains(t, got.stderr, "failed to decode API response")
				assert.Empty(t, got.stdout)
			}
			got := runCLIAgainstBody(t, http.StatusOK, `{"data":[],"pagination":{"total_pages":0}}`, args...)
			assert.Equal(t, 0, got.code, got.stderr)
		})
	}
}

func TestCommands_CutOffErrorStatus(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusInternalServerError} {
		server := newCutOffServer(t, status)
		got := runCLI(t, t.TempDir(), server.URL, "hosts")
		assert.Equal(t, 1, got.code)
		assert.Contains(t, got.stderr, "HTTP status "+strconv.Itoa(status))
		assert.Contains(t, got.stderr, "unexpected EOF")
		assert.NotContains(t, got.stderr, "added")
		assert.Empty(t, got.stdout)
	}
}
