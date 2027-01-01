package services

import (
	"context"
	"errors"
	"slices"

	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Ullaakut/nmap/v4"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/nmapexec"
	"github.com/anstrom/scanorama/internal/profiles"
	"github.com/anstrom/scanorama/internal/scanning"
)

// knownHost is an up host with an OS, a usable name and, from the test
// service, open ports and identified services: every earlier stage is done.
func knownHost(ip string) *db.Host {
	h := hostUp(ip)
	h.OSFamily = strPtr("linux")
	return h
}

func TestEvaluateHost_DeviceIdentification(t *testing.T) {
	tests := []struct {
		name  string
		setup func(h *db.Host)
		want  string
	}{
		{"no device type yet", func(h *db.Host) {
			h.DeviceType, h.DeviceTypeSource, h.DeviceTypeConfidence = nil, nil, nil
		}, stageDeviceIdentification},
		{"unknown type", func(h *db.Host) {
			h.DeviceType, h.DeviceTypeConfidence = strPtr(string(devicetype.Unknown)), intPtr(0)
		}, stageDeviceIdentification},
		{"low confidence", func(h *db.Host) { h.DeviceTypeConfidence = intPtr(45) }, stageDeviceIdentification},
		{"inferred without a confidence", func(h *db.Host) { h.DeviceTypeConfidence = nil }, stageDeviceIdentification},
		{"confident type", func(h *db.Host) { h.DeviceTypeConfidence = intPtr(deviceTypeLowConfidence) }, stageSkip},
		{"manual type", func(h *db.Host) {
			h.DeviceType, h.DeviceTypeSource, h.DeviceTypeConfidence = strPtr("unknown"), strPtr("manual"), nil
		}, stageSkip},
		{"confirmed type", func(h *db.Host) {
			h.DeviceTypeSource, h.DeviceTypeConfidence = strPtr("confirmed"), nil
		}, stageSkip},
		{"down host", func(h *db.Host) { h.Status = "down"; h.DeviceType = nil }, stageSkip},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := newTestService(true, true)
			host := knownHost("10.0.9.1")
			tt.setup(host)

			stage, err := svc.EvaluateHost(context.Background(), host)
			require.NoError(t, err)
			assert.Equal(t, tt.want, stage.Stage, stage.Reason)
		})
	}
}

func TestEvaluateHost_DeviceIdentificationComesAfterServiceScan(t *testing.T) {
	svc := newTestService(true, false /*hasServices*/)
	host := knownHost("10.0.9.2")
	host.DeviceType = nil

	stage, err := svc.EvaluateHost(context.Background(), host)
	require.NoError(t, err)
	assert.Equal(t, stageServiceScan, stage.Stage)
}

func TestKnownRouterIdentification(t *testing.T) {
	svc := newTestService(true, true)
	h := knownHost("192.0.2.15")
	h.DeviceType = strPtr(string(devicetype.Router))
	check := func(want string) {
		t.Helper()
		next, err := svc.EvaluateHost(t.Context(), h)
		require.NoError(t, err)
		plan := testPlan(t, svc, []*db.Host{h})
		selected := plan.evaluateBatchHost(t.Context(), h, nil,
			BatchFilter{Selected: true, Stage: stageDeviceIdentification})
		for _, stage := range []*ScanStage{next, selected} {
			require.Equal(t, want, stage.Stage, stage.Reason)
			if want == stageDeviceIdentification {
				require.Equal(t, "udp", stage.ScanType)
				require.Equal(t, "10001", stage.Ports)
				require.Nil(t, stage.ProfileID)
				require.False(t, stage.runOptions.ServiceDetection)
				require.Empty(t, stage.runOptions.Scripts)
			}
		}
	}
	check(stageDeviceIdentification)
	h.DeviceTypeSource = strPtr("manual")
	check(stageDeviceIdentification)
	h.DeviceTypeSource = strPtr("confirmed")
	check(stageDeviceIdentification)
	h.DeviceTypeSource = strPtr("inferred")
	setHistory(svc, stageDeviceIdentification)
	check(stageDeviceIdentification) // A full scan does not record which plugin ran.
}

