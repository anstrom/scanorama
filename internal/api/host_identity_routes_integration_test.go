//go:build integration

package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/auth"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/identity"
)

// withServer is the same database behind a server with other settings.
func (a *identityAPI) withServer(t *testing.T, authenticate bool, workDir string) *identityAPI {
	t.Helper()
	cfg := createTestConfig()
	cfg.API.Lifecycle.SnapshotMaxAge = a.srv.config.API.Lifecycle.SnapshotMaxAge
	cfg.API.AuthEnabled, cfg.API.RateLimitEnabled = authenticate, false
	cfg.API.APIKeys, cfg.API.AllowCatalogWrites = []string{identityTestKey}, true
	cfg.Daemon.WorkDir = workDir
	srv, err := New(cfg, a.database)
	require.NoError(t, err)
	srv.authenticator.WithOIDCIssuer(replayIssuer)
	return &identityAPI{a.database, srv}
}

func (a *identityAPI) addHTTPRead(t *testing.T, host uuid.UUID, ip, title string, headers db.JSONB) {
	t.Helper()
	var snapshot string
	require.NoError(t, a.database.QueryRowContext(t.Context(), `SELECT pg_current_snapshot()::text`).Scan(&snapshot))
	saved, err := db.NewBannerRepository(a.database).UpsertPortBanner(t.Context(), ip, &db.PortBanner{
		HostID: host, Port: 443, Protocol: db.ProtocolTCP, HTTPTitle: &title, HTTPResponseHeaders: headers,
		Read: db.EvidenceRead{ObservedAt: time.Now(), Snapshot: snapshot},
	})
	require.NoError(t, err)
	require.True(t, saved)
}

func decisionBody(action, product string, supersedes ...string) map[string]any {
	body := map[string]any{"action": action, "supersedes": append([]string{}, supersedes...)}
	if action != "revoke" {
		body["kind"], body["scope"] = "hardware", map[string]any{"type": "host"}
	}
	if product != "" {
		body["product_id"] = product
	}
	return body
}

func decisionOf(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var page struct{ Data []map[string]any }
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
	require.Len(t, page.Data, 1)
	return page.Data[0]
}

func hardwareOf(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var host map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &host))
	return host["identity"].(map[string]any)["hardware"].(map[string]any)
}

