// Package services - unit tests for SmartScanService.
package services

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/profiles"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
}

// ── mock implementations ──────────────────────────────────────────────────────

type mockSmartHostRepo struct {
	batchSkipsFn func(db.HostFilters) ([]db.BatchSkip, error)
	getHostFn    func(ctx context.Context, id uuid.UUID) (*db.Host, error)
	listHostsFn  func(ctx context.Context, filters *db.HostFilters, offset, limit int) ([]*db.Host, int64, error)
	// refreshedDeviceTypes records RefreshDeviceType calls.
	refreshedDeviceTypes []uuid.UUID
}

func (m *mockSmartHostRepo) BatchSkips(
	_ context.Context, f db.HostFilters, _ int, _ *time.Time,
) ([]db.BatchSkip, error) {
	if m.batchSkipsFn != nil {
		return m.batchSkipsFn(f)
	}
	return nil, nil
}

func (m *mockSmartHostRepo) GetHost(ctx context.Context, id uuid.UUID) (*db.Host, error) {
	if m.getHostFn != nil {
		return m.getHostFn(ctx, id)
	}
	return nil, errors.New("mockSmartHostRepo: GetHost not configured")
}

func (m *mockSmartHostRepo) ListHosts(
	ctx context.Context, f *db.HostFilters, offset, limit int,
) ([]*db.Host, int64, error) {
	if m.listHostsFn != nil {
		return m.listHostsFn(ctx, f, offset, limit)
	}
	return nil, 0, errors.New("mockSmartHostRepo: ListHosts not configured")
}

func (m *mockSmartHostRepo) RefreshDeviceType(_ context.Context, id uuid.UUID) error {
	m.refreshedDeviceTypes = append(m.refreshedDeviceTypes, id)
	return nil
}

type mockSmartScanRepo struct {
	createScanFn func(ctx context.Context, input db.CreateScanInput) (*db.Scan, error)
	startScanFn  func(ctx context.Context, id uuid.UUID) error
	stopScanFn   func(ctx context.Context, id uuid.UUID, msg ...string) error
}

func (m *mockSmartScanRepo) CreateScan(ctx context.Context, input db.CreateScanInput) (*db.Scan, error) {
	if m.createScanFn != nil {
		return m.createScanFn(ctx, input)
	}
	return nil, errors.New("mockSmartScanRepo: CreateScan not configured")
}

func (m *mockSmartScanRepo) StartScan(ctx context.Context, id uuid.UUID) error {
	if m.startScanFn != nil {
		return m.startScanFn(ctx, id)
	}
	return nil
}

func (m *mockSmartScanRepo) StopScan(ctx context.Context, id uuid.UUID, msg ...string) error {
	if m.stopScanFn != nil {
		return m.stopScanFn(ctx, id, msg...)
	}
	return nil
}

func (m *mockSmartScanRepo) CompleteScan(_ context.Context, _ uuid.UUID) error { return nil }
func (m *mockSmartScanRepo) DeleteScan(_ context.Context, _ uuid.UUID) error   { return nil }
func (m *mockSmartScanRepo) ListScans(_ context.Context, _ db.ScanFilters, _, _ int) ([]*db.Scan, int64, error) {
	return nil, 0, nil
}
func (m *mockSmartScanRepo) GetScan(_ context.Context, _ uuid.UUID) (*db.Scan, error) {
	return nil, nil
}
func (m *mockSmartScanRepo) UpdateScan(_ context.Context, _ uuid.UUID, _ db.UpdateScanInput) (*db.Scan, error) {
	return nil, nil
}
func (m *mockSmartScanRepo) GetScanResults(
	_ context.Context, _ uuid.UUID, _, _ int, _ string,
) ([]*db.ScanResult, int64, error) {
	return nil, 0, nil
}
func (m *mockSmartScanRepo) GetScanSummary(_ context.Context, _ uuid.UUID) (*db.ScanSummary, error) {
	return nil, nil
}
func (m *mockSmartScanRepo) GetAllScanResults(_ context.Context, _ uuid.UUID) ([]*db.ScanResult, error) {
	return make([]*db.ScanResult, 0), nil
}
func (m *mockSmartScanRepo) GetProfile(_ context.Context, _ string) (*db.ScanProfile, error) {
	return nil, nil
}
func (m *mockSmartScanRepo) GetScanActivity(_ context.Context, _ time.Time) ([]db.ScanActivityDay, error) {
	return make([]db.ScanActivityDay, 0), nil
}

// ── test helpers ──────────────────────────────────────────────────────────────

func testKnowledge(ports, services bool) func(context.Context, []*db.Host) (map[uuid.UUID]db.ScanKnowledge, error) {
	return func(_ context.Context, hosts []*db.Host) (map[uuid.UUID]db.ScanKnowledge, error) {
		out := make(map[uuid.UUID]db.ScanKnowledge)
		for _, h := range hosts {
			k := db.ScanKnowledge{Family: h.OSFamily, Name: h.OSName, HasOpenPorts: ports, HasServices: services}
			k.OSDue = !k.HasOS()
			out[h.ID] = k
		}
		return out, nil
	}
}

func newTestService(hasOpenPorts, hasServices bool) *SmartScanService {
	svc := &SmartScanService{logger: discardLogger()}
	svc.knowledgeFn = testKnowledge(hasOpenPorts, hasServices)
	return svc
}

func testPlan(t *testing.T, svc *SmartScanService, hosts []*db.Host) *scanPlan {
	t.Helper()
	plan, err := svc.plan(t.Context(), hosts)
	require.NoError(t, err)
	return plan
}

func strPtr(s string) *string { return &s }

func mustParseIP(s string) db.IPAddr {
	ip := net.ParseIP(s)
	if ip == nil {
		panic("invalid IP: " + s)
	}
	return db.IPAddr{IP: ip}
}

// hostUp returns a minimal up host seen recently (not stale). Hostname is
// set to a name that passes enrichment.DNSNameIsUsable so the identity
// enrichment stage does not fire in tests that care about other stages, and
// the device type is confidently inferred so the device identification stage
// does not either. Tests that want those paths clear the fields explicitly.
func hostUp(ip string) *db.Host {
	return &db.Host{
		ID:                   uuid.New(),
		IPAddress:            mustParseIP(ip),
		Status:               "up",
		LastSeen:             time.Now(),
		Hostname:             strPtr("srv.example.com"),
		DeviceType:           strPtr("server"),
		DeviceTypeSource:     strPtr("inferred"),
		DeviceTypeConfidence: intPtr(80),
	}
}

func intPtr(n int) *int { return &n }

// hostStale returns an up host whose last_seen is beyond the stale threshold.
func hostStale(ip string) *db.Host {
	h := hostUp(ip)
	h.LastSeen = time.Now().Add(-40 * 24 * time.Hour)
	return h
}

// ── EvaluateHost: skip conditions ────────────────────────────────────────────

func TestEvaluateHost_SkipsGoneHost(t *testing.T) {
	svc := newTestService(false, false)
	host := hostUp("10.0.0.1")
	host.Status = "gone"

	stage, err := svc.EvaluateHost(context.Background(), host)
	require.NoError(t, err)
	assert.Equal(t, "skip", stage.Stage)
}

func TestEvaluateHost_SkipsIgnoredHost(t *testing.T) {
	svc := newTestService(false, false)
	host := hostUp("10.0.0.1")
	host.IgnoreScanning = true

	stage, err := svc.EvaluateHost(context.Background(), host)
	require.NoError(t, err)
	assert.Equal(t, "skip", stage.Stage)
}

