package services

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	apierrors "github.com/anstrom/scanorama/internal/errors"
)

type fakeRetentionSettings map[string]string

func (f fakeRetentionSettings) GetSetting(_ context.Context, key string) (*db.Setting, error) {
	value, ok := f[key]
	if !ok {
		return nil, apierrors.ErrNotFound("setting")
	}
	return &db.Setting{Key: key, Value: value}, nil
}

// fakeRetentionRepo has batches[id] full batches of expired scans per host.
type fakeRetentionRepo struct {
	hosts          []uuid.UUID
	batches        map[uuid.UUID]int
	purgeHook      func(ctx context.Context, id uuid.UUID) error
	limits         []db.RetentionLimits
	jobBatches     int
	jobCalls       int
	timeoutBatches int
	timeoutCalls   int
	timeoutDays    []int
	timeoutHook    func(ctx context.Context) error
	statusBatches  int
	statusCalls    int
	statusHook     func(ctx context.Context) error
	discBatches    int
	discCalls      int
	webhookBatches int
	webhookCalls   int
}

func (f *fakeRetentionRepo) ScannedHosts(_ context.Context, after uuid.UUID, limit int) ([]uuid.UUID, error) {
	page := make([]uuid.UUID, 0, limit)
	for _, id := range f.hosts {
		if bytes.Compare(id[:], after[:]) > 0 && len(page) < limit {
			page = append(page, id)
		}
	}
	return page, nil
}

func (f *fakeRetentionRepo) PurgeHost(
	ctx context.Context, id uuid.UUID, limits db.RetentionLimits,
) (purged int, more bool, err error) {
	f.limits = append(f.limits, limits)
	if f.purgeHook != nil {
		if err := f.purgeHook(ctx, id); err != nil {
			return 0, false, err
		}
	}
	if f.batches[id] == 0 {
		return 0, false, nil
	}
	f.batches[id]--
	return 1, true, nil
}

func (f *fakeRetentionRepo) DeleteEmptiedJobs(context.Context, db.RetentionLimits) (deleted int, more bool, err error) {
	f.jobCalls++
	f.jobBatches--
	return 1, f.jobBatches > 0, nil
}

func (f *fakeRetentionRepo) DeleteExpiredTimeoutEvents(
	ctx context.Context, days int,
) (deleted int, more bool, err error) {
	f.timeoutCalls++
	f.timeoutDays = append(f.timeoutDays, days)
	if f.timeoutHook != nil {
		if err := f.timeoutHook(ctx); err != nil {
			return 0, false, err
		}
	}
	if f.timeoutBatches <= 0 {
		return 0, false, nil
	}
	f.timeoutBatches--
	return 1, f.timeoutBatches > 0, nil
}

func (f *fakeRetentionRepo) DeleteExpiredStatusEvents(
	ctx context.Context, _ int,
) (deleted int, more bool, err error) {
	f.statusCalls++
	if f.statusHook != nil {
		if err := f.statusHook(ctx); err != nil {
			return 0, false, err
		}
	}
	if f.statusBatches <= 0 {
		return 0, false, nil
	}
	f.statusBatches--
	return 1, f.statusBatches > 0, nil
}

func (f *fakeRetentionRepo) DeleteExpiredDiscoveryJobs(
	context.Context, int,
) (deleted int, more bool, err error) {
	f.discCalls++
	if f.discBatches <= 0 {
		return 0, false, nil
	}
	f.discBatches--
	return 1, f.discBatches > 0, nil
}

func (f *fakeRetentionRepo) DeleteExpiredWebhookLogs(
	context.Context, int,
) (deleted int, more bool, err error) {
	f.webhookCalls++
	if f.webhookBatches <= 0 {
		return 0, false, nil
	}
	f.webhookBatches--
	return 1, f.webhookBatches > 0, nil
}

