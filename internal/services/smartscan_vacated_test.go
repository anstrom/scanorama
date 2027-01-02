package services

import (
	"context"
	"net"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	apierrors "github.com/anstrom/scanorama/internal/errors"
)

// hostVacated is an up host whose last known address, ip, another host holds.
func hostVacated(ip string) *db.Host {
	host := hostUp(ip)
	host.IPVacated = true
	return host
}

func TestQueueForVacatedHost_IsConflict(t *testing.T) {
	gone := hostVacated("192.0.2.11")
	gone.Status = hostStatusGone
	hosts := map[string]*db.Host{"up": hostVacated("192.0.2.10"), "gone": gone}

	for name, host := range hosts {
		jobs := &fakeScanJobs{}
		svc := newDedupeSvc(t, jobs, host)
		for action, queue := range map[string]func(context.Context, uuid.UUID) (uuid.UUID, error){
			"smart scan": func(ctx context.Context, id uuid.UUID) (uuid.UUID, error) {
				scan, _, err := svc.QueueSmartScan(ctx, id)
				return scan, err
			},
			"identity refresh": svc.QueueIdentityEnrichment,
		} {
			t.Run(name+" "+action, func(t *testing.T) {
				scanID, err := queue(context.Background(), host.ID)
				require.Error(t, err)
				assert.True(t, apierrors.IsConflict(err), "want a conflict error, got %v", err)
				assert.Contains(t, err.Error(), reasonHostVacated)
				assert.Equal(t, uuid.Nil, scanID)
				assert.Empty(t, jobs.queued())
			})
		}
	}
}

func TestQueueBatch_SkipsVacatedHosts(t *testing.T) {
	holder, vacated, other := hostUp("192.0.2.10"), hostVacated("192.0.2.10"), hostUp("192.0.2.12")
	hosts := []*db.Host{vacated, holder, other}
	ids := []uuid.UUID{vacated.ID, holder.ID, other.ID}

	for name, filter := range map[string]BatchFilter{
		"selected hosts":        {HostIDs: ids},
		"every host":            {},
		"one network":           {NetworkCIDR: "192.0.2.0/24"},
		"scheduled":             {Source: db.ScanSourceScheduled},
		"device identification": {Stage: stageDeviceIdentification, HostIDs: ids},
	} {
		t.Run(name, func(t *testing.T) {
			var targets []string
			owners := map[string]uuid.UUID{holder.IPAddress.String(): holder.ID, other.IPAddress.String(): other.ID}
			svc := newDedupeSvc(t, &fakeScanJobs{}, hosts...)
			for _, h := range hosts {
				h.DeviceType = strPtr("unknown")
			}
			svc.stageTakenFn = nil
			svc.hostRepo = &mockSmartHostRepo{
				getHostFn: svc.hostRepo.GetHost,
				listHostsFn: func(context.Context, *db.HostFilters, int, int) ([]*db.Host, int64, error) {
					return hosts, int64(len(hosts)), nil
				},
			}
			svc.scanRepo = &mockSmartScanRepo{
				createScanFn: func(_ context.Context, in db.CreateScanInput) (*db.Scan, error) {
					targets = append(targets, in.Targets...)
					assert.Equal(t, owners[in.Targets[0]], in.TargetHostIDs[in.Targets[0]])
					return &db.Scan{ID: uuid.New()}, nil
				},
			}

			result, err := svc.QueueBatch(context.Background(), filter)
			require.NoError(t, err)
			assert.Equal(t, []string{"192.0.2.10", "192.0.2.12"}, targets, "each current host is scanned once")
			assert.Equal(t, 2, result.Queued)
			assert.Equal(t, 1, result.Skipped)
			assert.Equal(t, 1, result.Vacated)
			assert.Zero(t, result.Excluded, "no exclusion covers the host")
			require.Len(t, result.Details, 3)
			assert.Equal(t, BatchDetailEntry{
				HostID: vacated.ID.String(), Stage: stageSkip, Reason: reasonHostVacated,
			}, result.Details[0])
		})
	}
}

