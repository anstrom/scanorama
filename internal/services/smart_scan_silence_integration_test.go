//go:build integration

package services

import (
	"context"
	"fmt"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Ullaakut/nmap/v4"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/nmapexec"
	"github.com/anstrom/scanorama/internal/scanning"
)

func TestSmartRunEndsAfterSilentPortSweep(t *testing.T) {
	inv := newStoredInventory(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const address = "192.0.2.79"
	host := inv.host(address)
	inv.port(host, db.PortStateOpen, time.Now())
	inv.exec(`UPDATE hosts SET custom_name='fixture', device_type='server', device_type_source='manual',
		os_name='Linux', os_source='manual' WHERE id=$1`, host)
	inv.exec("UPDATE port_scans SET service_name='ssh', service_method='probed' WHERE host_id=$1", host)
	dispatch := refreshDispatcher{db.NewScanRepository(inv.db), make(chan uuid.UUID, 1)}
	smart := NewSmartScanService(inv.db, nil, dispatch, discardLogger())
	svc := NewSmartRunService(inv.db, smart, dispatch.repo.StopScan)
	svc.probeSilence = func(_ context.Context, ip net.IP) (bool, error) {
		assert.Equal(t, address, ip.String())
		return true, nil
	}
	require.NoError(t, svc.Bind(ctx))
	defer svc.Shutdown(ctx)

	hook := make(chan struct{}, 1)
	scanning.SetPostScanHook(func(database *db.DB, _ []uuid.UUID, _ *uuid.UUID) {
		if database == inv.db {
			hook <- struct{}{}
		}
	})
	t.Cleanup(func() { scanning.SetPostScanHook(nil) })

	stubFilteredSweep(t, address, "no-response")
	executeSmartRunPortJob(t, ctx, svc, dispatch, host)
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		final, err := svc.Latest(ctx, host)
		require.NoError(c, err)
		require.Equal(c, db.RunDone, final.State)
		assert.Equal(c, db.RunDone, final.Stages[0].State)
		assert.Equal(c, "The host did not answer. It may be off or asleep.", final.Stages[0].Result)
		assert.Empty(c, final.EndReason)
		for _, step := range final.Stages[1:] {
			assert.Equal(c, runNotStarted, step.State)
		}
		assert.Empty(c, final.Changes)
		assert.Empty(c, final.Unchanged)
	}, 3*time.Second, 50*time.Millisecond)
	rows, _, err := dispatch.repo.ListScanRows(ctx, &db.ScanRowFilters{Kind: db.ScanKindSmart}, 0, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, db.ScanJobStatusCompleted, rows[0].Status)
	assert.Equal(t, 0, *rows[0].HostsUp, "the list says that there was no answer")
	assert.Empty(t, dispatch.queued)
	require.Never(t, func() bool { return len(hook) > 0 }, 100*time.Millisecond, 10*time.Millisecond)
	got, err := inv.hosts.GetHost(ctx, host)
	require.NoError(t, err)
	assert.Equal(t, db.HostStatusUp, got.Status)
	require.NotNil(t, got.CustomName)
	assert.Equal(t, "fixture", *got.CustomName)
	require.NotNil(t, got.DeviceType)
	assert.Equal(t, "server", *got.DeviceType)
	var osName string
	require.NoError(t, inv.db.GetContext(ctx, &osName, "SELECT os_name FROM hosts WHERE id=$1", host))
	assert.Equal(t, "Linux", osName)
	assert.Contains(t, got.OpenPortKeys, "8899/tcp")
	_, _, _, facts, err := svc.readOnce(ctx, host, nil)
	require.NoError(t, err)
	assert.Equal(t, "ssh", facts.servicesByPort[portKey{storedPort, db.ProtocolTCP}])
}

func TestSmartRunKeepsGoingAfterTargetFirewallReply(t *testing.T) {
	inv := newStoredInventory(t)
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	const address = "192.0.2.81"
	host := inv.host(address)
	inv.port(host, db.PortStateOpen, time.Now())
	dispatch := refreshDispatcher{db.NewScanRepository(inv.db), make(chan uuid.UUID, 1)}
	smart := NewSmartScanService(inv.db, nil, dispatch, discardLogger())
	svc := NewSmartRunService(inv.db, smart, dispatch.repo.StopScan)
	var probed atomic.Bool
	svc.probeSilence = func(context.Context, net.IP) (bool, error) {
		probed.Store(true)
		return true, nil
	}
	require.NoError(t, svc.Bind(ctx))
	defer svc.Shutdown(ctx)

	stubFilteredSweep(t, address, "admin-prohibited")
	portJob := executeSmartRunPortJob(t, ctx, svc, dispatch, host)
	var state string
	require.NoError(t, inv.db.GetContext(ctx, &state,
		"SELECT state FROM port_scans WHERE job_id=$1 AND port=$2", portJob, storedPort))
	assert.Equal(t, db.PortStateFiltered, state)
	got, err := inv.hosts.GetHost(ctx, host)
	require.NoError(t, err)
	assert.NotContains(t, got.OpenPortKeys, fmt.Sprintf("%d/tcp", storedPort))

	following := nextRunJob(t, ctx, dispatch)
	scan, err := dispatch.repo.GetScan(ctx, following)
	require.NoError(t, err)
	require.NotNil(t, scan.RunOptions)
	assert.Equal(t, db.StageIdentity, scan.RunOptions.SmartRunStage)
	assert.False(t, probed.Load())
}