// ── EvaluateHost: OS detection ────────────────────────────────────────────────

func TestEvaluateHost_OSDetectionWhenNoOSAndUp(t *testing.T) {
	svc := newTestService(true, true)
	host := hostUp("10.0.0.2")
	// OSFamily is nil — no OS known

	stage, err := svc.EvaluateHost(context.Background(), host)
	require.NoError(t, err)
	assert.Equal(t, "os_detection", stage.Stage)
	assert.True(t, stage.OSDetection, "OS detection flag must be set")
	assert.Equal(t, "syn", stage.ScanType, "OS detection requires SYN scan for raw-socket access")
	assert.NotEmpty(t, stage.Ports)
}

func TestEvaluateHost_AmbiguousOSFingerprint(t *testing.T) {
	host := hostUp("10.0.0.2")
	host.OSFamily = strPtr("")
	host.OSName = strPtr("Apple macOS 10.13 or iOS 11.0")
	require.False(t, (db.ScanKnowledge{}).MatchesScope(host, 0, nil, true, time.Now()))

	for _, tt := range []struct {
		ports, services bool
		want            string
	}{
		{false, false, "port_expansion"},
		{true, false, "service_scan"},
		{true, true, "skip"},
	} {
		t.Run(tt.want, func(t *testing.T) {
			stage, err := newTestService(tt.ports, tt.services).EvaluateHost(context.Background(), host)
			require.NoError(t, err)
			assert.Equal(t, tt.want, stage.Stage)
			assert.False(t, stage.OSDetection)
		})
	}
}

func TestEvaluateHost_NoOSOnDownHostSkips(t *testing.T) {
	svc := newTestService(false, false)
	host := hostUp("10.0.0.3")
	host.Status = "down"
	// No OS, but host is down — os_detection case requires status=="up".

	stage, err := svc.EvaluateHost(context.Background(), host)
	require.NoError(t, err)
	assert.Equal(t, "skip", stage.Stage)
}

// ── EvaluateHost: port expansion ─────────────────────────────────────────────

func TestEvaluateHost_PortExpansionWhenOSKnownButNoPorts(t *testing.T) {
	svc := newTestService(false /*hasOpenPorts*/, false)
	host := hostUp("10.0.0.4")
	host.OSFamily = strPtr("linux")

	stage, err := svc.EvaluateHost(context.Background(), host)
	require.NoError(t, err)
	assert.Equal(t, "port_expansion", stage.Stage)
	assert.NotEmpty(t, stage.Ports)
}

// ── EvaluateHost: service scan ────────────────────────────────────────────────

func TestEvaluateHost_ServiceScanWhenPortsButNoServices(t *testing.T) {
	svc := newTestService(true /*hasOpenPorts*/, false /*hasServices*/)
	host := hostUp("10.0.0.5")
	host.OSFamily = strPtr("linux")

	stage, err := svc.EvaluateHost(context.Background(), host)
	require.NoError(t, err)
	assert.Equal(t, "service_scan", stage.Stage)
	assert.NotEmpty(t, stage.Ports)
}

// ── EvaluateHost: stale refresh ───────────────────────────────────────────────

func TestEvaluateHost_RefreshWhenStale(t *testing.T) {
	// A host with complete knowledge (OS + open ports + services) but last seen
	// over 30 days ago should be refreshed, not skipped.
	svc := newTestService(true /*hasOpenPorts*/, true /*hasServices*/)
	host := hostStale("10.0.0.6")
	host.OSFamily = strPtr("linux")

	stage, err := svc.EvaluateHost(context.Background(), host)
	require.NoError(t, err)
	assert.Equal(t, "refresh", stage.Stage)
}

func TestEvaluateHost_NotStaleWhenRecentlySeen(t *testing.T) {
	svc := newTestService(true /*hasOpenPorts*/, true /*hasServices*/)
	host := hostUp("10.0.0.6")
	host.OSFamily = strPtr("linux")

	stage, err := svc.EvaluateHost(context.Background(), host)
	require.NoError(t, err)
	assert.Equal(t, "skip", stage.Stage)
}

// ── EvaluateHost: skip when complete ─────────────────────────────────────────

func TestEvaluateHost_SkipWhenComplete(t *testing.T) {
	svc := newTestService(true /*hasOpenPorts*/, true /*hasServices*/)
	host := hostUp("10.0.0.7")
	host.OSFamily = strPtr("linux")

	stage, err := svc.EvaluateHost(context.Background(), host)
	require.NoError(t, err)
	assert.Equal(t, "skip", stage.Stage)
}

// ── EvaluateHost: DB error tolerance ─────────────────────────────────────────

func TestEvaluateHost_KnowledgeError(t *testing.T) {
	svc := newTestService(false, false)
	svc.knowledgeFn = func(context.Context, []*db.Host) (map[uuid.UUID]db.ScanKnowledge, error) {
		return nil, errors.New("db error")
	}
	stage, err := svc.EvaluateHost(t.Context(), hostUp("10.0.0.8"))
	require.ErrorContains(t, err, "db error")
	assert.Nil(t, stage)
}

// ── EvaluateHost: identity enrichment ────────────────────────────────────────

func TestEvaluateHost_IdentityEnrichmentWhenNoName(t *testing.T) {
	// OS known, open ports found, services resolved — the host is otherwise
	// "complete" except it has no usable name. Identity enrichment must win.
	svc := newTestService(true /*hasOpenPorts*/, true /*hasServices*/)
	host := hostUp("10.0.0.20")
	host.OSFamily = strPtr("linux")
	host.Hostname = nil // no name at all

	stage, err := svc.EvaluateHost(context.Background(), host)
	require.NoError(t, err)
	assert.Equal(t, stageIdentityEnrichment, stage.Stage)
	assert.Equal(t, identityEnrichmentPorts, stage.Ports)
	assert.Equal(t, "connect", stage.ScanType)
	require.NotNil(t, stage.runOptions)
	assert.True(t, stage.runOptions.ProbeIdentitySNMP)
	assert.False(t, stage.runOptions.ExplicitIdentityRefresh)
	assert.False(t, stage.runOptions.IsZero(), "the probe must survive storing the scan")
}

func TestQueueIdentityEnrichment_OnlyExplicitRefreshOptsIn(t *testing.T) {
	ctx := context.Background()
	host := hostUp("192.0.2.20")
	host.OSFamily = strPtr("linux")
	host.Hostname = nil
	svc := newTestService(true, true)
	svc.hostRepo = &mockSmartHostRepo{
		getHostFn: func(context.Context, uuid.UUID) (*db.Host, error) { return host, nil },
		listHostsFn: func(context.Context, *db.HostFilters, int, int) ([]*db.Host, int64, error) {
			return []*db.Host{host}, 1, nil
		},
	}
	dispatcher, pending, _, _ := newTestDispatcher(2)
	svc.dispatcher = dispatcher
	var inputs []db.CreateScanInput
	svc.scanRepo = &mockSmartScanRepo{
		createScanFn: func(_ context.Context, input db.CreateScanInput) (*db.Scan, error) {
			inputs = append(inputs, input)
			id := uuid.New()
			pending.add(id)
			return &db.Scan{ID: id}, nil
		},
	}

	_, err := svc.QueueIdentityEnrichment(ctx, host.ID)
	require.NoError(t, err)
	batch, err := svc.QueueBatch(ctx, BatchFilter{Limit: 1, Source: db.ScanSourceAPI})
	require.NoError(t, err)
	require.Equal(t, 1, batch.Queued)
	require.Len(t, inputs, 2)
	for _, input := range inputs {
		require.NotNil(t, input.Source)
		assert.Equal(t, db.ScanSourceAPI, *input.Source)
		require.NotNil(t, input.RunOptions)
		assert.True(t, input.RunOptions.ProbeIdentitySNMP)
	}
	assert.True(t, inputs[0].RunOptions.ExplicitIdentityRefresh)
	assert.False(t, inputs[1].RunOptions.ExplicitIdentityRefresh)
}

