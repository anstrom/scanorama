package handlers

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

type mockDeviceEditor struct {
	join     func([]uuid.UUID) error
	separate func(uuid.UUID, bool) error
}

func (m mockDeviceEditor) JoinHosts(_ context.Context, ids []uuid.UUID) error { return m.join(ids) }
func (m mockDeviceEditor) SeparateHost(_ context.Context, id uuid.UUID, all bool) error {
	return m.separate(id, all)
}

func TestDeviceEdits(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	join := `{"host_ids":["` + a.String() + `","` + b.String() + `"]}`
	separate := "/hosts/" + a.String() + "/separate"
	missing := errors.ErrNotFoundWithID("host", a.String())
	for _, tc := range []struct {
		path, body string
		code       int
		err        error
	}{
		{"/hosts/join", join, 200, nil},
		{"/hosts/join", join, 404, missing},
		{"/hosts/join", `{"host_ids":["bad"]}`, 400, nil},
		{"/hosts/join", `{}`, 400, nil},
		{separate, `{"all":true}`, 200, nil},
		{separate, `{"all":true}`, 404, missing},
		{separate, `{"all":"yes"}`, 400, nil},
	} {
		editor := mockDeviceEditor{
			join: func(ids []uuid.UUID) error { require.Equal(t, []uuid.UUID{a, b}, ids); return tc.err },
			separate: func(id uuid.UUID, all bool) error {
				require.Equal(t, a, id)
				require.True(t, all)
				return tc.err
			},
		}
		h := NewHostHandler(nil, slog.Default(), nil).WithDeviceEditor(editor)
		router := mux.NewRouter()
		router.HandleFunc("/hosts/join", h.JoinHosts)
		router.HandleFunc("/hosts/{id}/separate", h.SeparateHost)
		req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		require.Equal(t, tc.code, w.Code, w.Body.String())
		if w.Code == http.StatusOK {
			var result map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
			require.Equal(t, a.String(), result["host_id"])
		}
	}
}