// Local products and rules reach the hosts of those who sign in, and nobody else.
func TestHostIdentityLocalRules(t *testing.T) {
	a := newIdentityAPI(t)
	workDir := t.TempDir()
	saveLocalRule(t, workDir, "local-lab-sensor", localSensorRule)
	const ip = "192.0.2.10"
	suggested, chosen := a.addHost(t, ip), a.addHost(t, "192.0.2.11")
	a.addHTTPRead(t, suggested, ip, "Sensor page", nil)
	path := func(id uuid.UUID, suffix string) string { return "/hosts/" + id.String() + suffix }
	const decisions = "/identity/decisions"

	private := a.withServer(t, true, workDir)
	hardware := hardwareOf(t, private.serve(http.MethodGet, path(suggested, ""), identityTestKey, nil))
	assert.Equal(t, "unidentified", hardware["state"])
	suggestion := hardware["suggestions"].([]any)[0].(map[string]any)
	assert.Equal(t, "local-lab-sensor", suggestion["product_id"])
	assert.Equal(t, "Lab sensor", suggestion["label"])
	assert.Equal(t, "private", suggestion["source"])
	assert.Equal(t, "private", suggestion["evidence"].(map[string]any)["source"], "the rule is not named")
	body := decisionBody("select", "local-lab-sensor")
	body["reason"] = "In the server room"
	saved := private.serve(http.MethodPost, path(chosen, decisions), identityTestKey, body)
	hardware = hardwareOf(t, saved)
	assert.Equal(t, "accepted", hardware["state"])
	assert.Equal(t, "Lab sensor", hardware["label"])
	assert.NotContains(t, saved.Body.String(), "server room", "the reason is in the history only")
	id := hardware["decision_ids"].([]any)[0].(string)

	// Another host has undone such a choice, for a reason that names the product.
	undone := a.addHost(t, "192.0.2.12")
	hardware = hardwareOf(t, private.serve(http.MethodPost, path(undone, decisions), identityTestKey,
		decisionBody("select", "local-lab-sensor")))
	revoke := decisionBody("revoke", "", hardware["decision_ids"].([]any)[0].(string))
	revoke["reason"] = "It is not the Lab sensor"
	hardwareOf(t, private.serve(http.MethodPost, path(undone, decisions), identityTestKey, revoke))
	history := private.serve(http.MethodGet, path(undone, decisions), identityTestKey, nil)
	assert.Contains(t, history.Body.String(), "It is not the Lab sensor")

	// And this one has only a suggestion, which the reason of another answer names.
	unknown := decisionBody("unknown", "")
	unknown["reason"] = "It is not the Lab sensor"
	hardwareOf(t, private.serve(http.MethodPost, path(suggested, decisions), identityTestKey, unknown))

	// The private file is there, but without authentication anyone can read the hosts.
	public := a.withServer(t, false, workDir)
	for _, url := range []string{
		"/hosts", path(suggested, ""), path(chosen, ""), path(suggested, decisions), path(chosen, decisions),
		path(undone, decisions), path(undone, decisions) + "?page_size=1", // the choice is on page 2
	} {
		w := public.serve(http.MethodGet, url, "", nil)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		for _, secret := range []string{"local-", "Lab sensor", "Example Labs", "server room"} {
			assert.NotContains(t, w.Body.String(), secret, url)
		}
	}
	w := public.serve(http.MethodPost, path(suggested, decisions), "", decisionBody("select", "local-lab-sensor"))
	assert.Equal(t, http.StatusBadRequest, w.Code, "it is not known to exist")
	// The hidden choice is still there: another one has to name it.
	w = public.serve(http.MethodPost, path(chosen, decisions), "", decisionBody("select", "apple-iphone-15"))
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"current_decision_ids":["`+id+`"]`)
	hardware = hardwareOf(t, public.serve(http.MethodPost, path(chosen, decisions), "",
		decisionBody("select", "apple-iphone-15", id)))
	assert.Equal(t, "apple-iphone-15", hardware["product_id"])

	t.Run("private software endpoint", func(t *testing.T) {
		dir := t.TempDir()
		saveLocalRule(t, dir, "local-console", localConsoleRule)
		signedIn := a.withServer(t, true, dir)
		const address = "192.0.2.13"
		url := path(a.addHost(t, address), decisions)
		body := decisionBody("select", "local-console")
		body["kind"], body["version"] = "software", "1.2"
		body["scope"] = map[string]any{
			"type": "endpoint", "address": address, "transport": "tcp", "port": 443, "virtual_host": "app.example",
		}
		hardwareOf(t, signedIn.serve(http.MethodPost, url, identityTestKey, body))
		row := decisionOf(t, signedIn.serve(http.MethodGet, url, identityTestKey, nil))
		require.Equal(t, "app.example", row["scope"].(map[string]any)["virtual_host"])
		require.Equal(t, "live", row["state"])
		for _, key := range []string{"kind", "scope", "product_id", "label", "version"} {
			row[key] = nil
		}
		assert.Equal(t, row, decisionOf(t, a.withServer(t, false, dir).serve(http.MethodGet, url, "", nil)))
	})
}

const localConsoleRule = `
product: {kind: software, id: local-console, name: Lab console, vendor: Example Labs}
rules: [{signal: http_title, operator: exact, pattern: Console page}]`

func TestHostIdentityBundledText(t *testing.T) {
	a := newIdentityAPI(t)
	const ip = "192.0.2.10"
	host := a.addHost(t, ip)
	// The old synthetic server token must not compete with a reviewed title.
	a.addHTTPRead(t, host, ip, "Sunny WebBox", db.JSONB(`{"Server":"wiim-pro"}`))
	dir := t.TempDir()
	saveLocalRule(t, dir, "local-lab-sensor", strings.ReplaceAll(localSensorRule, "Sensor page", "Sunny WebBox"))
	for _, tc := range []struct {
		name, workDir string
		auth          bool
	}{
		{"bundled alone", t.TempDir(), true},
		{"competing private rule", dir, true},
		{"authentication disabled", dir, false},
		{"rules unavailable", filepath.Join(t.TempDir(), "missing"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := a.withServer(t, tc.auth, tc.workDir)
			key := ""
			if tc.auth {
				key = identityTestKey
			}
			hardware := hardwareOf(t, server.serve(http.MethodGet, "/hosts/"+host.String(), key, nil))
			require.Equal(t, "unidentified", hardware["state"])
			suggestions := hardware["suggestions"].([]any)
			require.Len(t, suggestions, 1)
			suggestion := suggestions[0].(map[string]any)
			assert.Equal(t, "sma-sunny-webbox", suggestion["product_id"])
			assert.Equal(t, "hint", suggestion["source"])
			assert.Equal(t, db.SourceBannerGrab, suggestion["evidence"].(map[string]any)["source"])
		})
	}
}

func TestHostIdentityChangedProductKind(t *testing.T) {
	a := newIdentityAPI(t)
	dir := t.TempDir()
	const product = "local-lab-sensor"
	saveLocalRule(t, dir, product, localSensorRule)
	before := a.withServer(t, true, dir)
	selected := "/hosts/" + a.addHost(t, "192.0.2.10").String()
	rejected := "/hosts/" + a.addHost(t, "192.0.2.11").String()
	const decisions = "/identity/decisions"
	for path, action := range map[string]string{selected: "select", rejected: "reject"} {
		w := before.serve(http.MethodPost, path+decisions, identityTestKey, decisionBody(action, product))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), "Lab sensor")
	}
	saveLocalRule(t, dir, product, strings.ReplaceAll(localConsoleRule, "local-console", product))
	after := a.withServer(t, true, dir)
	choice := hardwareOf(t, after.serve(http.MethodGet, selected, identityTestKey, nil))
	assert.Equal(t, "accepted", choice["state"])
	assert.Equal(t, product, choice["label"])
	assert.Empty(t, after.requestProductJSON(t, http.MethodGet, "/catalog/product-counts", nil))
	assert.Empty(t, after.requestProductJSON(t, http.MethodGet, "/hosts?product="+product, nil)["data"])
	hardware := hardwareOf(t, after.serve(http.MethodGet, rejected, identityTestKey, nil))
	assert.Equal(t, product, hardware["rejected"].([]any)[0].(map[string]any)["label"])
	for _, path := range []string{selected, rejected} {
		row := decisionOf(t, after.serve(http.MethodGet, path+decisions, identityTestKey, nil))
		assert.Equal(t, "hardware", row["kind"])
		assert.Equal(t, product, row["label"])
	}
}

// The rule list and the host identities share one store: a rule applies to the next host
// response after it is confirmed, without a restart.
func TestHostIdentityUsesConfirmedRule(t *testing.T) {
	a := newIdentityAPI(t)
	const ip = "192.0.2.10"
	host := a.addHost(t, ip)
	a.addHTTPRead(t, host, ip, "Sensor page", nil)
	a = a.withServer(t, true, t.TempDir())
	path := "/hosts/" + host.String()
	assert.Equal(t, "unidentified", hardwareOf(t, a.serve(http.MethodGet, path, identityTestKey, nil))["state"])

	send := func(method, url string, body any) map[string]any {
		w := a.serve(method, url, identityTestKey, body)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var answer map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &answer))
		return answer
	}
	preview := send(http.MethodPost, "/local-rules/preview", map[string]any{
		"revision": send(http.MethodGet, "/local-rules", nil)["revision"], "action": "upsert",
		"rule": map[string]any{"id": "local-lab-sensor", "yaml": localSensorRule},
	})
	assert.Equal(t, "unidentified", hardwareOf(t, a.serve(http.MethodGet, path, identityTestKey, nil))["state"])
	send(http.MethodPost, "/local-rules/confirm", map[string]any{"handle": preview["handle"]})
	hardware := hardwareOf(t, a.serve(http.MethodGet, path, identityTestKey, nil))
	assert.Equal(t, "unidentified", hardware["state"])
	assert.Equal(t, "local-lab-sensor", hardware["suggestions"].([]any)[0].(map[string]any)["product_id"])
}

// The server starts and shows its hosts without usable rules. Only decisions wait.
func TestHostIdentityWithoutLocalRules(t *testing.T) {
	a := newIdentityAPI(t)
	host := a.addHost(t, "192.0.2.10")
	path := "/hosts/" + host.String()
	const decisions = "/identity/decisions"
	unsafe := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(unsafe, "products.d"), 0o755)) // others can read it
	for name, workDir := range map[string]string{
		"none": "", "missing": filepath.Join(t.TempDir(), "missing"), "unsafe": unsafe,
	} {
		t.Run(name, func(t *testing.T) {
			broken := a.withServer(t, true, workDir)
			for _, url := range []string{"/hosts", path} {
				w := broken.serve(http.MethodGet, url, identityTestKey, nil)
				assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
				assert.Contains(t, w.Body.String(), `"identity":{"hardware":{"shown":null,"state":"unidentified"`)
				assert.Contains(t, w.Body.String(), `"diagnostics":[{"source":"private"`)
				assert.Contains(t, w.Body.String(), "Local rules were not applied.")
			}
			w := broken.serve(http.MethodPut, path, identityTestKey, map[string]string{"hostname": "sensor"})
			assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), "Local rules were not applied.")
			for _, w := range []*httptest.ResponseRecorder{
				broken.serve(http.MethodGet, path+decisions, identityTestKey, nil),
				broken.serve(http.MethodPost, path+decisions, identityTestKey, decisionBody("unknown", "")),
			} {
				assert.Equal(t, http.StatusServiceUnavailable, w.Code)
				assert.Contains(t, w.Body.String(), "the product catalog is not available")
				assert.NotContains(t, w.Body.String(), "products.d")
			}
		})
	}
	// An invalid file leaves the directory usable, so it only takes the rules away.
	invalid := t.TempDir()
	saveLocalRule(t, invalid, "local-lab-sensor", localSensorRule)
	require.NoError(t, os.WriteFile(filepath.Join(invalid, "products.d", "rules.json"), []byte("{"), 0o600))
	rec := a.withServer(t, true, invalid).
		serve(http.MethodPost, path+decisions, identityTestKey, decisionBody("unknown", ""))
	hardware := hardwareOf(t, rec)
	assert.Equal(t, "unknown", hardware["state"])
	assert.Contains(t, rec.Body.String(), "Some local rules were not applied.")
}

func TestBundledMatchingWithBrokenLocalRuleDirectory(t *testing.T) {
	a := newIdentityAPI(t)
	dir := t.TempDir()
	saveLocalRule(t, dir, "local-lab-sensor", localSensorRule)
	server := a.withServer(t, true, dir)
	const ip = "192.0.2.29"
	host := server.addHost(t, ip)
	path := "/hosts/" + host.String()
	local := server.addHost(t, "192.0.2.30")
	localHost := "/hosts/" + local.String()
	hardwareOf(t, server.serve(http.MethodPost, localHost+"/identity/decisions", identityTestKey,
		decisionBody("select", "local-lab-sensor")))
	rec := server.serve(http.MethodPost, "/admin/identity"+path+"/observations", identityTestKey, identity.Observation{
		Subject: identity.Subject{Address: ip}, ObservedAt: time.Now().Truncate(time.Microsecond),
		Evidence: []identity.Evidence{{Signal: "hardware", Name: "iPhone 6"}},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	require.NoError(t, os.Chmod(filepath.Join(dir, "products.d"), 0o755))
	broken := a.withServer(t, true, dir)
	const bundled = "apple-iphone-6"
	rec = broken.serve(http.MethodGet, path, identityTestKey, nil)
	assert.Equal(t, bundled, hardwareOf(t, rec)["product_id"])
	assert.Contains(t, rec.Body.String(), "Local rules were not applied.")
	rec = broken.serve(http.MethodGet, localHost, identityTestKey, nil)
	assert.Equal(t, "local-lab-sensor", hardwareOf(t, rec)["product_id"])
	assert.Contains(t, rec.Body.String(), "Local rules were not applied.")
	assert.Equal(t, float64(1), broken.requestProductJSON(t, http.MethodGet, "/catalog/product-counts", nil)[bundled])

	require.NoError(t, os.Chmod(filepath.Join(dir, "products.d"), 0o700))
	rec = broken.serve(http.MethodGet, localHost, identityTestKey, nil)
	assert.Equal(t, "Lab sensor", hardwareOf(t, rec)["label"])
	assert.NotContains(t, rec.Body.String(), "diagnostics")
}

// Every answer with a host has its identity, also the answer to a change.
func TestHostIdentityOfChangedHosts(t *testing.T) {
	a := newIdentityAPI(t).withServer(t, true, t.TempDir())
	id := a.addHost(t, "192.0.2.10")
	path := "/hosts/" + id.String()
	decided := hardwareOf(t, a.serve(http.MethodPost, path+"/identity/decisions", identityTestKey,
		decisionBody("select", "apple-iphone-15")))
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodPut, "", `{"hostname":"sensor"}`},
		{http.MethodPost, "/notes", `{"append":"checked"}`},
		{http.MethodPatch, "/custom-name", `{"custom_name":"Sensor"}`},
		{http.MethodPut, "/device-type", `{"device_type":"phone"}`},
		{http.MethodPut, "/device-type", `{"device_type":null}`},
		{http.MethodPost, "/device-type/reclassify", ""},
		{http.MethodPut, "/os", `{"family":"iOS","name":"iOS","version":"17"}`},
		{http.MethodPut, "/os", `{"automatic":true}`},
		{http.MethodPut, "/tags", `{"tags":["a"]}`},
		{http.MethodPost, "/tags", `{"tags":["b"]}`},
		{http.MethodDelete, "/tags", `{"tags":["b"]}`},
	} {
		t.Run(tc.method+tc.path+tc.body, func(t *testing.T) {
			var body any
			if tc.body != "" {
				body = json.RawMessage(tc.body)
			}
			assert.Equal(t, decided, hardwareOf(t, a.serve(tc.method, path+tc.path, identityTestKey, body)))
		})
	}
	w := a.serve(http.MethodPost, "/hosts", identityTestKey, map[string]string{"ip_address": "192.0.2.20"})
	assert.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"identity":{"hardware":{"shown":null,"state":"unidentified"`)
}

func TestHostIdentityPermissions(t *testing.T) {
	a := newIdentityAPI(t)
	host := a.addHost(t, "192.0.2.10")
	workDir := t.TempDir()
	for _, role := range []string{auth.RoleAdmin, auth.RoleOperator, auth.RoleReadonly} {
		a.exec(t, `INSERT INTO ui_sessions(token_hash, oidc_issuer, oidc_subject, display_name, role, expires_at)
			VALUES ($1, $2, $3, $3, $3, NOW() + interval '1 hour')`, auth.HashToken(role), replayIssuer, role)
	}
	open, closed := a.withServer(t, false, workDir), a.withServer(t, true, workDir)
	path := "/api/v1/hosts/" + host.String()
	for _, tc := range []struct {
		name        string
		server      *identityAPI
		role, key   string
		read, write int
	}{
		{"admin", closed, auth.RoleAdmin, "", 200, 200},
		{"operator", closed, auth.RoleOperator, "", 200, 403},
		{"readonly", closed, auth.RoleReadonly, "", 200, 403},
		{"API key", closed, "", identityTestKey, 200, 200},
		{"wrong API key", closed, "", "wrong-" + identityTestKey, 401, 401},
		{"no credentials", closed, "", "", 401, 401},
		{"authentication disabled", open, "", "", 200, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a.exec(t, `DELETE FROM identity_decisions`)
			send := func(method, url, body string) *httptest.ResponseRecorder {
				request := httptest.NewRequest(method, url, strings.NewReader(body))
				request.Header.Set("Content-Type", "application/json")
				if tc.key != "" {
					request.Header.Set("X-API-Key", tc.key)
				}
				if tc.role != "" {
					request.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: tc.role})
				}
				w := httptest.NewRecorder()
				tc.server.srv.GetRouter().ServeHTTP(w, request)
				return w
			}
			w := send(http.MethodPost, path+"/identity/decisions",
				`{"action":"unknown","kind":"hardware","scope":{"type":"host"},"supersedes":[]}`)
			assert.Equal(t, tc.write, w.Code, w.Body.String())
			for _, url := range []string{"/api/v1/hosts", path, path + "/identity/decisions"} {
				w := send(http.MethodGet, url, "")
				assert.Equal(t, tc.read, w.Code, "%s: %s", url, w.Body.String())
				assert.Equal(t, tc.read == http.StatusOK && strings.HasSuffix(url, "decisions") &&
					tc.write == http.StatusOK, strings.Contains(w.Body.String(), `"action":"unknown"`), url)
			}
		})
	}
}

