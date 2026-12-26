package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ─── displayGroupsTable ───────────────────────────────────────────────────────

func TestDisplayGroupsTable(t *testing.T) {
	tests := []struct {
		name            string
		groups          []hostGroup
		expectedHeaders []string
		expectedRows    int
		expectNoRows    bool
	}{
		{
			name:            "empty_list",
			groups:          []hostGroup{},
			expectedHeaders: []string{},
			expectedRows:    0,
			expectNoRows:    true,
		},
		{
			name: "single_group",
			groups: []hostGroup{
				{
					ID:          "aaa-111",
					Name:        "Production",
					Description: "Prod servers",
					Color:       "#FF0000",
					MemberCount: 5,
					CreatedAt:   "2024-01-01T00:00:00Z",
					UpdatedAt:   "2024-01-02T00:00:00Z",
				},
			},
			expectedHeaders: []string{"ID", "NAME", "DESCRIPTION", "COLOR", "MEMBERS", "CREATED"},
			expectedRows:    1,
			expectNoRows:    false,
		},
		{
			name: "multiple_groups",
			groups: []hostGroup{
				{
					ID:          "aaa-111",
					Name:        "Production",
					Description: "Prod servers",
					Color:       "#FF0000",
					MemberCount: 10,
					CreatedAt:   "2024-01-01T00:00:00Z",
					UpdatedAt:   "2024-01-01T00:00:00Z",
				},
				{
					ID:          "bbb-222",
					Name:        "Staging",
					Description: "Staging environment",
					Color:       "#00FF00",
					MemberCount: 3,
					CreatedAt:   "2024-02-01T00:00:00Z",
					UpdatedAt:   "2024-02-02T00:00:00Z",
				},
				{
					ID:          "ccc-333",
					Name:        "Lab",
					Description: "",
					Color:       "",
					MemberCount: 0,
					CreatedAt:   "2024-03-01T00:00:00Z",
					UpdatedAt:   "2024-03-01T00:00:00Z",
				},
			},
			expectedHeaders: []string{"ID", "NAME", "DESCRIPTION", "COLOR", "MEMBERS", "CREATED"},
			expectedRows:    3,
			expectNoRows:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			oldStdout := os.Stdout
			r, w, err := os.Pipe()
			require.NoError(t, err)
			os.Stdout = w

			displayGroupsTable(tt.groups)

			w.Close()
			os.Stdout = oldStdout

			var buf bytes.Buffer
			_, err = buf.ReadFrom(r)
			require.NoError(t, err)

			output := buf.String()

			if tt.expectNoRows {
				assert.Contains(t, output, groupsNoGroupsFound)
				return
			}

			for _, header := range tt.expectedHeaders {
				assert.Contains(t, output, header, "Table should contain header: %s", header)
			}

			// Count data rows: lines with pipe separators that are not borders,
			// separators, or the header row (which contains "NAME" in all caps).
			lines := strings.Split(output, "\n")
			dataRows := 0
			for _, line := range lines {
				trimmed := strings.TrimSpace(line)
				if trimmed == "" {
					continue
				}
				isBorder := strings.ContainsAny(trimmed[:1], "┌└├")
				isSeparator := strings.Contains(line, "─")
				isHeader := strings.Contains(line, "NAME") && strings.Contains(line, "MEMBERS")
				if !isBorder && !isSeparator && !isHeader && strings.Count(line, "│") >= 2 {
					dataRows++
				}
			}
			assert.Equal(t, tt.expectedRows, dataRows,
				"expected %d data rows, got %d\n%s", tt.expectedRows, dataRows, output)

			for _, g := range tt.groups {
				assert.Contains(t, output, g.ID)
				assert.Contains(t, output, g.Name)
			}
		})
	}
}

// ─── displayGroupsJSON ────────────────────────────────────────────────────────

