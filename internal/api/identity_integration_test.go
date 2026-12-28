//go:build integration

package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/lifecycle"
)

const identityTestKey = "identity-integration-test-key"

type identityAPI struct {
	database *db.DB
	srv      *Server
}

type identityView struct {
	Current   []identity.Current  `json:"current"`
	History   []identity.Record   `json:"history"`
	Findings  []json.RawMessage   `json:"findings"`
	Decisions []identity.Decision `json:"decisions"`
}

func newIdentityAPI(t *testing.T) *identityAPI {
	t.Helper()
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	database := newScratchDatabase(t)
	cfg := createTestConfig()
	cfg.API.AuthEnabled = true
	cfg.API.APIKeys = []string{identityTestKey}
	srv, err := New(cfg, database)
	require.NoError(t, err)
	return &identityAPI{database, srv}
}

func (a *identityAPI) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	_, err := a.database.ExecContext(t.Context(), query, args...)
	require.NoError(t, err)
}

func (a *identityAPI) addHost(t *testing.T, ip string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	a.exec(t, `INSERT INTO hosts (id, ip_address, status) VALUES ($1, $2::inet, 'up')`, id, ip)
	return id
}

// addPort records one port result from a completed scan of its own. The time
// comes from the test's clock, which the server also uses to judge age.
func (a *identityAPI) addPort(t *testing.T, host uuid.UUID, state, product, version string, at time.Time) {
	t.Helper()
	job := uuid.New()
	a.exec(t, `INSERT INTO scan_jobs (id, status, created_at, started_at, completed_at)
		VALUES ($1, 'completed', $2, $2, $2)`, job, at)
	a.exec(t, `INSERT INTO port_scans
		(job_id, host_id, port, protocol, state, service_product, service_version, scanned_at, origin)
		SELECT $1, id, 443, 'tcp', $3, NULLIF($4, ''), NULLIF($5, ''), $6,
		       ROW(ip_address, mac_address, $6, address_period(ip_address))::evidence_origin
		FROM hosts WHERE id = $2`,
		job, host, state, product, version, at)
}

func (a *identityAPI) serve(method, path, key string, body any) *httptest.ResponseRecorder {
	payload := ""
	if body != nil {
		encoded, _ := json.Marshal(body) // test bodies are maps of strings
		payload = string(encoded)
	}
	req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("X-API-Key", key)
	}
	w := httptest.NewRecorder()
	a.srv.GetRouter().ServeHTTP(w, req)
	return w
}

// view sends an authenticated request that answers 200 with a host's identities.
func (a *identityAPI) view(t *testing.T, method string, host uuid.UUID, suffix string, body any) identityView {
	t.Helper()
	path := "/hosts/" + host.String() + "/identities" + suffix
	w := a.serve(method, path, identityTestKey, body)
	require.Equal(t, http.StatusOK, w.Code, "%s %s: %s", method, path, w.Body.String())

	var raw map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
	for _, key := range []string{"current", "history", "findings", "decisions"} {
		require.Contains(t, raw, key)
		assert.True(t, strings.HasPrefix(string(raw[key]), "["), "%s must be an array, got %s", key, raw[key])
	}
	var view identityView
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &view))
	return view
}

func onlyClaim(t *testing.T, view identityView, product string) identity.Current {
	t.Helper()
	require.Len(t, view.Current, 1)
	require.Equal(t, product, view.Current[0].Product)
	return view.Current[0]
}

func rejection(claim identity.Current) map[string]string {
	return map[string]string{
		"product": claim.Product, "component": claim.Component,
		"basis_observation": claim.ObservationID, "field": "identity", "verdict": "rejected",
	}
}