func TestRouterModelDoesNotDelayFullIdentification(t *testing.T) {
	h := knownHost("192.0.2.16")
	h.DeviceType = strPtr("router")
	svc := newTestService(true, true)
	svc.dispatcher = stubEnqueuer{}
	svc.hostRepo = &mockSmartHostRepo{
		getHostFn: func(context.Context, uuid.UUID) (*db.Host, error) { return h, nil },
	}
	var jobs []db.CreateScanInput
	svc.scanRepo = &mockSmartScanRepo{
		createScanFn: func(_ context.Context, in db.CreateScanInput) (*db.Scan, error) {
			jobs = append(jobs, in)
			return &db.Scan{ID: uuid.New()}, nil
		},
	}
	svc.knowledgeFn = func(ctx context.Context, hosts []*db.Host) (map[uuid.UUID]db.ScanKnowledge, error) {
		facts, err := testKnowledge(true, true)(ctx, hosts)
		k := facts[h.ID]
		for _, job := range jobs {
			k.History = append(k.History, db.StageAttempt{
				Stage: job.Smart.Stage, Variant: job.Smart.Variant, Ports: job.Ports, At: time.Now()})
		}
		facts[h.ID] = k
		return facts, err
	}
	queue := func(want int) {
		t.Helper()
		_, _, err := svc.QueueSmartScan(t.Context(), h.ID)
		require.NoError(t, err)
		require.Len(t, jobs, want)
	}
	queue(1)
	require.Equal(t, scanTypeUDP, jobs[0].ScanType)
	queue(1)
	h.DeviceTypeConfidence = intPtr(49)
	svc.inFlightFn = func(_ context.Context, key db.StageKey) (bool, error) {
		return jobs[0].Smart.Stage == key.Stage, nil
	}
	queue(1)
	svc.inFlightFn = nil
	queue(2)
	require.Equal(t, devicetype.IdentificationPortSpec(), jobs[1].Ports)
	require.NotEqual(t, jobs[0].Name, jobs[1].Name)
	queue(2)
	h.DeviceTypeConfidence = intPtr(95)
	jobs = jobs[1:]
	queue(2) // The full scan has its own attempt key.
	require.Equal(t, "ubiquiti.discovery", jobs[1].Smart.Variant)
}

func TestEvaluateHost_DeviceIdentificationNotRepeatedWithinInterval(t *testing.T) {
	host := knownHost("10.0.9.3")
	host.DeviceType = nil
	host.LastSeen = time.Now().Add(-40 * 24 * time.Hour) // stale, so refresh is next

	svc := newTestService(true, true)
	setHistory(svc, stageDeviceIdentification)
	stage, err := svc.EvaluateHost(t.Context(), host)
	require.NoError(t, err)
	assert.Equal(t, stageRefresh, stage.Stage)
}

// A failed batch read must not trigger a duplicate.
func TestFailedHistoryRead(t *testing.T) {
	svc := newTestService(true, true)
	svc.knowledgeFn = func(context.Context, []*db.Host) (map[uuid.UUID]db.ScanKnowledge, error) {
		return nil, errors.New("history unavailable")
	}
	_, err := svc.EvaluateHost(t.Context(), knownHost("192.0.2.1"))
	require.ErrorContains(t, err, "history unavailable")
}

// A refresh that left the host stale must not run again on every smart scan,
// whether a schedule or a person started it.
func TestEvaluateBatchHost_RefreshNotRepeated(t *testing.T) {
	host := knownHost("10.0.9.4")
	host.LastSeen = time.Now().Add(-40 * 24 * time.Hour)
	for _, tc := range []struct {
		fillGaps, tried bool
		want            string
	}{
		{true, false, stageRefresh},
		{true, true, stageSkip},
		{false, false, stageRefresh},
		{false, true, stageSkip},
	} {
		svc := newTestService(true, true)
		if tc.tried {
			setHistory(svc, stageRefresh)
		}
		plan, err := svc.plan(t.Context(), []*db.Host{host})
		require.NoError(t, err)
		stage := plan.evaluateBatchHost(t.Context(), host, nil, BatchFilter{FillGaps: tc.fillGaps})
		assert.Equal(t, tc.want, stage.Stage, stage.Reason)
	}
}