func TestEvaluateHost_PortExpansionPreferredOverIdentity(t *testing.T) {
	// No open ports and no name: ports come first, since a service can also
	// supply the name.
	svc := newTestService(false /*hasOpenPorts*/, false)
	host := hostUp("10.0.0.21")
	host.OSFamily = strPtr("linux")
	host.Hostname = nil

	stage, err := svc.EvaluateHost(context.Background(), host)
	require.NoError(t, err)
	assert.Equal(t, stagePortExpansion, stage.Stage)
}

func TestEvaluateHost_IdentityWinsOverOSDetection(t *testing.T) {
	// No OS and no name: the OS scan always comes last.
	svc := newTestService(true, true)
	host := hostUp("10.0.0.22")
	host.Hostname = nil
	// OSFamily left nil

	stage, err := svc.EvaluateHost(context.Background(), host)
	require.NoError(t, err)
	assert.Equal(t, stageIdentityEnrichment, stage.Stage)
}

func TestEvaluateHost_IdentitySkippedWhenMDNSLocalPresent(t *testing.T) {
	svc := newTestService(true, true)
	host := hostUp("10.0.0.23")
	host.OSFamily = strPtr("linux")
	host.Hostname = nil
	host.MDNSName = strPtr("printer.local")

	stage, err := svc.EvaluateHost(context.Background(), host)
	require.NoError(t, err)
	assert.Equal(t, "skip", stage.Stage, "mDNS .local name makes identity enrichment unnecessary")
}

func TestEvaluateHost_IdentitySkippedWhenCustomNameSet(t *testing.T) {
	svc := newTestService(true, true)
	host := hostUp("10.0.0.24")
	host.OSFamily = strPtr("linux")
	host.Hostname = nil
	host.CustomName = strPtr("sams-laptop")

	stage, err := svc.EvaluateHost(context.Background(), host)
	require.NoError(t, err)
	assert.Equal(t, "skip", stage.Stage, "custom_name is the user's override and counts as a usable name")
}

func TestEvaluateHost_IdentityFiresWhenHostnameIsJunkPTR(t *testing.T) {
	// Host has a hostname but it's a DHCP-generated ISP PTR pattern that
	// DNSNameIsUsable rejects. Identity must fire so we can probe for
	// something better.
	svc := newTestService(true, true)
	host := hostUp("10.0.0.25")
	host.OSFamily = strPtr("linux")
	host.Hostname = strPtr("dhcp-10-0-0-25.dynamic.comcast.net")

	stage, err := svc.EvaluateHost(context.Background(), host)
	require.NoError(t, err)
	assert.Equal(t, stageIdentityEnrichment, stage.Stage)
}

// A generated-looking name is a name when a user typed it, and only then.
func TestEvaluateHost_IdentityByHostnameSource(t *testing.T) {
	tests := []struct {
		name     string
		hostname string
		source   *string
		want     string
	}{
		{"manual", "host-12", strPtr(db.HostnameSourceManual), stageSkip},
		{"manual with embedded address", "client-10-0-0-25", strPtr(db.HostnameSourceManual), stageSkip},
		{"manual blank", "   ", strPtr(db.HostnameSourceManual), stageIdentityEnrichment},
		{"ptr", "host-12", strPtr(db.HostnameSourcePTR), stageIdentityEnrichment},
		{"mdns", "host-12", strPtr("mdns"), stageIdentityEnrichment},
		{"snmp", "host-12", strPtr("snmp"), stageIdentityEnrichment},
		{"cert", "host-12", strPtr("cert"), stageIdentityEnrichment},
		{"unknown source", "host-12", nil, stageIdentityEnrichment},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc := newTestService(true, true)
			host := hostUp("10.0.0.27")
			host.OSFamily = strPtr("linux")
			host.Hostname = &tc.hostname
			host.HostnameSource = tc.source

			stage, err := svc.EvaluateHost(context.Background(), host)
			require.NoError(t, err)
			assert.Equal(t, tc.want, stage.Stage)
		})
	}
}

func TestEvaluateHost_IdentitySkippedWhenHostIsDown(t *testing.T) {
	// A down host with no name should not trigger identity enrichment —
	// we can't probe it.
	svc := newTestService(false, false)
	host := hostUp("10.0.0.26")
	host.Status = "down"
	host.OSFamily = strPtr("linux")
	host.Hostname = nil

	stage, err := svc.EvaluateHost(context.Background(), host)
	require.NoError(t, err)
	assert.Equal(t, stageSkip, stage.Stage)
	assert.Equal(t, db.ReasonDown, stage.Reason)
}

func TestHasUsableHostName(t *testing.T) {
	tests := []struct {
		name string
		host *db.Host
		want bool
	}{
		{
			"custom_name set",
			&db.Host{CustomName: strPtr("alias")},
			true,
		},
		{
			"custom_name whitespace only does not count",
			&db.Host{CustomName: strPtr("   ")},
			false,
		},
		{
			"mdns .local counts",
			&db.Host{MDNSName: strPtr("printer.local")},
			true,
		},
		{
			"mdns without .local does not count",
			&db.Host{MDNSName: strPtr("printer")},
			false,
		},
		{
			"usable hostname counts",
			&db.Host{Hostname: strPtr("srv.example.com")},
			true,
		},
		{
			"DHCP-pattern hostname does not count",
			&db.Host{Hostname: strPtr("dhcp-10-0-0-1.dynamic.comcast.net")},
			false,
		},
		{
			"all nil",
			&db.Host{},
			false,
		},
		{
			"custom wins even when everything else is junk",
			&db.Host{
				CustomName: strPtr("alias"),
				Hostname:   strPtr("dhcp-10-0-0-1.dynamic.comcast.net"),
				MDNSName:   strPtr("not-a-local-name"),
			},
			true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, db.HasUsableHostName(tc.host))
		})
	}
}

// ── QueueBatch ────────────────────────────────────────────────────────────────

func TestQueueBatch_RespectsLimit(t *testing.T) {
	createCalls := 0
	scanRepo := &mockSmartScanRepo{
		createScanFn: func(_ context.Context, _ db.CreateScanInput) (*db.Scan, error) {
			createCalls++
			return &db.Scan{ID: uuid.New()}, nil
		},
	}

	// 10 hosts, all needing os_detection (no OS, no ports).
	hosts := make([]*db.Host, 10)
	for i := range hosts {
		hosts[i] = hostUp(fmt.Sprintf("10.0.0.%d", i+1))
	}
	hostRepo := &mockSmartHostRepo{
		listHostsFn: func(_ context.Context, _ *db.HostFilters, _, _ int) ([]*db.Host, int64, error) {
			return hosts, int64(len(hosts)), nil
		},
	}

	svc := &SmartScanService{
		hostRepo:    hostRepo,
		scanRepo:    scanRepo,
		logger:      discardLogger(),
		knowledgeFn: testKnowledge(false, false),
	}

	result, err := svc.QueueBatch(context.Background(), BatchFilter{Limit: 3})
	require.NoError(t, err)
	assert.Equal(t, 3, result.Queued, "should stop queuing after limit")
	assert.Equal(t, 3, createCalls, "CreateScan should not be called beyond the limit")
}

