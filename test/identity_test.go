package test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/api"
	"github.com/anstrom/scanorama/internal/api/handlers"
	"github.com/anstrom/scanorama/internal/config"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/identity"
	identityfixture "github.com/anstrom/scanorama/test/fixtures/identity"
	"github.com/anstrom/scanorama/test/helpers"
)

const (
	inventoryIP   = "192.0.2.10"
	inventoryKey  = "inventory-acceptance-test-key"
	decisionsPath = "/identity/decisions"
)

type inventoryAPI struct {
	t      *testing.T
	router http.Handler
	key    string
	cookie *http.Cookie
}

func inventoryConfig(t *testing.T) *config.Config {
	cfg := config.Default()
	cfg.API.Host, cfg.API.Port = testLocalhostIP, 0
	cfg.API.AuthEnabled, cfg.API.AllowCatalogWrites = true, true
	cfg.API.APIKeys = []string{inventoryKey}
	cfg.API.RateLimitEnabled = false
	// Use the bundled schedule even when the checkout is older than a week.
	cfg.API.Lifecycle = config.LifecycleConfig{SnapshotMaxAge: 100 * 365 * 24 * time.Hour}
	cfg.Daemon.WorkDir = t.TempDir()
	return cfg
}

func (a inventoryAPI) request(method, path string, body any, status int) []byte {
	a.t.Helper()
	var buf bytes.Buffer
	if body != nil {
		require.NoError(a.t, json.NewEncoder(&buf).Encode(body))
	}
	req := httptest.NewRequestWithContext(a.t.Context(), method, "/api/v1"+path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if a.key != "" {
		req.Header.Set("X-API-Key", a.key)
	}
	if a.cookie != nil {
		req.AddCookie(a.cookie)
	}
	w := httptest.NewRecorder()
	a.router.ServeHTTP(w, req)
	require.Equal(a.t, status, w.Code, "%s %s: %s", method, path, w.Body.String())
	return w.Body.Bytes()
}

func (a inventoryAPI) get(path string) []byte {
	a.t.Helper()
	return a.request(http.MethodGet, path, nil, http.StatusOK)
}

func (a inventoryAPI) post(path string, body any) []byte {
	a.t.Helper()
	return a.request(http.MethodPost, path, body, http.StatusOK)
}

func decoded[T any](t *testing.T, data []byte) T {
	t.Helper()
	var v T
	require.NoError(t, json.Unmarshal(data, &v))
	return v
}

func exampleDecisions(t *testing.T) map[string]json.RawMessage {
	t.Helper()
	set, err := identityfixture.Load()
	require.NoError(t, err)
	bodies := make(map[string]json.RawMessage)
	for i := range set.Requests {
		req := &set.Requests[i]
		bodies[req.Name] = req.Body
	}
	return bodies
}

// Each installation owns its database so coverage counts are exact and a restart
// can close the entire connection pool without affecting the other tests.
func inventoryDatabase(t *testing.T) *db.Config {
	t.Helper()
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	admin, err := helpers.GetAvailableDatabase()
	if err != nil {
		t.Skipf("requires PostgreSQL: %v", err)
	}
	scratch, err := createScratchDatabase(t.Context(), admin)
	require.NoError(t, err)
	t.Cleanup(func() { dropScratchDatabase(context.Background(), admin, scratch) })
	cfg := adminConfig(scratch)
	cfg.MaxOpenConns = 10
	return cfg
}

func TestInventoryProductKinds(t *testing.T) {
	database, err := db.ConnectAndMigrate(t.Context(), inventoryDatabase(t))
	require.NoError(t, err)
	t.Cleanup(func() { database.Close() })
	srv, err := api.New(inventoryConfig(t), database)
	require.NoError(t, err)
	a := inventoryAPI{t: t, router: srv.GetRouter(), key: inventoryKey}
	hosts := db.NewHostRepository(database)
	host, err := hosts.CreateHost(t.Context(), db.CreateHostInput{IPAddress: inventoryIP})
	require.NoError(t, err)
	path := "/hosts/" + host.ID.String()
	a.post("/admin/identity"+path+"/observations", identity.Observation{
		Subject: identity.Subject{Address: inventoryIP}, ObservedAt: time.Now(),
		Evidence: []identity.Evidence{{Signal: "os", Name: "DSM"}},
	})
	plex := exampleDecisions(t)["select-software-version"]
	before := decoded[handlers.HostResponse](t, a.post(path+decisionsPath, plex)).Identity
	require.Equal(t, identity.AnswerAccepted, before.OS.State)
	require.Equal(t, "synology-dsm", *before.OS.ProductID)
	require.Nil(t, before.OS.Family)
	require.Len(t, before.Software, 1)
	require.Equal(t, identity.AnswerAccepted, before.Software[0].State)
	require.Equal(t, "plex", *before.Software[0].ProductID)
	coverage := func(undetermined int) {
		t.Helper()
		counts := decoded[handlers.HostCoverageResponse](t, a.get("/hosts/coverage"))
		require.Equal(t, 1, counts.Total)
		require.Zero(t, counts.Missing.OS)
		require.Equal(t, undetermined, counts.OSUndetermined)
	}
	coverage(1)
	for _, group := range []string{"DSM", "synology+dsm"} {
		matches := decoded[struct{ Data []handlers.HostResponse }](t, a.get("/hosts?os="+group))
		require.Len(t, matches.Data, 1)
	}

	// All twelve IDs once appeared in both catalogs. Only ten describe hardware.
	change := map[string]any{"action": "select", "kind": "hardware", "scope": identity.HostScope(),
		"supersedes": []string{}}
	for _, id := range []string{"apple-iphone", "apple-tv", "athom-homey", "denon", "hp-printers",
		"marantz", "roborock", "ubiquiti", "wiim", "wiim-pro"} {
		change["product_id"] = id
		got := decoded[handlers.HostResponse](t, a.post(path+decisionsPath, change)).Identity
		require.Equal(t, identity.AnswerAccepted, got.Hardware.State, id)
		require.Equal(t, id, *got.Hardware.ProductID)
		require.Equal(t, before.OS, got.OS, id)
		require.Equal(t, before.Software, got.Software, id)
		change["supersedes"] = got.Hardware.DecisionIDs
	}
	for _, id := range []string{"plex", "synology-dsm"} {
		change["product_id"] = id
		a.request(http.MethodPost, path+decisionsPath, change, http.StatusBadRequest)
	}
	page := decoded[struct{ Data []handlers.HostResponse }](t, a.get("/hosts"))
	require.Len(t, page.Data, 1)
	listed := page.Data[0].Identity
	require.Equal(t, "wiim-pro", *listed.Hardware.ProductID)
	require.Equal(t, before.OS, listed.OS)
	require.Equal(t, before.Software, listed.Software)
	a.request(http.MethodPut, path+"/os", map[string]string{"family": "Linux", "name": "DSM"}, http.StatusOK)
	coverage(0)

	// Rejecting the selected model also suppresses its automatic mDNS match.
	snapshot, err := hosts.MDNSSnapshot(t.Context())
	require.NoError(t, err)
	saved, err := hosts.UpdateMDNSInfo(t.Context(), host.ID, host.IPAddress, db.MDNSInfo{
		Model: "WiiM Pro", ObservedAt: time.Now(), Snapshot: snapshot,
	})
	require.NoError(t, err)
	require.True(t, saved)
	change["action"], change["product_id"] = "reject", "wiim-pro"
	rejected := decoded[handlers.HostResponse](t, a.post(path+decisionsPath, change)).Identity.Hardware
	require.Empty(t, rejected.Suggestions)
	require.Len(t, rejected.Rejected, 1)
	require.Equal(t, "wiim-pro", *rejected.Rejected[0].ProductID)
	require.Equal(t, rejected, decoded[handlers.HostResponse](t, a.get(path)).Identity.Hardware)
	undo := map[string]any{"action": "revoke", "supersedes": []string{rejected.Rejected[0].DecisionID}}
	restored := decoded[handlers.HostResponse](t, a.post(path+decisionsPath, undo)).Identity.Hardware
	require.Equal(t, identity.AnswerAccepted, restored.State)
	require.Equal(t, identity.SourceObserved, *restored.Source)
	require.Equal(t, "wiim-pro", *restored.ProductID)
	require.Empty(t, restored.Suggestions)
}