func TestStageDeviceIdentification_DefaultsWithoutProfileManager(t *testing.T) {
	svc := newTestService(true, true)

	stage := svc.stageDeviceIdentification(context.Background())
	assert.Equal(t, stageDeviceIdentification, stage.Stage)
	assert.Equal(t, scanTypeSYN, stage.ScanType)
	assert.Equal(t, devicetype.IdentificationPortSpec(), stage.Ports)
	assert.False(t, stage.OSDetection)
	assert.Nil(t, stage.ProfileID)
	require.NotNil(t, stage.runOptions)
	assert.Equal(t, "normal", stage.runOptions.Timing)
	assert.Equal(t, 10, stage.runOptions.MaxRatePPS)
	assert.True(t, stage.runOptions.ServiceDetection)
	assert.Equal(t, []string{"http-title"}, stage.runOptions.Scripts)
}

var profileCols = []string{
	"id", "name", "description", "os_family", "os_pattern", "ports", "scan_type", "timing", "scripts",
	"options", "priority", "built_in", "created_at", "updated_at",
}

func TestStageDeviceIdentification_UsesBuiltInProfile(t *testing.T) {
	database, mock := newSmartScanMockDB(t)
	mock.ExpectQuery(`FROM scan_profiles\s+WHERE id = \$1`).
		WithArgs(db.DeviceIdentificationProfileID).
		WillReturnRows(sqlmock.NewRows(profileCols).AddRow(
			db.DeviceIdentificationProfileID, "Device identification", "", pq.StringArray{}, pq.StringArray{},
			"T:80", "syn", "polite", pq.StringArray{"http-title"},
			[]byte(`{"os_detection": false, "service_detection": true, "max_rate_pps": 3}`),
			0, true, time.Now(), time.Now(),
		))
	svc := newTestService(true, true)
	svc.profileManager = profiles.NewManager(database)

	stage := svc.stageDeviceIdentification(context.Background())
	require.NotNil(t, stage.ProfileID)
	assert.Equal(t, db.DeviceIdentificationProfileID, *stage.ProfileID)
	assert.Equal(t, devicetype.IdentificationPortSpec(), stage.Ports,
		"the ports come from the classifier, so a new rule is probed before the profile is updated")
	require.NotNil(t, stage.runOptions)
	assert.Equal(t, "polite", stage.runOptions.Timing)
	assert.Equal(t, 3, stage.runOptions.MaxRatePPS)
	assert.True(t, stage.runOptions.ServiceDetection)
	assert.Equal(t, []string{"http-title"}, stage.runOptions.Scripts)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestStageDeviceIdentification_MissingProfileFallsBack(t *testing.T) {
	database, mock := newSmartScanMockDB(t)
	mock.ExpectQuery(`FROM scan_profiles`).WillReturnError(errors.New("no rows"))
	svc := newTestService(true, true)
	svc.profileManager = profiles.NewManager(database)

	stage := svc.stageDeviceIdentification(context.Background())
	assert.Nil(t, stage.ProfileID, "no profile row to attribute the scan to")
	require.NotNil(t, stage.runOptions)
	assert.Equal(t, "normal", stage.runOptions.Timing)
	assert.Equal(t, 10, stage.runOptions.MaxRatePPS)
	assert.True(t, stage.runOptions.ServiceDetection)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestQueueSmartScan_DeviceIdentificationCarriesRunOptions(t *testing.T) {
	host := knownHost("10.0.9.4")
	host.DeviceType = nil

	var got db.CreateScanInput
	svc := newTestService(true, true)
	svc.hostRepo = &mockSmartHostRepo{
		getHostFn: func(context.Context, uuid.UUID) (*db.Host, error) { return host, nil },
	}
	svc.scanRepo = &mockSmartScanRepo{
		createScanFn: func(_ context.Context, in db.CreateScanInput) (*db.Scan, error) {
			got = in
			return &db.Scan{ID: uuid.New(), Targets: in.Targets, Ports: in.Ports, ScanType: in.ScanType}, nil
		},
	}
	svc.dispatcher = stubEnqueuer{}

	scanID, _, err := svc.QueueSmartScan(context.Background(), host.ID)
	require.NoError(t, err)
	assert.NotEqual(t, uuid.Nil, scanID)
	assert.Equal(t, "Smart Scan: 10.0.9.4 [device_identification]", got.Name)
	assert.Equal(t, devicetype.IdentificationPortSpec(), got.Ports)
	assert.Equal(t, scanTypeSYN, got.ScanType)
	assert.False(t, got.OSDetection)
	require.NotNil(t, got.RunOptions)
	assert.True(t, got.RunOptions.ServiceDetection)
	assert.Equal(t, "normal", got.RunOptions.Timing)
	assert.Equal(t, 10, got.RunOptions.MaxRatePPS)
}

func TestDeviceIdentificationKeepsEvidenceAndTiming(t *testing.T) {
	const report = `<nmaprun>
<host starttime="1767225600" endtime="1767225722"><status state="up"/>
<address addr="192.0.2.17" addrtype="ipv4"/><ports>
<extraports state="filtered" count="81"/>
<port protocol="tcp" portid="80"><state state="open"/><service name="http" version="1.2"/>
<script id="http-title" output="Example thermostat"/></port>
<port protocol="udp" portid="161"><state state="open"/><service name="snmp"/></port>
<port protocol="udp" portid="500"><state state="open|filtered"/></port>
</ports></host><runstats><hosts up="1" down="0" total="1"/></runstats></nmaprun>`
	var calls [][]string
	nmapexec.SetForTest(t, func(
		ctx context.Context, _ string, opts ...nmap.Option,
	) (*nmapexec.Report, []string, error) {
		scanner, err := nmap.NewScanner(append(opts, nmap.WithBinaryPath("/bin/true"))...)
		require.NoError(t, err)
		calls = append(calls, scanner.Args())
		run, err := nmapexec.Parse([]byte(report))
		return run, nil, err
	})
	stage := newTestService(true, true).stageDeviceIdentification(t.Context())
	cfg := scanning.ConfigFromScan(&db.Scan{
		Targets: []string{"192.0.2.17"}, ScanType: stage.ScanType, Ports: stage.Ports, RunOptions: stage.runOptions,
	}, "")
	result, err := scanning.RunScanWithContext(t.Context(), cfg, nil)
	require.NoError(t, err)
	require.Len(t, calls, 1)
	args := calls[0]
	assert.Contains(t, args, devicetype.IdentificationPortSpec())
	for _, flag := range []string{"-T3", "-sS", "-sU", "-sV", "--script=http-title"} {
		assert.Contains(t, args, flag)
	}
	for _, flag := range []string{"-T2", "--min-rate", "--max-retries", "--script-timeout", "--scan-delay",
		"--version-light", "--version-intensity", "--min-hostgroup", "--max-hostgroup"} {
		assert.NotContains(t, args, flag)
	}
	for flag, value := range map[string]string{"--max-rate": "10", "--host-timeout": "15m"} {
		i := slices.Index(args, flag)
		require.NotEqual(t, -1, i)
		require.Greater(t, len(args), i+1)
		assert.Equal(t, value, args[i+1])
	}
	require.Len(t, result.Hosts, 1)
	host := result.Hosts[0]
	require.NotNil(t, host.ScanDurationMs)
	assert.Equal(t, 122000, *host.ScanDurationMs)
	assert.Equal(t, 84, host.PortCount)
	require.Len(t, host.Ports, 3)
	require.NotNil(t, host.Ports[0].NSE)
	assert.Equal(t, "Example thermostat", host.Ports[0].NSE.HTTPTitle)
	assert.Equal(t, "1.2", host.Ports[0].Version)
	assert.Equal(t, "snmp", host.Ports[1].Service)
	assert.Equal(t, "filtered", host.Ports[2].State)
}

func setHistory(svc *SmartScanService, stages ...string) {
	read := svc.knowledgeFn
	svc.knowledgeFn = func(ctx context.Context, hosts []*db.Host) (map[uuid.UUID]db.ScanKnowledge, error) {
		facts, err := read(ctx, hosts)
		for id := range facts {
			k := facts[id]
			for _, st := range stages {
				k.History = append(k.History, db.StageAttempt{Stage: st, Variant: db.VariantFull,
					Ports: devicetype.IdentificationPortSpec(), At: time.Now()})
			}
			facts[id] = k
		}
		return facts, err
	}
}

func TestEvaluateHost_DeviceIdentificationAfterTriedGapStages(t *testing.T) {
	unnamedUnknown := func() *db.Host {
		h := knownHost("10.0.9.5")
		h.Hostname = nil
		h.DeviceType, h.DeviceTypeSource, h.DeviceTypeConfidence = strPtr("unknown"), strPtr("inferred"), intPtr(0)
		return h
	}
	newUnknown := func() *db.Host {
		h := unnamedUnknown()
		h.OSFamily = nil
		return h
	}
	tests := []struct {
		name         string
		host         func() *db.Host
		hasOpenPorts bool
		hasServices  bool
		taken        []string
		want         string
	}{
		{"unnamed unknown host: name before device", unnamedUnknown, true, true, nil, stageIdentityEnrichment},
		{"unnamed unknown host after identity enrichment", unnamedUnknown, true, true,
			[]string{stageIdentityEnrichment}, stageDeviceIdentification},
		{"unknown host after a service scan that found nothing", unnamedUnknown, true, false,
			[]string{stageIdentityEnrichment, stageServiceScan}, stageDeviceIdentification},
		{"unknown host after port expansion that found nothing", unnamedUnknown, false, false,
			[]string{stageIdentityEnrichment, stagePortExpansion}, stageDeviceIdentification},
		{"next untried gap still comes first", unnamedUnknown, true, false,
			[]string{stageIdentityEnrichment}, stageServiceScan},
		{"confident host does not repeat its gap stage", func() *db.Host {
			h := knownHost("10.0.9.6")
			h.Hostname = nil
			return h
		}, true, true, []string{stageIdentityEnrichment}, stageSkip},
		{"new unknown host: ports first", newUnknown, false, false, nil, stagePortExpansion},
		{"unknown host with ports: services second", newUnknown, true, false, nil, stageServiceScan},
		{"unknown host with services: name third", newUnknown, true, true, nil, stageIdentityEnrichment},
		{"unknown host: device before OS", newUnknown, true, true,
			[]string{stageIdentityEnrichment}, stageDeviceIdentification},
		{"unknown host: OS last", newUnknown, true, true,
			[]string{stageIdentityEnrichment, stageDeviceIdentification}, stageOSDetection},
		{"silent host still gets an OS scan after everything else", newUnknown, false, false,
			[]string{stagePortExpansion, stageIdentityEnrichment, stageDeviceIdentification}, stageOSDetection},
		{"OS scan that found nothing", newUnknown, true, true,
			[]string{stageIdentityEnrichment, stageDeviceIdentification, stageOSDetection}, stageSkip},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := newTestService(tt.hasOpenPorts, tt.hasServices)
			setHistory(svc, tt.taken...)
			stage, err := svc.EvaluateHost(context.Background(), tt.host())
			require.NoError(t, err)
			assert.Equal(t, tt.want, stage.Stage, stage.Reason)
		})
	}
}

