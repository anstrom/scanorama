package mcpserver

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const notesPath = "/api/v1/hosts/" + testHostID

// notesAPI is a fake API that stores one host's notes.
type notesAPI struct {
	*fakeAPI
	notesMu sync.Mutex
	stored  string
}

func newNotesAPI(t *testing.T, notes string) *notesAPI {
	api := &notesAPI{fakeAPI: newFakeAPI(t), stored: notes}
	api.json("GET "+notesPath, func() any { return updatedHost(map[string]any{"notes": api.notes()})() })
	api.routes["PUT "+notesPath] = func(w http.ResponseWriter, _ *http.Request, body []byte) {
		var in map[string]string
		assert.NoError(t, json.Unmarshal(body, &in))
		api.notesMu.Lock()
		api.stored = in["notes"]
		api.notesMu.Unlock()
		assert.NoError(t, json.NewEncoder(w).Encode(updatedHost(nil)()))
	}
	return api
}

func (a *notesAPI) notes() string {
	a.notesMu.Lock()
	defer a.notesMu.Unlock()
	return a.stored
}

func TestAppendNotes(t *testing.T) {
	long := "Rack 4\n- PSU A: replaced\n\n" + strings.Repeat("x", 3000)
	for _, tc := range []struct{ name, stored, text, want string }{
		{"to empty notes", "", "PSU B: ok", "PSU B: ok"},
		{"on a new line", "Rack 4", "PSU B: ok", "Rack 4\nPSU B: ok"},
		{"after a final line break", "Rack 4\n\n", "PSU B: ok", "Rack 4\n\nPSU B: ok"},
		{"to notes get_host cuts", long, "- PSU B: ok\n- Fan: ok", long + "\n- PSU B: ok\n- Fan: ok"},
		{"up to the limit", strings.Repeat("ø", maxNotesRunes-2), "ø", strings.Repeat("ø", maxNotesRunes-2) + "\nø"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newNotesAPI(t, tc.stored)
			cs := connect(t, api, Options{AllowWrites: true})
			out := withNotice(t, call(t, cs, "append_notes", map[string]any{"host_id": testHostID, "text": tc.text}))
			assert.Equal(t, testHostID, out["host"].(map[string]any)["id"])
			assert.Equal(t, tc.want, api.notes())
		})
	}

	for _, tc := range []struct{ name, stored, text, wantErr string }{
		{"over the limit", strings.Repeat("ø", maxNotesRunes-1), "ø", "max 10000"},
		{"blank text", "Rack 4", " \n", "text is required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newNotesAPI(t, tc.stored)
			cs := connect(t, api, Options{AllowWrites: true})
			res := call(t, cs, "append_notes", map[string]any{"host_id": testHostID, "text": tc.text})
			assert.True(t, res.IsError)
			assert.Contains(t, text(t, res), tc.wantErr)
			assert.Empty(t, api.writes())
		})
	}

	t.Run("unknown host", func(t *testing.T) {
		api := newFakeAPI(t)
		api.status("GET "+notesPath, http.StatusNotFound, "host not found")
		cs := connect(t, api, Options{AllowWrites: true})
		res := call(t, cs, "append_notes", map[string]any{"host_id": testHostID, "text": "x"})
		assert.True(t, res.IsError)
		assert.Contains(t, text(t, res), "host not found")
		assert.Empty(t, api.writes())
	})

	t.Run("calls at the same time all arrive", func(t *testing.T) {
		const calls = 8
		api := newNotesAPI(t, "")
		cs := connect(t, api, Options{AllowWrites: true})
		var wg sync.WaitGroup
		for range calls {
			wg.Go(func() {
				res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
					Name: "append_notes", Arguments: map[string]any{"host_id": testHostID, "text": "line"},
				})
				if assert.NoError(t, err) {
					assert.False(t, res.IsError)
				}
			})
		}
		wg.Wait()
		assert.Equal(t, strings.TrimSuffix(strings.Repeat("line\n", calls), "\n"), api.notes())
	})
}

func TestSetNotes_KeepsNotesThatAreCutOnRead(t *testing.T) {
	// The line breaks at the end do not count: get_host drops them.
	whole := strings.Repeat("x", maxNotesOutputRunes) + "\n\n"
	cut := whole + "x"
	set := func(t *testing.T, api *notesAPI, notes string) *mcp.CallToolResult {
		cs := connect(t, api, Options{AllowWrites: true})
		return call(t, cs, "set_notes", map[string]any{"host_id": testHostID, "notes": notes})
	}

	t.Run("refuses to replace them", func(t *testing.T) {
		api := newNotesAPI(t, cut)
		res := set(t, api, cleanN(cut, maxNotesOutputRunes)+" more")
		require.True(t, res.IsError)
		assert.Contains(t, text(t, res), "append_notes")
		assert.Equal(t, cut, api.notes())
		assert.Empty(t, api.writes())
	})
	t.Run("clears them", func(t *testing.T) {
		api := newNotesAPI(t, cut)
		decode(t, set(t, api, ""))
		assert.Empty(t, api.notes())
	})
	t.Run("refuses a cut copy of notes that are short by now", func(t *testing.T) {
		api := newNotesAPI(t, cut)
		api.json("GET "+notesPath+"/scans", func() any { return map[string]any{"data": []any{}} })
		cs := connect(t, api, Options{AllowWrites: true})
		read := func() string {
			host := withNotice(t, call(t, cs, "get_host", map[string]any{"host_id": testHostID}))
			us, _ := host["user_supplied"].(map[string]any)
			notes, _ := us["notes"].(string)
			return notes
		}
		write := func(notes string) *mcp.CallToolResult {
			return call(t, cs, "set_notes", map[string]any{"host_id": testHostID, "notes": notes})
		}
		store := func(notes string) {
			api.notesMu.Lock()
			defer api.notesMu.Unlock()
			api.stored = notes
		}

		stale := read()
		require.True(t, strings.HasSuffix(stale, truncatedMark))
		store("short")
		res := write(stale)
		require.True(t, res.IsError)
		assert.Contains(t, text(t, res), "Read the host again")
		assert.Equal(t, "short", api.notes(), "the user's edit stays")
		assert.Empty(t, api.writes())

		decode(t, call(t, cs, "append_notes", map[string]any{"host_id": testHostID, "text": "more"}))
		assert.Equal(t, "short\nmore", api.notes())
		assert.True(t, write(stale).IsError, "appending does not make the copy whole")

		read()
		decode(t, write("new"))
		assert.Equal(t, "new", api.notes(), "a whole read allows a replace again")

		store(cut)
		read()
		decode(t, write(""))
		decode(t, write("after clearing"))
		assert.Equal(t, "after clearing", api.notes())
	})
	t.Run("replaces notes shown whole", func(t *testing.T) {
		api := newNotesAPI(t, whole)
		decode(t, set(t, api, "new"))
		assert.Equal(t, "new", api.notes())
	})
}