func TestDisplayGroupsJSON(t *testing.T) {
	tests := []struct {
		name   string
		groups []hostGroup
		count  int
	}{
		{
			name:   "empty_list",
			groups: []hostGroup{},
			count:  0,
		},
		{
			name: "single_group",
			groups: []hostGroup{
				{
					ID:          "aaa-111",
					Name:        "Production",
					Description: "Prod servers",
					Color:       "#FF0000",
					MemberCount: 5,
					CreatedAt:   "2024-01-01T00:00:00Z",
					UpdatedAt:   "2024-01-02T00:00:00Z",
				},
			},
			count: 1,
		},
		{
			name: "multiple_groups",
			groups: []hostGroup{
				{
					ID:   "aaa-111",
					Name: "Production",
				},
				{
					ID:   "bbb-222",
					Name: "Staging",
				},
			},
			count: 2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			oldStdout := os.Stdout
			r, w, err := os.Pipe()
			require.NoError(t, err)
			os.Stdout = w

			displayGroupsJSON(tt.groups)

			w.Close()
			os.Stdout = oldStdout

			var buf bytes.Buffer
			_, err = buf.ReadFrom(r)
			require.NoError(t, err)

			output := buf.String()
			require.NotEmpty(t, output)

			// Must be valid JSON.
			var raw map[string]interface{}
			require.NoError(t, json.Unmarshal([]byte(output), &raw),
				"output must be valid JSON: %s", output)

			// Top-level keys must be present.
			assert.Contains(t, raw, "groups", "JSON should have 'groups' key")
			assert.Contains(t, raw, "count", "JSON should have 'count' key")

			count, ok := raw["count"].(float64)
			require.True(t, ok, "'count' should be a number")
			assert.Equal(t, float64(tt.count), count)

			groups, ok := raw["groups"].([]interface{})
			require.True(t, ok, "'groups' should be an array")
			assert.Len(t, groups, tt.count)

			// Verify indentation is present (pretty-printed).
			assert.Contains(t, output, "  ")
		})
	}
}

func TestDisplayGroupsJSON_NilSlice(t *testing.T) {
	oldStdout := os.Stdout
	r, w, err := os.Pipe()
	require.NoError(t, err)
	os.Stdout = w

	displayGroupsJSON(nil)

	w.Close()
	os.Stdout = oldStdout

	var buf bytes.Buffer
	_, err = buf.ReadFrom(r)
	require.NoError(t, err)

	output := buf.String()
	require.NotEmpty(t, output)

	var raw map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(output), &raw))

	groups, ok := raw["groups"].([]interface{})
	require.True(t, ok, "'groups' should be an array even when nil was passed")
	assert.Len(t, groups, 0)

	count, ok := raw["count"].(float64)
	require.True(t, ok)
	assert.Equal(t, float64(0), count)
}

// ─── displayGroupMembersTable ─────────────────────────────────────────────────

func TestDisplayGroupMembersTable_ShowsTheDisplayName(t *testing.T) {
	out := captureStdout(t, func() {
		displayGroupMembersTable([]groupMember{
			{ID: "host-a", IPAddress: "192.0.2.10", Hostname: "old.example.test",
				DisplayName: "new.example.test", DisplayNameSource: "ptr"},
			{ID: "host-b", IPAddress: "192.0.2.12", DisplayName: "192.0.2.12", DisplayNameSource: "ip"},
		})
	})

	assert.Contains(t, out, "NAME")
	assert.NotContains(t, out, "HOSTNAME")
	assert.Contains(t, out, "new.example.test")
	assert.NotContains(t, out, "old.example.test")
	assert.Equal(t, 1, strings.Count(out, "192.0.2.12"), "an address is not repeated as a name")
}

// ─── displayGroupMembersJSON ──────────────────────────────────────────────────

