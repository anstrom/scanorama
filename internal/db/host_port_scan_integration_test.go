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
	f := newMigratedRetentionFixture(t)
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
	assert.True(t, at.Equal(later), "a scan of unknown time")
	assert.Equal(t, 1000, *ports)

	// The stored host still scans into the model.
	host, err := repo.GetByIP(f.ctx, IPAddr{IP: []byte{192, 0, 2, 1}})
	require.NoError(t, err)
	require.NotNil(t, host.LastPortScanPorts)
	assert.Equal(t, 1000, *host.LastPortScanPorts)
}

func TestRecordPortScan_SurvivesMerge(t *testing.T) {
	t.Parallel()
	f := newMigratedRetentionFixture(t)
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
