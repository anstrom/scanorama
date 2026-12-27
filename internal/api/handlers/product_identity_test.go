package handlers

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/api/middleware"
	"github.com/anstrom/scanorama/internal/auth"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/lifecycle"
)

type productIdentityRepositoryStub struct {
	host         func(context.Context, uuid.UUID, *db.IdentityChange) (*db.IdentityReport, error)
	snapshot     func(context.Context) (lifecycle.Snapshot, error)
	saveSnapshot func(context.Context, lifecycle.Snapshot) error
}

func (m productIdentityRepositoryStub) Host(
	ctx context.Context, id uuid.UUID, change *db.IdentityChange,
) (*db.IdentityReport, error) {
	return m.host(ctx, id, change)
}

func (m productIdentityRepositoryStub) Snapshot(ctx context.Context) (lifecycle.Snapshot, error) {
	return m.snapshot(ctx)
}

func (m productIdentityRepositoryStub) SaveSnapshot(ctx context.Context, snapshot lifecycle.Snapshot) error {
	return m.saveSnapshot(ctx, snapshot)
}

const (
	productIdentityTestHostID = "6d7e7e6e-c5ba-413c-8040-a409435b9730"
	productIdentityHostPath   = "/hosts/" + productIdentityTestHostID + "/identities"
	productIdentityImportPath = "/admin/identity/hosts/" + productIdentityTestHostID + "/observations"
	productIdentitySnapshot   = "/admin/identity/snapshot"
	productIdentityRefresh    = "/admin/identity/refresh"
)

func productIdentityRequest(
	t *testing.T, h ProductIdentityHandler, ctx context.Context, method, path, body string,
) *httptest.ResponseRecorder {
	t.Helper()
	if h.fetchLifecycle == nil {
		h.fetchLifecycle = func(context.Context) (lifecycle.Snapshot, error) {
			t.Fatal("unexpected lifecycle fetch")
			return lifecycle.Snapshot{}, nil
		}
	}
	router := mux.NewRouter()
	router.HandleFunc("/identity/catalog", h.Catalog).Methods(http.MethodGet)
	router.HandleFunc("/hosts/{id}/identities", h.Host).Methods(http.MethodGet)
	router.HandleFunc("/hosts/{id}/identities/manual", h.Manual).Methods(http.MethodPost)
	router.HandleFunc("/hosts/{id}/identities/decisions", h.Decide).Methods(http.MethodPost)
	router.HandleFunc("/admin/identity/hosts/{id}/observations", h.Import).Methods(http.MethodPost)
	router.HandleFunc(productIdentitySnapshot, h.ExportSnapshot).Methods(http.MethodGet)
	router.HandleFunc(productIdentitySnapshot, h.ImportSnapshot).Methods(http.MethodPut)
	router.HandleFunc(productIdentityRefresh, h.Refresh).Methods(http.MethodPost)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body)))
	assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	return rec
}

func productIdentitySession(t *testing.T, role string) context.Context {
	t.Helper()
	return context.WithValue(t.Context(), middleware.SessionInfoKey, &auth.SessionInfo{ID: "example", Role: role})
}

func productIdentityJSON(t *testing.T, rec *httptest.ResponseRecorder, status int) map[string]any {
	t.Helper()
	require.Equal(t, status, rec.Code, rec.Body.String())
	var raw map[string]any
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&raw))
	return raw
}

func emptyProductIdentityReport() *db.IdentityReport {
	return &db.IdentityReport{
		History: []identity.Record{}, Decisions: []identity.Decision{},
		Current: []identity.Current{}, Findings: []identity.Finding{},
	}
}

func TestProductIdentityCatalog(t *testing.T) {
	rec := productIdentityRequest(t, ProductIdentityHandler{}, t.Context(), http.MethodGet, "/identity/catalog", "")
	raw := productIdentityJSON(t, rec, http.StatusOK)
	assert.NotEmpty(t, raw["revision"])
	products, ok := raw["products"].([]any)
	require.True(t, ok)
	require.NotEmpty(t, products)
	product, ok := products[0].(map[string]any)
	require.True(t, ok)
	assert.NotEmpty(t, product["id"])
	assert.NotEmpty(t, product["kind"])
}