func TestHostIdentities_ScannedAndManualProducts(t *testing.T) {
	a := newIdentityAPI(t)
	scanned, silent := a.addHost(t, "192.0.2.10"), a.addHost(t, "192.0.2.11")
	a.addPort(t, scanned, "open", "GitLab", "17.8.2", time.Now().Add(-time.Hour))

	first := a.view(t, http.MethodGet, scanned, "", nil)
	claim := onlyClaim(t, first, "gitlab")
	assert.Equal(t, "accepted", claim.State)
	assert.Equal(t, "17.8.2", claim.Version)
	assert.Equal(t, scanned.String(), claim.Subject.HostID)
	assert.Equal(t, 443, claim.Subject.Port)
	assert.Equal(t, "tcp", claim.Subject.Transport)
	require.NotEmpty(t, first.History)
	assert.Empty(t, first.Decisions)

	// A new database has only the bundled snapshot. It keeps the date after it
	// goes stale, but then no longer decides the status.
	assert.Equal(t, "17.8", claim.Assessment.Cycle)
	assert.Equal(t, "2025-04-17", claim.Assessment.EndOfLife)
	if time.Since(lifecycle.Bundled().FetchedAt) < lifecycle.DefaultMaxAge {
		assert.Equal(t, lifecycle.Ended, claim.Assessment.Status)
	} else {
		assert.Equal(t, lifecycle.Unknown, claim.Assessment.Status)
		assert.Equal(t, "stale-snapshot", claim.Assessment.Reason)
	}

	// Reading again publishes nothing new.
	again := a.view(t, http.MethodGet, scanned, "", nil)
	assert.Len(t, again.History, len(first.History))
	assert.Equal(t, claim.ObservationID, onlyClaim(t, again, "gitlab").ObservationID)

	empty := a.view(t, http.MethodGet, silent, "", nil)
	assert.Empty(t, empty.Current)
	assert.Empty(t, empty.History)

	manual := a.view(t, http.MethodPost, silent, "/manual", map[string]string{"product": "apple-iphone-6"})
	phone := onlyClaim(t, manual, "apple-iphone-6")
	assert.Equal(t, "accepted", phone.State)
	assert.Equal(t, "operator", phone.Source)
	assert.Equal(t, silent.String(), phone.Subject.HostID)
	assert.Zero(t, phone.Subject.Port)
	require.Len(t, manual.History, 1)
	require.Len(t, manual.Decisions, 1)
	assert.Equal(t, "confirmed", manual.Decisions[0].Verdict)
	assert.True(t, manual.Decisions[0].DecidedAt.Equal(manual.History[0].Observation.ObservedAt))
	assert.NotEmpty(t, manual.Decisions[0].Actor)
	assert.Equal(t, "accepted", onlyClaim(t, a.view(t, http.MethodGet, silent, "", nil), "apple-iphone-6").State)

	// Another host's observation cannot carry a decision.
	cross := a.serve(http.MethodPost, "/hosts/"+silent.String()+"/identities/decisions",
		identityTestKey, rejection(claim))
	assert.Equal(t, http.StatusBadRequest, cross.Code, cross.Body.String())
	assert.Len(t, a.view(t, http.MethodGet, silent, "", nil).Decisions, 1)
	assert.Empty(t, a.view(t, http.MethodGet, scanned, "", nil).Decisions)

	rejected := a.view(t, http.MethodPost, scanned, "/decisions", rejection(claim))
	assert.Equal(t, "rejected", onlyClaim(t, rejected, "gitlab").State)
	require.Len(t, rejected.Decisions, 1)
	assert.Equal(t, claim.ObservationID, rejected.Decisions[0].BasisObservation)
	assert.Equal(t, "rejected", onlyClaim(t, a.view(t, http.MethodGet, scanned, "", nil), "gitlab").State)
}

func TestHostIdentities_MissingVersionAndClosure(t *testing.T) {
	a := newIdentityAPI(t)
	host := a.addHost(t, "192.0.2.12")
	a.addPort(t, host, "open", "GitLab", "", time.Now().Add(-2*time.Hour))

	claim := onlyClaim(t, a.view(t, http.MethodGet, host, "", nil), "gitlab")
	assert.Equal(t, "accepted", claim.State)
	assert.Empty(t, claim.Version)
	assert.Equal(t, lifecycle.Unknown, claim.Assessment.Status)
	assert.Equal(t, "missing-version", claim.Assessment.Reason)

	a.addPort(t, host, "closed", "", "", time.Now().Add(-time.Hour))
	assert.Equal(t, "closed", onlyClaim(t, a.view(t, http.MethodGet, host, "", nil), "gitlab").State)
}

