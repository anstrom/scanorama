package services

import (
	"context"
	"errors"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/profiles"
)

func fastTiming() db.HostFullTCPTiming {
	return db.HostFullTCPTiming{
		HasTiming:     true,
		Slow:          false,
		PortCount:     100,
		MsPerPort:     3.2,
		OpenCount:     2,
		ClosedCount:   98,
		FilteredCount: 0,
	}
}

func TestEvaluateFullTCP_EligibilityRules(t *testing.T) {
	tests := []struct {
		name       string
		host       func() *db.Host
		timing     db.HostFullTCPTiming
		timingErr  error
		taken      []string
		wantStage  string
		wantSubstr string
	}{
		{
			name:      "fast non-filtered server is eligible",
			host:      func() *db.Host { return knownHost("10.20.0.1") },
			timing:    fastTiming(),
			wantStage: stageFullTCP,
		},
		{
			name:       "missing timing sample is skipped",
			host:       func() *db.Host { return knownHost("10.20.0.2") },
			timing:     db.HostFullTCPTiming{HasTiming: false},
			wantStage:  stageSkip,
			wantSubstr: "no completed scan timing",
		},
		{
			name:       "timing query error fails closed",
			host:       func() *db.Host { return knownHost("10.20.0.3") },
			timingErr:  errors.New("db down"),
			wantStage:  stageSkip,
			wantSubstr: "failed to load",
		},
		{
			name: "slow timing is skipped",
			host: func() *db.Host { return knownHost("10.20.0.4") },
			timing: db.HostFullTCPTiming{
				HasTiming: true, Slow: true, PortCount: 100, MsPerPort: 120,
			},
			wantStage:  stageSkip,
			wantSubstr: "slow",
		},
		{
			name: "ms_per_port above threshold is skipped even when not flagged slow",
			host: func() *db.Host { return knownHost("10.20.0.5") },
			timing: db.HostFullTCPTiming{
				HasTiming: true, Slow: false, PortCount: 100, DurationMs: 3500, MsPerPort: 35,
			},
			wantStage:  stageSkip,
			wantSubstr: "ms/port",
		},
		{
			name: "too few sample ports is skipped",
			host: func() *db.Host { return knownHost("10.20.0.6") },
			timing: db.HostFullTCPTiming{
				HasTiming: true, Slow: false, PortCount: 6, MsPerPort: 2,
			},
			wantStage:  stageSkip,
			wantSubstr: "too few ports",
		},
		{
			name: "predominantly filtered host is skipped",
			host: func() *db.Host { return knownHost("10.20.0.7") },
			timing: db.HostFullTCPTiming{
				HasTiming: true, Slow: false, PortCount: 100, MsPerPort: 5,
				OpenCount: 1, ClosedCount: 0, FilteredCount: 19,
			},
			wantStage:  stageSkip,
			wantSubstr: "filters most",
		},
		{
			name: "confident printer is skipped as fragile",
			host: func() *db.Host {
				h := knownHost("10.20.0.8")
				h.DeviceType = strPtr(string(devicetype.Printer))
				h.DeviceTypeConfidence = intPtr(70)
				return h
			},
			timing:     fastTiming(),
			wantStage:  stageSkip,
			wantSubstr: "fragile",
		},
		{
			name: "manual iot device is skipped as fragile even without confidence",
			host: func() *db.Host {
				h := knownHost("10.20.0.9")
				h.DeviceType = strPtr(string(devicetype.IoT))
				h.DeviceTypeSource = strPtr(string(devicetype.SourceManual))
				h.DeviceTypeConfidence = nil
				return h
			},
			timing:     fastTiming(),
			wantStage:  stageSkip,
			wantSubstr: "fragile",
		},
		{
			name: "confirmed printer is skipped as fragile even without confidence",
			host: func() *db.Host {
				h := knownHost("10.20.0.11")
				h.DeviceType = strPtr(string(devicetype.Printer))
				h.DeviceTypeSource = strPtr(string(devicetype.SourceConfirmed))
				h.DeviceTypeConfidence = nil
				return h
			},
			timing:     fastTiming(),
			wantStage:  stageSkip,
			wantSubstr: "fragile",
		},
		{
			name: "low-confidence printer is still eligible",
			host: func() *db.Host {
				h := knownHost("10.20.0.10")
				h.DeviceType = strPtr(string(devicetype.Printer))
				h.DeviceTypeConfidence = intPtr(30)
				return h
			},
			timing:    fastTiming(),
			wantStage: stageFullTCP,
		},
		{
			name:       "host scanned within cooldown is skipped",
			host:       func() *db.Host { return knownHost("10.20.0.11") },
			timing:     fastTiming(),
			taken:      []string{stageFullTCP},
			wantStage:  stageSkip,
			wantSubstr: "recently",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := newTestService(true, true)
			svc.fullTCPTimingFn = func(context.Context, uuid.UUID) (db.HostFullTCPTiming, error) {
				return tt.timing, tt.timingErr
			}
			setHistory(svc, tt.taken...)

			h := tt.host()
			stage := testPlan(t, svc, []*db.Host{h}).evaluateFullTCP(t.Context(), h, nil, db.ScanRequest{})
			assert.Equal(t, tt.wantStage, stage.Stage, stage.Reason)
			if tt.wantSubstr != "" {
				assert.Contains(t, stage.Reason, tt.wantSubstr)
			}
		})
	}
}