func newFakeRetentionRepo(hosts int) *fakeRetentionRepo {
	repo := &fakeRetentionRepo{batches: map[uuid.UUID]int{}}
	for range hosts {
		id := uuid.New()
		repo.hosts = append(repo.hosts, id)
		repo.batches[id] = 1
	}
	slices.SortFunc(repo.hosts, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
	return repo
}

func retentionTestSettings(days, scans string) fakeRetentionSettings {
	return fakeRetentionSettings{
		SettingAutoPurgeDays: days, SettingMaxScanHistory: scans, SettingFullTCPCooldownDays: "30",
	}
}

// newTestRetentionService returns a service whose first run starts at the first
// host.
func newTestRetentionService(repo retentionRepository, settings retentionSettings) *RetentionService {
	service := NewRetentionService(repo, settings, slog.New(slog.DiscardHandler))
	service.cursor = uuid.Nil
	return service
}

func TestRetentionPurge_ProcessesEveryHostAndBatch(t *testing.T) {
	repo := newFakeRetentionRepo(retentionHostPage + 3)
	repo.batches[repo.hosts[0]] = 3
	repo.jobBatches = 2
	repo.timeoutBatches = 2
	repo.statusBatches = 3
	repo.discBatches = 1
	repo.webhookBatches = 2

	require.NoError(t, newTestRetentionService(repo, retentionTestSettings("7", "20")).Purge(t.Context()))
	for _, id := range repo.hosts {
		assert.Zero(t, repo.batches[id])
	}
	assert.Equal(t, 2, repo.jobCalls)
	assert.Equal(t, 2, repo.timeoutCalls)
	assert.Equal(t, []int{7, 7}, repo.timeoutDays)
	assert.Equal(t, 3, repo.statusCalls)
	assert.Equal(t, 1, repo.discCalls)
	assert.Equal(t, 2, repo.webhookCalls)
	assert.Equal(t, db.RetentionLimits{MaxAgeDays: 7, MaxScansPerHost: 20, FullTCPCooldownDays: 30}, repo.limits[0])
}

func TestRetentionPurge_EventLogsOnlyRunWhenAgeLimitPositive(t *testing.T) {
	repo := newFakeRetentionRepo(1)
	repo.timeoutBatches = 2
	repo.statusBatches = 2
	repo.discBatches = 2
	repo.webhookBatches = 2

	require.NoError(t, newTestRetentionService(repo, retentionTestSettings("0", "5")).Purge(t.Context()))
	assert.Equal(t, 1, repo.jobCalls)
	assert.Zero(t, repo.timeoutCalls, "max_scan_history alone must not delete event logs")
	assert.Zero(t, repo.statusCalls)
	assert.Zero(t, repo.discCalls)
	assert.Zero(t, repo.webhookCalls)
}

func TestRetentionPurge_EventTableErrorsAndTimeoutDoNotStarveOthers(t *testing.T) {
	t.Run("error in one table continues to others", func(t *testing.T) {
		repo := newFakeRetentionRepo(1)
		boom := errors.New("timeout table error")
		repo.timeoutHook = func(context.Context) error { return boom }
		repo.statusBatches = 1
		repo.discBatches = 1
		repo.webhookBatches = 1

		err := newTestRetentionService(repo, retentionTestSettings("365", "0")).Purge(t.Context())
		require.ErrorIs(t, err, boom)
		assert.Equal(t, 1, repo.statusCalls)
		assert.Equal(t, 1, repo.discCalls)
		assert.Equal(t, 1, repo.webhookCalls)
	})

	t.Run("slow event table does not starve remaining tables", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			repo := newFakeRetentionRepo(1)
			repo.timeoutHook = func(ctx context.Context) error {
				<-ctx.Done()
				return ctx.Err()
			}
			repo.statusBatches = 1
			repo.discBatches = 1
			repo.webhookBatches = 1

			require.NoError(t, newTestRetentionService(repo, retentionTestSettings("365", "0")).Purge(t.Context()))
			assert.Equal(t, 1, repo.timeoutCalls)
			assert.Equal(t, 1, repo.statusCalls)
			assert.Equal(t, 1, repo.discCalls)
			assert.Equal(t, 1, repo.webhookCalls)
		})
	})

	t.Run("clearing auto_purge_days mid-event-purge stops immediately", func(t *testing.T) {
		repo := newFakeRetentionRepo(1)
		settings := retentionTestSettings("365", "0")
		repo.timeoutBatches = 3
		repo.statusBatches = 2
		repo.timeoutHook = func(context.Context) error {
			settings[SettingAutoPurgeDays] = "0"
			return nil
		}

		require.NoError(t, newTestRetentionService(repo, settings).Purge(t.Context()))
		assert.Equal(t, 1, repo.timeoutCalls)
		assert.Zero(t, repo.statusCalls)
		assert.Zero(t, repo.discCalls)
		assert.Zero(t, repo.webhookCalls)
	})
}

