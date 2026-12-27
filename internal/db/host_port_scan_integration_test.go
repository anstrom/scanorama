//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// portScanOf reads what the host records about its last port scan.
func (f *retentionFixture) portScanOf(id uuid.UUID) (at *time.Time, ports *int) {
	f.t.Helper()
	require.NoError(f.t, f.db.QueryRowContext(f.ctx,
		`SELECT last_port_scan_at, last_port_scan_ports FROM hosts WHERE id = $1`, id).Scan(&at, &ports))
	return at, ports
}

func TestRecordPortScan_KeepsTheLatest(t *testing.T) {
	t.Parallel()
	f := newRetentionFixture(t).migrate()
	repo := NewHostRepository(f.db)
	id := f.host("192.0.2.1")
	later := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)

	at, ports := f.portScanOf(id)
	assert.Nil(t, at)
	assert.Nil(t, ports)

	require.NoError(t, repo.RecordPortScan(f.ctx, id, later, 1000))
	require.NoError(t, repo.RecordPortScan(f.ctx, id, later.Add(-time.Hour), 3))
	at, ports = f.portScanOf(id)
	assert.True(t, at.Equal(later), "an earlier scan stored late")
	assert.Equal(t, 1000, *ports)

	require.NoError(t, repo.RecordPortScan(f.ctx, id, time.Time{}, 22))
	at, ports = f.portScanOf(id)
	assert.WithinDuration(t, time.Now(), *at, time.Minute, "an unknown answer time counts as now")
	assert.Equal(t, 22, *ports)

	// The stored host still scans into the model.
	host, err := repo.GetByIP(f.ctx, IPAddr{IP: []byte{192, 0, 2, 1}})
	require.NoError(t, err)
	require.NotNil(t, host.LastPortScanPorts)
	assert.Equal(t, 22, *host.LastPortScanPorts)
}

func TestRecordPortScan_SurvivesMerge(t *testing.T) {
	t.Parallel()
	f := newRetentionFixture(t).migrate()
	repo := NewHostRepository(f.db)
	now := time.Now().UTC().Truncate(time.Second)

	for _, tt := range []struct {
		name            string
		target, source  time.Duration // age of the scan; 0 = never scanned
		wantAge         time.Duration
		wantPorts, last int
	}{
		{name: "source later", target: 2 * time.Hour, source: time.Hour, wantAge: time.Hour, wantPorts: 20, last: 1},
		{name: "target later", target: time.Hour, source: 2 * time.Hour, wantAge: time.Hour, wantPorts: 10, last: 2},
		{name: "only source", source: time.Hour, wantAge: time.Hour, wantPorts: 20, last: 3},
		{name: "only target", target: time.Hour, wantAge: time.Hour, wantPorts: 10, last: 4},
		{name: "neither", last: 5},
	} {
		t.Run(tt.name, func(t *testing.T) {
			target := f.host("192.0.2." + string(rune('0'+tt.last)))
			source := f.host("198.51.100." + string(rune('0'+tt.last)))
			if tt.target > 0 {
				require.NoError(t, repo.RecordPortScan(f.ctx, target, now.Add(-tt.target), 10))
			}
			if tt.source > 0 {
				require.NoError(t, repo.RecordPortScan(f.ctx, source, now.Add(-tt.source), 20))
			}

			_, err := repo.MergeHosts(f.ctx, target, source)
			require.NoError(t, err)

			at, ports := f.portScanOf(target)
			if tt.wantAge == 0 {
				assert.Nil(t, at)
				assert.Nil(t, ports)
				return
			}
			require.NotNil(t, at)
			assert.True(t, at.Equal(now.Add(-tt.wantAge)))
			assert.Equal(t, tt.wantPorts, *ports)
		})
	}
}

// TestMigration090_BackfillsLastPortScan upgrades a database whose history
// records port scans in each of the ways it can.
func TestMigration090_BackfillsLastPortScan(t *testing.T) {
	t.Parallel()
	f := newRetentionFixture(t)
	applyMigrationsBefore(f.ctx, t, f.db, "091")

	rowsAndTiming, timingOnly := f.host("192.0.2.1"), f.host("192.0.2.2")
	rowsOnly, retained := f.host("192.0.2.3"), f.host("192.0.2.4")
	retainedPort, never := f.host("192.0.2.5"), f.host("192.0.2.6")

	old := f.job("completed", 48, "")
	f.port(old, rowsAndTiming, 22, "open", "1")
	f.timing(old, rowsAndTiming, 500, 100)
	recent := f.job("completed", 24, "")
	f.port(recent, rowsAndTiming, 22, "open", "1")
	f.timing(recent, rowsAndTiming, 500, 1000)
	f.timing(recent, timingOnly, 500, 1000)
	f.port(recent, rowsOnly, 80, "open", "1")
	f.exec(`INSERT INTO retained_host_history (host_id, timing_job_id, timing_completed_at, duration_ms, port_count)
		VALUES ($1, gen_random_uuid(), NOW() - INTERVAL '90 days', 500, 65535)`, retained)
	f.exec(`INSERT INTO retained_port_states (host_id, port, protocol, id, state, scanned_at)
		VALUES ($1, 22, 'tcp', gen_random_uuid(), 'open', NOW() - INTERVAL '100 days')`, retainedPort)

	script, err := migrationFiles.ReadFile("091_host_last_port_scan.sql")
	require.NoError(t, err)
	f.exec(string(script))
	f.exec(string(script)) // applying it twice is harmless

	for _, tt := range []struct {
		name    string
		host    uuid.UUID
		daysAgo int
		ports   any
	}{
		{"port rows and a timing: the latest run", rowsAndTiming, 1, 1000},
		{"a timing alone", timingOnly, 1, 1000},
		{"port rows alone leave the count unknown", rowsOnly, 1, nil},
		{"retained timing", retained, 90, 65535},
		{"retained port state", retainedPort, 100, nil},
	} {
		at, ports := f.portScanOf(tt.host)
		require.NotNil(t, at, tt.name)
		assert.WithinDuration(t, time.Now().AddDate(0, 0, -tt.daysAgo), *at, time.Hour, tt.name)
		if tt.ports == nil {
			assert.Nil(t, ports, tt.name)
		} else {
			require.NotNil(t, ports, tt.name)
			assert.Equal(t, tt.ports, *ports, tt.name)
		}
	}
	at, _ := f.portScanOf(never)
	assert.Nil(t, at)
}