func TestDisplayGroupMembersJSON(t *testing.T) {
	tests := []struct {
		name    string
		members []groupMember
		count   int
	}{
		{
			name:    "empty_list",
			members: []groupMember{},
			count:   0,
		},
		{
			name: "single_member",
			members: []groupMember{
				{
					ID:        "host-aaa",
					IPAddress: "10.0.0.1",
					Hostname:  "web-01",
					Status:    "up",
					LastSeen:  "2024-06-01T12:00:00Z",
				},
			},
			count: 1,
		},
		{
			name: "multiple_members",
			members: []groupMember{
				{
					ID:        "host-aaa",
					IPAddress: "10.0.0.1",
					Status:    "up",
					LastSeen:  "2024-06-01T12:00:00Z",
				},
				{
					ID:        "host-bbb",
					IPAddress: "10.0.0.2",
					Hostname:  "db-01",
					Status:    "down",
					LastSeen:  "2024-05-31T00:00:00Z",
				},
			},
			count: 2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			oldStdout := os.Stdout
			r, w, err := os.Pipe()
			require.NoError(t, err)
			os.Stdout = w

			displayGroupMembersJSON(tt.members)

			w.Close()
			os.Stdout = oldStdout

			var buf bytes.Buffer
			_, err = buf.ReadFrom(r)
			require.NoError(t, err)

			output := buf.String()
			require.NotEmpty(t, output)

			// Must be valid JSON.
			var raw map[string]interface{}
			require.NoError(t, json.Unmarshal([]byte(output), &raw),
				"output must be valid JSON: %s", output)

			// Top-level keys must be present.
			assert.Contains(t, raw, "members", "JSON should have 'members' key")
			assert.Contains(t, raw, "count", "JSON should have 'count' key")

			count, ok := raw["count"].(float64)
			require.True(t, ok, "'count' should be a number")
			assert.Equal(t, float64(tt.count), count)

			members, ok := raw["members"].([]interface{})
			require.True(t, ok, "'members' should be an array")
			assert.Len(t, members, tt.count)

			// Verify indentation is present (pretty-printed).
			assert.Contains(t, output, "  ")
		})
	}
}

func TestDisplayGroupMembersJSON_NilSlice(t *testing.T) {
	oldStdout := os.Stdout
	r, w, err := os.Pipe()
	require.NoError(t, err)
	os.Stdout = w

	displayGroupMembersJSON(nil)

	w.Close()
	os.Stdout = oldStdout

	var buf bytes.Buffer
	_, err = buf.ReadFrom(r)
	require.NoError(t, err)

	output := buf.String()
	require.NotEmpty(t, output)

	var raw map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(output), &raw))

	members, ok := raw["members"].([]interface{})
	require.True(t, ok, "'members' should be an array even when nil was passed")
	assert.Len(t, members, 0)

	count, ok := raw["count"].(float64)
	require.True(t, ok)
	assert.Equal(t, float64(0), count)
}

// ─── Command structure ────────────────────────────────────────────────────────

func TestGroupsCommandStructure(t *testing.T) {
	t.Run("groups help lists subcommands", func(t *testing.T) {
		out, errOut, err := executeCommand("groups", "--help")

		require.NoError(t, err)
		all := combined(out, errOut)
		assert.Contains(t, all, "list", "groups help should list the list subcommand")
		assert.Contains(t, all, "show", "groups help should list the show subcommand")
		assert.Contains(t, all, "create", "groups help should list the create subcommand")
		assert.Contains(t, all, "update", "groups help should list the update subcommand")
		assert.Contains(t, all, "delete", "groups help should list the delete subcommand")
		assert.Contains(t, all, "members", "groups help should list the members subcommand")
		assert.Contains(t, all, "add-member", "groups help should list the add-member subcommand")
		assert.Contains(t, all, "remove-member", "groups help should list the remove-member subcommand")
	})

	t.Run("groups show requires exactly one arg", func(t *testing.T) {
		_, _, err := executeCommand("groups", "show")
		assert.Error(t, err, "groups show with no args should fail")
	})

	t.Run("groups delete requires exactly one arg", func(t *testing.T) {
		_, _, err := executeCommand("groups", "delete")
		assert.Error(t, err, "groups delete with no args should fail")
	})

	t.Run("groups members requires exactly one arg", func(t *testing.T) {
		_, _, err := executeCommand("groups", "members")
		assert.Error(t, err, "groups members with no args should fail")
	})

	t.Run("groups add-member requires exactly one arg", func(t *testing.T) {
		_, _, err := executeCommand("groups", "add-member")
		assert.Error(t, err, "groups add-member with no args should fail")
	})

	t.Run("groups create requires exactly one arg", func(t *testing.T) {
		_, _, err := executeCommand("groups", "create")
		assert.Error(t, err, "groups create with no args should fail")
	})

	t.Run("groups create help shows flags", func(t *testing.T) {
		out, errOut, err := executeCommand("groups", "create", "--help")

		require.NoError(t, err)
		all := combined(out, errOut)
		assert.Contains(t, all, "--description", "groups create help should show --description flag")
		assert.Contains(t, all, "--color", "groups create help should show --color flag")
		assert.Contains(t, all, "--output", "groups create help should show --output flag")
	})

	t.Run("groups update help shows flags", func(t *testing.T) {
		out, errOut, err := executeCommand("groups", "update", "--help")

		require.NoError(t, err)
		all := combined(out, errOut)
		assert.Contains(t, all, "--name", "groups update help should show --name flag")
		assert.Contains(t, all, "--description", "groups update help should show --description flag")
		assert.Contains(t, all, "--color", "groups update help should show --color flag")
	})

	t.Run("groups add-member help shows hosts flag", func(t *testing.T) {
		out, errOut, err := executeCommand("groups", "add-member", "--help")

		require.NoError(t, err)
		all := combined(out, errOut)
		assert.Contains(t, all, "--hosts", "groups add-member help should show --hosts flag")
	})

	t.Run("groups remove-member help shows hosts flag", func(t *testing.T) {
		out, errOut, err := executeCommand("groups", "remove-member", "--help")

		require.NoError(t, err)
		all := combined(out, errOut)
		assert.Contains(t, all, "--hosts", "groups remove-member help should show --hosts flag")
	})
}