func TestRetentionPurge_Limits(t *testing.T) {
	tests := []struct {
		name     string
		settings fakeRetentionSettings
		want     *db.RetentionLimits // nil: nothing is purged
		wantErr  string
	}{
		{name: "defaults are disabled", settings: retentionTestSettings("0", "0")},
		{name: "age only", settings: retentionTestSettings("30", "0"),
			want: &db.RetentionLimits{MaxAgeDays: 30, FullTCPCooldownDays: 30}},
		{name: "count only", settings: retentionTestSettings("0", "5"),
			want: &db.RetentionLimits{MaxScansPerHost: 5, FullTCPCooldownDays: 30}},
		{name: "huge age is capped", settings: retentionTestSettings("9223372036854775807", "0"),
			want: &db.RetentionLimits{MaxAgeDays: maxRetentionDays, FullTCPCooldownDays: 30}},
		{name: "cooldown of 0 is the default", settings: fakeRetentionSettings{
			SettingAutoPurgeDays: "1", SettingMaxScanHistory: "0", SettingFullTCPCooldownDays: "0"},
			want: &db.RetentionLimits{MaxAgeDays: 1, FullTCPCooldownDays: DefaultFullTCPCooldownDays}},
		{name: "null", settings: retentionTestSettings("null", "5"), wantErr: SettingAutoPurgeDays},
		{name: "negative", settings: retentionTestSettings("-1", "5"), wantErr: SettingAutoPurgeDays},
		{name: "fraction", settings: retentionTestSettings("30", "1.5"), wantErr: SettingMaxScanHistory},
		{name: "text", settings: retentionTestSettings("30", `"5"`), wantErr: SettingMaxScanHistory},
		{name: "too large", settings: retentionTestSettings("30", "9223372036854775808"),
			wantErr: SettingMaxScanHistory},
		{name: "missing", settings: fakeRetentionSettings{SettingAutoPurgeDays: "30"}, wantErr: SettingMaxScanHistory},
		{name: "invalid cooldown", settings: fakeRetentionSettings{
			SettingAutoPurgeDays: "30", SettingMaxScanHistory: "0", SettingFullTCPCooldownDays: "null"},
			wantErr: SettingFullTCPCooldownDays},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newFakeRetentionRepo(1)
			err := newTestRetentionService(repo, tt.settings).Purge(t.Context())
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
			}
			if tt.want == nil {
				assert.Empty(t, repo.limits)
				assert.Zero(t, repo.jobCalls)
				return
			}
			assert.Equal(t, *tt.want, repo.limits[0])
		})
	}
}

// A purged scan must stay on record while its stage may not run again, or every
// cleanup would queue the stage anew.
func TestRetentionKeepsSmartScanRecordsLongEnough(t *testing.T) {
	assert.GreaterOrEqual(t, db.SmartScanRecordDays*hoursPerDay*time.Hour, db.IdentificationRetryInterval)
	assert.GreaterOrEqual(t, 24*time.Hour, (&SmartScanService{}).effectiveAutoWindow(),
		"DeleteEmptiedJobs keeps every scan for a day")
}

func TestRetentionPurge_StopsWhenTheLimitsAreCleared(t *testing.T) {
	repo := newFakeRetentionRepo(3)
	settings := retentionTestSettings("30", "0")
	repo.purgeHook = func(context.Context, uuid.UUID) error {
		settings[SettingAutoPurgeDays] = "null"
		return nil
	}
	require.Error(t, newTestRetentionService(repo, settings).Purge(t.Context()))
	assert.Len(t, repo.limits, 1)
	assert.Zero(t, repo.jobCalls)
}

func TestRetentionPurge_ContinuesPastAFailingHost(t *testing.T) {
	repo := newFakeRetentionRepo(3)
	failing, boom := repo.hosts[0], errors.New("boom")
	repo.purgeHook = func(_ context.Context, id uuid.UUID) error {
		if id == failing {
			return boom
		}
		return nil
	}
	err := newTestRetentionService(repo, retentionTestSettings("30", "0")).Purge(t.Context())
	require.ErrorIs(t, err, boom)
	assert.ErrorContains(t, err, failing.String())
	assert.Zero(t, repo.batches[repo.hosts[2]])
}

func TestRetentionPurge_GivesUpAfterManyFailures(t *testing.T) {
	repo := newFakeRetentionRepo(maxRetentionHostFailures * 2)
	repo.purgeHook = func(context.Context, uuid.UUID) error { return errors.New("boom") }
	require.Error(t, newTestRetentionService(repo, retentionTestSettings("30", "0")).Purge(t.Context()))
	assert.Len(t, repo.limits, maxRetentionHostFailures)
}