func TestProductIdentityHost(t *testing.T) {
	report := emptyProductIdentityReport()
	report.Current = []identity.Current{{
		Claim: identity.Claim{ObservationID: "example-observation", Subject: identity.Subject{
			HostID: productIdentityTestHostID, VirtualHost: "gitlab.example",
		}},
		State: "accepted",
	}}
	h := ProductIdentityHandler{Repository: productIdentityRepositoryStub{
		host: func(_ context.Context, id uuid.UUID, change *db.IdentityChange) (*db.IdentityReport, error) {
			assert.Equal(t, productIdentityTestHostID, id.String())
			assert.Nil(t, change)
			return report, nil
		},
	}}
	rec := productIdentityRequest(t, h, t.Context(), http.MethodGet, productIdentityHostPath, "")
	raw := productIdentityJSON(t, rec, http.StatusOK)
	for _, key := range []string{"history", "decisions", "findings"} {
		assert.Equal(t, []any{}, raw[key], key)
	}
	current, ok := raw["current"].([]any)
	require.True(t, ok)
	require.Len(t, current, 1)
	claim, ok := current[0].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "example-observation", claim["observation_id"])
	assert.Equal(t, "accepted", claim["state"])
	subject, ok := claim["subject"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, productIdentityTestHostID, subject["host_id"])
	assert.Equal(t, "gitlab.example", subject["virtual_host"])
}

func TestProductIdentityWrites(t *testing.T) {
	for _, tc := range []struct {
		name, path, body, role string
		checkChange            func(*testing.T, *db.IdentityChange)
	}{
		{
			name: "manual", path: productIdentityHostPath + "/manual", role: auth.RoleOperator,
			body: `{"product":"gitlab","version":"17.0.1"}`,
			checkChange: func(t *testing.T, c *db.IdentityChange) {
				t.Helper()
				assert.Equal(t, &identity.Evidence{Signal: "manual", Name: "gitlab", Version: "17.0.1"}, c.Manual)
			},
		},
		{
			name: "decision", path: productIdentityHostPath + "/decisions", role: auth.RoleOperator,
			body: `{"basis_observation":"example-observation","product":"gitlab","field":"identity",
				"verdict":"confirmed","id":"client-id","actor":"client","decided_at":"2000-01-01T00:00:00Z"}`,
			checkChange: func(t *testing.T, c *db.IdentityChange) {
				t.Helper()
				assert.Equal(t, &identity.Decision{
					BasisObservation: "example-observation", Product: "gitlab", Field: "identity", Verdict: "confirmed",
				}, c.Decision)
			},
		},
		{
			name: "observation", path: productIdentityImportPath, role: auth.RoleAdmin,
			body: `{"id":"client-id","source":"client","subject":{"scope":"other","host_id":"client-host",
				"address":"::ffff:192.0.2.1","port":443,"transport":"tcp","virtual_host":"GitLab.Example."},
				"observed_at":"2000-01-01T00:00:00Z","state":"open",
				"evidence":[{"signal":"imported-server","name":"GitLab"}]}`,
			checkChange: func(t *testing.T, c *db.IdentityChange) {
				t.Helper()
				require.NotNil(t, c.Import)
				assert.Empty(t, c.Import.ID)
				assert.Empty(t, c.Import.Source)
				assert.Equal(t, identity.Subject{
					Address: "192.0.2.1", Port: 443, Transport: "tcp", VirtualHost: "gitlab.example",
				}, c.Import.Subject)
				assert.Equal(t, []identity.Evidence{{Signal: "imported-server", Name: "GitLab"}}, c.Import.Evidence)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := ProductIdentityHandler{AuthEnabled: true, Repository: productIdentityRepositoryStub{
				host: func(_ context.Context, id uuid.UUID, change *db.IdentityChange) (*db.IdentityReport, error) {
					assert.Equal(t, productIdentityTestHostID, id.String())
					require.NotNil(t, change)
					assert.Equal(t, fmt.Sprintf("operator:%x", sha256.Sum256([]byte("session:example"))), change.Actor)
					tc.checkChange(t, change)
					return emptyProductIdentityReport(), nil
				},
			}}
			rec := productIdentityRequest(t, h, productIdentitySession(t, tc.role), http.MethodPost, tc.path, tc.body)
			raw := productIdentityJSON(t, rec, http.StatusOK)
			assert.Equal(t, []any{}, raw["current"])
		})
	}
}

