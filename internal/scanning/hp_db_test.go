//go:build integration

package scanning

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/enrichment/plugins/hp"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

// One synthetic IPP response. Unrequested fields must never reach history.
const printerReply = "\x01\x01\x00\x00\x00\x00\x00\x01\x01" +
	"\x47\x00\x12attributes-charset\x00\x05utf-8" +
	"\x48\x00\x1battributes-natural-language\x00\x02en\x04" +
	"\x41\x00\x16printer-make-and-model\x00\x0dHP Example 42" +
	"\x41\x00\x1fprinter-firmware-string-version\x00\x06EX.1.2" +
	"\x41\x00\x15printer-serial-number\x00\x07private\x03"

func TestPrinterReportedModel(t *testing.T) {
	ctx := t.Context()
	database := setupTestDB(t)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/ipp")
		_, _ = io.WriteString(w, printerReply)
	}))
	defer server.Close()
	p := hp.Plugin()
	p.IPPPort = netip.MustParseAddrPort(server.Listener.Addr().String()).Port()
	repo := db.NewIdentityRepository(database)
	engine, err := probe.New(probe.Limits{Concurrency: 1, AttemptsPerHost: 1,
		HostTimeout: 2 * time.Second, ProbeTimeout: time.Second}, repo, p)
	require.NoError(t, err)
	const address = "127.0.0.1"
	h, err := db.NewHostRepository(database).CreateHost(ctx,
		db.CreateHostInput{IPAddress: address, Status: "up", Vendor: "HP"})
	require.NoError(t, err)
	_, err = db.NewHostRepository(database).BulkSetDeviceType(ctx, []uuid.UUID{h.ID}, new(devicetype.Printer), "")
	require.NoError(t, err)
	cfg := &ScanConfig{Targets: []string{address}, Probes: engine}
	local := Host{Address: address, Status: "up",
		Ports: []Port{{Number: p.IPPPort, Protocol: "tcp", State: portStateOpen}}}
	run := func() []uuid.UUID { return runPluginEnrichment(ctx, database, cfg, []*db.Host{h}, []Host{local}) }
	cfg.Exclusions = []string{address}
	require.Empty(t, run())
	cfg.Exclusions = nil
	require.Zero(t, requests.Load())
	ids := []uuid.UUID{h.ID}
	require.Equal(t, ids, run())
	current, err := repo.CurrentPluginObservations(ctx, ids)
	require.NoError(t, err)
	require.Len(t, current[h.ID], 1)
	saved := current[h.ID][0]
	require.Equal(t, "tcp", saved.Target.Protocol)
	require.Len(t, saved.Facts, 2)
	assert.Equal(t, "EX.1.2", saved.Facts[1].Value)
	devices, err := identity.DefaultDeviceRecognition()
	require.NoError(t, err)
	catalog, err := identity.DefaultCatalog()
	require.NoError(t, err)
	page, err := repo.ResolverInputs(ctx, ids, time.Now(), db.ResolverRules{Catalog: catalog, Devices: devices})
	require.NoError(t, err)
	got := page.Resolver(catalog.ProductInfo).Resolve(page.Hosts[h.ID], page.At).Identity.Hardware
	require.Equal(t, identity.AnswerReported, got.State)
	assert.Equal(t, new("HP Example 42"), got.Label)
	assert.Nil(t, got.ProductID)
	require.NotNil(t, got.Evidence)
	require.NotEmpty(t, got.Suggestions)
	assert.Equal(t, new("hp-printers"), got.Suggestions[0].ProductID)
	require.Equal(t, "hp.printer", got.Evidence.Source)
	require.Empty(t, run())
	require.EqualValues(t, 1, requests.Load())
}

func TestPrinterUnknownDecision(t *testing.T) {
	database := setupTestDB(t)
	ctx := t.Context()
	repo := db.NewHostRepository(database)
	h, err := repo.CreateHost(ctx, db.CreateHostInput{IPAddress: "192.0.2.23", Status: "up", Vendor: "HP"})
	require.NoError(t, err)
	_, err = repo.BulkSetDeviceType(ctx, []uuid.UUID{h.ID}, new(devicetype.Printer), "")
	require.NoError(t, err)
	choice, err := identity.CheckDecision(identity.OperatorDecision{Action: identity.ActionUnknown,
		Kind: productcatalog.Hardware, Scope: identity.HostScope(), Reason: "No matching model"}, nil)
	require.NoError(t, err)
	_, err = db.NewDecisionRepository(database).Decide(ctx, h.ID, choice)
	require.NoError(t, err)
	facts, err := repo.ProbeEvidence(ctx, []uuid.UUID{h.ID})
	require.NoError(t, err)
	e := facts[h.ID]
	e.State = probe.Open
	require.True(t, e.ModelAnswered)
	assert.False(t, hp.Plugin().Trigger(e))
}