// Another host holds the address whatever else covers the host, so that is the
// one reason it is counted under.
func TestQueueBatch_VacatedHostCountsOnce(t *testing.T) {
	host := hostVacated("192.0.2.10")
	host.SlowScan, host.ExcludeScheduledScans = true, true
	svc := newDedupeSvc(t, &fakeScanJobs{}, host)

	result, err := svc.QueueBatch(context.Background(), BatchFilter{
		HostIDs: []uuid.UUID{host.ID}, ExcludeSlow: true, Source: db.ScanSourceScheduled,
	})

	require.NoError(t, err)
	assert.Equal(t, &BatchResult{Skipped: 1, Vacated: 1, Details: []BatchDetailEntry{
		{HostID: host.ID.String(), Stage: stageSkip, Reason: reasonHostVacated},
	}}, result)
}

// A batch of selected hosts stops at its limit. The hosts after it are not
// looked at, whatever the reason they would be skipped for.
func TestQueueBatch_LimitLeavesLaterHostsOut(t *testing.T) {
	gone, slow, excluded := hostUp("192.0.2.20"), hostUp("192.0.2.21"), hostUp("192.0.2.22")
	gone.Status = hostStatusGone
	slow.SlowScan = true
	for name, later := range map[string]*db.Host{
		"vacated": hostVacated("192.0.2.10"), "gone": gone, "slow": slow, "excluded": excluded,
	} {
		t.Run(name, func(t *testing.T) {
			first := hostUp("192.0.2.12")
			svc := withExclusions(newDedupeSvc(t, &fakeScanJobs{}, first, later), "192.0.2.22/32")

			result, err := svc.QueueBatch(context.Background(), BatchFilter{
				HostIDs: []uuid.UUID{first.ID, later.ID}, Limit: 1, ExcludeSlow: true,
			})

			require.NoError(t, err)
			assert.Equal(t, 1, result.Queued)
			assert.Zero(t, result.Skipped)
			assert.Zero(t, result.Excluded)
			assert.Zero(t, result.Vacated)
			require.Len(t, result.Details, 1)
			assert.Equal(t, first.ID.String(), result.Details[0].HostID)
		})
	}
}

func TestReEvaluateHosts_DoesNotAutoQueueVacatedHosts(t *testing.T) {
	jobs := &fakeScanJobs{}
	vacated, other := hostVacated("192.0.2.10"), hostUp("192.0.2.12")
	svc := newDedupeSvc(t, jobs, vacated, other)
	svc.settingsRepo = &fakeSettingsReader{bools: map[string]bool{SettingAutoFullTCP: true}}
	svc.fullTCPTimingFn = func(context.Context, uuid.UUID) (db.HostFullTCPTiming, error) {
		return fastTiming(), nil
	}

	svc.ReEvaluateHosts(nil, []uuid.UUID{vacated.ID, other.ID}, nil)

	assert.Equal(t, []string{"Smart Scan: 192.0.2.12 [port_expansion]"}, jobs.queued(),
		"neither the next stage nor a full TCP scan runs for the host that left")
}

func TestEvaluateFullTCP_SkipsVacatedHost(t *testing.T) {
	svc := newTestService(true, true)
	svc.fullTCPTimingFn = func(context.Context, uuid.UUID) (db.HostFullTCPTiming, error) {
		return fastTiming(), nil
	}
	host := knownHost("192.0.2.10")
	plan := testPlan(t, svc, []*db.Host{host})
	require.Equal(t, stageFullTCP, plan.evaluateFullTCP(t.Context(), host, nil, db.ScanRequest{}).Stage)

	host.IPVacated = true
	stage := plan.evaluateFullTCP(t.Context(), host, nil, db.ScanRequest{})
	assert.Equal(t, stageSkip, stage.Stage)
	assert.Equal(t, reasonHostVacated, stage.Reason)
}

// A host found by discovery can lose its address while it is enriched.
func TestOnHostsDiscovered_SkipsHostVacatedDuringEnrichment(t *testing.T) {
	const ip = "192.0.2.10"
	host, jobs := hostUp(ip), &fakeScanJobs{}
	settings := &fakeSettingsReader{bools: map[string]bool{
		SettingAutoEnrichNewHosts: true, SettingAutoScanNewHosts: true,
	}}
	svc, _, _ := newPostDiscoveryTestSvc(map[string]*db.Host{ip: host}, settings, jobs)
	svc.tier0EnrichFn = func(context.Context, *db.DB, []*db.Host) { host.IPVacated = true }

	svc.OnHostsDiscovered(nil, []net.IP{net.ParseIP(ip)})

	assert.Empty(t, jobs.queued())
}
