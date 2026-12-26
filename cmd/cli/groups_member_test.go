package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/api/handlers"
)

func TestGroupsMemberCommands_ReportTheServersCount(t *testing.T) {
	for name, tc := range map[string]struct {
		command  string
		method   string
		hosts    string
		response handlers.GroupMembershipResponse
		want     string
	}{
		"all added": {
			"add-member", http.MethodPost, "h1,h2",
			handlers.GroupMembershipResponse{Added: new(2)},
			"2 host(s) added to group g1.\n",
		},
		"already a member": {
			"add-member", http.MethodPost, "h1",
			handlers.GroupMembershipResponse{Added: new(0)},
			"0 host(s) added to group g1. " +
				"1 of the 1 ID(s) sent changed nothing (already members or repeated).\n",
		},
		"repeated ID": {
			"add-member", http.MethodPost, "h1,h2,h1",
			handlers.GroupMembershipResponse{Added: new(2)},
			"2 host(s) added to group g1. " +
				"1 of the 3 ID(s) sent changed nothing (already members or repeated).\n",
		},
		"all removed": {
			"remove-member", http.MethodDelete, "h1",
			handlers.GroupMembershipResponse{Removed: new(1)},
			"1 host(s) removed from group g1.\n",
		},
		"not a member": {
			"remove-member", http.MethodDelete, "h1,h2",
			handlers.GroupMembershipResponse{Removed: new(1)},
			"1 host(s) removed from group g1. " +
				"1 of the 2 ID(s) sent changed nothing (not members or repeated).\n",
		},
		"add without a count": {
			"add-member", http.MethodPost, "h1",
			handlers.GroupMembershipResponse{},
			"Request to add hosts to group g1 succeeded; the server did not report how many hosts changed.\n",
		},
		"remove without a count": {
			"remove-member", http.MethodDelete, "h1",
			handlers.GroupMembershipResponse{},
			"Request to remove hosts from group g1 succeeded; the server did not report how many hosts changed.\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, tc.method, r.Method)
				assert.Equal(t, "/api/v1/groups/g1/hosts", r.URL.Path)
				var body handlers.GroupMembershipRequest
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				assert.NotEmpty(t, body.HostIDs)
				writeTestJSON(w, http.StatusOK, tc.response)
			}))
			t.Cleanup(server.Close)

			got := runCLI(t, t.TempDir(), server.URL, "groups", tc.command, "g1", "--hosts", tc.hosts)

			require.Equal(t, 0, got.code, got.stderr)
			assert.Equal(t, tc.want, got.stdout)
		})
	}
}

// A 204 has no body and so no count; a body of another shape is unreadable.
func TestGroupsMemberCommands_OtherSuccessResponses(t *testing.T) {
	serve := func(status int, body string) cliResult {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeTestBody(w, status, body)
		}))
		t.Cleanup(server.Close)
		return runCLI(t, t.TempDir(), server.URL, "groups", "add-member", "g1", "--hosts", "h1")
	}

	noContent := serve(http.StatusNoContent, "")
	assert.Equal(t, 0, noContent.code, noContent.stderr)
	assert.Contains(t, noContent.stdout, "the server did not report how many hosts changed")

	list := serve(http.StatusOK, `["h1"]`)
	assert.Equal(t, 1, list.code)
	assert.Empty(t, list.stdout)
	assert.Contains(t, list.stderr, "Error: add hosts to group failed: failed to decode API response")
}