func TestQueueBatch_StageFilter(t *testing.T) {
	scanRepo := &mockSmartScanRepo{
		createScanFn: func(_ context.Context, _ db.CreateScanInput) (*db.Scan, error) {
			return &db.Scan{ID: uuid.New()}, nil
		},
	}

	needsOS, needsPorts := hostUp("10.0.0.1"), hostUp("10.0.0.2")

	hostRepo := &mockSmartHostRepo{
		listHostsFn: func(_ context.Context, _ *db.HostFilters, _, _ int) ([]*db.Host, int64, error) {
			return []*db.Host{needsOS, needsPorts}, 2, nil
		},
	}

	svc := &SmartScanService{
		hostRepo: hostRepo,
		scanRepo: scanRepo,
		logger:   discardLogger(),
	}
	svc.knowledgeFn = func(context.Context, []*db.Host) (map[uuid.UUID]db.ScanKnowledge, error) {
		return map[uuid.UUID]db.ScanKnowledge{needsOS.ID: {HasOpenPorts: true, HasServices: true, OSDue: true}}, nil
	}

	result, err := svc.QueueBatch(context.Background(), BatchFilter{Stage: "port_expansion", Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, 1, result.Queued, "only the host needing port_expansion should be queued")
	assert.Equal(t, 1, result.Skipped, "the os_detection host should be skipped by stage filter")
	require.Len(t, result.Details, 1)
	assert.Equal(t, "port_expansion", result.Details[0].Stage)
}

// ── applyKnowledgeFilter ─────────────────────────────────────────────────────

func TestApplyKnowledgeFilter(t *testing.T) {
	now := time.Now()
	highScore := &db.Host{ID: uuid.New(), KnowledgeScore: 90, LastSeen: now, IPAddress: mustParseIP("10.0.0.1")}
	lowScore := &db.Host{ID: uuid.New(), KnowledgeScore: 50, LastSeen: now, IPAddress: mustParseIP("10.0.0.2")}
	staleHost := &db.Host{
		ID:             uuid.New(),
		KnowledgeScore: 90,
		LastSeen:       now.Add(-50 * time.Hour),
		IPAddress:      mustParseIP("10.0.0.3"),
	}
	lowScoreAndStale := &db.Host{
		ID:             uuid.New(),
		KnowledgeScore: 40,
		LastSeen:       now.Add(-50 * time.Hour),
		IPAddress:      mustParseIP("10.0.0.4"),
	}
	all := []*db.Host{highScore, lowScore, staleHost, lowScoreAndStale}

	tests := []struct {
		name      string
		filter    BatchFilter
		wantIDs   []uuid.UUID
		wantCount int
	}{
		{
			name:      "score threshold only — includes low-score hosts",
			filter:    BatchFilter{ScoreThreshold: 80},
			wantIDs:   []uuid.UUID{lowScore.ID, lowScoreAndStale.ID},
			wantCount: 2,
		},
		{
			name:      "staleness only — includes hosts not seen within 24h",
			filter:    BatchFilter{MaxStalenessHours: 24},
			wantIDs:   []uuid.UUID{staleHost.ID, lowScoreAndStale.ID},
			wantCount: 2,
		},
		{
			name:      "OR logic — score OR staleness",
			filter:    BatchFilter{ScoreThreshold: 80, MaxStalenessHours: 24},
			wantIDs:   []uuid.UUID{lowScore.ID, staleHost.ID, lowScoreAndStale.ID},
			wantCount: 3,
		},
		{
			name:      "both zero — no filter applied, all hosts returned",
			filter:    BatchFilter{},
			wantCount: 0, // applyKnowledgeFilter is not called when both zero; passing here to show empty result
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.filter.ScoreThreshold == 0 && tt.filter.MaxStalenessHours == 0 {
				// Both zero: guard in resolveHosts prevents the call; verify contract
				got := (&scanPlan{at: now}).applyKnowledgeFilter(all, tt.filter)
				assert.Empty(t, got, "both-zero filter should return no hosts (caller guards this)")
				return
			}
			got := (&scanPlan{at: now}).applyKnowledgeFilter(all, tt.filter)
			assert.Equal(t, tt.wantCount, len(got))
			gotIDs := make(map[uuid.UUID]bool, len(got))
			for _, h := range got {
				gotIDs[h.ID] = true
			}
			for _, id := range tt.wantIDs {
				assert.True(t, gotIDs[id], "expected host %s in result", id)
			}
		})
	}
}

// ── WithAutoProgression ───────────────────────────────────────────────────────

func TestWithAutoProgression_DefaultValues(t *testing.T) {
	svc := &SmartScanService{logger: discardLogger()}
	// Pass zero for all optional parameters — should fall back to defaults.
	got := svc.WithAutoProgression(0, 0)

	assert.Same(t, svc, got, "must return receiver for chaining")
	assert.True(t, svc.autoProgressEnabled)
	assert.Equal(t, AutoProgressDefaultMaxPerWindow, svc.autoProgressMaxPerWin)
	assert.Equal(t, time.Duration(AutoProgressDefaultWindowHours)*time.Hour, svc.autoProgressWindow)
}

func TestWithAutoProgression_ExplicitValues(t *testing.T) {
	svc := &SmartScanService{logger: discardLogger()}
	got := svc.WithAutoProgression(5, 48)

	assert.Same(t, svc, got)
	assert.True(t, svc.autoProgressEnabled)
	assert.Equal(t, 5, svc.autoProgressMaxPerWin)
	assert.Equal(t, 48*time.Hour, svc.autoProgressWindow)
}

// ── QueueBatch with ScoreThreshold / MaxStalenessHours ───────────────────────