// A device product with the ID of software or an OS hides neither, and no service of an
// endpoint hides another.
func TestHostIdentityOverlappingIDs(t *testing.T) {
	a := newIdentityAPI(t).withServer(t, true, t.TempDir())
	host := a.addHost(t, "192.0.2.10")
	at := time.Now().UTC() // in the period that began with the host
	report := func(virtualHost string, evidence ...map[string]string) {
		w := a.serve(http.MethodPost, "/admin/identity/hosts/"+host.String()+"/observations", identityTestKey,
			map[string]any{
				"observed_at": at, "state": "open", "evidence": evidence,
				"subject": map[string]any{
					"address": "192.0.2.10", "port": 443, "transport": "tcp", "virtual_host": virtualHost,
				},
			})
		require.Less(t, w.Code, http.StatusMultipleChoices, w.Body.String())
	}
	plex := map[string]string{"signal": "service", "name": "Plex Media Server", "version": "1.40"}
	nginx := map[string]string{"signal": "service", "name": "nginx", "version": "1.26.2"}
	report("a.example", plex, nginx)
	report("b.example", plex)
	for _, id := range []string{"Plex", "Synology DSM"} {
		body := decisionBody("select", "")
		body["label"] = id
		if id == "Synology DSM" {
			detail := a.serve(http.MethodGet, "/hosts/"+host.String(), identityTestKey, nil)
			body["supersedes"] = hardwareOf(t, detail)["decision_ids"]
		}
		hardwareOf(t, a.serve(http.MethodPost, "/hosts/"+host.String()+"/identity/decisions", identityTestKey, body))
		w := a.serve(http.MethodGet, "/hosts", identityTestKey, nil)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var page struct{ Data []map[string]any }
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
		require.Len(t, page.Data, 1)
		view := page.Data[0]["identity"].(map[string]any)
		software := view["software"].([]any)
		got := make([]string, 0, len(software))
		for _, entry := range software {
			answer := entry.(map[string]any)
			scope := answer["scope"].(map[string]any)
			got = append(got, fmt.Sprint(answer["product_id"], " on ", scope["virtual_host"]))
		}
		assert.Equal(t, []string{"nginx on a.example", "plex on a.example", "plex on b.example"}, got, id)
		assert.Equal(t, id, view["hardware"].(map[string]any)["label"])
	}
}

