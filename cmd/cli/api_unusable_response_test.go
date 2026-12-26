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
