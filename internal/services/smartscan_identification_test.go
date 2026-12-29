package services

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Ullaakut/nmap/v3"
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
		selected := plan.evaluateSelectedStage(t.Context(), h, nil, stageDeviceIdentification)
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
	check(stageSkip)
	h.DeviceTypeSource = strPtr("confirmed")
	check(stageSkip)
	h.DeviceTypeSource = strPtr("inferred")
	svc.stageTakenFn = func(context.Context, string, time.Time) (bool, error) { return true, nil }
	check(stageSkip)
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
	svc.stageTakenFn = func(_ context.Context, name string, _ time.Time) (bool, error) {
		for _, job := range jobs {
			if job.Name == name {
				return true, nil
			}
		}
		return false, nil
	}
	queue := func(want int) {
		t.Helper()
		_, err := svc.QueueSmartScan(t.Context(), h.ID)
		require.NoError(t, err)
		require.Len(t, jobs, want)
	}
	queue(1)
	require.Equal(t, scanTypeUDP, jobs[0].ScanType)
	queue(1)
	h.DeviceTypeConfidence = intPtr(49)
	svc.inFlightFn = func(_ context.Context, name string) (bool, error) { return jobs[0].Name == name, nil }
	queue(1)
	svc.inFlightFn = nil
	queue(2)
	require.Equal(t, devicetype.IdentificationPortSpec(), jobs[1].Ports)
	require.NotEqual(t, jobs[0].Name, jobs[1].Name)
	queue(2)
	h.DeviceTypeConfidence = intPtr(95)
	jobs = jobs[1:]
	queue(1) // Full identification already covered the discovery port.
}

func TestEvaluateHost_DeviceIdentificationNotRepeatedWithinInterval(t *testing.T) {
	host := knownHost("10.0.9.3")
	host.DeviceType = nil
	host.LastSeen = time.Now().Add(-40 * 24 * time.Hour) // stale, so refresh is next

	var gotName string
	var gotSince time.Time
	for _, tc := range []struct {
		name  string
		taken bool
		err   error
		want  string
	}{
		{"not tried", false, nil, stageDeviceIdentification},
		{"tried recently", true, nil, stageRefresh},
		{"check failed", false, errors.New("db down"), stageRefresh},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := newTestService(true, true)
			svc.stageTakenFn = func(_ context.Context, name string, since time.Time) (bool, error) {
				gotName, gotSince = name, since
				return tc.taken, tc.err
			}
			stage, err := svc.EvaluateHost(context.Background(), host)
			require.NoError(t, err)
			assert.Equal(t, tc.want, stage.Stage)
			assert.Equal(t, "Smart Scan: 10.0.9.3 [device_identification]", gotName)
			assert.WithinDuration(t, time.Now().Add(-identificationRetryInterval), gotSince, time.Minute)
		})
	}
}