func TestEvaluateHost_DoesNotAdvancePastInFlightOSDetection(t *testing.T) {
	unknownHost := func() *db.Host {
		h := hostUp("10.0.9.14")
		h.Hostname = nil
		h.DeviceType, h.DeviceTypeSource, h.DeviceTypeConfidence = strPtr("unknown"), strPtr("inferred"), intPtr(0)
		return h
	}

	host := unknownHost()
	plan := testPlan(t, newTestService(false, false), []*db.Host{host})
	k := plan.knowledge[host.ID]
	k.History = db.StageHistory{{Stage: stageOSDetection, Active: true, At: time.Now()}}
	plan.knowledge[host.ID] = k
	stage := plan.evaluate(t.Context(), host, nil, db.ScanRequest{})
	assert.Equal(t, stageSkip, stage.Stage)
	assert.Equal(t, reasonStageInFlight, stage.Reason)
	k.History[0].Active = false
	stage = plan.evaluate(t.Context(), host, nil, db.ScanRequest{})
	assert.Equal(t, stagePortExpansion, stage.Stage)
}

func TestQueueBatch_DeviceIdentificationStageReachesHostsWithGaps(t *testing.T) {
	unnamed := knownHost("10.0.9.7")
	unnamed.Hostname = nil
	unnamed.DeviceType, unnamed.DeviceTypeConfidence = strPtr("unknown"), intPtr(0)
	confident := knownHost("10.0.9.8")
	probed := knownHost("10.0.9.9")
	probed.DeviceType = nil

	var queued []string
	svc := newTestService(true, false)
	svc.hostRepo = &mockSmartHostRepo{
		listHostsFn: func(context.Context, *db.HostFilters, int, int) ([]*db.Host, int64, error) {
			return []*db.Host{unnamed, confident, probed}, 3, nil
		},
	}
	svc.scanRepo = &mockSmartScanRepo{
		createScanFn: func(_ context.Context, in db.CreateScanInput) (*db.Scan, error) {
			queued = append(queued, in.Name)
			return &db.Scan{ID: uuid.New()}, nil
		},
	}
	svc.dispatcher = stubEnqueuer{}
	svc.knowledgeFn = func(ctx context.Context, hosts []*db.Host) (map[uuid.UUID]db.ScanKnowledge, error) {
		facts, err := testKnowledge(true, false)(ctx, hosts)
		k := facts[probed.ID]
		k.History = db.StageHistory{{Stage: stageDeviceIdentification, Variant: db.VariantFull,
			Ports: devicetype.IdentificationPortSpec(), At: time.Now()}}
		facts[probed.ID] = k
		return facts, err
	}
	result, err := svc.QueueBatch(context.Background(), BatchFilter{Stage: stageDeviceIdentification})
	require.NoError(t, err)
	assert.Equal(t, 1, result.Queued)
	assert.Equal(t, 2, result.Skipped)
	assert.Equal(t, []string{"Smart Scan: 10.0.9.7 [device_identification]"}, queued,
		"the unnamed host is reached although identity enrichment and the service scan were never run")
}

