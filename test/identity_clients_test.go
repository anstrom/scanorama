package test

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/cmd/cli"
	"github.com/anstrom/scanorama/internal/api"
	"github.com/anstrom/scanorama/internal/api/handlers"
	"github.com/anstrom/scanorama/internal/auth"
	"github.com/anstrom/scanorama/internal/config"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/lifecycle"
	"github.com/anstrom/scanorama/internal/nmapexec"
)

const (
	privateWiki   = "local-wiki"
	privateLabel  = "Staff handbook"
	privateReason = "Model number on the back"
)

type inventoryHost struct {
	ID       string
	Identity json.RawMessage
}

func TestInventoryOfflineRestart(t *testing.T) {
	cfg := inventoryConfig(t)
	cfg.Database = *inventoryDatabase(t)
	t.Setenv(nmapexec.RealNmapEnv, "0")
	t.Cleanup(nmapexec.Resume)
	// No HTTP provider is available. Even an ignored refresh failure fails this test.
	original := http.DefaultTransport
	offline := original.(*http.Transport).Clone()
	offline.DialContext = func(_ context.Context, _, address string) (net.Conn, error) {
		t.Errorf("unexpected outbound connection to %s", address)
		return nil, errors.New("offline")
	}
	http.DefaultTransport = offline
	t.Cleanup(func() { http.DefaultTransport = original })

	var saved inventoryHost
	var finding identity.Finding
	runInventory(t, cfg, func(a inventoryAPI, database *db.DB, _ string) {
		saved = seedInventory(t, a, database)
		finding = checkFinding(t, a, saved)
	})
	runInventory(t, cfg, func(a inventoryAPI, database *db.DB, url string) {
		after := checkFinding(t, a, saved)
		require.Equal(t, finding.ID, after.ID)
		require.Equal(t, finding.Events, after.Events)
		history := checkInventory(t, a, saved)
		checkExports(t, a)
		checkClients(t, url, saved, history)
		checkAccess(t, *cfg, database, saved, history)

		// Undo after restarting. The private rule on disk still matches the stored title.
		id := decoded[identity.HostIdentity](t, saved.Identity)
		body := map[string]any{"action": "revoke", "supersedes": id.Software[0].DecisionIDs}
		updated := a.post("/hosts/"+saved.ID+decisionsPath, body)
		wiki := decoded[handlers.HostResponse](t, updated).Identity.Software[2]
		require.Equal(t, identity.AnswerUnidentified, wiki.State)
		require.Equal(t, privateWiki, *wiki.Suggestions[0].ProductID)
		require.Equal(t, "private", string(wiki.Suggestions[0].Source))
		require.Equal(t, "phone", decoded[handlers.HostResponse](t, updated).DeviceType)
	})

	// Shorten the window instead of sleeping or editing the evidence. The operator's
	// choice of an iPhone outlives it and is then all that supports the role.
	cfg.API.Lifecycle.ObservationMaxAge = time.Microsecond
	runInventory(t, cfg, func(a inventoryAPI, database *db.DB, _ string) {
		hosts := db.NewHostRepository(database)
		require.Eventually(t, func() bool {
			h, err := hosts.GetHost(t.Context(), uuid.MustParse(saved.ID))
			return err == nil && h.DeviceType != nil && *h.DeviceType == "phone"
		}, 5*time.Second, 20*time.Millisecond)
		path := "/hosts/" + saved.ID
		host := decoded[handlers.HostResponse](t, a.get(path))
		require.Len(t, host.DeviceTypeEvidence, 1)
		require.Equal(t, "hardware_manual", host.DeviceTypeEvidence[0].Source)
		hw := host.Identity.Hardware
		require.Empty(t, hw.Suggestions)
		require.Equal(t, identity.AnswerAccepted, hw.State)
		require.Equal(t, "apple-iphone-6", *hw.ProductID)
		require.Equal(t, identity.EvidenceStale, hw.Evidence.State)
		require.Equal(t, identity.SupportNeedsReview, hw.Support)
		report := decoded[db.IdentityReport](t, a.get(path+"/identities"))
		require.Len(t, report.Findings, 1)
		require.Equal(t, finding.ID, report.Findings[0].ID)
		require.Equal(t, "needs-review", report.Findings[0].State)
	})
}

