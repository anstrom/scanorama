//go:build integration

package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

// hostFieldsAPI sends host requests to a server with a database of its own and
// reads back what the host's row holds.
type hostFieldsAPI struct {
	database *db.DB
	srv      *Server
}

func newHostFieldsAPI(t *testing.T) *hostFieldsAPI {
	t.Helper()
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	database := newScratchDatabase(t)
	srv, err := New(createTestConfig(), database)
	require.NoError(t, err)
	return &hostFieldsAPI{database, srv}
}

func (a *hostFieldsAPI) send(t *testing.T, method, path string, body map[string]any, status int) uuid.UUID {
	t.Helper()
	payload, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(method, "/api/v1/hosts"+path, strings.NewReader(string(payload)))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	a.srv.GetRouter().ServeHTTP(w, req)
	require.Equal(t, status, w.Code, w.Body.String())
	var host struct {
		ID uuid.UUID `json:"id"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &host))
	return host.ID
}

// create adds a host with the given fields; it is deleted after the test.
func (a *hostFieldsAPI) create(t *testing.T, fields map[string]any) uuid.UUID {
	t.Helper()
	body := map[string]any{"ip_address": "192.0.2.10"}
	for key, value := range fields {
		body[key] = value
	}
	id := a.send(t, http.MethodPost, "", body, http.StatusCreated)
	t.Cleanup(func() { a.exec(t, `DELETE FROM hosts WHERE id = $1`, id) })
	return id
}

func (a *hostFieldsAPI) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	_, err := a.database.Exec(query, args...)
	require.NoError(t, err)
}

// stored returns the given columns of a host's row; nil is NULL.
func (a *hostFieldsAPI) stored(t *testing.T, id uuid.UUID, columns string) (values []any) {
	t.Helper()
	var row []byte
	require.NoError(t, a.database.QueryRowContext(t.Context(),
		`SELECT jsonb_build_array(`+columns+`) FROM hosts WHERE id = $1`, id).Scan(&row))
	require.NoError(t, json.Unmarshal(row, &values))
	return values
}

// #1978: a name without a visible character is stored as no name, so DNS
// enrichment still fills in a hostname.
func TestHostNames_WithoutVisibleCharacterAreNotStored(t *testing.T) {
	a := newHostFieldsAPI(t)
	const names = "hostname, hostname_source, custom_name"
	const joined = "می\u200cخواهم"

	for _, blank := range []string{"", "  ", "\u00a0", "\u200b", "\u2060", "\ufeff", "\u200c\u200d", " \u200b "} {
		t.Run(blank, func(t *testing.T) {
			id := a.create(t, map[string]any{"hostname": blank})
			assert.Equal(t, []any{nil, nil, nil}, a.stored(t, id, names), "created")

			path := "/" + id.String()
			a.send(t, http.MethodPut, path, map[string]any{"hostname": joined}, http.StatusOK)
			a.send(t, http.MethodPatch, path+"/custom-name", map[string]any{"custom_name": joined}, http.StatusOK)
			assert.Equal(t, []any{joined, "manual", joined}, a.stored(t, id, names), "joiners are kept")

			a.send(t, http.MethodPut, path, map[string]any{"hostname": blank}, http.StatusOK)
			a.send(t, http.MethodPatch, path+"/custom-name", map[string]any{"custom_name": blank}, http.StatusOK)
			assert.Equal(t, []any{nil, nil, nil}, a.stored(t, id, names), "cleared")

			repo := db.NewHostRepository(a.database)
			host, err := repo.GetHost(t.Context(), id)
			require.NoError(t, err)
			_, err = repo.SetPTRHostname(t.Context(), host, "ptr.example.test")
			require.NoError(t, err)
			assert.Equal(t, []any{"ptr.example.test", "ptr", nil}, a.stored(t, id, names), "enriched")
		})
	}
}

// #1979: a blank OS value is as good as none: it neither changes the stored OS
// nor makes it a manual one, which scans would keep.
func TestHostOS_BlankValuesAreNotStored(t *testing.T) {
	a := newHostFieldsAPI(t)
	const columns = "os_family, os_name, os_version, os_source"

	for _, blank := range []string{"", "  ", " \t\u00a0"} {
		t.Run(blank, func(t *testing.T) {
			id := a.create(t, map[string]any{"os": blank, "os_version": blank})
			assert.Equal(t, []any{nil, nil, nil, nil}, a.stored(t, id, columns), "created")

			path := "/" + id.String()
			a.exec(t,
				`UPDATE hosts SET os_family = 'Linux', os_name = 'Linux 5.15', os_version = '5.X' WHERE id = $1`, id)
			detected := []any{"Linux", "Linux 5.15", "5.X", nil}
			a.send(t, http.MethodPut, path,
				map[string]any{"os": blank, "os_version": blank, "notes": "rack 3"}, http.StatusOK)
			assert.Equal(t, detected, a.stored(t, id, columns), "with another field")
			a.send(t, http.MethodPut, path, map[string]any{"os_version": blank}, http.StatusBadRequest)
			assert.Equal(t, detected, a.stored(t, id, columns), "alone")

			a.send(t, http.MethodPut, path, map[string]any{"os": " bsd ", "os_version": blank}, http.StatusOK)
			assert.Equal(t, []any{"BSD", nil, nil, "manual"}, a.stored(t, id, columns), "with a family")
		})
	}

	t.Run("surrounding whitespace is removed", func(t *testing.T) {
		id := a.create(t, map[string]any{"os": " linux ", "os_version": " Debian 12 "})
		assert.Equal(t, []any{"Linux", "Debian 12", nil, "manual"}, a.stored(t, id, columns), "created")

		a.send(t, http.MethodPut, "/"+id.String(), map[string]any{"os_version": "\tDebian 13 "}, http.StatusOK)
		assert.Equal(t, []any{"Linux", "Debian 13", nil, "manual"}, a.stored(t, id, columns), "updated")
	})
}