func TestStageDeviceIdentification_IgnoresNonBuiltInProfile(t *testing.T) {
	database, mock := newSmartScanMockDB(t)
	mock.ExpectQuery(`FROM scan_profiles\s+WHERE id = \$1`).
		WithArgs(db.DeviceIdentificationProfileID).
		WillReturnRows(sqlmock.NewRows(profileCols).AddRow(
			db.DeviceIdentificationProfileID, "Device identification", "", pq.StringArray{}, pq.StringArray{},
			"T:22", "connect", "insane", pq.StringArray{}, []byte(`{}`), 0, false, time.Now(), time.Now(),
		))
	svc := newTestService(true, true)
	svc.profileManager = profiles.NewManager(database)

	stage := svc.stageDeviceIdentification(context.Background())
	assert.Nil(t, stage.ProfileID, "a user profile holding the id is not the built-in one")
	assert.Equal(t, scanTypeSYN, stage.ScanType)
	require.NotNil(t, stage.runOptions)
	assert.Equal(t, "normal", stage.runOptions.Timing)
	assert.Equal(t, 10, stage.runOptions.MaxRatePPS)
	assert.True(t, stage.runOptions.ServiceDetection)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRoonIdentificationPreview(t *testing.T) {
	svc := newTestService(true, true)
	stage := svc.identificationFor(t.Context(), "roon.discovery")
	assert.Equal(t, stageDeviceIdentification, stage.Stage)
	assert.Equal(t, "roon.discovery", stage.variant)
	assert.Equal(t, scanTypeSYN, stage.ScanType)
	assert.Equal(t, "T:9330,U:9003", stage.Ports)
	assert.Equal(t, "check the Roon Server version", stage.Reason)
}
