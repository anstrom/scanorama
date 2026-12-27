package mcpserver

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/api/handlers"
)

const notesPath = "/api/v1/hosts/" + testHostID

// notesAPI is a fake API that stores one host's notes as the real one does.
type notesAPI struct {
	*fakeAPI
	notesMu sync.Mutex
	stored  string
	// beforePut, when set, runs before a PUT is handled.
	beforePut func()
}

func newNotesAPI(t *testing.T, notes string) *notesAPI {
	api := &notesAPI{fakeAPI: newFakeAPI(t), stored: notes}
	api.json("GET "+notesPath, func() any { return updatedHost(map[string]any{"notes": api.notes()})() })
	api.json("GET "+notesPath+"/scans", func() any { return map[string]any{"data": []any{}} })
	api.routes["PUT "+notesPath] = func(w http.ResponseWriter, _ *http.Request, body []byte) {
		if api.beforePut != nil {
			api.beforePut()
		}
		var in handlers.HostUpdateRequest
		assert.NoError(t, json.Unmarshal(body, &in))
		api.notesMu.Lock()
		defer api.notesMu.Unlock()
		if in.ExpectedNotes == nil || *in.ExpectedNotes != api.stored {
			w.WriteHeader(http.StatusConflict)
			return
		}
		api.stored = *in.Notes
		assert.NoError(t, json.NewEncoder(w).Encode(updatedHost(nil)()))
	}
	api.routes["POST "+notesPath+"/notes"] = func(w http.ResponseWriter, _ *http.Request, body []byte) {
		var in handlers.AppendNotesRequest
		assert.NoError(t, json.Unmarshal(body, &in))
		api.notesMu.Lock()
		defer api.notesMu.Unlock()
		if api.stored != "" && !strings.HasSuffix(api.stored, "\n") {
			api.stored += "\n"
		}
		api.stored += in.Append
		assert.NoError(t, json.NewEncoder(w).Encode(updatedHost(nil)()))
	}
	return api
}

func (a *notesAPI) store(notes string) {
	a.notesMu.Lock()
	defer a.notesMu.Unlock()
	a.stored = notes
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
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newNotesAPI(t, tc.stored)
			cs := connect(t, api, Options{AllowWrites: true})
			out := withNotice(t, call(t, cs, "append_notes", map[string]any{"host_id": testHostID, "text": tc.text}))
			assert.Equal(t, testHostID, out["host"].(map[string]any)["id"])
			assert.Equal(t, tc.want, api.notes())
		})
	}

	t.Run("blank text", func(t *testing.T) {
		api := newNotesAPI(t, "Rack 4")
		cs := connect(t, api, Options{AllowWrites: true})
		res := call(t, cs, "append_notes", map[string]any{"host_id": testHostID, "text": " \n"})
		assert.True(t, res.IsError)
		assert.Contains(t, text(t, res), "text is required")
		assert.Empty(t, api.writes())
	})

	for status, message := range map[int]string{
		http.StatusBadRequest: "the notes would be too long",
		http.StatusNotFound:   "host not found",
	} {
		t.Run(message, func(t *testing.T) {
			api := newFakeAPI(t)
			api.status("POST "+notesPath+"/notes", status, message)
			cs := connect(t, api, Options{AllowWrites: true})
			res := call(t, cs, "append_notes", map[string]any{"host_id": testHostID, "text": "x"})
			assert.True(t, res.IsError)
			assert.Contains(t, text(t, res), message)
		})
	}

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
		stale := read()
		require.True(t, strings.HasSuffix(stale, truncatedMark))
		api.store("short")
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

		api.store(cut)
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

func TestSetNotes_RefusesNotesChangedSinceTheyWereRead(t *testing.T) {
	start := func(t *testing.T) (*notesAPI, func(tool string, args map[string]any) *mcp.CallToolResult) {
		api := newNotesAPI(t, "a")
		cs := connect(t, api, Options{AllowWrites: true})
		run := func(tool string, args map[string]any) *mcp.CallToolResult {
			args["host_id"] = testHostID
			return call(t, cs, tool, args)
		}
		withNotice(t, run("get_host", map[string]any{}))
		return api, run
	}
	refused := func(t *testing.T, res *mcp.CallToolResult) {
		t.Helper()
		require.True(t, res.IsError)
		assert.Contains(t, text(t, res), "Read the host again with get_host")
	}

	for _, notes := range []string{"b", ""} {
		t.Run("before the call, writing "+strconv.Quote(notes), func(t *testing.T) {
			api, run := start(t)
			api.store("edited")
			refused(t, run("set_notes", map[string]any{"notes": notes}))
			assert.Equal(t, "edited", api.notes())
			assert.Empty(t, api.writes())

			withNotice(t, run("get_host", map[string]any{}))
			decode(t, run("set_notes", map[string]any{"notes": notes}))
			assert.Equal(t, notes, api.notes())
		})
	}
	t.Run("during the call", func(t *testing.T) {
		api, run := start(t)
		api.beforePut = func() { api.store("edited") }
		refused(t, run("set_notes", map[string]any{"notes": "b"}))
		assert.Equal(t, "edited", api.notes())
	})
	t.Run("before an append", func(t *testing.T) {
		api, run := start(t)
		api.store("edited")
		decode(t, run("append_notes", map[string]any{"text": "more"}))
		assert.Equal(t, "edited\nmore", api.notes())
		refused(t, run("set_notes", map[string]any{"notes": "b"}))
	})
	t.Run("but not its own changes", func(t *testing.T) {
		api, run := start(t)
		decode(t, run("append_notes", map[string]any{"text": "more"}))
		decode(t, run("set_notes", map[string]any{"notes": "b"}))
		decode(t, run("set_notes", map[string]any{"notes": "c"}))
		assert.Equal(t, "c", api.notes())
	})
}
