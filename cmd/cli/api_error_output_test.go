package cli

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// runGroupsListAgainst runs "groups list" against a server with this handler.
func runGroupsListAgainst(t *testing.T, handler http.HandlerFunc) cliResult {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return runCLI(t, t.TempDir(), server.URL, "groups", "list")
}

// writeTestBody answers with a body that is not JSON, as a proxy does.
func writeTestBody(w http.ResponseWriter, status int, body string) {
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func TestAPIError_LargeBodyIsCut(t *testing.T) {
	for name, body := range map[string]string{
		"one long line": "<html>" + strings.Repeat("x", 1<<20),
		"many lines":    "<html>\n" + strings.Repeat("<p>x</p>\n", 1<<16),
	} {
		t.Run(name, func(t *testing.T) {
			handler := func(w http.ResponseWriter, _ *http.Request) {
				writeTestBody(w, http.StatusBadGateway, body)
			}

			got := runGroupsListAgainst(t, handler)

			assert.Equal(t, 1, got.code)
			assert.Contains(t, got.stderr, "Error: list groups failed: <html>")
			assert.Contains(t, got.stderr, "[cut]")
			assert.Less(t, len(got.stderr), 1000)
			assert.LessOrEqual(t, strings.Count(got.stderr, "\n"), 6)

			// The rest of the body is not kept in memory either.
			server := httptest.NewServer(http.HandlerFunc(handler))
			defer server.Close()
			client := &APIClient{baseURL: server.URL, httpClient: server.Client()}
			_, err := client.Get("/groups")
			var apiErr *APIError
			require.ErrorAs(t, err, &apiErr)
			assert.LessOrEqual(t, len(apiErr.Message), 8<<10)
		})
	}
}

func TestAPIError_ControlCharactersAreReplaced(t *testing.T) {
	const hostile = "bad\x1b[31mred\x1b]0;title\x07\rover\u009b2J\u202e\n\tnext"

	for name, handler := range map[string]http.HandlerFunc{
		"JSON body": func(w http.ResponseWriter, _ *http.Request) {
			writeTestJSON(w, http.StatusForbidden, map[string]string{"message": hostile, "request_id": "id\x1b[2J"})
		},
		"other body": func(w http.ResponseWriter, _ *http.Request) {
			writeTestBody(w, http.StatusForbidden, hostile)
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := runGroupsListAgainst(t, handler)

			assert.Equal(t, 1, got.code)
			assert.Contains(t, got.stderr, "bad\ufffd[31mred")
			assert.Contains(t, got.stderr, "\n\tnext")
			for _, c := range []string{"\x1b", "\x07", "\r", "\u009b", "\u202e"} {
				assert.NotContains(t, got.stderr, c)
			}
		})
	}
}

// Other places print an API error as its Error text.
func TestAPIError_ErrorTextIsSafeToPrint(t *testing.T) {
	err := &APIError{StatusCode: http.StatusBadGateway, Message: "a\x1bb", RequestID: "c\x1bd"}

	assert.Equal(t, "API error (status 502, request c\ufffdd): a\ufffdb", err.Error())
}

// A command that wraps the API error keeps its own words and gets the hint.
func TestAPIError_WrappedGetsTheHint(t *testing.T) {
	const forbidden = "Your API key does not have the required permissions.\nRequest ID: req-42\n"

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/scans") {
			writeTestJSON(w, http.StatusCreated, map[string]string{"id": "s1"})
			return
		}
		writeTestJSON(w, http.StatusForbidden,
			map[string]string{"message": "rejected-by-server", "request_id": "req-42"})
	}))
	t.Cleanup(server.Close)

	for name, tt := range map[string]struct {
		args []string
		want string
	}{
		"settings get": {
			[]string{"settings", "get"},
			"Error: Insufficient permissions for get settings: failed to get settings: rejected-by-server\n",
		},
		"settings update": {
			[]string{"settings", "update", "--key", "k", "--value", "1"},
			"Error: Insufficient permissions for update setting: failed to update setting: rejected-by-server\n",
		},
		"scan start": {
			[]string{"scan", "--targets", "192.0.2.1"},
			"Error: Insufficient permissions for run scan: " +
				"scan s1 was created but could not be started: rejected-by-server\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := runCLI(t, t.TempDir(), server.URL, tt.args...)

			assert.Equal(t, 1, got.code)
			assert.Equal(t, tt.want+forbidden, got.stderr)
		})
	}
}

// Every failure of a joined error is printed, each with its hint.
func TestHandleAPIError_Joined(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeTestError(w, http.StatusTooManyRequests, "slow down")
	}))
	t.Cleanup(server.Close)
	client := &APIClient{baseURL: server.URL, httpClient: server.Client()}
	_, apiErr := client.Get("/scans/s1")
	require.Error(t, apiErr)

	output := captureStderr(t, func() {
		handleAPIError(errors.Join(apiErr, errors.New("scan s2 failed: timed out")), "run scan")
	})

	assert.Equal(t, "Error: Rate limit exceeded for run scan: slow down\n"+
		"Please wait a moment and try again.\n"+
		"Error: run scan failed: scan s2 failed: timed out\n", output)
}

// A proxy's error page has no request_id, but the server's header may be there.
func TestAPIError_RequestIDFromHeader(t *testing.T) {
	got := runGroupsListAgainst(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Request-ID", "req-header")
		writeTestBody(w, http.StatusInternalServerError, "upstream broke\n")
	})

	assert.Equal(t, 1, got.code)
	assert.Equal(t, "Error: Server error during list groups: upstream broke\n"+
		"Please report this issue with request ID: req-header\n", got.stderr)
}

// The --hosts check needs no server, so it comes before the server URL is read.
func TestGroupsMemberCommands_CheckHostsFirst(t *testing.T) {
	for _, command := range []string{"add-member", "remove-member"} {
		t.Run(command, func(t *testing.T) {
			got := runCLI(t, t.TempDir(), "ftp://example.com", "groups", command, "g1", "--hosts", "")

			assert.Equal(t, 1, got.code)
			assert.Equal(t, "Error: --hosts flag is required\n", got.stderr)
		})
	}
}

// captureStderr returns what fn writes to os.Stderr.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	read, write, err := os.Pipe()
	require.NoError(t, err)
	defer func() { _ = read.Close() }()
	original := os.Stderr
	os.Stderr = write
	defer func() { os.Stderr = original }()

	fn()

	require.NoError(t, write.Close())
	output, err := io.ReadAll(read)
	require.NoError(t, err)
	return string(output)
}
