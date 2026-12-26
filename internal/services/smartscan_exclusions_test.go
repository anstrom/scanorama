package services

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	apierrors "github.com/anstrom/scanorama/internal/errors"
)

// withExclusions makes svc see cidrs as the exclusions that apply to any target.
func withExclusions(svc *SmartScanService, cidrs ...string) *SmartScanService {
	svc.exclusionsFn = func(context.Context, []string) (db.ExclusionList, error) {
		return db.ParseExclusionList(cidrs), nil
	}
	return svc
}

func TestEvaluateHost_SkipsHostInExcludedRange(t *testing.T) {
	svc := withExclusions(newTestService(false, false), "10.0.1.128/28")

	stage, err := svc.EvaluateHost(context.Background(), hostUp("10.0.1.130"))
	require.NoError(t, err)
	assert.Equal(t, stageSkip, stage.Stage)
	assert.Equal(t, reasonHostExcluded, stage.Reason)

	// An address outside the excluded range still gets its stage.
	stage, err = svc.EvaluateHost(context.Background(), hostUp("10.0.1.5"))
	require.NoError(t, err)
	assert.Equal(t, stageOSDetection, stage.Stage)
}

func TestEvaluateHost_ExclusionLookupFails(t *testing.T) {
	svc := newTestService(false, false)
	lookupErr := errors.New("connection reset")
	svc.exclusionsFn = func(context.Context, []string) (db.ExclusionList, error) { return nil, lookupErr }

	_, err := svc.EvaluateHost(context.Background(), hostUp("10.0.1.5"))
	require.ErrorIs(t, err, lookupErr)
}