func stubFilteredSweep(t *testing.T, address, stateReason string) {
	t.Helper()
	nmapexec.SetForTest(t, func(context.Context, string, ...nmap.Option) (*nmapexec.Report, []string, error) {
		report, err := nmapexec.Parse(fmt.Appendf(nil, `<nmaprun><host><status state="up" reason="user-set"/>
		  <address addr="%s" addrtype="ipv4"/>
		  <ports><port protocol="tcp" portid="%d"><state state="filtered" reason="%s"/></port></ports>
		  </host><runstats><finished exit="success"/><hosts up="1" down="0" total="1"/></runstats></nmaprun>`,
			address, storedPort, stateReason))
		return report, nil, err
	})
}

func executeSmartRunPortJob(
	t *testing.T, ctx context.Context, svc *SmartRunService, dispatch refreshDispatcher, host uuid.UUID,
) uuid.UUID {
	t.Helper()
	_, err := svc.Start(ctx, host)
	require.NoError(t, err)
	job := nextRunJob(t, ctx, dispatch)
	worker := NewScanDispatcher(dispatch.repo, &fakeJobQueue{}, svc.smart.database, discardLogger())
	scan, err := dispatch.repo.GetScan(ctx, job)
	require.NoError(t, err)
	require.NoError(t, worker.buildJob(scan).Execute(ctx))
	return job
}

func TestSmartRunChecksPresenceOnceOnFirstSuccessfulSilentStage(t *testing.T) {
	const (
		silentPorts   = `{"Answered":false}`
		repliedPorts  = `{"Answered":true}`
		timedOutPorts = `{"TimedOut":true}`
	)
	for _, tc := range []struct {
		name, firstTally   string
		probeErr           error
		firstFails, silent bool
		wantProbeStage     string
	}{
		{name: "presence reply continues to the end", firstTally: silentPorts, wantProbeStage: db.StagePorts},
		{name: "presence failure continues", firstTally: silentPorts, probeErr: assert.AnError,
			wantProbeStage: db.StagePorts},
		{name: "goes silent after port reply", firstTally: repliedPorts, silent: true,
			wantProbeStage: db.StageServices},
		{name: "port scan timed out", firstTally: timedOutPorts, wantProbeStage: db.StageServices},
		{name: "port scan failed", firstTally: silentPorts, firstFails: true, wantProbeStage: db.StageServices},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inv := newStoredInventory(t)
			ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
			defer cancel()
			host := inv.host("192.0.2.80")
			inv.port(host, db.PortStateOpen, time.Now())
			dispatch := refreshDispatcher{db.NewScanRepository(inv.db), make(chan uuid.UUID, 1)}
			smart := NewSmartScanService(inv.db, nil, dispatch, discardLogger())
			svc := NewSmartRunService(inv.db, smart, dispatch.repo.StopScan)
			probed := make(chan string, 6)
			repo := db.NewSmartRunRepository(inv.db)
			var stage atomic.Value
			svc.probeSilence = func(context.Context, net.IP) (bool, error) {
				probed <- stage.Load().(string)
				return tc.silent, tc.probeErr
			}
			require.NoError(t, svc.Bind(ctx))
			defer svc.Shutdown(ctx)
			_, err := svc.Start(ctx, host)
			require.NoError(t, err)
			stages := []string{db.StagePorts, db.StageServices, db.StageIdentity, db.StageIdentify, db.StageOS}
			if tc.silent {
				stages = stages[:2]
			}
			for i, expected := range stages {
				job := nextRunJob(t, ctx, dispatch)
				scan, err := dispatch.repo.GetScan(ctx, job)
				require.NoError(t, err)
				require.NotNil(t, scan.RunOptions)
				require.Equal(t, expected, scan.RunOptions.SmartRunStage)
				stage.Store(expected)
				tally := silentPorts
				if i == 0 {
					tally = tc.firstTally
				}
				require.NoError(t, repo.RecordCheck(ctx, job, scanning.RunCheckPortCounts, tally))
				require.NoError(t, dispatch.repo.StartScan(ctx, job))
				if i == 0 && tc.firstFails {
					require.NoError(t, dispatch.repo.StopScan(ctx, job, "nmap missing"))
				} else {
					require.NoError(t, dispatch.repo.CompleteScan(ctx, job))
				}
			}
			require.EventuallyWithT(t, func(c *assert.CollectT) {
				final, err := svc.Latest(ctx, host)
				require.NoError(c, err)
				require.Equal(c, db.RunDone, final.State)
				if tc.silent {
					assert.Equal(c, db.RunDone, final.Stages[1].State)
					assert.Equal(c, "The host did not answer. It may be off or asleep.", final.Stages[1].Result)
					assert.Equal(c, runNotStarted, final.Stages[2].State)
				} else {
					assert.Equal(c, db.RunDone, final.Stages[len(final.Stages)-1].State)
				}
			}, 3*time.Second, 50*time.Millisecond)
			require.Len(t, probed, 1)
			assert.Equal(t, tc.wantProbeStage, <-probed)
			assert.Empty(t, dispatch.queued)
		})
	}
}