func TestHostIdentityPublicFindingWithHiddenChoice(t *testing.T) {
	a := newIdentityAPI(t)
	dir := t.TempDir()
	saveLocalRule(t, dir, "local-lab-sensor", localSensorRule)
	private := a.withServer(t, true, dir)
	const ip = "192.0.2.29"
	id := private.addHost(t, ip)
	path := "/hosts/" + id.String()
	w := private.serve(http.MethodPost, path+"/identity/decisions", identityTestKey,
		decisionBody("select", "local-lab-sensor"))
	require.Equal(t, "local-lab-sensor", hardwareOf(t, w)["product_id"])

	w = private.serve(http.MethodPost, "/admin/identity"+path+"/observations", identityTestKey, identity.Observation{
		Subject: identity.Subject{Address: ip}, ObservedAt: time.Now().Truncate(time.Microsecond),
		Evidence: []identity.Evidence{{Signal: "hardware", Name: "iPhone 6"}},
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Empty(t, private.evidence(t, id).Findings)

	public := a.withServer(t, false, dir)
	w = public.serve(http.MethodGet, path+"/identities", "", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), "local-lab-sensor")
	var got db.IdentityReport
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.Len(t, got.Findings, 1)
	assert.Equal(t, "open", got.Findings[0].State)
	assert.Equal(t, "apple-iphone-6", got.Findings[0].Product)
}

func TestProductCountsRespectLocalVisibility(t *testing.T) {
	a := newIdentityAPI(t)
	dir := t.TempDir()
	const product = "local-lab-sensor"
	saveLocalRule(t, dir, product, localSensorRule)
	const ip = "192.0.2.53"
	a.addHTTPRead(t, a.addHost(t, ip), ip, "Sensor page", nil)
	const other = "192.0.2.54"
	a.addHTTPRead(t, a.addHost(t, other), other, "Other page", nil)
	private := a.withServer(t, true, dir)
	const counts = "/catalog/product-counts"
	assert.Equal(t, float64(1), private.requestProductJSON(t, http.MethodGet, counts, nil)[product])
	detail := private.requestProductJSON(t, http.MethodGet, "/catalog/products/"+product, nil)
	filter := detail["product"].(map[string]any)["host_filter"].(string)
	assert.NotContains(t, filter, product)
	assert.Empty(t, detail["recognition"])
	public := a.withServer(t, false, dir)
	assert.JSONEq(t, "{}", public.serve(http.MethodGet, counts, "", nil).Body.String())
	for _, value := range []string{filter, product} {
		path := "/hosts?product=" + value
		assert.Len(t, private.requestProductJSON(t, http.MethodGet, path, nil)["data"], 1)
		result := public.serve(http.MethodGet, path, "", nil)
		require.Equal(t, http.StatusOK, result.Code)
		var page struct{ Data []map[string]any }
		require.NoError(t, json.Unmarshal(result.Body.Bytes(), &page))
		assert.Empty(t, page.Data)
	}
}
