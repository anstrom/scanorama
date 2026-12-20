package services

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	apierrors "github.com/anstrom/scanorama/internal/errors"
)

// retiredUpHost returns a host record that was retired but kept an up status
// and every knowledge gap, so only retirement can keep it from a scan.
func retiredUpHost(ip string) *db.Host {
	host := hostUp(ip)
	host.Hostname = nil
	host.DeviceType = nil
	host.KnowledgeScore = 0
	retired := time.Now().Add(-time.Hour)
	host.RetiredAt = &retired
	return host
}

// noSideEffectsService returns a service whose every probe of the host's
// address or scan path fails the test.
func noSideEffectsService(t *testing.T, host *db.Host) *SmartScanService {
	t.Helper()
	fail := func(what string) { t.Fatalf("retired host %s: unexpected %s", host.ID, what) }
	return &SmartScanService{
		hostRepo: &mockSmartHostRepo{
			getHostFn: func(_ context.Context, id uuid.UUID) (*db.Host, error) {
				require.Equal(t, host.ID, id)
				return host, nil
			},
		},
		scanRepo: &mockSmartScanRepo{
			createScanFn: func(context.Context, db.CreateScanInput) (*db.Scan, error) {
				fail("scan creation")
				return nil, nil
			},
			startScanFn: func(context.Context, uuid.UUID) error { fail("scan start"); return nil },
		},
		logger: discardLogger(),
		hasOpenPortsFn: func(context.Context, uuid.UUID) (bool, error) {
			fail("open-port check")
			return false, nil
		},
		hasServicesFn: func(context.Context, uuid.UUID) (bool, error) {
			fail("service check")
			return false, nil
		},
		exclusionsFn: func(_ context.Context, targets []string) (db.ExclusionList, error) {
			assert.NotContains(t, targets, host.IPAddress.String(), "former address looked up")
			return nil, nil
		},
		stageTakenFn: func(context.Context, string, time.Time) (bool, error) {
			fail("stage history check")
			return false, nil
		},
		inFlightFn: func(context.Context, string) (bool, error) {
			fail("in-flight check")
			return false, nil
		},
		failUnqueuedFn: func(context.Context, uuid.UUID) error { fail("unqueued marking"); return nil },
	}
}

func TestEvaluateHostByID_RetiredHostGetsNoStage(t *testing.T) {
	host := retiredUpHost("10.0.2.10")
	svc := noSideEffectsService(t, host)

	stage, err := svc.EvaluateHostByID(context.Background(), host.ID)
	require.NoError(t, err)
	assert.Equal(t, stageSkip, stage.Stage)
	assert.Equal(t, reasonHostRetired, stage.Reason)
	assert.Empty(t, stage.ScanType)
	assert.Empty(t, stage.Ports)
}

func TestSkipReason_RetirementWinsOverOtherReasons(t *testing.T) {
	host := retiredUpHost("10.0.2.11")
	host.IgnoreScanning = true
	excluded := db.ParseExclusionList([]string{"10.0.2.0/24"})

	assert.Equal(t, reasonHostRetired, skipReason(host, excluded))

	host.RetiredAt = nil
	assert.Equal(t, reasonHostIgnored, skipReason(host, excluded), "a current host keeps its reason")
}

func TestQueueSmartScan_RetiredHostIsConflict(t *testing.T) {
	host := retiredUpHost("10.0.2.12")
	svc := noSideEffectsService(t, host)

	scanID, err := svc.QueueSmartScan(context.Background(), host.ID)
	assert.Equal(t, uuid.Nil, scanID)
	require.Error(t, err)
	assert.True(t, apierrors.IsConflict(err), "want a conflict error, got %v", err)
	assert.Contains(t, err.Error(), reasonHostRetired)
}