// A refresh that left the host stale must not run again on every run of the
// default schedule. Any other smart scan may repeat it.
func TestEvaluateBatchHost_ScheduledRefreshNotRepeated(t *testing.T) {
	host := knownHost("10.0.9.4")
	host.LastSeen = time.Now().Add(-40 * 24 * time.Hour)
	for _, tc := range []struct {
		fillGaps, tried bool
		want            string
	}{
		{true, false, stageRefresh},
		{true, true, stageSkip},
		{false, true, stageRefresh},
	} {
		svc := newTestService(true, true)
		svc.stageTakenFn = func(_ context.Context, name string, since time.Time) (bool, error) {
			assert.Equal(t, "Smart Scan: 10.0.9.4 [refresh]", name)
			assert.WithinDuration(t, time.Now().Add(-identificationRetryInterval), since, time.Minute)
			return tc.tried, nil
		}
		plan, err := svc.plan(t.Context(), []*db.Host{host})
		require.NoError(t, err)
		stage, err := plan.evaluateBatchHost(t.Context(), host, nil, BatchFilter{FillGaps: tc.fillGaps})
		require.NoError(t, err)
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

	scanID, err := svc.QueueSmartScan(context.Background(), host.ID)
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
	nmapexec.SetForTest(t, func(ctx context.Context, _ string, opts ...nmap.Option) (*nmap.Run, []string, error) {
		scanner, err := nmap.NewScanner(ctx, append(opts, nmap.WithBinaryPath("/bin/true"))...)
		require.NoError(t, err)
		calls = append(calls, scanner.Args())
		run := &nmap.Run{}
		return run, nil, nmap.Parse([]byte(report), run)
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
	for flag, value := range map[string]string{"--max-rate": "10", "--host-timeout": "900000ms"} {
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

// takenStages returns a stageTakenFn that reports the named stages as taken.
func takenStages(stages ...string) func(context.Context, string, time.Time) (bool, error) {
	return func(_ context.Context, name string, _ time.Time) (bool, error) {
		for _, st := range stages {
			if strings.HasSuffix(name, "["+st+"]") {
				return true, nil
			}
		}
		return false, nil
	}
}

func TestEvaluateHost_DeviceIdentificationAfterTriedGapStages(t *testing.T) {
	unnamedUnknown := func() *db.Host {
		h := knownHost("10.0.9.5")
		h.Hostname = nil
		h.DeviceType, h.DeviceTypeSource, h.DeviceTypeConfidence = strPtr("unknown"), strPtr("inferred"), intPtr(0)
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
		{"unnamed unknown host: identity first", unnamedUnknown, true, true, nil, stageIdentityEnrichment},
		{"unnamed unknown host after identity enrichment", unnamedUnknown, true, true,
			[]string{stageIdentityEnrichment}, stageDeviceIdentification},
		{"unknown host after a service scan that found nothing", unnamedUnknown, true, false,
			[]string{stageIdentityEnrichment, stageServiceScan}, stageDeviceIdentification},
		{"unknown host after port expansion that found nothing", unnamedUnknown, false, false,
			[]string{stageIdentityEnrichment, stagePortExpansion}, stageDeviceIdentification},
		{"next untried gap still comes first", unnamedUnknown, true, false,
			[]string{stageIdentityEnrichment}, stageServiceScan},
		{"confident host keeps its gap stage", func() *db.Host {
			h := knownHost("10.0.9.6")
			h.Hostname = nil
			return h
		}, true, true, []string{stageIdentityEnrichment}, stageIdentityEnrichment},
		{"unknown host without OS: os_detection first", func() *db.Host {
			h := hostUp("10.0.9.10")
			h.DeviceType, h.DeviceTypeSource, h.DeviceTypeConfidence = strPtr("unknown"), strPtr("inferred"), intPtr(0)
			return h
		}, false, false, nil, stageOSDetection},
		{"unknown unnamed host after failed os_detection advances to identity_enrichment", func() *db.Host {
			h := hostUp("10.0.9.11")
			h.Hostname = nil
			h.DeviceType, h.DeviceTypeSource, h.DeviceTypeConfidence = strPtr("unknown"), strPtr("inferred"), intPtr(0)
			return h
		}, false, false, []string{stageOSDetection}, stageIdentityEnrichment},
		{"unknown named host after failed os_detection advances to device_identification", func() *db.Host {
			h := hostUp("10.0.9.12")
			h.DeviceType, h.DeviceTypeSource, h.DeviceTypeConfidence = strPtr("unknown"), strPtr("inferred"), intPtr(0)
			return h
		}, false, false, []string{stageOSDetection}, stageDeviceIdentification},
		{"confident host also waits after inconclusive OS detection", func() *db.Host {
			return hostUp("10.0.9.13")
		}, false, false, []string{stageOSDetection}, stageSkip},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := newTestService(tt.hasOpenPorts, tt.hasServices)
			svc.stageTakenFn = takenStages(tt.taken...)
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

	t.Run("pending or running os_detection stays on os_detection", func(t *testing.T) {
		svc := newTestService(false, false)
		svc.stageTakenFn = takenStages(stageOSDetection)
		svc.inFlightFn = func(_ context.Context, name string) (bool, error) {
			return strings.HasSuffix(name, "["+stageOSDetection+"]"), nil
		}
		stage, err := svc.EvaluateHost(context.Background(), unknownHost())
		require.NoError(t, err)
		assert.Equal(t, stageOSDetection, stage.Stage)
	})

	t.Run("in-flight check error does not advance prematurely", func(t *testing.T) {
		svc := newTestService(false, false)
		svc.stageTakenFn = takenStages(stageOSDetection)
		svc.inFlightFn = func(context.Context, string) (bool, error) {
			return false, errors.New("db timeout")
		}
		stage, err := svc.EvaluateHost(context.Background(), unknownHost())
		require.NoError(t, err)
		assert.Equal(t, stageOSDetection, stage.Stage)
	})

	t.Run("completed os_detection advances to next stage", func(t *testing.T) {
		svc := newTestService(false, false)
		svc.stageTakenFn = takenStages(stageOSDetection)
		svc.inFlightFn = func(context.Context, string) (bool, error) { return false, nil }
		stage, err := svc.EvaluateHost(context.Background(), unknownHost())
		require.NoError(t, err)
		assert.Equal(t, stageIdentityEnrichment, stage.Stage)
	})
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
	svc.stageTakenFn = func(_ context.Context, name string, _ time.Time) (bool, error) {
		return name == "Smart Scan: 10.0.9.9 [device_identification]", nil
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
