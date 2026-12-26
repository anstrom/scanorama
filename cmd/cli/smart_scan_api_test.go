package cli

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

// runProfileRecsAgainst runs "smart-scan profile-recommendations" with args
// against a server that answers its endpoint with body.
func runProfileRecsAgainst(t *testing.T, body string, args ...string) cliResult {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/smart-scan/profile-recommendations" {
			writeTestError(w, http.StatusNotFound, "unexpected request "+r.Method+" "+r.URL.Path)
			return
		}
		writeTestBody(w, http.StatusOK, body)
	}))
	t.Cleanup(server.Close)
	return runCLI(t, t.TempDir(), server.URL, append([]string{"smart-scan", "profile-recommendations"}, args...)...)
}

// The endpoint answers with a bare JSON list, without a {"data": ...} envelope.
func TestProfileRecommendations_ShowsTheServersList(t *testing.T) {
	const body = `[
		{"os_family":"linux","host_count":12,"profile_id":"linux-server","profile_name":"Linux Server",
		 "action":"port_expansion"},
		{"os_family":"windows","host_count":3,"profile_id":"windows-server","profile_name":"Windows Server",
		 "action":"port_expansion"}]` + "\n"

	t.Run("table", func(t *testing.T) {
		got := runProfileRecsAgainst(t, body)

		assert.Equal(t, 0, got.code, got.stderr)
		assert.Empty(t, got.stderr)
		for _, want := range []string{
			"linux", "12", "linux-server", "Linux Server",
			"windows", "3", "windows-server", "Windows Server", "port_expansion",
		} {
			assert.Contains(t, got.stdout, want)
		}
		assert.NotContains(t, got.stdout, "No profile recommendations available.")
	})

	t.Run("json", func(t *testing.T) {
		got := runProfileRecsAgainst(t, body, "--output", "json")

		assert.Equal(t, 0, got.code, got.stderr)
		assert.JSONEq(t, body, got.stdout)
	})
}

func TestProfileRecommendations_EmptyList(t *testing.T) {
	t.Run("table", func(t *testing.T) {
		got := runProfileRecsAgainst(t, "[]\n")

		assert.Equal(t, 0, got.code, got.stderr)
		assert.Equal(t, "No profile recommendations available.\n", got.stdout)
	})

	for _, body := range []string{"[]", "null"} {
		t.Run("json from "+body, func(t *testing.T) {
			got := runProfileRecsAgainst(t, body, "--output", "json")

			assert.Equal(t, 0, got.code, got.stderr)
			assert.Equal(t, "[]\n", got.stdout)
		})
	}
}

func TestProfileRecommendations_UnreadableBodyIsAnError(t *testing.T) {
	for name, body := range map[string]string{
		"not JSON":       "<html>please sign in</html>",
		"cut off":        `[{"os_family":"linux"`,
		"empty":          "",
		"not a list":     `{"recommendations":[]}`,
		"wrong elements": `["linux"]`,
	} {
		for _, output := range []string{outputFormatTable, outputFormatJSON} {
			t.Run(name+" "+output, func(t *testing.T) {
				got := runProfileRecsAgainst(t, body, "--output", output)

				assert.Equal(t, 1, got.code)
				assert.Contains(t, got.stderr, "Error: smart-scan profile-recommendations failed: "+
					"failed to decode API response: ")
				assert.Empty(t, got.stdout)
			})
		}
	}
}