func TestProductIdentityValidation(t *testing.T) {
	h := ProductIdentityHandler{AuthEnabled: true, Repository: productIdentityRepositoryStub{}}
	for _, tc := range []struct {
		name, method, path, body string
		status                   int
	}{
		{"invalid host ID", http.MethodGet, "/hosts/not-a-uuid/identities", "", http.StatusBadRequest},
		{"zero host ID", http.MethodGet, "/hosts/" + uuid.Nil.String() + "/identities", "", http.StatusBadRequest},
		{"manual product required", http.MethodPost, productIdentityHostPath + "/manual", `{}`, http.StatusBadRequest},
		{"decision whitespace", http.MethodPost, productIdentityHostPath + "/decisions", `{"verdict":" accept"}`,
			http.StatusBadRequest},
		{"observation location", http.MethodPost, productIdentityImportPath, `{"subject":{"address":"host.example"},
			"observed_at":"2000-01-01T00:00:00Z","evidence":[{"signal":"software","name":"GitLab"}]}`,
			http.StatusBadRequest},
		{"invalid snapshot", http.MethodPut, productIdentitySnapshot, `{}`, http.StatusBadRequest},
		{"oversized snapshot", http.MethodPut, productIdentitySnapshot,
			strings.Repeat(" ", lifecycle.MaxSnapshotBytes+1),
			http.StatusRequestEntityTooLarge},
		{"unexpected refresh input", http.MethodPost, productIdentityRefresh, `{"product":"gitlab"}`,
			http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := productIdentityRequest(t, h, productIdentitySession(t, auth.RoleAdmin), tc.method, tc.path, tc.body)
			productIdentityJSON(t, rec, tc.status)
		})
	}
}

func TestProductIdentityHostErrors(t *testing.T) {
	for _, tc := range []struct {
		name, method, path, body, message string
		err                               error
		status                            int
	}{
		{"missing host", http.MethodGet, productIdentityHostPath, "", "host not found",
			fmt.Errorf("private DB detail: %w", sql.ErrNoRows), http.StatusNotFound},
		{"invalid decision", http.MethodPost, productIdentityHostPath + "/decisions", `{"product":"gitlab"}`,
			"invalid product, observation or decision", db.ErrInvalidIdentity, http.StatusBadRequest},
		{"manual write failure", http.MethodPost, productIdentityHostPath + "/manual", `{"product":"gitlab"}`,
			"host identities unavailable", errors.New("private DB detail"), http.StatusInternalServerError},
		{"observation write failure", http.MethodPost, productIdentityImportPath,
			`{"observed_at":"2000-01-01T00:00:00Z","subject":{"address":"192.0.2.1"},
			 "evidence":[{"signal":"software","name":"GitLab"}]}`,
			"host identities unavailable", errors.New("private DB detail"), http.StatusInternalServerError},
		{"repository failure", http.MethodGet, productIdentityHostPath, "", "host identities unavailable",
			errors.New("private DB detail"), http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := ProductIdentityHandler{AuthEnabled: true, Repository: productIdentityRepositoryStub{
				host: func(context.Context, uuid.UUID, *db.IdentityChange) (*db.IdentityReport, error) {
					return nil, tc.err
				},
			}}
			rec := productIdentityRequest(t, h, productIdentitySession(t, auth.RoleAdmin), tc.method, tc.path, tc.body)
			assert.Equal(t, tc.message, productIdentityJSON(t, rec, tc.status)["message"])
		})
	}
}

func TestProductIdentityAccess(t *testing.T) {
	for _, tc := range []struct {
		name, method, path, role string
		authEnabled, repository  bool
		status                   int
	}{
		{"authentication disabled", http.MethodPost, productIdentityRefresh, auth.RoleAdmin,
			false, true, http.StatusForbidden},
		{"anonymous", http.MethodGet, productIdentitySnapshot, "", true, true, http.StatusForbidden},
		{"operator", http.MethodPost, productIdentityImportPath, auth.RoleOperator, true, true, http.StatusForbidden},
		{"readonly", http.MethodPut, productIdentitySnapshot, auth.RoleReadonly, true, true, http.StatusForbidden},
		{"no repository for host", http.MethodGet, productIdentityHostPath, "", false, false,
			http.StatusServiceUnavailable},
		{"no repository for refresh", http.MethodPost, productIdentityRefresh, auth.RoleAdmin, true, false,
			http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := ProductIdentityHandler{AuthEnabled: tc.authEnabled}
			if tc.repository {
				h.Repository = productIdentityRepositoryStub{}
			}
			ctx := t.Context()
			if tc.role != "" {
				ctx = productIdentitySession(t, tc.role)
			}
			rec := productIdentityRequest(t, h, ctx, tc.method, tc.path, "")
			productIdentityJSON(t, rec, tc.status)
		})
	}
}