func TestQueueBatch_SkipsExcludedHosts(t *testing.T) {
	var created []string
	scanRepo := &mockSmartScanRepo{
		createScanFn: func(_ context.Context, in db.CreateScanInput) (*db.Scan, error) {
			created = append(created, in.Targets...)
			return &db.Scan{ID: uuid.New()}, nil
		},
	}
	hosts := []*db.Host{hostUp("10.0.1.5"), hostUp("10.0.1.250")}
	hostRepo := &mockSmartHostRepo{
		listHostsFn: func(_ context.Context, _ *db.HostFilters, _, _ int) ([]*db.Host, int64, error) {
			return hosts, int64(len(hosts)), nil
		},
	}
	lookups := 0
	svc := &SmartScanService{
		hostRepo:       hostRepo,
		scanRepo:       scanRepo,
		logger:         discardLogger(),
		hasOpenPortsFn: func(_ context.Context, _ uuid.UUID) (bool, error) { return false, nil },
		hasServicesFn:  func(_ context.Context, _ uuid.UUID) (bool, error) { return false, nil },
		exclusionsFn: func(_ context.Context, targets []string) (db.ExclusionList, error) {
			lookups++
			assert.Equal(t, []string{"10.0.1.5", "10.0.1.250"}, targets)
			return db.ParseExclusionList([]string{"10.0.1.250/32"}), nil
		},
	}

	result, err := svc.QueueBatch(context.Background(), BatchFilter{Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, 1, result.Queued)
	assert.Equal(t, 1, result.Skipped)
	assert.Equal(t, []string{"10.0.1.5"}, created, "no smart scan may target an excluded host")
	assert.Equal(t, 1, lookups, "a batch loads its exclusions once")
	assert.Equal(t, 1, result.Excluded)
	require.Len(t, result.Details, 2)
	assert.Equal(t, hosts[1].ID.String(), result.Details[1].HostID)
	assert.Equal(t, stageSkip, result.Details[1].Stage)
	assert.Equal(t, reasonHostExcluded, result.Details[1].Reason)
}

func TestQueueBatch_ExclusionLookupFails(t *testing.T) {
	hostRepo := &mockSmartHostRepo{
		listHostsFn: func(_ context.Context, _ *db.HostFilters, _, _ int) ([]*db.Host, int64, error) {
			return []*db.Host{hostUp("10.0.1.5")}, 1, nil
		},
	}
	lookupErr := errors.New("connection reset")
	svc := &SmartScanService{
		hostRepo: hostRepo,
		scanRepo: &mockSmartScanRepo{},
		logger:   discardLogger(),
		exclusionsFn: func(context.Context, []string) (db.ExclusionList, error) {
			return nil, lookupErr
		},
	}

	_, err := svc.QueueBatch(context.Background(), BatchFilter{Limit: 10})
	require.ErrorIs(t, err, lookupErr)
}

func TestReEvaluateHosts_DoesNotAutoQueueExcludedHosts(t *testing.T) {
	excludedHost := hostUp("10.0.1.250")
	excludedHost.KnowledgeScore = 10
	scanRepo := &mockSmartScanRepo{
		createScanFn: func(context.Context, db.CreateScanInput) (*db.Scan, error) {
			t.Fatal("no scan may be auto-queued for an excluded host")
			return nil, nil
		},
	}
	svc := withExclusions(&SmartScanService{
		hostRepo: &mockSmartHostRepo{
			getHostFn: func(context.Context, uuid.UUID) (*db.Host, error) { return excludedHost, nil },
		},
		scanRepo:       scanRepo,
		logger:         discardLogger(),
		hasOpenPortsFn: func(_ context.Context, _ uuid.UUID) (bool, error) { return false, nil },
		hasServicesFn:  func(_ context.Context, _ uuid.UUID) (bool, error) { return false, nil },
	}, "10.0.1.0/24")
	svc.WithAutoProgression(AutoProgressDefaultThreshold, 0, 0)

	svc.ReEvaluateHosts(nil, []uuid.UUID{excludedHost.ID})
}

func TestQueueIdentityEnrichment_RefusesExcludedHost(t *testing.T) {
	host := hostUp("10.0.1.250")
	scanRepo := &mockSmartScanRepo{
		createScanFn: func(context.Context, db.CreateScanInput) (*db.Scan, error) {
			t.Fatal("no scan may be created for an excluded host")
			return nil, nil
		},
	}
	svc := withExclusions(&SmartScanService{
		hostRepo: &mockSmartHostRepo{
			getHostFn: func(context.Context, uuid.UUID) (*db.Host, error) { return host, nil },
		},
		scanRepo: scanRepo,
		logger:   discardLogger(),
	}, "10.0.1.0/24")

	_, err := svc.QueueIdentityEnrichment(context.Background(), host.ID)
	require.Error(t, err)
	assert.True(t, apierrors.IsConflict(err), "want a conflict error, got %v", err)
	assert.Contains(t, err.Error(), reasonHostExcluded)
}

func TestQueueSmartScan_UnscannableHostIsConflict(t *testing.T) {
	excludedHost := hostUp("10.0.1.250")
	goneHost := hostUp("10.0.1.6")
	goneHost.Status = hostStatusGone
	wellKnown := hostUp("10.0.1.7")
	wellKnown.OSFamily = strPtr("linux")

	for _, tc := range []struct {
		name     string
		host     *db.Host
		conflict bool
	}{
		{"excluded", excludedHost, true},
		{"gone", goneHost, true},
		{"knowledge sufficient", wellKnown, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := withExclusions(newTestService(true, true), "10.0.1.250/32")
			svc.hostRepo = &mockSmartHostRepo{
				getHostFn: func(context.Context, uuid.UUID) (*db.Host, error) { return tc.host, nil },
			}

			scanID, err := svc.QueueSmartScan(context.Background(), tc.host.ID)
			assert.Equal(t, uuid.Nil, scanID)
			if tc.conflict {
				require.Error(t, err)
				assert.True(t, apierrors.IsConflict(err), "want a conflict error, got %v", err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestQueueBatchExcludeSlow(t *testing.T) {
	host := hostUp("192.0.2.15")
	host.SlowScan = true
	created := 0
	svc := newBatchLimitService(1, &created)
	svc.hostRepo = &mockSmartHostRepo{
		listHostsFn: func(_ context.Context, _ *db.HostFilters, _, _ int) ([]*db.Host, int64, error) {
			return []*db.Host{host}, 1, nil
		},
	}
	result, err := svc.QueueBatch(context.Background(), BatchFilter{ExcludeSlow: true})
	require.NoError(t, err)
	assert.Zero(t, created)
	assert.Equal(t, 1, result.Excluded)
	require.Len(t, result.Details, 1)
	assert.Equal(t, reasonSlowSkip, result.Details[0].Reason)
	_, err = svc.QueueBatch(context.Background(), BatchFilter{})
	require.NoError(t, err)
	assert.Equal(t, 1, created)
}

// A batch over a scope decides which hosts it skips in one read, and lists the
// rest without them, so a flag that changes in between cannot count a host twice.
func TestQueueBatch_ScopeSkipsAreDecidedOnce(t *testing.T) {
	const network = "192.0.2.0/24"
	for _, filter := range []BatchFilter{
		{NetworkCIDR: network, ExcludeSlow: true},
		{NetworkCIDR: network, Source: db.ScanSourceScheduled},
		{NetworkCIDR: network},
	} {
		excluded, vacated, eligible := uuid.New(), uuid.New(), hostUp("192.0.2.12")
		svc := newTestService(false, false)
		svc.scanRepo = &mockSmartScanRepo{createScanFn: (&fakeScanJobs{}).createScan}
		svc.dispatcher = stubEnqueuer{}
		repo := &mockSmartHostRepo{
			batchSkipsFn: func(f db.HostFilters) ([]db.BatchSkip, error) {
				assert.Equal(t, "up", f.Status)
				assert.Equal(t, network, f.Network)
				assert.Equal(t, filter.ExcludeSlow, f.ExcludeSlow)
				assert.Equal(t, filter.Source == db.ScanSourceScheduled, f.ScheduledScan)
				return []db.BatchSkip{{HostID: excluded}, {HostID: vacated, Vacated: true}}, nil
			},
			listHostsFn: func(_ context.Context, f *db.HostFilters, _, limit int) ([]*db.Host, int64, error) {
				assert.Equal(t, maxBatchHostsQuery, limit)
				assert.Equal(t, &db.HostFilters{
					Status: "up", Network: network, ExcludeIDs: []uuid.UUID{excluded, vacated},
				}, f)
				return []*db.Host{eligible}, 1, nil
			},
		}
		svc.hostRepo = repo
		result, err := svc.QueueBatch(context.Background(), filter)
		require.NoError(t, err)
		assert.Equal(t, 1, result.Queued)
		assert.Equal(t, 2, result.Skipped)
		assert.Equal(t, 1, result.Excluded)
		assert.Equal(t, 1, result.Vacated)
		assert.Contains(t, result.Details, BatchDetailEntry{
			HostID: vacated.String(), Stage: stageSkip, Reason: reasonHostVacated,
		})

		repo.batchSkipsFn = func(db.HostFilters) ([]db.BatchSkip, error) { return nil, context.Canceled }
		_, err = svc.QueueBatch(context.Background(), filter)
		require.ErrorIs(t, err, context.Canceled)
	}
}