func TestIdentityCatalog_RequiresKeyAndListsProducts(t *testing.T) {
	a := newIdentityAPI(t)

	assert.Equal(t, http.StatusUnauthorized, a.serve(http.MethodGet, "/identity/catalog", "", nil).Code)

	w := a.serve(http.MethodGet, "/identity/catalog", identityTestKey, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var catalog struct {
		Products []struct {
			ID string `json:"id"`
		} `json:"products"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &catalog))
	ids := make([]string, 0, len(catalog.Products))
	for _, product := range catalog.Products {
		ids = append(ids, product.ID)
	}
	assert.Subset(t, ids, []string{"gitlab", "apple-iphone-6"})
}

func TestHostIdentities_RouteHistoryAndAddressRetirement(t *testing.T) {
	a := newIdentityAPI(t)
	host := a.addHost(t, "192.0.2.25")
	path := "/admin/identity/hosts/" + host.String() + "/observations"
	o := identity.Observation{
		Subject: identity.Subject{Address: "192.0.2.25", Transport: "tcp", Port: 443, VirtualHost: "git.example"},
		State:   "open", ObservedAt: time.Now().Add(-time.Hour),
		Evidence: []identity.Evidence{
			{Signal: "imported-application", Name: "GitLab", Version: "17.8.2"},
			{Signal: "imported-server", Name: "nginx", Version: "1.26.2"},
		},
	}
	w := a.serve(http.MethodPost, path, identityTestKey, o)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	v := a.view(t, http.MethodGet, host, "", nil)
	require.Len(t, v.Current, 2)
	versions := map[string]string{}
	for i := range v.Current {
		c := &v.Current[i]
		versions[c.Product] = c.Version
		assert.Equal(t, "git.example", c.Subject.VirtualHost)
	}
	assert.Equal(t, map[string]string{"gitlab": "17.8.2", "nginx": "1.26.2"}, versions)
	if time.Since(lifecycle.Bundled().FetchedAt) < lifecycle.DefaultMaxAge {
		require.Len(t, v.Findings, 1)
	}
	a.exec(t, "UPDATE hosts SET ip_address='192.0.2.26' WHERE id=$1", host)
	require.NoError(t, db.NewIdentityRepository(a.database).Reevaluate(t.Context(), false))
	retired := a.view(t, http.MethodGet, host, "", nil)
	require.Len(t, retired.Current, 2)
	for i := range retired.Current {
		assert.Equal(t, "closed", retired.Current[i].State)
	}
	if len(v.Findings) > 0 {
		require.Len(t, retired.Findings, 1)
		var f identity.Finding
		require.NoError(t, json.Unmarshal(retired.Findings[0], &f))
		assert.Equal(t, "needs-review", f.State)
		require.Len(t, f.Events, 2)
	}
	assert.Equal(t, http.StatusBadRequest, a.serve(http.MethodPost, path, identityTestKey, o).Code)
}

func TestHostIdentities_SnapshotAndOperatorVersion(t *testing.T) {
	a := newIdentityAPI(t)
	const path = "/admin/identity/snapshot"
	export := a.serve(http.MethodGet, path, identityTestKey, nil)
	require.Equal(t, http.StatusOK, export.Code)
	var snap lifecycle.Snapshot
	require.NoError(t, json.Unmarshal(export.Body.Bytes(), &snap))
	require.Equal(t, http.StatusOK, a.serve(http.MethodPut, path, identityTestKey, snap).Code)
	snap.ID = "invalid"
	require.Equal(t, http.StatusBadRequest, a.serve(http.MethodPut, path, identityTestKey, snap).Code)
	host := a.addHost(t, "192.0.2.28")
	manual := a.view(t, http.MethodPost, host, "/manual", map[string]string{"product": "gitlab", "version": "17.8.2"})
	c := onlyClaim(t, manual, "gitlab")
	require.Equal(t, "17.8.2", c.Version)
	require.Equal(t, "17.8", c.Assessment.Cycle)
	require.Len(t, manual.Decisions, 2)
	require.Equal(t, lifecycle.Bundled().ID, c.Assessment.SnapshotID)
	d := rejection(c)
	require.Equal(t, http.StatusBadRequest, a.serve(http.MethodPost, "/hosts/"+host.String()+
		"/identities/decisions", identityTestKey, d).Code)
	d["supersedes"] = manual.Decisions[0].ID
	changed := a.view(t, http.MethodPost, host, "/decisions", d)
	require.Equal(t, "rejected", onlyClaim(t, changed, "gitlab").State)
}

func TestHostIdentities_ClosedImportHasEmptyEvidence(t *testing.T) {
	a := newIdentityAPI(t)
	host := a.addHost(t, "192.0.2.31")
	path := "/admin/identity/hosts/" + host.String() + "/observations"
	w := a.serve(http.MethodPost, path, identityTestKey, map[string]any{
		"state": "closed", "observed_at": time.Now().Add(-time.Hour),
		"subject": map[string]any{"address": "192.0.2.31", "port": 443, "transport": "tcp"},
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var raw map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
	history, ok := raw["history"].([]any)
	require.True(t, ok)
	require.Len(t, history, 1)
	record, ok := history[0].(map[string]any)
	require.True(t, ok)
	observation, ok := record["observation"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, []any{}, observation["evidence"])
}