func TestProductIdentitySnapshotSuccess(t *testing.T) {
	snapshot := lifecycle.Bundled()
	body, err := json.Marshal(snapshot)
	require.NoError(t, err)
	for _, tc := range []struct {
		name, method, path, body string
		save, fetch              bool
	}{
		{"export", http.MethodGet, productIdentitySnapshot, "", false, false},
		{"import", http.MethodPut, productIdentitySnapshot, string(body), true, false},
		{"refresh", http.MethodPost, productIdentityRefresh, "", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var saved, fetched bool
			h := ProductIdentityHandler{
				AuthEnabled: true,
				Repository: productIdentityRepositoryStub{
					snapshot: func(context.Context) (lifecycle.Snapshot, error) { return snapshot, nil },
					saveSnapshot: func(_ context.Context, got lifecycle.Snapshot) error {
						saved = true
						assert.Equal(t, snapshot, got)
						return nil
					},
				},
			}
			if tc.fetch {
				h.fetchLifecycle = func(context.Context) (lifecycle.Snapshot, error) {
					fetched = true
					return snapshot, nil
				}
			}
			ctx := context.WithValue(t.Context(), middleware.ConfigKeyIDKey, "example")
			rec := productIdentityRequest(t, h, ctx, tc.method, tc.path, tc.body)
			raw := productIdentityJSON(t, rec, http.StatusOK)
			assert.Equal(t, snapshot.ID, raw["id"])
			assert.Equal(t, snapshot.FetchedAt.Format(time.RFC3339Nano), raw["fetched_at"])
			assert.NotEmpty(t, raw["releases"])
			assert.Equal(t, tc.save, saved)
			assert.Equal(t, tc.fetch, fetched)
		})
	}
}

func TestProductIdentityImportReturnsActiveSnapshot(t *testing.T) {
	incoming := lifecycle.Bundled()
	body, err := json.Marshal(incoming)
	require.NoError(t, err)
	active := incoming
	active.ID = "newer-schedule"
	saved := false
	h := ProductIdentityHandler{AuthEnabled: true, Repository: productIdentityRepositoryStub{
		saveSnapshot: func(_ context.Context, got lifecycle.Snapshot) error {
			assert.Equal(t, incoming.ID, got.ID)
			saved = true
			return nil
		},
		snapshot: func(context.Context) (lifecycle.Snapshot, error) {
			assert.True(t, saved)
			return active, nil
		},
	}}
	ctx := productIdentitySession(t, auth.RoleAdmin)
	rec := productIdentityRequest(t, h, ctx, http.MethodPut, productIdentitySnapshot, string(body))
	assert.Equal(t, active.ID, productIdentityJSON(t, rec, http.StatusOK)["id"])
}

func TestProductIdentitySnapshotErrors(t *testing.T) {
	failure := errors.New("private dependency detail")
	ctx := productIdentitySession(t, auth.RoleAdmin)
	t.Run("snapshot unavailable", func(t *testing.T) {
		h := ProductIdentityHandler{AuthEnabled: true, Repository: productIdentityRepositoryStub{
			snapshot: func(context.Context) (lifecycle.Snapshot, error) { return lifecycle.Snapshot{}, failure },
		}}
		rec := productIdentityRequest(t, h, ctx, http.MethodGet, productIdentitySnapshot, "")
		assert.Equal(t, "lifecycle snapshot unavailable",
			productIdentityJSON(t, rec, http.StatusServiceUnavailable)["message"])
	})
	t.Run("provider unavailable", func(t *testing.T) {
		h := ProductIdentityHandler{AuthEnabled: true, Repository: productIdentityRepositoryStub{},
			fetchLifecycle: func(context.Context) (lifecycle.Snapshot, error) { return lifecycle.Snapshot{}, failure },
		}
		rec := productIdentityRequest(t, h, ctx, http.MethodPost, productIdentityRefresh, "{}")
		assert.Equal(t, "lifecycle provider unavailable", productIdentityJSON(t, rec, http.StatusBadGateway)["message"])
	})
	t.Run("save failed", func(t *testing.T) {
		h := ProductIdentityHandler{AuthEnabled: true, Repository: productIdentityRepositoryStub{
			saveSnapshot: func(context.Context, lifecycle.Snapshot) error { return failure },
		}}
		snapshot, err := json.Marshal(lifecycle.Bundled())
		require.NoError(t, err)
		rec := productIdentityRequest(t, h, ctx, http.MethodPut, productIdentitySnapshot, string(snapshot))
		assert.Equal(t, "lifecycle snapshot was not saved",
			productIdentityJSON(t, rec, http.StatusInternalServerError)["message"])
	})
}