// Shut down the server and close the pool before reopening the same installation.
func runInventory(t *testing.T, cfg *config.Config, run func(inventoryAPI, *db.DB, string)) {
	t.Helper()
	database, err := db.ConnectAndMigrate(t.Context(), &cfg.Database)
	require.NoError(t, err)
	defer database.Close()
	srv, err := api.New(cfg, database)
	require.NoError(t, err)
	require.NoError(t, srv.Listen())
	done := make(chan error, 1)
	ctx, stop := context.WithCancel(t.Context())
	go func() { done <- srv.Start(ctx) }()
	defer func() {
		stop()
		require.NoError(t, <-done)
	}()
	require.Eventually(t, srv.IsRunning, 5*time.Second, time.Millisecond)
	run(inventoryAPI{t: t, router: srv.GetRouter(), key: inventoryKey}, database, "http://"+srv.BoundAddress())
}

func seedInventory(t *testing.T, a inventoryAPI, database *db.DB) inventoryHost {
	hosts := db.NewHostRepository(database)
	host, err := hosts.CreateHost(t.Context(), db.CreateHostInput{IPAddress: inventoryIP})
	require.NoError(t, err)
	snapshot, err := hosts.MDNSSnapshot(t.Context())
	require.NoError(t, err)
	ok, err := hosts.UpdateMDNSInfo(t.Context(), host.ID, host.IPAddress, db.MDNSInfo{
		Model: "iPhone15,4", ObservedAt: time.Now(), Snapshot: snapshot,
	})
	require.NoError(t, err)
	require.True(t, ok)
	banners := db.NewBannerRepository(database)
	read, err := banners.BeginRead(t.Context())
	require.NoError(t, err)
	ok, err = banners.UpsertPortBanner(t.Context(), inventoryIP, &db.PortBanner{
		HostID: host.ID, Protocol: "tcp", Port: 32401, Read: read,
		HTTPResponseHeaders: db.JSONB(`{"Server":"nginx/1.24.0 (Ubuntu)"}`),
	})
	require.NoError(t, err)
	require.True(t, ok)
	for port, title := range map[int]string{80: "Example Labs Orbit R9", 443: "Sample Wiki"} {
		read, err := banners.BeginRead(t.Context())
		require.NoError(t, err)
		ok, err := banners.UpsertPortBanner(t.Context(), inventoryIP, &db.PortBanner{
			HostID: host.ID, Protocol: "tcp", Port: port, HTTPTitle: &title, Read: read,
		})
		require.NoError(t, err)
		require.True(t, ok)
	}

	path := "/hosts/" + host.ID.String()
	requests := exampleDecisions(t)
	a.post(path+decisionsPath, requests["select-product"])
	a.post(path+decisionsPath, requests["select-software-version"])
	a.request(http.MethodPut, path+"/os", map[string]string{"family": "Linux", "name": "Ubuntu"}, http.StatusOK)
	saveWikiRule(t, a)
	current := decoded[handlers.HostResponse](t, a.get(path)).Identity
	require.Len(t, current.Software, 3)
	wiki := current.Software[2]
	require.Equal(t, identity.AnswerUnidentified, wiki.State)
	require.Equal(t, privateWiki, *wiki.Suggestions[0].ProductID)
	require.Equal(t, privateLabel, wiki.Suggestions[0].Label)
	require.Equal(t, identity.SupportNotAssessed, wiki.Support)
	body := handlers.HostDecisionRequest{Action: "select", Kind: "software", Scope: wiki.Scope,
		ProductID: privateWiki, Version: "2.1", Supersedes: []string{}}
	response := a.post(path+decisionsPath, body)
	require.NotContains(t, string(response), privateReason)
	result := decoded[inventoryHost](t, response)
	require.Equal(t, host.ID.String(), result.ID)
	preview := a.post("/catalog/contributions/preview", map[string]any{
		"target": result.ID, "kind": "hardware", "vendor": "Example Labs", "product": "Orbit R9",
		"confirmed_public_identity": true,
	})
	draft := decoded[struct {
		Decision string
		Export   json.RawMessage
	}](t, preview)
	require.Equal(t, "new", draft.Decision)
	require.Contains(t, string(draft.Export), "example-labs-orbit-r9.yaml")
	for _, secret := range []string{inventoryIP, result.ID, privateReason, privateWiki, privateLabel, "Sample Wiki"} {
		require.NotContains(t, string(draft.Export), secret)
	}
	return result
}

func saveWikiRule(t *testing.T, a inventoryAPI) {
	file, err := os.ReadFile("fixtures/localrules/private-rules.json")
	require.NoError(t, err)
	fixture := decoded[struct{ Rules []map[string]string }](t, file)
	i := slices.IndexFunc(fixture.Rules, func(rule map[string]string) bool { return rule["id"] == privateWiki })
	require.GreaterOrEqual(t, i, 0)
	// The observed HTTP title stays visible even when the private label is hidden.
	rule := fixture.Rules[i]
	rule["yaml"] = strings.Replace(rule["yaml"], "name: Sample Wiki", "name: "+privateLabel, 1)
	list := decoded[struct{ Revision string }](t, a.get("/local-rules"))
	preview := a.post("/local-rules/preview", map[string]any{
		"action": "upsert", "revision": list.Revision, "rule": rule,
	})
	handle := decoded[struct{ Handle string }](t, preview).Handle
	a.post("/local-rules/confirm", map[string]string{"handle": handle})
}