// ─── splitHosts ───────────────────────────────────────────────────────────────

func TestSplitHosts(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected []string
	}{
		{
			name:     "single host",
			input:    "host-aaa",
			expected: []string{"host-aaa"},
		},
		{
			name:     "multiple hosts",
			input:    "host-aaa,host-bbb,host-ccc",
			expected: []string{"host-aaa", "host-bbb", "host-ccc"},
		},
		{
			name:     "hosts with spaces",
			input:    " host-aaa , host-bbb ",
			expected: []string{"host-aaa", "host-bbb"},
		},
		{
			name:     "empty string",
			input:    "",
			expected: []string{},
		},
		{
			name:     "only commas",
			input:    ",,,",
			expected: []string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := splitHosts(tt.input)
			assert.Equal(t, tt.expected, result)
		})
	}
}

// ─── fetchGroupMembers ────────────────────────────────────────────────────────

// membersServer serves pages[n-1] as page n of a group's members, with the
// total_pages that page reports. A page past the end is empty.
func membersServer(t *testing.T, totalPages []int, pages ...[]int) *httptest.Server {
	t.Helper()
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		assert.Equal(t, "/api/v1/groups/g1/hosts", r.URL.Path)
		assert.Equal(t, strconv.Itoa(requests), r.URL.Query().Get("page"))
		assert.Equal(t, "100", r.URL.Query().Get("page_size"))

		data := make([]groupMember, 0)
		total := totalPages[len(totalPages)-1]
		if requests <= len(pages) {
			total = totalPages[requests-1]
			for _, n := range pages[requests-1] {
				data = append(data, groupMember{ID: fmt.Sprintf("host-%d", n)})
			}
		}
		w.Header().Set("Content-Type", "application/json")
		assert.NoError(t, json.NewEncoder(w).Encode(map[string]any{
			"data":       data,
			"pagination": map[string]any{"page": requests, "total_pages": total},
		}))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// numbers returns from..to inclusive.
func numbers(from, to int) []int {
	out := make([]int, 0, to-from+1)
	for n := from; n <= to; n++ {
		out = append(out, n)
	}
	return out
}

func TestGroupsMembersListsEveryPage(t *testing.T) {
	srv := membersServer(t, []int{2, 2}, numbers(1, 100), numbers(101, 120))
	useServerEnv(t, srv.URL, "")
	previous := groupsOutput
	groupsOutput = outputFormatJSON
	t.Cleanup(func() { groupsOutput = previous })

	out := captureStdout(t, func() { require.NoError(t, executeGroupsMembers("g1")) })

	var raw map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &raw))
	assert.EqualValues(t, 120, raw["count"])
	assert.Len(t, raw["members"], 120)
}