func TestReEvaluateHosts_AutoFullTCPFollowUp(t *testing.T) {
	t.Run("queues full_tcp for high-score fast host using cooldown window", func(t *testing.T) {
		h := knownHost("10.20.1.1")
		jobs := &fakeScanJobs{}
		svc := newDedupeSvc(t, jobs, h)
		h.KnowledgeScore = 100
		svc.knowledgeFn = testKnowledge(true, true)
		svc.settingsRepo = &fakeSettingsReader{
			bools: map[string]bool{SettingAutoFullTCP: true},
			ints:  map[string]int{SettingFullTCPCooldownDays: 30},
		}
		var checkedSince time.Time
		svc.stageTakenFn = func(ctx context.Context, key db.StageKey, since time.Time) (bool, error) {
			checkedSince = since
			return jobs.taken(ctx, key, since)
		}
		svc.fullTCPTimingFn = func(context.Context, uuid.UUID) (db.HostFullTCPTiming, error) {
			return fastTiming(), nil
		}

		svc.ReEvaluateHosts(nil, []uuid.UUID{h.ID}, nil)
		assert.Equal(t, []string{"Smart Scan: 10.20.1.1 [full_tcp]"}, jobs.queued())
		assert.WithinDuration(t, time.Now().Add(-30*24*time.Hour), checkedSince, time.Minute,
			"full_tcp must check the configured 30-day cooldown, not the 24h auto window")
	})

	t.Run("host without a usable timing sample gets one port scan first", func(t *testing.T) {
		for _, timing := range []db.HostFullTCPTiming{
			{},
			{HasTiming: true, PortCount: 6, DurationMs: 12, MsPerPort: 2},
			// Over the limit only because nmap reports whole seconds.
			{HasTiming: true, PortCount: 25, DurationMs: 1000, MsPerPort: 40},
		} {
			h := knownHost("10.20.1.2")
			jobs := &fakeScanJobs{}
			svc := newDedupeSvc(t, jobs, h)
			h.KnowledgeScore = 100
			var checkedSince time.Time
			svc.stageTakenFn = func(ctx context.Context, key db.StageKey, since time.Time) (bool, error) {
				checkedSince = since
				return jobs.taken(ctx, key, since)
			}
			var created db.CreateScanInput
			svc.scanRepo = &mockSmartScanRepo{
				createScanFn: func(ctx context.Context, in db.CreateScanInput) (*db.Scan, error) {
					created = in
					return jobs.createScan(ctx, in)
				},
			}
			svc.inFlightFn = func(context.Context, db.StageKey) (bool, error) { return false, nil }
			svc.knowledgeFn = testKnowledge(true, true)
			settings := &fakeSettingsReader{
				bools: map[string]bool{SettingAutoFullTCP: false},
				ints:  map[string]int{SettingFullTCPCooldownDays: 30},
			}
			svc.settingsRepo = settings
			svc.fullTCPTimingFn = func(context.Context, uuid.UUID) (db.HostFullTCPTiming, error) {
				return timing, nil
			}
			svc.ReEvaluateHosts(nil, []uuid.UUID{h.ID}, nil)
			assert.Empty(t, jobs.queued(), "the setting is off")
			settings.bools[SettingAutoFullTCP] = true
			svc.ReEvaluateHosts(nil, []uuid.UUID{h.ID}, nil)
			svc.ReEvaluateHosts(nil, []uuid.UUID{h.ID}, nil)
			assert.Equal(t, []string{"Smart Scan: 10.20.1.2 [timing_sample]"}, jobs.queued())
			assert.WithinDuration(t, time.Now().Add(-30*24*time.Hour), checkedSince, time.Minute)
			assert.Equal(t, refreshPorts, created.Ports)
			assert.Nil(t, created.ProfileID)
			assert.False(t, created.OSDetection)
			assert.Nil(t, created.RunOptions)
		}
	})

	t.Run("low-score host with already-tried gap stage falls through to full_tcp", func(t *testing.T) {
		h := hostUp("192.0.2.3") // no open ports -> recommends port_expansion
		jobs := withPriorStage("192.0.2.3", stagePortExpansion)
		svc := newDedupeSvc(t, jobs, h)
		svc.inFlightFn = func(context.Context, db.StageKey) (bool, error) { return false, nil }
		svc.settingsRepo = &fakeSettingsReader{
			bools: map[string]bool{SettingAutoFullTCP: true},
		}
		svc.fullTCPTimingFn = func(context.Context, uuid.UUID) (db.HostFullTCPTiming, error) {
			return fastTiming(), nil
		}

		svc.ReEvaluateHosts(nil, []uuid.UUID{h.ID}, nil)
		assert.Contains(t, jobs.queued(), "Smart Scan: 192.0.2.3 [full_tcp]")
	})

	t.Run("low-score host with in-flight gap stage waits before full_tcp", func(t *testing.T) {
		h := hostUp("192.0.2.4")
		jobs := withPriorStage("192.0.2.4", stagePortExpansion)
		svc := newDedupeSvc(t, jobs, h)
		svc.inFlightFn = func(_ context.Context, key db.StageKey) (bool, error) {
			return key.Stage == stagePortExpansion, nil
		}
		svc.settingsRepo = &fakeSettingsReader{
			bools: map[string]bool{SettingAutoFullTCP: true},
		}
		svc.fullTCPTimingFn = func(context.Context, uuid.UUID) (db.HostFullTCPTiming, error) {
			return fastTiming(), nil
		}

		svc.ReEvaluateHosts(nil, []uuid.UUID{h.ID}, nil)
		assert.NotContains(t, jobs.queued(), "Smart Scan: 192.0.2.4 [full_tcp]")
	})

	t.Run("skips full_tcp when auto_full_tcp is disabled", func(t *testing.T) {
		h := knownHost("10.20.1.2")
		jobs := &fakeScanJobs{}
		svc := newDedupeSvc(t, jobs, h)
		h.KnowledgeScore = 100
		svc.knowledgeFn = testKnowledge(true, true)
		svc.settingsRepo = &fakeSettingsReader{
			bools: map[string]bool{SettingAutoFullTCP: false},
		}
		svc.fullTCPTimingFn = func(context.Context, uuid.UUID) (db.HostFullTCPTiming, error) {
			return fastTiming(), nil
		}

		svc.ReEvaluateHosts(nil, []uuid.UUID{h.ID}, nil)
		assert.Empty(t, jobs.queued())
	})
}