func TestQueueIdentityEnrichment_RetiredHostIsConflict(t *testing.T) {
	host := retiredUpHost("10.0.2.13")
	svc := noSideEffectsService(t, host)

	scanID, err := svc.QueueIdentityEnrichment(context.Background(), host.ID)
	assert.Equal(t, uuid.Nil, scanID)
	require.Error(t, err)
	assert.True(t, apierrors.IsConflict(err), "want a conflict error, got %v", err)
	assert.Contains(t, err.Error(), reasonHostRetired)
}

func TestQueueBatch_ExplicitRetiredHostIsSkipped(t *testing.T) {
	retired := retiredUpHost("10.0.2.14")
	retired.ExcludeScheduledScans = true
	retired.SlowScan = true
	current := hostUp("10.0.2.15")
	current.DeviceType = nil // every filter below has a stage for it

	for _, filter := range []BatchFilter{
		{},
		{Stage: stageDeviceIdentification},
		{Source: db.ScanSourceScheduled, ExcludeSlow: true},
		{ScoreThreshold: AutoProgressDefaultThreshold},
	} {
		t.Run(filter.Stage+filter.Source, func(t *testing.T) {
			var targets []string
			svc := noSideEffectsService(t, retired)
			svc.hostRepo = &mockSmartHostRepo{
				getHostFn: func(_ context.Context, id uuid.UUID) (*db.Host, error) {
					if id == retired.ID {
						return retired, nil
					}
					return current, nil
				},
			}
			svc.scanRepo = &mockSmartScanRepo{
				createScanFn: func(_ context.Context, in db.CreateScanInput) (*db.Scan, error) {
					targets = append(targets, in.Targets...)
					return &db.Scan{ID: uuid.New()}, nil
				},
			}
			svc.dispatcher = stubEnqueuer{}
			svc.hasOpenPortsFn = func(context.Context, uuid.UUID) (bool, error) { return false, nil }
			svc.hasServicesFn = func(context.Context, uuid.UUID) (bool, error) { return false, nil }
			svc.stageTakenFn = nil
			svc.inFlightFn = func(_ context.Context, name string) (bool, error) {
				assert.NotContains(t, name, retired.IPAddress.String())
				return false, nil
			}

			filter.HostIDs = []uuid.UUID{retired.ID, current.ID}
			filter.Limit = 10
			result, err := svc.QueueBatch(context.Background(), filter)
			require.NoError(t, err)

			assert.Equal(t, []string{current.IPAddress.String()}, targets)
			assert.Equal(t, 1, result.Queued)
			assert.Equal(t, 1, result.Skipped)
			assert.Zero(t, result.Excluded, "retirement is not a network exclusion")
			require.NotEmpty(t, result.Details)
			assert.Equal(t, BatchDetailEntry{
				HostID: retired.ID.String(), Stage: stageSkip, Reason: reasonHostRetired,
			}, result.Details[0])
		})
	}
}

func TestReEvaluateHosts_DoesNotAutoQueueRetiredHost(t *testing.T) {
	host := retiredUpHost("10.0.2.16")
	svc := noSideEffectsService(t, host)
	svc.WithAutoProgression(AutoProgressDefaultThreshold, 0, 0)

	// smartRepo is nil: reaching the loop guard would panic as well.
	svc.ReEvaluateHosts(nil, []uuid.UUID{host.ID})
}

func TestStoredPrefixIsNotATarget(t *testing.T) {
	host := hostUp("192.0.2.10")
	host.IPAddress = db.IPAddr{}
	host.StoredIP = "192.0.2.10/28"
	svc := noSideEffectsService(t, host)
	stage, err := svc.EvaluateHostByID(t.Context(), host.ID)
	require.NoError(t, err)
	assert.Equal(t, stageSkip, stage.Stage)
	assert.Equal(t, reasonHostPrefix, stage.Reason)
	_, err = svc.QueueSmartScan(t.Context(), host.ID)
	require.True(t, apierrors.IsConflict(err), "%v", err)
	_, err = svc.QueueIdentityEnrichment(t.Context(), host.ID)
	require.True(t, apierrors.IsConflict(err), "%v", err)
}