func TestFetchGroupMembers(t *testing.T) {
	for _, tc := range []struct {
		name       string
		totalPages []int
		pages      [][]int
		want       []string
	}{
		{"no members", []int{0}, [][]int{{}}, []string{}},
		{
			"member added during the read is not repeated",
			[]int{2, 2}, [][]int{{1, 2}, {2, 3}}, []string{"host-1", "host-2", "host-3"},
		},
		{
			"page of repeats does not end the read",
			[]int{2, 3, 3}, [][]int{{1, 2}, {1, 2}, {3}}, []string{"host-1", "host-2", "host-3"},
		},
		{
			"group that shrank ends at the empty page",
			[]int{3, 3}, [][]int{{1, 2}, {}}, []string{"host-1", "host-2"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := membersServer(t, tc.totalPages, tc.pages...)

			members, err := fetchGroupMembers(newTestAPIClient(srv.URL, ""), "g1")
			require.NoError(t, err)

			ids := make([]string, 0, len(members))
			for i := range members {
				ids = append(ids, members[i].ID)
			}
			assert.NotNil(t, members)
			assert.Equal(t, tc.want, ids)
		})
	}
}

func TestFetchGroupMembers_Ends(t *testing.T) {
	// repeats answers every request with the same member and claims pages
	// pages; otherwise each page brings a new one and the count keeps growing.
	for _, tc := range []struct {
		name     string
		repeats  bool
		pages    func(page int) int
		requests int
	}{
		{
			"same member under a page count that is too large",
			true, func(int) int { return 1_000_000 }, groupMembersSparePages + 2,
		},
		{
			"page count that stays ahead of the pages",
			false, func(page int) int { return page + 2 }, 3 + groupMembersSparePages,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests++
				id := "host-1"
				if !tc.repeats {
					id = fmt.Sprintf("host-%d", requests)
				}
				assert.NoError(t, json.NewEncoder(w).Encode(map[string]any{
					"data":       []groupMember{{ID: id}},
					"pagination": map[string]any{"total_pages": tc.pages(requests)},
				}))
			}))
			t.Cleanup(srv.Close)

			members, err := fetchGroupMembers(newTestAPIClient(srv.URL, ""), "g1")
			require.ErrorContains(t, err, "the member list did not end")
			assert.Nil(t, members, "an incomplete list is not returned")
			assert.Equal(t, tc.requests, requests)
		})
	}
}

func TestGroupsMembersFailsWithoutAList(t *testing.T) {
	type answer struct {
		status int
		body   string
	}
	for _, tc := range []struct {
		name  string
		pages []answer // the answer to each request in turn
		want  string
	}{
		{"unknown group", []answer{{http.StatusNotFound, `{"message":"group not found"}`}}, "group not found"},
		{"second page fails", []answer{
			{http.StatusOK, `{"data":[{"id":"host-1"}],"pagination":{"total_pages":2}}`},
			{http.StatusInternalServerError, `{"message":"database is gone"}`},
		}, "database is gone"},
		{"not JSON", []answer{{http.StatusOK, "<html>proxy</html>"}}, "failed to decode API response"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				page := tc.pages[min(requests, len(tc.pages)-1)]
				requests++
				w.WriteHeader(page.status)
				_, _ = w.Write([]byte(page.body))
			}))
			t.Cleanup(srv.Close)
			useServerEnv(t, srv.URL, "")

			var err error
			out := captureStdout(t, func() { err = executeGroupsMembers("g1") })

			require.ErrorContains(t, err, tc.want)
			assert.Empty(t, out, "no partial list")
			assert.Equal(t, len(tc.pages), requests)
		})
	}
}

// ─── add-member / remove-member ───────────────────────────────────────────────

const (
	memberHostA = "6f1c2b1e-0000-4000-8000-00000000000a"
	memberHostB = "6f1c2b1e-0000-4000-8000-00000000000b"
)