func TestQueueBatch_FullTCPStageQueuesOnlyEligibleFastHosts(t *testing.T) {
	fast := knownHost("10.20.2.1")
	slow := knownHost("10.20.2.2")
	slow.SlowScan = true
	printer := knownHost("10.20.2.3")
	printer.DeviceType = strPtr(string(devicetype.Printer))
	printer.DeviceTypeConfidence = intPtr(80)

	var queued []string
	svc := newTestService(true, true)
	svc.hostRepo = &mockSmartHostRepo{
		listHostsFn: func(context.Context, *db.HostFilters, int, int) ([]*db.Host, int64, error) {
			return []*db.Host{fast, slow, printer}, 3, nil
		},
	}
	svc.scanRepo = &mockSmartScanRepo{
		createScanFn: func(_ context.Context, in db.CreateScanInput) (*db.Scan, error) {
			queued = append(queued, in.Name)
			return &db.Scan{ID: uuid.New()}, nil
		},
	}
	svc.dispatcher = stubEnqueuer{}
	svc.fullTCPTimingFn = func(_ context.Context, id uuid.UUID) (db.HostFullTCPTiming, error) {
		if id == slow.ID {
			return db.HostFullTCPTiming{HasTiming: true, Slow: true, PortCount: 100, MsPerPort: 150}, nil
		}
		return fastTiming(), nil
	}

	res, err := svc.QueueBatch(context.Background(), BatchFilter{Stage: stageFullTCP})
	require.NoError(t, err)
	assert.Equal(t, 1, res.Queued)
	assert.Equal(t, 2, res.Skipped)
	assert.Equal(t, []string{"Smart Scan: 10.20.2.1 [full_tcp]"}, queued)
}