func TestQueueBatch_ScoreThresholdFilter(t *testing.T) {
	createCalls := 0
	scanRepo := &mockSmartScanRepo{
		createScanFn: func(_ context.Context, _ db.CreateScanInput) (*db.Scan, error) {
			createCalls++
			return &db.Scan{ID: uuid.New()}, nil
		},
	}

	// Two hosts: one high-score (should be skipped), one low-score (should be queued).
	// Both have no OS so EvaluateHost → os_detection.
	highScore := &db.Host{
		ID: uuid.New(), KnowledgeScore: 90,
		Status:    "up",
		LastSeen:  time.Now(),
		IPAddress: mustParseIP("10.0.0.1"),
	}
	lowScore := &db.Host{
		ID: uuid.New(), KnowledgeScore: 30,
		Status:    "up",
		LastSeen:  time.Now(),
		IPAddress: mustParseIP("10.0.0.2"),
	}

	hostRepo := &mockSmartHostRepo{
		listHostsFn: func(_ context.Context, _ *db.HostFilters, _, _ int) ([]*db.Host, int64, error) {
			return []*db.Host{highScore, lowScore}, 2, nil
		},
	}
	svc := &SmartScanService{
		hostRepo:    hostRepo,
		scanRepo:    scanRepo,
		logger:      discardLogger(),
		knowledgeFn: testKnowledge(false, false),
	}

	result, err := svc.QueueBatch(context.Background(), BatchFilter{ScoreThreshold: 80, Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, 1, result.Queued, "only low-score host should be queued")
	assert.Equal(t, 1, createCalls)
}

func TestQueueBatch_StalenessFilter(t *testing.T) {
	createCalls := 0
	scanRepo := &mockSmartScanRepo{
		createScanFn: func(_ context.Context, _ db.CreateScanInput) (*db.Scan, error) {
			createCalls++
			return &db.Scan{ID: uuid.New()}, nil
		},
	}

	recent := &db.Host{
		ID:        uuid.New(),
		Status:    "up",
		LastSeen:  time.Now(),
		IPAddress: mustParseIP("10.0.0.1"),
	}
	stale := &db.Host{
		ID:        uuid.New(),
		Status:    "up",
		LastSeen:  time.Now().Add(-72 * time.Hour),
		IPAddress: mustParseIP("10.0.0.2"),
	}

	hostRepo := &mockSmartHostRepo{
		listHostsFn: func(_ context.Context, _ *db.HostFilters, _, _ int) ([]*db.Host, int64, error) {
			return []*db.Host{recent, stale}, 2, nil
		},
	}
	svc := &SmartScanService{
		hostRepo:    hostRepo,
		scanRepo:    scanRepo,
		logger:      discardLogger(),
		knowledgeFn: testKnowledge(false, false),
	}

	result, err := svc.QueueBatch(context.Background(), BatchFilter{MaxStalenessHours: 48, Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, 1, result.Queued, "only stale host should be queued")
	assert.Equal(t, 1, createCalls)
}

// ── ReEvaluateHosts auto-progression paths ────────────────────────────────────

func newAutoProgressSvc(
	t *testing.T, maxPerWin int,
	createFn func(context.Context, db.CreateScanInput) (*db.Scan, error),
) *SmartScanService {
	t.Helper()
	scanRepo := &mockSmartScanRepo{createScanFn: createFn}
	svc := &SmartScanService{
		logger:                discardLogger(),
		scanRepo:              scanRepo,
		autoProgressEnabled:   true,
		autoProgressMaxPerWin: maxPerWin,
		autoProgressWindow:    24 * time.Hour,
		knowledgeFn:           testKnowledge(false, false),
	}
	return svc
}

func TestReEvaluateHosts_AutoProgressionDisabled(t *testing.T) {
	queued := 0
	scanRepo := &mockSmartScanRepo{
		createScanFn: func(_ context.Context, _ db.CreateScanInput) (*db.Scan, error) {
			queued++
			return &db.Scan{ID: uuid.New()}, nil
		},
	}
	host := hostUp("10.0.1.1")
	hostRepo := &mockSmartHostRepo{
		getHostFn: func(_ context.Context, _ uuid.UUID) (*db.Host, error) { return host, nil },
	}
	svc := &SmartScanService{
		logger:              discardLogger(),
		hostRepo:            hostRepo,
		scanRepo:            scanRepo,
		autoProgressEnabled: false, // disabled
		knowledgeFn:         testKnowledge(false, false),
	}

	svc.ReEvaluateHosts(nil, []uuid.UUID{host.ID}, nil)
	assert.Equal(t, 0, queued, "no scan should be created when auto-progression is disabled")
	assert.Equal(t, []uuid.UUID{host.ID}, hostRepo.refreshedDeviceTypes, "post-scan hook re-classifies device types")
}

func TestReEvaluateHosts_AutoProgressionScansTheOSOfHighScoreHost(t *testing.T) {
	var queued []string
	host := hostUp("10.0.1.5")
	host.KnowledgeScore = 95 // only the OS is missing
	svc := newAutoProgressSvc(t, 0, func(_ context.Context, in db.CreateScanInput) (*db.Scan, error) {
		queued = append(queued, in.Smart.Stage)
		return &db.Scan{ID: uuid.New()}, nil
	})
	svc.hostRepo = &mockSmartHostRepo{
		getHostFn: func(_ context.Context, _ uuid.UUID) (*db.Host, error) { return host, nil },
	}
	svc.knowledgeFn = testKnowledge(true, true)

	svc.ReEvaluateHosts(nil, []uuid.UUID{host.ID}, nil)
	assert.Equal(t, []string{stageOSDetection}, queued)
}

func TestReEvaluateHosts_AutoProgressionSkipsSkipStage(t *testing.T) {
	queued := 0
	// A host that evaluates to skip: all knowledge present and not stale.
	host := hostUp("10.0.1.3")
	host.KnowledgeScore = 30
	host.OSFamily = strPtr("linux")

	hostRepo := &mockSmartHostRepo{
		getHostFn: func(_ context.Context, _ uuid.UUID) (*db.Host, error) { return host, nil },
	}
	svc := newAutoProgressSvc(t, 0, func(_ context.Context, _ db.CreateScanInput) (*db.Scan, error) {
		queued++
		return &db.Scan{ID: uuid.New()}, nil
	})
	svc.hostRepo = hostRepo
	// Force EvaluateHost to return skip by making port and service checks return true.
	svc.knowledgeFn = testKnowledge(true, true)

	svc.ReEvaluateHosts(nil, []uuid.UUID{host.ID}, nil)
	assert.Equal(t, 0, queued, "skip stage must not trigger a re-queue")
}

func TestReEvaluateHosts_AutoProgressionQueuesNextStage(t *testing.T) {
	queued := 0
	host := hostUp("10.0.1.4")

	hostRepo := &mockSmartHostRepo{
		getHostFn: func(_ context.Context, _ uuid.UUID) (*db.Host, error) { return host, nil },
	}
	// maxPerWin=0 skips the exceedsAutoQueueLimit DB query so no real DB needed.
	svc := newAutoProgressSvc(t, 0, func(_ context.Context, _ db.CreateScanInput) (*db.Scan, error) {
		queued++
		return &db.Scan{ID: uuid.New()}, nil
	})
	svc.hostRepo = hostRepo

	svc.ReEvaluateHosts(nil, []uuid.UUID{host.ID}, nil)
	assert.Equal(t, 1, queued, "a host with gaps must be re-queued")
}

// ── GetSuggestions ────────────────────────────────────────────────────────────

func TestGetSuggestions_PassesNetworkCIDRFilter(t *testing.T) {
	for _, cidr := range []string{"", "192.0.2.0/24"} {
		t.Run("cidr="+cidr, func(t *testing.T) {
			database, mock := newSmartScanMockDB(t)
			mock.ExpectBegin()
			rows := sqlmock.NewRows([]string{"id"})
			if cidr == "" {
				mock.ExpectQuery("FROM hosts").WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
					sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnRows(rows)
			} else {
				mock.ExpectQuery("WHERE hosts.ip_address <<=").WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(),
					sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), cidr).WillReturnRows(rows)
			}
			mock.ExpectRollback()
			svc := &SmartScanService{
				database:  database,
				smartRepo: db.NewSmartScanRepository(database),
			}
			got, err := svc.GetSuggestions(context.Background(), cidr)
			require.NoError(t, err)
			assert.Zero(t, got.NoOSInfo.Count)
			assert.Zero(t, got.TotalHosts)
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

// ── exceedsAutoQueueLimit ─────────────────────────────────────────────────────

// newSmartScanMockDB returns a *db.DB backed by sqlmock for exceedsAutoQueueLimit tests.
func newSmartScanMockDB(t *testing.T) (*db.DB, sqlmock.Sqlmock) {
	t.Helper()
	sqlDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	return &db.DB{DB: sqlx.NewDb(sqlDB, "sqlmock")}, mock
}

func TestExceedsAutoQueueLimit_BelowLimit(t *testing.T) {
	database, mock := newSmartScanMockDB(t)
	mock.ExpectQuery("SELECT COUNT").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))

	svc := &SmartScanService{
		database:              database,
		smartRepo:             db.NewSmartScanRepository(database),
		autoProgressMaxPerWin: 3,
		autoProgressWindow:    24 * time.Hour,
	}

	exceeded := svc.exceedsAutoQueueLimit(context.Background(), "10.0.0.1")
	assert.False(t, exceeded, "count 1 < limit 3: must not be exceeded")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestExceedsAutoQueueLimit_AtOrAboveLimit(t *testing.T) {
	database, mock := newSmartScanMockDB(t)
	mock.ExpectQuery("SELECT COUNT").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(3))

	svc := &SmartScanService{
		database:              database,
		smartRepo:             db.NewSmartScanRepository(database),
		autoProgressMaxPerWin: 3,
		autoProgressWindow:    24 * time.Hour,
	}

	exceeded := svc.exceedsAutoQueueLimit(context.Background(), "10.0.0.1")
	assert.True(t, exceeded, "count 3 == limit 3: must be exceeded")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestExceedsAutoQueueLimit_DBErrorFailsOpen(t *testing.T) {
	database, mock := newSmartScanMockDB(t)
	mock.ExpectQuery("SELECT COUNT").
		WillReturnError(sql.ErrConnDone)

	svc := &SmartScanService{
		database:              database,
		smartRepo:             db.NewSmartScanRepository(database),
		autoProgressMaxPerWin: 3,
		autoProgressWindow:    24 * time.Hour,
	}

	exceeded := svc.exceedsAutoQueueLimit(context.Background(), "10.0.0.1")
	assert.False(t, exceeded, "DB error must fail open (allow the queue)")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// ── filterByOSFamily ──────────────────────────────────────────────────────────

func TestFilterByOSFamily_MatchesCaseInsensitive(t *testing.T) {
	linux := strPtr("linux")
	windows := strPtr("Windows")
	empty := strPtr("")
	hosts := []*db.Host{
		{ID: uuid.New(), OSFamily: linux, IPAddress: mustParseIP("10.0.0.1")},
		{ID: uuid.New(), OSFamily: windows, IPAddress: mustParseIP("10.0.0.2")},
		{ID: uuid.New(), OSFamily: empty, IPAddress: mustParseIP("10.0.0.3")},
		{ID: uuid.New(), OSFamily: nil, IPAddress: mustParseIP("10.0.0.4")},
	}

	got := testPlan(t, newTestService(false, false), hosts).filterByOSFamily(hosts, "Linux")
	require.Len(t, got, 1)
	assert.Equal(t, hosts[0].ID, got[0].ID)
}

func TestFilterByOSFamily_NormalizesFilterValue(t *testing.T) {
	hosts := []*db.Host{
		{ID: uuid.New(), OSFamily: strPtr("BSD"), IPAddress: mustParseIP("10.0.0.1")},
		{ID: uuid.New(), OSFamily: strPtr("macOS"), IPAddress: mustParseIP("10.0.0.2")},
		{ID: uuid.New(), OSFamily: strPtr("Linux"), IPAddress: mustParseIP("10.0.0.3")},
	}

	got := testPlan(t, newTestService(false, false), hosts).filterByOSFamily(hosts, "FreeBSD")
	require.Len(t, got, 1, "a batch saved as FreeBSD must match hosts now stored as BSD")
	assert.Equal(t, hosts[0].ID, got[0].ID)

	got = testPlan(t, newTestService(false, false), hosts).filterByOSFamily(hosts, "Mac OS X")
	require.Len(t, got, 1)
	assert.Equal(t, hosts[1].ID, got[0].ID)
}

func TestFilterByOSFamily_EmptyFamilyReturnsNone(t *testing.T) {
	// A nil OSFamily host must not match even when the filter is "".
	// filterByOSFamily is only called with non-empty filter values, but ensure
	// the nil-check is robust.
	hosts := []*db.Host{{ID: uuid.New(), OSFamily: nil, IPAddress: mustParseIP("10.0.0.1")}}
	got := testPlan(t, newTestService(false, false), hosts).filterByOSFamily(hosts, "")
	// nil-check: no os_family match for ""
	assert.Empty(t, got)
}

// ── GetProfileRecommendations ─────────────────────────────────────────────────

func TestGetProfileRecommendations_NilProfileManager_ReturnsEmpty(t *testing.T) {
	database, _ := newSmartScanMockDB(t)
	// nil profileManager causes early return before any DB query.
	svc := &SmartScanService{
		database:       database,
		smartRepo:      db.NewSmartScanRepository(database),
		profileManager: nil,
	}
	recs, err := svc.GetProfileRecommendations(context.Background())
	require.NoError(t, err)
	assert.NotNil(t, recs, "nil profileManager must return [] not nil")
	assert.Empty(t, recs)
}

func TestGetProfileRecommendations_DBError_ReturnsError(t *testing.T) {
	dbErr := errors.New("connection reset")
	svc := &SmartScanService{
		profileManager: &profiles.Manager{},
		hostRepo: &mockSmartHostRepo{
			listHostsFn: func(context.Context, *db.HostFilters, int, int) ([]*db.Host, int64, error) {
				return nil, 0, dbErr
			},
		},
	}
	_, err := svc.GetProfileRecommendations(context.Background())
	require.ErrorIs(t, err, dbErr)
}

func TestGetProfileRecommendations_NoHosts_ReturnsEmpty(t *testing.T) {
	svc := &SmartScanService{
		profileManager: &profiles.Manager{},
		hostRepo: &mockSmartHostRepo{
			listHostsFn: func(context.Context, *db.HostFilters, int, int) ([]*db.Host, int64, error) {
				return []*db.Host{}, 0, nil
			},
		},
	}
	recs, err := svc.GetProfileRecommendations(context.Background())
	require.NoError(t, err)
	assert.NotNil(t, recs, "no hosts must return [] not nil")
	assert.Empty(t, recs)
}

func TestGetProfileRecommendations_CountsOnlyQueueableHosts(t *testing.T) {
	database, mock := newSmartScanMockDB(t)
	eligible := hostUp("192.0.2.1")
	eligible.OSFamily = strPtr("macOS")
	legacy := hostUp("192.0.2.2")
	legacy.OSFamily = strPtr("Mac OS X")
	scanned := hostUp("192.0.2.3")
	scanned.OSFamily = strPtr("Windows")
	inFlight := hostUp("192.0.2.4")
	inFlight.OSFamily = eligible.OSFamily
	unnamed := hostUp("192.0.2.5")
	unnamed.OSFamily, unnamed.Hostname = eligible.OSFamily, nil
	excluded := hostUp("192.0.2.6")
	excluded.OSFamily = eligible.OSFamily
	_, excludedNet, err := net.ParseCIDR("192.0.2.6/32")
	require.NoError(t, err)

	svc := newTestService(false, false)
	svc.profileManager = profiles.NewManager(database)
	svc.hostRepo = &mockSmartHostRepo{
		listHostsFn: func(_ context.Context, filters *db.HostFilters, offset, limit int) ([]*db.Host, int64, error) {
			assert.Equal(t, "up", filters.Status)
			assert.Zero(t, offset)
			assert.Equal(t, maxBatchHostsQuery, limit)
			hosts := []*db.Host{eligible, legacy, scanned, inFlight, unnamed, excluded}
			return hosts, int64(len(hosts)), nil
		},
	}
	svc.knowledgeFn = func(ctx context.Context, hosts []*db.Host) (map[uuid.UUID]db.ScanKnowledge, error) {
		facts, err := testKnowledge(false, false)(ctx, hosts)
		k := facts[scanned.ID]
		k.HasOpenPorts = true
		facts[scanned.ID] = k
		k = facts[inFlight.ID]
		k.History = db.StageHistory{{Stage: stagePortExpansion, Active: true}}
		facts[inFlight.ID] = k
		return facts, err
	}
	svc.exclusionsFn = func(context.Context, []string) (db.ExclusionList, error) {
		return db.ExclusionList{excludedNet}, nil
	}
	mock.ExpectQuery("FROM scan_profiles").WithArgs(`{"mac os x","macos","os x"}`).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "name", "description", "os_family", "os_pattern", "ports", "scan_type", "timing",
			"scripts", "options", "priority", "built_in", "created_at", "updated_at",
		}).AddRow(
			"macos", "macOS Profile", "", "{macOS}", "{}", "22,80", "connect", "", "{}", []byte("{}"),
			50, true, time.Now(), time.Now(),
		))

	recs, err := svc.GetProfileRecommendations(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []ProfileRecommendation{{
		OSFamily: "macOS", HostCount: 3, ProfileID: "macos", ProfileName: "macOS Profile", Action: stagePortExpansion,
		HostIDs: []string{eligible.ID.String(), legacy.ID.String(), unnamed.ID.String()},
	}}, recs)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestPortExpansionHosts_RespectsDefaultBatchLimit(t *testing.T) {
	svc := newTestService(false, false)
	hosts := make([]*db.Host, DefaultBatchLimit+1)
	for i := range hosts {
		hosts[i] = hostUp(fmt.Sprintf("192.0.2.%d", i+1))
		hosts[i].OSFamily = strPtr("linux")
	}
	byFamily := testPlan(t, svc, hosts).portExpansionHosts(t.Context(), hosts, nil)
	require.Len(t, byFamily, 1)
	assert.Len(t, byFamily["linux"], DefaultBatchLimit)
}

// ── PortListResolver integration ─────────────────────────────────────────────

// stubResolver implements portListResolverIface for testing.
// Return empty string to simulate resolver failure (triggers fallback).
type stubResolver struct {
	ports string
}

func (sr *stubResolver) Resolve(_ context.Context, _ string, _ *db.Host) string {
	return sr.ports
}

func TestEvaluateHost_OSDetection_UsesResolver(t *testing.T) {
	svc := newTestService(true, true)
	svc.portListResolver = &stubResolver{ports: "22,443,8080"}

	host := hostUp("10.0.0.1")

	stage, err := svc.EvaluateHost(context.Background(), host)
	require.NoError(t, err)
	assert.Equal(t, "os_detection", stage.Stage)
	assert.Equal(t, "22,443,8080", stage.Ports)
}

func TestEvaluateHost_OSDetection_FallsBackOnEmptyResolver(t *testing.T) {
	svc := newTestService(true, true)
	svc.portListResolver = &stubResolver{ports: ""} // empty → fallback

	host := hostUp("10.0.0.1")

	stage, err := svc.EvaluateHost(context.Background(), host)
	require.NoError(t, err)
	assert.Equal(t, "os_detection", stage.Stage)
	assert.Equal(t, "22,80,135,443,445,3389", stage.Ports)
}

func TestEvaluateHost_IdentityEnrichment_UsesResolver(t *testing.T) {
	svc := newTestService(true, true)
	svc.portListResolver = &stubResolver{ports: "22,80,161,443,8443"}

	host := hostUp("10.0.0.2")
	host.Hostname = nil
	host.OSFamily = strPtr("linux")

	stage, err := svc.EvaluateHost(context.Background(), host)
	require.NoError(t, err)
	assert.Equal(t, stageIdentityEnrichment, stage.Stage)
	assert.Equal(t, "22,80,161,443,8443", stage.Ports)
}

func TestEvaluateHost_IdentityEnrichment_FallsBackOnEmptyResolver(t *testing.T) {
	svc := newTestService(true, true)
	svc.portListResolver = &stubResolver{ports: ""} // empty → fallback

	host := hostUp("10.0.0.2")
	host.Hostname = nil
	host.OSFamily = strPtr("linux")

	stage, err := svc.EvaluateHost(context.Background(), host)
	require.NoError(t, err)
	assert.Equal(t, stageIdentityEnrichment, stage.Stage)
	assert.Equal(t, identityEnrichmentPorts, stage.Ports)
}

func TestEvaluateHost_Refresh_UsesResolver(t *testing.T) {
	svc := newTestService(true /*hasOpenPorts*/, true /*hasServices*/)
	svc.portListResolver = &stubResolver{ports: "1-65535"}

	host := hostStale("10.0.0.3")
	host.OSFamily = strPtr("linux")

	stage, err := svc.EvaluateHost(context.Background(), host)
	require.NoError(t, err)
	assert.Equal(t, "refresh", stage.Stage)
	assert.Equal(t, "1-65535", stage.Ports)
}

func TestEvaluateHost_Refresh_FallsBackOnEmptyResolver(t *testing.T) {
	svc := newTestService(true, true)
	svc.portListResolver = &stubResolver{ports: ""} // empty → fallback

	host := hostStale("10.0.0.3")
	host.OSFamily = strPtr("linux")

	stage, err := svc.EvaluateHost(context.Background(), host)
	require.NoError(t, err)
	assert.Equal(t, "refresh", stage.Stage)
	assert.Equal(t, "1-1024", stage.Ports)
}

// ── queue-full handling ───────────────────────────────────────────────────────

// TestQueueBatch_FullQueueLeavesScansPending verifies that a batch larger than
// the scan queue queues every host: scans that do not fit wait as pending and
// are never stopped (which would mark them failed).
func TestQueueBatch_FullQueueLeavesScansPending(t *testing.T) {
	d, dispatchRepo, queue, _ := newTestDispatcher(1)
	stopCalls := 0
	scanRepo := &mockSmartScanRepo{
		createScanFn: func(_ context.Context, _ db.CreateScanInput) (*db.Scan, error) {
			id := uuid.New()
			dispatchRepo.add(id)
			return &db.Scan{ID: id}, nil
		},
		startScanFn: func(_ context.Context, _ uuid.UUID) error {
			t.Fatal("StartScan must not be called at submit time; the worker does it")
			return nil
		},
		stopScanFn: func(_ context.Context, _ uuid.UUID, _ ...string) error {
			stopCalls++
			return nil
		},
	}

	hosts := []*db.Host{hostUp("10.0.0.1"), hostUp("10.0.0.2"), hostUp("10.0.0.3")}
	svc := &SmartScanService{
		hostRepo: &mockSmartHostRepo{
			listHostsFn: func(_ context.Context, _ *db.HostFilters, _, _ int) ([]*db.Host, int64, error) {
				return hosts, int64(len(hosts)), nil
			},
		},
		scanRepo:    scanRepo,
		dispatcher:  d,
		logger:      discardLogger(),
		knowledgeFn: testKnowledge(false, false),
	}

	result, err := svc.QueueBatch(context.Background(), BatchFilter{Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, 3, result.Queued, "hosts beyond queue capacity are still queued")
	assert.Equal(t, 0, result.Skipped)
	assert.Equal(t, 0, stopCalls, "no scan is stopped because the queue is full")
	assert.Len(t, queue.ids(), 1, "only one scan fits in the queue right now")

	for _, entry := range result.Details {
		id := uuid.MustParse(entry.ScanID)
		status, queued := dispatchRepo.get(id)
		assert.Equal(t, db.ScanJobStatusPending, status)
		assert.True(t, queued)
	}
}

func TestCreateAndQueueScan_EnqueueErrorIsReturned(t *testing.T) {
	d, _, _, _ := newTestDispatcher(1)
	scanRepo := &mockSmartScanRepo{
		createScanFn: func(_ context.Context, _ db.CreateScanInput) (*db.Scan, error) {
			// Not registered with the dispatcher's repo → QueueScan reports not found.
			return &db.Scan{ID: uuid.New()}, nil
		},
	}
	svc := &SmartScanService{scanRepo: scanRepo, dispatcher: d, logger: discardLogger()}

	_, err := svc.createAndQueueScan(context.Background(), hostUp("10.0.0.9"),
		&ScanStage{Stage: "os_detection", ScanType: "connect", Ports: "22"}, db.ScanSourceAPI)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to queue smart scan")
}

// The recommendation must name the profile a scan of that family would use.
func TestGetProfileRecommendations_NamesCustomProfileForItsFamily(t *testing.T) {
	database, mock := newSmartScanMockDB(t)
	host := hostUp("192.0.2.1")
	host.OSFamily = strPtr("Linux")

	svc := newTestService(false, false)
	svc.profileManager = profiles.NewManager(database)
	svc.hostRepo = &mockSmartHostRepo{
		listHostsFn: func(context.Context, *db.HostFilters, int, int) ([]*db.Host, int64, error) {
			return []*db.Host{host}, 1, nil
		},
	}

	svc.inFlightFn = func(context.Context, db.StageKey) (bool, error) { return false, nil }
	svc.exclusionsFn = func(context.Context, []string) (db.ExclusionList, error) { return nil, nil }
	rows := sqlmock.NewRows([]string{
		"id", "name", "description", "os_family", "os_pattern", "ports", "scan_type", "timing",
		"scripts", "options", "priority", "built_in", "created_at", "updated_at",
	})
	for _, p := range []struct {
		id       string
		priority int
		builtIn  bool
	}{{"linux-server", 80, true}, {"mine", 0, false}} {
		rows.AddRow(p.id, p.id, "", "{Linux}", "{}", "22", "connect", "", "{}", []byte("{}"),
			p.priority, p.builtIn, time.Now(), time.Now())
	}
	mock.ExpectQuery("FROM scan_profiles").WillReturnRows(rows)

	recs, err := svc.GetProfileRecommendations(context.Background())

	require.NoError(t, err)
	require.Len(t, recs, 1)
	assert.Equal(t, "mine", recs[0].ProfileID)
}

// Profiles and smart scan settings may still hold empty port entries, so the
// scan is stored with the list that will run.
func TestCreateAndQueueScan_StoresPortsWithoutEmptyEntries(t *testing.T) {
	d, _, _, _ := newTestDispatcher(1)
	var got db.CreateScanInput
	scanRepo := &mockSmartScanRepo{
		createScanFn: func(_ context.Context, input db.CreateScanInput) (*db.Scan, error) {
			got = input
			return &db.Scan{ID: uuid.New()}, nil
		},
	}
	svc := &SmartScanService{scanRepo: scanRepo, dispatcher: d, logger: discardLogger()}

	// Only what the repository is asked to store matters; queueing then fails.
	_, _ = svc.createAndQueueScan(context.Background(), hostUp("10.0.0.9"),
		&ScanStage{Stage: "os_detection", ScanType: "connect", Ports: "22,,1-1024,"}, db.ScanSourceAPI)

	assert.Equal(t, "22,1-1024", got.Ports)
}

func TestProfileIgnoresAnUnestablishedOS(t *testing.T) {
	host := &db.Host{ID: uuid.New(), OSFamily: new("Linux"), OSName: new("Ubuntu")}
	plan := scanPlan{knowledge: map[uuid.UUID]db.ScanKnowledge{host.ID: {OSDue: true}}}
	hint := plan.profileHint(host)
	assert.Nil(t, hint.OSFamily)
	assert.Nil(t, hint.OSName)
	assert.Equal(t, new("Linux"), host.OSFamily)
}

func TestRejectedOSDoesNotBlockPortExpansion(t *testing.T) {
	h := &db.Host{ID: uuid.New(), Status: "up", CustomName: new("example")}
	plan := scanPlan{knowledge: map[uuid.UUID]db.ScanKnowledge{h.ID: {OSDue: false}}}
	assert.Equal(t, stagePortExpansion, plan.decide(h, nil, db.ScanRequest{}).Stage)
	svc := &SmartScanService{}
	assert.NotContains(t, svc.stageWithProfile(t.Context(), h, stagePortExpansion).Reason, "OS known")
}

func TestEvaluateHostUDPOnlyStage(t *testing.T) {
	for _, raw := range []bool{false, true} {
		svc := newTestService(true, true)
		svc.rawSockets = func() bool { return raw }
		svc.portListResolver = &stubResolver{ports: "U:161,162"}
		host := hostUp("192.0.2.2")
		host.Hostname = nil
		host.OSFamily = strPtr("linux")

		stage, err := svc.EvaluateHost(t.Context(), host)
		require.NoError(t, err)
		if raw {
			assert.Equal(t, stageIdentityEnrichment, stage.Stage)
			assert.Equal(t, scanTypeSYN, stage.ScanType)
			assert.Contains(t, stage.Reason, "Using a SYN scan")
		} else {
			assert.Equal(t, stageIdentityEnrichment, stage.Stage)
			assert.Equal(t, scanTypeConnect, stage.ScanType)
			assert.Equal(t, identityEnrichmentPorts, stage.Ports)
			assert.Contains(t, stage.Reason, "Using the default TCP ports")
		}
	}
}

func TestCreateConnectScanRejectsUDPOnlyPorts(t *testing.T) {
	input := validCreateInput()
	input.ScanType, input.Ports = scanTypeConnect, "U:161,162"
	assert.ErrorContains(t, validateScanInput(input), "connect scan requires at least one TCP port")
}

func TestSmartScanIncludesDiscoveryHints(t *testing.T) {
	svc := newTestService(false, false)
	host := hostUp("192.0.2.5")
	stage := svc.stageWithProfile(t.Context(), host, stagePortExpansion)
	assert.Equal(t, "1-1024,8008,8009,8443,7000,9330", stage.Ports)
	assert.Equal(t, "T:80,U:53,T:8008,8009,8443,7000,9330", includeDiscoveryHints("T:80,U:53"))
	assert.Equal(t, "9300-9350,8008,8009,8443,7000,80", includeDiscoveryHints("9300-9350"))
}

func TestSmartScanDiscoveryHintsByProfile(t *testing.T) {
	for _, tt := range []struct {
		name    string
		builtIn bool
		want    string
	}{
		{"built-in", true, "T:22,U:53,T:8008,8009,8443,7000,80,9330"},
		{"custom", false, "T:22,U:53"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			database, mock := newSmartScanMockDB(t)
			mock.ExpectQuery("FROM scan_profiles").
				WillReturnRows(sqlmock.NewRows(profileCols).AddRow("generic", "Generic", "", "{}", "{}",
					"T:22,U:53", "syn", "normal", "{}", []byte("{}"), 10, tt.builtIn, time.Now(), time.Now()))
			svc := newTestService(false, false)
			svc.profileManager = profiles.NewManager(database)
			stage := svc.stageWithProfile(t.Context(), hostUp("192.0.2.31"), stagePortExpansion)
			require.Equal(t, new("generic"), stage.ProfileID)
			assert.Equal(t, tt.want, stage.Ports)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func (m *mockSmartScanRepo) ListScanRows(context.Context, *db.ScanRowFilters, int, int) ([]*db.ScanRow, int64, error) {
	return nil, 0, nil
}

func (m *mockSmartScanRepo) ListScanRowSteps(context.Context, *db.ScanRowFilters, int, int) ([]*db.Scan, int64, error) {
	return nil, 0, nil
}