// memberChangeServer answers a membership change of hosts with status and body.
func memberChangeServer(t *testing.T, add bool, hosts []string, status int, body string) *httptest.Server {
	t.Helper()
	method := http.MethodDelete
	if add {
		method = http.MethodPost
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, method, r.Method)
		assert.Equal(t, "/api/v1/groups/g1/hosts", r.URL.Path)
		var sent map[string]any
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&sent))
		ids := make([]any, 0, len(hosts))
		for _, host := range hosts {
			ids = append(ids, host)
		}
		assert.Equal(t, map[string]any{"host_ids": ids}, sent)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// setGroupsHosts sets the --hosts value for one test.
func setGroupsHosts(t *testing.T, hosts ...string) {
	t.Helper()
	previous := groupsHosts
	groupsHosts = strings.Join(hosts, ",")
	t.Cleanup(func() { groupsHosts = previous })
}

func TestGroupsMemberChange_ReportsTheServersCount(t *testing.T) {
	for _, tc := range []struct {
		name  string
		add   bool
		hosts []string
		body  string
		want  string
	}{
		{
			"all added", true, []string{memberHostA, memberHostB}, `{"added":2}`,
			"2 host(s) added to group g1.\n",
		},
		{
			"none added", true, []string{memberHostA, memberHostB}, `{"added":0}`,
			"0 host(s) added to group g1; 2 already in the group.\n",
		},
		{
			"some added", true, []string{memberHostA, memberHostB}, `{"added":1}`,
			"1 host(s) added to group g1; 1 already in the group.\n",
		},
		{
			"added ID listed twice", true, []string{memberHostA, memberHostA}, `{"added":1}`,
			"1 host(s) added to group g1.\n",
		},
		{
			"member listed twice", true, []string{memberHostA, memberHostA}, `{"added":0}`,
			"0 host(s) added to group g1; 1 already in the group.\n",
		},
		{
			"added ID spelled two ways", true,
			[]string{memberHostA, strings.ToUpper(memberHostA)}, `{"added":1}`,
			"1 host(s) added to group g1.\n",
		},
		{
			"all removed", false, []string{memberHostA, memberHostB}, `{"removed":2}`,
			"2 host(s) removed from group g1.\n",
		},
		{
			"none removed", false, []string{memberHostA, memberHostB}, `{"removed":0}`,
			"0 host(s) removed from group g1; 2 not in the group.\n",
		},
		{
			"some removed", false, []string{memberHostA, memberHostB}, `{"removed":1}`,
			"1 host(s) removed from group g1; 1 not in the group.\n",
		},
		{
			"removed ID listed twice", false, []string{memberHostA, memberHostA}, `{"removed":1}`,
			"1 host(s) removed from group g1.\n",
		},
		{
			"non-member listed twice", false, []string{memberHostA, memberHostA}, `{"removed":0}`,
			"0 host(s) removed from group g1; 1 not in the group.\n",
		},
		{
			"removed ID spelled two ways", false,
			[]string{memberHostA, strings.ToUpper(memberHostA)}, `{"removed":1}`,
			"1 host(s) removed from group g1.\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useServerEnv(t, memberChangeServer(t, tc.add, tc.hosts, http.StatusOK, tc.body).URL, "")
			setGroupsHosts(t, tc.hosts...)

			out := captureStdout(t, func() { require.NoError(t, executeGroupsMemberChange("g1", tc.add)) })

			assert.Equal(t, tc.want, out)
		})
	}
}

// The count reaches stdout of the command itself, with a zero exit status.
func TestGroupsMemberCommands_PrintTheCount(t *testing.T) {
	hosts := []string{memberHostA, memberHostB}
	for _, tc := range []struct {
		command string
		add     bool
		body    string
		want    string
	}{
		{"add-member", true, `{"added":1}`, "1 host(s) added to group g1; 1 already in the group.\n"},
		{"remove-member", false, `{"removed":0}`, "0 host(s) removed from group g1; 2 not in the group.\n"},
	} {
		t.Run(tc.command, func(t *testing.T) {
			srv := memberChangeServer(t, tc.add, hosts, http.StatusOK, tc.body)

			got := runCLI(t, t.TempDir(), srv.URL,
				"groups", tc.command, "g1", "--hosts", strings.Join(hosts, ","))

			assert.Equal(t, 0, got.code)
			assert.Equal(t, tc.want, got.stdout)
			assert.Empty(t, got.stderr)
		})
	}
}