func checkFinding(t *testing.T, a inventoryAPI, saved inventoryHost) identity.Finding {
	report := decoded[db.IdentityReport](t, a.get("/hosts/"+saved.ID+"/identities"))
	require.Len(t, report.Findings, 1)
	f := report.Findings[0]
	require.Equal(t, "open", f.State)
	require.Equal(t, "apple-iphone-6", f.Product)
	require.Len(t, f.Events, 1)
	require.Equal(t, lifecycle.Bundled().ID, f.Events[0].Assessment.SnapshotID)
	require.Equal(t, decoded[identity.HostIdentity](t, saved.Identity).Hardware.DecisionIDs, f.Events[0].DecisionIDs)
	return f
}

func checkInventory(t *testing.T, a inventoryAPI, saved inventoryHost) []byte {
	path := "/hosts/" + saved.ID
	list, detail := a.get("/hosts"), a.get(path)
	require.NotContains(t, string(list), privateReason)
	require.NotContains(t, string(detail), privateReason)
	page := decoded[struct{ Data []inventoryHost }](t, list)
	require.Len(t, page.Data, 1)
	for _, got := range []inventoryHost{page.Data[0], decoded[inventoryHost](t, detail)} {
		require.Equal(t, saved.ID, got.ID)
		require.JSONEq(t, string(saved.Identity), string(got.Identity))
	}
	id := decoded[identity.HostIdentity](t, saved.Identity)
	require.Equal(t, identity.SupportEnded, id.Hardware.Support)
	require.Equal(t, "apple-iphone-15", *id.Hardware.Suggestions[0].ProductID)
	require.Equal(t, "Linux", *id.OS.Family)
	require.Len(t, id.Software, 3)
	require.Equal(t, 443, id.Software[0].Scope.Port)
	require.Equal(t, 32400, id.Software[1].Scope.Port)
	web := id.Software[2]
	require.Equal(t, 32401, web.Scope.Port)
	require.Equal(t, "nginx", *web.ProductID)
	require.Equal(t, "1.24.0", *web.Version)
	require.Equal(t, db.SourceBannerGrab, web.Evidence.Source)
	history := a.get(path + decisionsPath)
	require.Contains(t, string(history), privateReason)
	rows := decoded[struct{ Data []handlers.HostDecision }](t, history).Data
	answers := map[string]*identity.Answer{"apple-iphone-6": &id.Hardware, "ubuntu": &id.OS.Answer,
		privateWiki: &id.Software[0].Answer, "plex": &id.Software[1].Answer}
	require.Len(t, rows, len(answers))
	for i := range rows {
		row := &rows[i]
		answer := answers[*row.ProductID]
		require.NotNil(t, answer)
		require.Equal(t, identity.DecisionLive, *row.State)
		require.Equal(t, identity.AnswerAccepted, answer.State)
		require.Equal(t, identity.SourceOperator, *answer.Source)
		require.Equal(t, row.ProductID, answer.ProductID)
		require.Equal(t, *row.Scope, answer.Scope)
		require.Equal(t, []string{row.ID}, answer.DecisionIDs)
		delete(answers, *row.ProductID)
	}
	return history
}

func checkExports(t *testing.T, a inventoryAPI) {
	// Both formats show the OS label displayed in the host list.
	rows := decoded[[]map[string]any](t, a.get("/hosts/export?format=json"))
	require.Len(t, rows, 1)
	require.Equal(t, inventoryIP, rows[0]["ip"])
	require.Equal(t, "Ubuntu", rows[0]["os"])
	require.Equal(t, "Ubuntu", rows[0]["device_os"])
	csvRows, err := csv.NewReader(bytes.NewReader(a.get("/hosts/export?format=csv"))).ReadAll()
	require.NoError(t, err)
	require.Len(t, csvRows, 2)
	for _, key := range []string{"ip", "os", "device_os"} {
		require.Equal(t, rows[0][key], csvRows[1][slices.Index(csvRows[0], key)])
	}
}