func TestRetentionPurge_Cancellation(t *testing.T) {
	waitForEnd := func(ctx context.Context, _ uuid.UUID) error {
		<-ctx.Done()
		return ctx.Err()
	}
	t.Run("shutdown", func(t *testing.T) {
		repo := newFakeRetentionRepo(3)
		ctx, cancel := context.WithCancel(t.Context())
		repo.purgeHook = func(hookCtx context.Context, id uuid.UUID) error {
			cancel()
			return waitForEnd(hookCtx, id)
		}
		err := newTestRetentionService(repo, retentionTestSettings("30", "0")).Purge(ctx)
		require.ErrorIs(t, err, context.Canceled)
		assert.Len(t, repo.limits, 1)
		assert.Zero(t, repo.jobCalls)
	})
	t.Run("time limit is no failure", func(t *testing.T) {
		repo := newFakeRetentionRepo(3)
		repo.purgeHook = waitForEnd
		service := newTestRetentionService(repo, retentionTestSettings("30", "0"))
		service.runLimit = 50 * time.Millisecond
		require.NoError(t, service.Purge(t.Context()))
		assert.Len(t, repo.limits, 1)
		assert.Equal(t, 1, repo.jobCalls, "emptied scans have time of their own")
	})
}

// TestRetentionPurge_ShortRunsReachEveryHost gives each run time for one host
// only: consecutive runs reach them all in turn, and start over after the last.
func TestRetentionPurge_ShortRunsReachEveryHost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		repo := newFakeRetentionRepo(4)
		var reached []uuid.UUID
		repo.purgeHook = func(ctx context.Context, id uuid.UUID) error {
			reached = append(reached, id)
			// Advance to the host deadline, leaving the rest of the run for jobs.
			<-ctx.Done()
			return ctx.Err()
		}
		service := newTestRetentionService(repo, retentionTestSettings("30", "0"))
		for run := range 6 {
			require.NoError(t, service.Purge(t.Context()))
			require.Len(t, reached, run+1)
			assert.Equal(t, repo.hosts[run%len(repo.hosts)], reached[run])
			assert.Equal(t, run+1, repo.jobCalls)
		}
	})
}

// TestRetentionPurge_FrontFailuresStarveNothing has more hosts that always
// fail than one run puts up with, ahead of the healthy ones.
func TestRetentionPurge_FrontFailuresStarveNothing(t *testing.T) {
	const failing = maxRetentionHostFailures*2 + 3
	repo := newFakeRetentionRepo(failing + retentionHostPage + 5)
	broken := map[uuid.UUID]bool{}
	for _, id := range repo.hosts[:failing] {
		broken[id] = true
	}
	repo.purgeHook = func(_ context.Context, id uuid.UUID) error {
		if broken[id] {
			return errors.New("boom")
		}
		return nil
	}
	service := newTestRetentionService(repo, retentionTestSettings("30", "0"))
	for run := range 3 {
		require.Error(t, service.Purge(t.Context()))
		assert.Equal(t, run+1, repo.jobCalls, "emptied scans are deleted in every run")
	}
	for _, id := range repo.hosts[failing:] {
		assert.Zero(t, repo.batches[id])
	}
}

// TestRetentionPurge_WrapsAround starts in the middle, and at a host that is gone:
// each host is visited once, also with more than a page on either side.
func TestRetentionPurge_WrapsAround(t *testing.T) {
	const hosts = 2*retentionHostPage + 50
	for name, first := range map[string]int{
		"middle": retentionHostPage + 20, "page end": retentionHostPage, "first": 0, "last": hosts - 1,
	} {
		t.Run(name, func(t *testing.T) {
			repo := newFakeRetentionRepo(hosts)
			var visited []uuid.UUID
			repo.purgeHook = func(_ context.Context, id uuid.UUID) error {
				if len(visited) == 0 || visited[len(visited)-1] != id {
					visited = append(visited, id)
				}
				return nil
			}
			service := newTestRetentionService(repo, retentionTestSettings("30", "0"))
			service.cursor = repo.hosts[first]
			require.NoError(t, service.Purge(t.Context()))
			assert.Equal(t, append(slices.Clone(repo.hosts[first+1:]), repo.hosts[:first+1]...), visited)
		})
	}
	t.Run("deleted host", func(t *testing.T) {
		repo := newFakeRetentionRepo(3)
		service := newTestRetentionService(repo, retentionTestSettings("30", "0"))
		service.cursor = repo.hosts[1]
		repo.hosts = slices.Delete(slices.Clone(repo.hosts), 1, 2)
		require.NoError(t, service.Purge(t.Context()))
		for _, id := range repo.hosts {
			assert.Zero(t, repo.batches[id])
		}
	})
	t.Run("a new service starts anywhere", func(t *testing.T) {
		assert.NotEqual(t, NewRetentionService(nil, nil, nil).cursor, NewRetentionService(nil, nil, nil).cursor)
	})
}