func TestGroupsMemberChange_FailsWithoutACount(t *testing.T) {
	const undecoded, unusable = "failed to decode API response", "the API response has no usable"
	for _, tc := range []struct {
		name  string
		add   bool
		body  string
		cause string
	}{
		{"empty body", true, "", undecoded},
		{"not JSON", true, "<html>proxy</html>", undecoded},
		{"truncated JSON", true, `{"added":`, undecoded},
		{"JSON of another shape", true, `[1]`, undecoded},
		{"no count", true, `{}`, unusable},
		{"null count", true, `{"added":null}`, unusable},
		{"count is not a number", true, `{"added":"1"}`, undecoded},
		{"count of the other operation", true, `{"removed":1}`, unusable},
		{"more than were sent", true, `{"added":2}`, unusable},
		{"negative count", true, `{"added":-1}`, unusable},
		{"not JSON on remove", false, "<html>proxy</html>", undecoded},
		{"no count on remove", false, `{}`, unusable},
		{"count of the other operation on remove", false, `{"added":1}`, unusable},
		{"negative count on remove", false, `{"removed":-1}`, unusable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			command := "remove-member"
			if tc.add {
				command = "add-member"
			}
			srv := memberChangeServer(t, tc.add, []string{memberHostA}, http.StatusOK, tc.body)

			got := runCLI(t, t.TempDir(), srv.URL, "groups", command, "g1", "--hosts", memberHostA)

			assert.Equal(t, 1, got.code)
			assert.Empty(t, got.stdout, "no success message without a count")
			assert.Contains(t, got.stderr, "the request may have been applied, but how many hosts changed is unknown")
			assert.Contains(t, got.stderr, "scanorama groups members g1")
			assert.Contains(t, got.stderr, tc.cause)
		})
	}
}

// An error status gets no hint that the change may have been made.
func TestGroupsMemberChange_ErrorStatusHasNoHint(t *testing.T) {
	srv := memberChangeServer(t, true, []string{memberHostA}, http.StatusBadGateway, "<html>proxy</html>")

	got := runCLI(t, t.TempDir(), srv.URL, "groups", "add-member", "g1", "--hosts", memberHostA)

	assert.Equal(t, 1, got.code)
	assert.Equal(t, "Error: add hosts to group failed: <html>proxy</html>\n", got.stderr)
	assert.NotContains(t, got.stderr, "may have been applied")
	assert.NotContains(t, got.stderr, "scanorama groups members")
}

// TestGroupsListShortensDescriptionByCharacters checks that `groups list` keeps
// maxDescriptionLength characters of a long description, whole (#1981).
func TestGroupsListShortensDescriptionByCharacters(t *testing.T) {
	for name, tc := range map[string]struct{ description, want string }{
		"two-byte at the limit": {
			strings.Repeat("ø", maxDescriptionLength),
			strings.Repeat("ø", maxDescriptionLength),
		},
		"byte cut would split a character": {
			"a" + strings.Repeat("ø", maxDescriptionLength),
			"a" + strings.Repeat("ø", maxDescriptionLength-1) + "...",
		},
		"ASCII over the limit": {
			strings.Repeat("a", maxDescriptionLength+1),
			strings.Repeat("a", maxDescriptionLength) + "...",
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				assert.NoError(t, json.NewEncoder(w).Encode(groupsListResponse{
					Groups: []hostGroup{{ID: "g1", Name: "lab", Description: tc.description}},
					Total:  1,
				}))
			}))
			t.Cleanup(srv.Close)
			useServerEnv(t, srv.URL, "")

			out := captureStdout(t, func() { require.NoError(t, executeGroupsList()) })

			assert.True(t, utf8.ValidString(out), "output must be valid UTF-8")
			assert.Contains(t, out, " "+tc.want+" ")
		})
	}
}
