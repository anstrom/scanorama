package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/services"
)

// runProfileRecsAgainst runs "smart-scan profile-recommendations" against a
// server with this handler.
func runProfileRecsAgainst(t *testing.T, handler http.HandlerFunc, args ...string) cliResult {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return runCLI(t, t.TempDir(), server.URL,
		append([]string{"smart-scan", "profile-recommendations"}, args...)...)
}

// serveProfileRecs answers as GetProfileRecommendations does: with a bare list.
func serveProfileRecs(t *testing.T, recs []services.ProfileRecommendation) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/smart-scan/profile-recommendations", r.URL.Path)
		writeTestJSON(w, http.StatusOK, recs)
	}
}

func TestSmartScanProfileRecs_ShowsTheServersList(t *testing.T) {
	handler := serveProfileRecs(t, []services.ProfileRecommendation{{
		OSFamily: "linux", HostCount: 7, ProfileID: "linux-server",
		ProfileName: "Linux Server", Action: "port_expansion",
	}})

	t.Run("table", func(t *testing.T) {
		got := runProfileRecsAgainst(t, handler)

		require.Equal(t, 0, got.code, got.stderr)
		for _, want := range []string{"linux", "7", "linux-server", "Linux Server", "port_expansion"} {
			assert.Contains(t, got.stdout, want)
		}
	})

	t.Run("json", func(t *testing.T) {
		got := runProfileRecsAgainst(t, handler, "--output", "json")

		require.Equal(t, 0, got.code, got.stderr)
		var recs []map[string]any
		require.NoError(t, json.Unmarshal([]byte(got.stdout), &recs))
		require.Len(t, recs, 1)
		assert.Equal(t, "linux", recs[0]["os_family"])
		assert.EqualValues(t, 7, recs[0]["host_count"])
		assert.Equal(t, "linux-server", recs[0]["profile_id"])
	})
}

func TestSmartScanProfileRecs_EmptyList(t *testing.T) {
	handler := serveProfileRecs(t, []services.ProfileRecommendation{})

	table := runProfileRecsAgainst(t, handler)
	require.Equal(t, 0, table.code, table.stderr)
	assert.Equal(t, "No profile recommendations available.\n", table.stdout)

	asJSON := runProfileRecsAgainst(t, handler, "--output", "json")
	require.Equal(t, 0, asJSON.code, asJSON.stderr)
	assert.Equal(t, "[]\n", asJSON.stdout)
}

func TestSmartScanProfileRecs_UnreadableBodyIsAnError(t *testing.T) {
	for name, body := range map[string]string{
		"proxy page":     "<html>sign in</html>",
		"cut list":       `[{"os_family":"linux"`,
		"empty body":     "",
		"not a list":     `{"message":"ok"}`,
		"wrong elements": `["linux"]`,
	} {
		t.Run(name, func(t *testing.T) {
			got := runProfileRecsAgainst(t, func(w http.ResponseWriter, _ *http.Request) {
				writeTestBody(w, http.StatusOK, body)
			})

			assert.Equal(t, 1, got.code)
			assert.Empty(t, got.stdout)
			assert.Contains(t, got.stderr, "Error: smart-scan profile-recommendations failed: ")
		})
	}
}
