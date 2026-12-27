//go:build integration

package db

import (
	"context"
	"database/sql"
	"testing"
	"time"

	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDeleteNetworkPreservesScanHistoryAndDisablesSchedules(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	networkID, hostID, scanID := uuid.New(), uuid.New(), uuid.New()
	queuedID := uuid.New()
	scanSchedule, discoverySchedule, unrelatedSchedule := uuid.New(), uuid.New(), uuid.New()
	name := "delete-network-" + networkID.String()
	ipPrefix := "2001:db8:" + networkID.String()[:4] + ":" + networkID.String()[4:8]
	t.Cleanup(func() {
		for _, id := range []uuid.UUID{scanSchedule, discoverySchedule, unrelatedSchedule} {
			_, err := database.ExecContext(ctx, `DELETE FROM scheduled_jobs WHERE id = $1`, id)
			assert.NoError(t, err)
		}
		_, err := database.ExecContext(ctx, `DELETE FROM scan_jobs WHERE id IN ($1, $2)`, scanID, queuedID)
		assert.NoError(t, err)
		_, err = database.ExecContext(ctx, `DELETE FROM hosts WHERE id = $1`, hostID)
		assert.NoError(t, err)
		_, err = database.ExecContext(ctx, `DELETE FROM networks WHERE id = $1`, networkID)
		assert.NoError(t, err)
	})
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := database.ExecContext(ctx, query, args...)
		require.NoError(t, err)
	}
	exec(`INSERT INTO networks (id, name, cidr) VALUES ($1, $2, $3)`, networkID, name, ipPrefix+"::/64")
	exec(`INSERT INTO hosts (id, ip_address) VALUES ($1, $2)`, hostID, ipPrefix+"::22")
	exec(`INSERT INTO scan_jobs (id, network_id, status, started_at, completed_at)
	      VALUES ($1, $2, 'completed', NOW(), NOW())`, scanID, networkID)
	exec(`INSERT INTO scan_jobs (id, network_id, status, queued_at) VALUES ($1, $2, 'pending', NOW())`,
		queuedID, networkID)
	exec(`INSERT INTO port_scans (job_id, host_id, port, state) VALUES ($1, $2, 22, 'open')`, scanID, hostID)
	const insertSchedule = `INSERT INTO scheduled_jobs (id, name, type, cron_expression, config, next_run, run_count)
	                         VALUES ($1, $2, $3, '0 * * * *', $4::jsonb, NOW() + interval '1 hour', 3)`
	networkConfig := `{"network_id":"` + networkID.String() + `"}`
	exec(insertSchedule, scanSchedule, name+"-scan", "scan", networkConfig)
	exec(insertSchedule, discoverySchedule, name+"-discovery", "discovery", networkConfig)
	exec(insertSchedule, unrelatedSchedule, name+"-unrelated", "scan", `{"networks":["192.0.2.0/24"]}`)

	require.NoError(t, NewNetworkRepository(database).DeleteNetwork(ctx, networkID))
	scanRepo := NewScanRepository(database)
	queued, err := scanRepo.GetScan(ctx, queuedID)
	require.NoError(t, err)
	assert.Equal(t, ScanJobStatusFailed, queued.Status)
	require.NotNil(t, queued.ErrorMessage)
	assert.Equal(t, "network was deleted", *queued.ErrorMessage)
	assert.True(t, apierrors.IsConflict(scanRepo.StartScan(ctx, queuedID)))
	// A run still finishing after deletion can record its outcome but cannot
	// restore the next run time of the now-disabled schedule.
	require.NoError(t, NewSchedulerRepository(database).UpdateScheduledJobRun(ctx, scanSchedule, ScheduledJobRun{
		LastRun: time.Now(), NextRun: time.Now().Add(time.Hour), Status: ScheduledRunSuccess,
	}))

	host, err := NewHostRepository(database).GetHost(ctx, hostID)
	require.NoError(t, err)
	assert.Equal(t, 1, host.ScanCount)
	assert.Equal(t, 1, host.OpenPorts)
	if assert.Len(t, host.Ports, 1) {
		assert.Equal(t, 22, host.Ports[0].Port)
	}
	var linkedNetwork uuid.NullUUID
	err = database.QueryRowContext(ctx, `SELECT network_id FROM scan_jobs WHERE id = $1`, scanID).Scan(&linkedNetwork)
	if assert.NoError(t, err) {
		assert.False(t, linkedNetwork.Valid)
	}
	for _, id := range []uuid.UUID{scanSchedule, discoverySchedule, unrelatedSchedule} {
		var enabled bool
		var nextRun sql.NullTime
		var runCount int
		err = database.QueryRowContext(ctx,
			`SELECT enabled, next_run, run_count FROM scheduled_jobs WHERE id = $1`, id).
			Scan(&enabled, &nextRun, &runCount)
		require.NoError(t, err)
		assert.Equal(t, id == unrelatedSchedule, enabled)
		assert.Equal(t, id == unrelatedSchedule, nextRun.Valid)
		if id == scanSchedule {
			assert.Equal(t, 4, runCount)
		} else {
			assert.Equal(t, 3, runCount)
		}
	}
}
