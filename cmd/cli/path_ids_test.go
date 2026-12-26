package cli

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCLIPathIDs(t *testing.T) {
	previous := groupsName
	groupsName = "updated"
	t.Cleanup(func() { groupsName = previous })
	setGroupsHosts(t, memberHostA)

	add := func(id string) error { return executeGroupsMemberChange(id, true) }
	remove := func(id string) error { return executeGroupsMemberChange(id, false) }
	for _, tc := range []struct {
		name, method, prefix, suffix, response string
		run                                    func(string) error
	}{
		{"show", "GET", "/groups/", "", `{"id":"g1"}`, executeGroupsShow},
		{"update", "PUT", "/groups/", "", `{"id":"g1"}`, executeGroupsUpdate},
		{"delete", "DELETE", "/groups/", "", `{}`, executeGroupsDelete},
		{"members", "GET", "/groups/", "/hosts?page=1&page_size=100", `{"data":[]}`, executeGroupsMembers},
		{"add", "POST", "/groups/", "/hosts", `{"added":1}`, add},
		{"remove", "DELETE", "/groups/", "/hosts", `{"removed":1}`, remove},
		{"stage", "GET", "/smart-scan/hosts/", "/stage", `{"stage":"basic"}`, executeSmartScanStage},
		{"trigger", "POST", "/smart-scan/hosts/", "/trigger", `{"queued":false}`, executeSmartScanTrigger},
	} {
		for _, id := range []struct{ name, raw, escaped string }{
			{"ordinary", memberHostA, memberHostA},
			{"reserved", "a..b ?x#%2F", "a..b%20%3Fx%23%252F"},
			{"empty", "", ""},
			{"slash", "a/b", ""},
			{"dot", ".", ""},
			{"double_dot", "..", ""},
		} {
			t.Run(tc.name+"/"+id.name, func(t *testing.T) {
				var requests []string
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					// Check the original encoding and query on the wire.
					requests = append(requests, r.Method+" "+r.RequestURI)
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(tc.response))
				}))
				useServerEnv(t, srv.URL, "")
				err := tc.run(id.raw)
				srv.Close()
				if id.escaped == "" {
					require.ErrorContains(t, err, "ID must be")
					assert.Empty(t, requests)
					return
				}
				require.NoError(t, err)
				want := tc.method + " /api/v1" + tc.prefix + id.escaped + tc.suffix
				assert.Equal(t, []string{want}, requests)
			})
		}
	}
}
