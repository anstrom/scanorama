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

func newIdentityAPI(t *testing.T) *identityAPI {
	t.Helper()
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	database := newScratchDatabase(t)
	cfg := createTestConfig()
	cfg.Daemon.WorkDir = t.TempDir()
	cfg.API.AuthEnabled = true
	// Keep the bundled schedules fresh for these tests regardless of the build date.
	cfg.API.Lifecycle.SnapshotMaxAge = 100 * 365 * 24 * time.Hour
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

func (a *identityAPI) evidence(t *testing.T, host uuid.UUID) db.IdentityReport {
	t.Helper()
	w := a.serve(http.MethodGet, "/hosts/"+host.String()+"/identities", identityTestKey, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var view db.IdentityReport
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &view))
	assert.NotNil(t, view.History)
	assert.NotNil(t, view.Findings)
	return view
}

func (a *identityAPI) inventory(t *testing.T, host uuid.UUID) identity.HostIdentity {
	t.Helper()
	w := a.serve(http.MethodGet, "/hosts/"+host.String(), identityTestKey, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var response struct{ Identity identity.HostIdentity }
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
	return response.Identity
}

func TestHostIdentities_MissingVersionAndClosure(t *testing.T) {
	a := newIdentityAPI(t)
	host := a.addHost(t, "192.0.2.24")
	require.Empty(t, a.evidence(t, host).History)
	a.addPort(t, host, "open", "GitLab", "", time.Now().Add(-time.Hour))
	first := a.evidence(t, host)
	require.Len(t, first.History, 1)
	require.Empty(t, first.Findings)
	assert.Equal(t, first, a.evidence(t, host))
	software := a.inventory(t, host).Software
	require.Len(t, software, 1)
	assert.Nil(t, software[0].Version)
	assert.Equal(t, identity.SupportUnknown, software[0].Support)
	a.addPort(t, host, "closed", "", "", time.Now())
	assert.Empty(t, a.inventory(t, host).Software)
	assert.Len(t, a.evidence(t, host).History, 2)
}

func TestHostIdentities_RouteHistoryAndAddressRetirement(t *testing.T) {
	a := newIdentityAPI(t)
	host := a.addHost(t, "192.0.2.25")
	path := "/admin/identity/hosts/" + host.String() + "/observations"
	o := identity.Observation{
		Subject: identity.Subject{Address: "192.0.2.25", Transport: "tcp", Port: 443, VirtualHost: "git.example"},
		State:   "open", ObservedAt: time.Now().Truncate(time.Microsecond),
		Evidence: []identity.Evidence{
			{Signal: "imported-application", Name: "GitLab", Version: "17.8.2"},
			{Signal: "imported-server", Name: "nginx", Version: "1.26.2"},
		},
	}
	w := a.serve(http.MethodPost, path, identityTestKey, o)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	v := a.evidence(t, host)
	software := a.inventory(t, host).Software
	require.Len(t, software, 2)
	versions := map[string]string{}
	for i := range software {
		answer := &software[i]
		versions[*answer.ProductID] = *answer.Version
		assert.Equal(t, "git.example", answer.Scope.VirtualHost)
	}
	assert.Equal(t, map[string]string{"gitlab": "17.8.2", "nginx": "1.26.2"}, versions)
	require.Len(t, v.Findings, 1)
	a.exec(t, "UPDATE hosts SET ip_address='192.0.2.26' WHERE id=$1", host)
	require.NoError(t, a.srv.identityRepository().Reevaluate(t.Context(), false))
	retired := a.evidence(t, host)
	assert.Empty(t, a.inventory(t, host).Software)
	assert.Len(t, retired.History, 2)
	require.Len(t, retired.Findings, 1)
	f := retired.Findings[0]
	assert.Equal(t, "needs-review", f.State)
	require.Len(t, f.Events, 2)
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
	body := map[string]any{
		"action": "select", "kind": "software", "scope": map[string]any{
			"type": "endpoint", "address": "192.0.2.28", "port": 443, "transport": "tcp"},
		"product_id": "gitlab", "version": "17.8.2", "supersedes": []string{},
	}
	url := "/hosts/" + host.String() + "/identity/decisions"
	a.requestProductJSON(t, http.MethodPost, url, body)
	software := a.inventory(t, host).Software
	require.Len(t, software, 1)
	assert.Equal(t, "17.8.2", *software[0].Version)
	evidence := a.evidence(t, host)
	assert.Empty(t, evidence.History, "a choice is not an observation")
	require.Equal(t, identity.SupportEnded, software[0].Support)
	require.Len(t, evidence.Findings, 1)
	require.Len(t, evidence.Findings[0].Events, 1)
	event := evidence.Findings[0].Events[0]
	assert.Equal(t, "17.8", event.Assessment.Cycle)
	assert.Equal(t, lifecycle.Bundled().ID, event.Assessment.SnapshotID)
	assert.Equal(t, software[0].DecisionIDs, event.DecisionIDs)
	body["action"] = "reject"
	delete(body, "version")
	assert.Equal(t, http.StatusConflict, a.serve(http.MethodPost, url, identityTestKey, body).Code)
	body["supersedes"] = software[0].DecisionIDs
	a.requestProductJSON(t, http.MethodPost, url, body)
	after := a.evidence(t, host)
	require.Len(t, after.Findings, 1)
	assert.Equal(t, "withdrawn", after.Findings[0].State)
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
	assert.Equal(t, []any{}, record["evidence"])
}
