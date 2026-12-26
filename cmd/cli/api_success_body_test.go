package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A success body that a command cannot read must not look like an empty result.
func TestCommands_UnreadableSuccessBodyIsAnError(t *testing.T) {
	const hostID = "0b8f3c56-5a5e-4a39-9a3e-2f4b1f0f7a11"

	for bodyName, body := range map[string]string{
		"not JSON":  "<html>please sign in</html>",
		"bare list": `[{"id":"x"}]`,
	} {
		for name, args := range map[string][]string{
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
		} {
			t.Run(name+" "+bodyName, func(t *testing.T) {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					writeTestBody(w, http.StatusOK, body)
				}))
				t.Cleanup(server.Close)

				got := runCLI(t, t.TempDir(), server.URL, args...)

				assert.Equal(t, 1, got.code)
				assert.Contains(t, got.stderr, "Error: ")
				assert.Empty(t, got.stdout)
			})
		}
	}
}

// A command that does not use the body must not claim success either: the
// answer may come from a proxy instead of the server.
func TestCommands_NonJSONSuccessBodyIsNotReportedAsDone(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeTestBody(w, http.StatusOK, "<html>please sign in</html>")
	}))
	t.Cleanup(server.Close)

	got := runCLI(t, t.TempDir(), server.URL, "groups", "delete", "g1")

	assert.Equal(t, 1, got.code)
	assert.Equal(t, "Error: delete group failed: failed to decode API response: the body (HTTP status 200) "+
		"is not JSON, so whether the request took effect is unknown: "+
		"invalid character '<' looking for beginning of value\n", got.stderr)
	assert.NotContains(t, got.stdout, "deleted successfully")
}

// "groups add-member" and "groups remove-member" rely on both the type and the
// text of this error: they recognize it with errors.As on *json.SyntaxError and
// add a hint that the number of changed hosts is unknown.
func TestAPIClient_NonJSONSuccessBodyIsASyntaxError(t *testing.T) {
	for name, body := range map[string]string{
		"proxy page": "<html>please sign in</html>",
		"cut off":    `{"added":`,
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				writeTestBody(w, http.StatusCreated, body)
			}))
			t.Cleanup(server.Close)

			resp, err := newTestAPIClient(server.URL, "sk_x").Post("/things", nil)

			assert.Nil(t, resp)
			var syntaxErr *json.SyntaxError
			require.ErrorAs(t, err, &syntaxErr)
			assert.ErrorContains(t, err, "failed to decode API response")
			assert.ErrorContains(t, err, "HTTP status 201")
			assert.ErrorContains(t, err, "whether the request took effect is unknown")
		})
	}
}

func TestAPIClient_SuccessBodyWithoutEnvelope(t *testing.T) {
	get := func(t *testing.T, status int, body string) (*APIResponse, error) {
		t.Helper()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if status == http.StatusNoContent {
				w.WriteHeader(status)
				return
			}
			writeTestBody(w, status, body)
		}))
		t.Cleanup(server.Close)
		return newTestAPIClient(server.URL, "sk_x").Get("/things")
	}

	// Each of these is JSON that is kept whole for the caller to decode.
	for name, body := range map[string]string{
		"object":                           `{"added":2}`,
		"list":                             `[{"id":"a"}]`,
		"object unlike the envelope":       `{"id":"a","error":{"code":7}}`,
		"object with an unusual timestamp": `{"id":"a","timestamp":"yesterday"}`,
	} {
		t.Run(name, func(t *testing.T) {
			resp, err := get(t, http.StatusOK, body)

			require.NoError(t, err)
			assert.Equal(t, json.RawMessage(body), resp.Data)
			assert.Equal(t, json.RawMessage(body), resp.Raw)
			assert.Empty(t, resp.Error)
		})
	}

	t.Run("no content", func(t *testing.T) {
		resp, err := get(t, http.StatusNoContent, "")

		require.NoError(t, err)
		assert.Nil(t, resp.Data)
	})

	t.Run("list with an error status", func(t *testing.T) {
		_, err := get(t, http.StatusBadGateway, `["upstream broke"]`)

		var apiErr *APIError
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, `["upstream broke"]`, apiErr.Message)
	})
}