func TestStageFullTCP_UsesBuiltInProfileAndAggressiveRetries(t *testing.T) {
	database, mock := newSmartScanMockDB(t)
	mock.ExpectQuery(`FROM scan_profiles\s+WHERE id = \$1`).
		WithArgs(db.FullTCPProfileID).
		WillReturnRows(sqlmock.NewRows(profileCols).AddRow(
			db.FullTCPProfileID, "Full TCP", "", pq.StringArray{}, pq.StringArray{},
			"1-65535", "syn", "normal", pq.StringArray{}, []byte(`{}`), 0, true, time.Now(), time.Now(),
		))
	svc := newTestService(true, true)
	svc.profileManager = profiles.NewManager(database)

	stage := svc.stageFullTCP(context.Background())
	require.NotNil(t, stage.ProfileID)
	assert.Equal(t, db.FullTCPProfileID, *stage.ProfileID)
	assert.Equal(t, "1-65535", stage.Ports)
	assert.Equal(t, scanTypeSYN, stage.ScanType)
	require.NotNil(t, stage.runOptions)
	assert.Equal(t, "aggressive", stage.runOptions.Timing)
	require.NotNil(t, stage.runOptions.MaxRetries)
	assert.Equal(t, 1, *stage.runOptions.MaxRetries)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestReadIntSettingAndCooldownClamp(t *testing.T) {
	ctx := context.Background()

	svc := newTestService(true, true)
	assert.Equal(t, 20, svc.readIntSetting(ctx, SettingFullTCPMaxMsPerPort, 20))

	svc.settingsRepo = &fakeSettingsReader{ints: map[string]int{
		SettingFullTCPMaxMsPerPort: 0,
		SettingFullTCPCooldownDays: 999999,
	}}
	assert.Equal(t, 20, svc.readIntSetting(ctx, SettingFullTCPMaxMsPerPort, 20), "zero falls back to default")
	assert.Equal(t, time.Duration(MaxFullTCPCooldownDays)*24*time.Hour, svc.fullTCPCooldown(ctx),
		"huge day values must clamp to prevent time.Duration overflow")

	svc.settingsRepo = &fakeSettingsReader{err: errors.New("db error")}
	assert.Equal(t, 30, svc.readIntSetting(ctx, SettingFullTCPCooldownDays, 30))
}