// Enable an issuer only on the in-process router so no provider discovery runs.
func checkAccess(t *testing.T, cfg config.Config, database *db.DB, saved inventoryHost, history []byte) {
	const issuer = "https://issuer.example"
	cfg.API.OIDC = config.OIDCConfig{Enabled: true, Issuer: issuer, ClientID: "example", ClientSecret: "test",
		RedirectURL: "https://client.example/callback"}
	srv, err := api.New(&cfg, database)
	require.NoError(t, err)
	a := inventoryAPI{t: t, router: srv.GetRouter()}
	path := "/hosts/" + saved.ID
	paths := []string{"/hosts", path, path + decisionsPath, "/hosts/export?format=json", "/hosts/export?format=csv"}
	for _, p := range paths {
		a.request(http.MethodGet, p, nil, http.StatusUnauthorized)
	}
	token, _, err := auth.NewAuthenticator(true, nil, database).LoginOIDC(t.Context(), auth.OIDCIdentity{
		Issuer: issuer, Subject: "reader", Role: auth.RoleReadonly,
	}, time.Hour)
	require.NoError(t, err)
	a.cookie = &http.Cookie{Name: auth.SessionCookieName, Value: token}
	require.JSONEq(t, string(history), string(checkInventory(t, a, saved)))
	a.request(http.MethodPost, path+decisionsPath, exampleDecisions(t)["select-product"], http.StatusForbidden)

	cfg.API.AuthEnabled = false
	public, err := api.New(&cfg, database)
	require.NoError(t, err)
	a = inventoryAPI{t: t, router: public.GetRouter()}
	for _, p := range paths {
		raw := string(a.get(p))
		for _, secret := range []string{privateReason, privateWiki, privateLabel} {
			require.NotContains(t, raw, secret, p)
		}
	}
	id := decoded[handlers.HostResponse](t, a.get(path)).Identity
	require.Len(t, id.Software, 2)
	require.Equal(t, "plex", *id.Software[0].ProductID)
	require.Equal(t, "nginx", *id.Software[1].ProductID)
	rows := decoded[struct{ Data []handlers.HostDecision }](t, a.get(path+decisionsPath)).Data
	require.Len(t, rows, 4)
	require.Equal(t, decoded[identity.HostIdentity](t, saved.Identity).Software[0].DecisionIDs, []string{rows[0].ID})
	require.Nil(t, rows[0].Scope)
	require.Nil(t, rows[0].ProductID)
	require.Nil(t, rows[0].Version)
}

// Run Cobra in a child process as in cmd/cli/cli_process_test.go. Short mode
// prevents TestMain from creating another database for each command.
func TestInventoryCommand(t *testing.T) {
	if os.Getenv("SCANORAMA_TEST_INVENTORY_COMMAND") == "" {
		return
	}
	os.Args = append([]string{"scanorama"}, os.Args[slices.Index(os.Args, "--")+1:]...)
	cli.Execute()
	os.Exit(0)
}

func checkClients(t *testing.T, url string, saved inventoryHost, history []byte) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	command := func(args ...string) *exec.Cmd {
		flags := []string{"-test.short", "-test.run=^TestInventoryCommand$", "--"}
		cmd := exec.CommandContext(ctx, os.Args[0], slices.Concat(flags, args)...)
		cmd.Dir = t.TempDir()
		cmd.Env = append(os.Environ(), "SCANORAMA_TEST_INVENTORY_COMMAND=1", "SCANORAMA_SERVER_URL="+url,
			"SCANORAMA_API_KEY="+inventoryKey)
		return cmd
	}
	for name, want := range map[string][]byte{"identity": saved.Identity, "decisions": history} {
		out, err := command("hosts", name, saved.ID).Output()
		require.NoError(t, err, name)
		require.JSONEq(t, string(want), string(out), name)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "inventory-test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: command("mcp")}, nil)
	require.NoError(t, err)
	defer func() { require.NoError(t, session.Close()) }()
	type host struct{ Untrusted inventoryHost }
	type result struct {
		host
		Hosts   []host
		History json.RawMessage `json:"user_supplied"`
	}
	call := func(name string, args map[string]any) result {
		t.Helper()
		res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		require.NoError(t, err)
		require.False(t, res.IsError, name)
		return decoded[struct{ Result result }](t, []byte(res.Content[0].(*mcp.TextContent).Text)).Result
	}
	list := call("list_hosts", map[string]any{})
	require.Len(t, list.Hosts, 1)
	require.JSONEq(t, string(saved.Identity), string(list.Hosts[0].Untrusted.Identity))
	detail := call("get_host", map[string]any{"host_id": saved.ID})
	require.JSONEq(t, string(saved.Identity), string(detail.Untrusted.Identity))
	records := call("list_identity_decisions", map[string]any{"host_id": saved.ID, "page_size": 50})
	require.JSONEq(t, string(history), string(records.History))
}
