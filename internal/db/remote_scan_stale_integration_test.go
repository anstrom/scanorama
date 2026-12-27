//go:build integration

package db

import (
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// remoteSeenAt is when the remote scan of these tests had its answer about a host.
var remoteSeenAt = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

// seedHostKnownAt stores a host with the given status whose times are all
// before remoteSeenAt, then applies changes (with the host's ID as $1).
func seedHostKnownAt(t *testing.T, database *DB, status string, changes ...string) (uuid.UUID, IPAddr) {
	t.Helper()
	id, ip := seedScanHost(t, database, status, true)
	queries := append([]string{`UPDATE hosts SET first_seen = '2026-01-01', last_seen = '2026-02-01',
		last_observed_at = '2026-02-01', status_changed_at = '2026-02-01' WHERE id = $1`}, changes...)
	for _, query := range queries {
		_, err := database.ExecContext(t.Context(), query, id)
		require.NoError(t, err)
	}
	return id, ip
}

// The report of a scan another machine ran can arrive long after the scan.
// It does not replace a status or ports stored since the scan, and a host the
// server has seen since is not marked down.
func TestRemoteScanWrite_LeavesWhatIsKnownMoreRecentlyThanTheScan(t *testing.T) {
	database := migratedTestDB(t, "", nil)
	const (
		seenLater     = `UPDATE hosts SET last_seen = '2026-03-02' WHERE id = $1`
		observedLater = `UPDATE hosts SET last_observed_at = '2026-03-02' WHERE id = $1`
		changedLater  = `UPDATE hosts SET status_changed_at = '2026-03-02' WHERE id = $1`
		scannedLater  = `UPDATE hosts SET last_port_scan_at = '2026-03-02', last_port_scan_ports = 3 WHERE id = $1`
		scannedBefore = `UPDATE hosts SET last_port_scan_at = '2026-02-01', last_port_scan_ports = 3 WHERE id = $1`
		missedLater   = `UPDATE hosts SET last_timeout_at = '2026-03-02', timeout_count = 3 WHERE id = $1`
		missedBefore  = `UPDATE hosts SET last_timeout_at = '2026-02-15', timeout_count = 3 WHERE id = $1`
	)
	for _, tc := range []struct {
		name     string
		from, to string
		change   string // what the server learned of the host
		written  bool
	}{
		{name: "nothing newer", from: HostStatusDown, to: HostStatusUp, written: true},
		{name: "ports scanned before the scan", from: HostStatusUp, to: HostStatusUp,
			change: scannedBefore, written: true},
		{name: "ports scanned after the scan", from: HostStatusUp, to: HostStatusUp, change: scannedLater},
		{name: "found down after the scan", from: HostStatusDown, to: HostStatusUp, change: changedLater},
		{name: "marked gone after the scan", from: HostStatusGone, to: HostStatusUp, change: changedLater},
		// Gone since before the scan, and discovery missed the host again after it.
		{name: "gone, and missed again after the scan", from: HostStatusGone, to: HostStatusUp, change: missedLater},
		{name: "gone, last missed before the scan", from: HostStatusGone, to: HostStatusUp,
			change: missedBefore, written: true},
		// Sightings between a scan and its report are ordinary: they hold nothing.
		{name: "seen after the scan", from: HostStatusUp, to: HostStatusUp, change: seenLater, written: true},
		{name: "observed after the scan", from: HostStatusUp, to: HostStatusUp,
			change: observedLater, written: true},
		// The first attempt to store a report set the status; the report is sent again.
		{name: "the same status set after the scan", from: HostStatusUp, to: HostStatusUp,
			change: changedLater, written: true},
		{name: "down, nothing newer", from: HostStatusUp, to: HostStatusDown, written: true},
		{name: "down, but seen after the scan", from: HostStatusUp, to: HostStatusDown, change: seenLater},
		{name: "down, but observed after the scan", from: HostStatusUp, to: HostStatusDown, change: observedLater},
		{name: "down, but found up after the scan", from: HostStatusUp, to: HostStatusDown, change: changedLater},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			var changes []string
			if tc.change != "" {
				changes = append(changes, tc.change)
			}
			id, ip := seedHostKnownAt(t, database, tc.from, changes...)
			repo := NewHostRepository(database)
			snapshot, err := repo.ScanSnapshot(ctx)
			require.NoError(t, err)
			before := hostRow(t, database, id)
			remote := repo.ForRemoteScan(snapshot, remoteSeenAt)

			if tc.to == HostStatusDown {
				err = remote.MarkDownForScan(ctx, ip)
			} else {
				_, err = remote.UpsertForScan(ctx, ip, tc.to, "", "", remoteSeenAt)
			}

			requireScanOutcome(t, database, id, scanWrite{from: tc.from, to: tc.to}, err, tc.written, before)
		})
	}
}

// A report stored after the server saw the host again does not take the
// host's last sighting back to the scan, and does not clear a miss that was
// counted since.
func TestRemoteScanWrite_KeepsALaterSightingAndALaterMiss(t *testing.T) {
	database := migratedTestDB(t, "", nil)
	ctx := t.Context()
	id, ip := seedHostKnownAt(t, database, HostStatusUp,
		`UPDATE hosts SET last_seen = '2026-03-02', timeout_count = 2, last_timeout_at = '2026-03-03' WHERE id = $1`)
	earlier, earlierIP := seedHostKnownAt(t, database, HostStatusUp,
		`UPDATE hosts SET timeout_count = 2, last_timeout_at = '2026-02-15' WHERE id = $1`)
	repo := NewHostRepository(database)
	snapshot, err := repo.ScanSnapshot(ctx)
	require.NoError(t, err)
	remote := repo.ForRemoteScan(snapshot, remoteSeenAt)

	_, err = remote.UpsertForScan(ctx, ip, HostStatusUp, "", "", remoteSeenAt)
	require.NoError(t, err)
	_, err = remote.UpsertForScan(ctx, earlierIP, HostStatusUp, "", "", remoteSeenAt)
	require.NoError(t, err)

	var lastSeen time.Time
	var misses int
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT last_seen, timeout_count FROM hosts WHERE id = $1`, id).Scan(&lastSeen, &misses))
	assert.True(t, lastSeen.Equal(time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)), "last seen %s", lastSeen)
	assert.Equal(t, 2, misses, "a miss after the scan stays counted")
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT last_seen, timeout_count FROM hosts WHERE id = $1`, earlier).Scan(&lastSeen, &misses))
	assert.True(t, lastSeen.Equal(remoteSeenAt), "last seen %s", lastSeen)
	assert.Zero(t, misses, "the scan saw the host after its misses")
}

// Storing a report is not a sighting: the host was last seen when the scan
// saw it, not when the report arrived.
func TestRemoteScanWrite_RecordsWhenTheScanSawTheHost(t *testing.T) {
	database := migratedTestDB(t, "", nil)
	ctx := t.Context()
	known, knownIP := seedHostKnownAt(t, database, HostStatusDown)
	newIP := IPAddr{IP: net.ParseIP("2001:db8:" + uuid.NewString()[:4] + "::91")}
	repo := NewHostRepository(database)
	snapshot, err := repo.ScanSnapshot(ctx)
	require.NoError(t, err)
	remote := repo.ForRemoteScan(snapshot, remoteSeenAt)

	_, err = remote.UpsertForScan(ctx, knownIP, HostStatusUp, "", "", remoteSeenAt)
	require.NoError(t, err)
	created, err := remote.UpsertForScan(ctx, newIP, HostStatusUp, "", "", remoteSeenAt)
	require.NoError(t, err)

	for name, id := range map[string]uuid.UUID{"a known host": known, "a new host": created.ID} {
		var lastSeen, observed time.Time
		require.NoError(t, database.QueryRowContext(ctx,
			`SELECT last_seen, last_observed_at FROM hosts WHERE id = $1`, id).Scan(&lastSeen, &observed), name)
		assert.True(t, lastSeen.Equal(remoteSeenAt), "%s was last seen at %s", name, lastSeen)
		assert.True(t, observed.Equal(remoteSeenAt), "%s was observed at %s", name, observed)
	}
}

// Without the time of the scan's answer nothing says how old the result is.
func TestRemoteScanWrite_HoldsAKnownHostWhenTheScanHasNoTime(t *testing.T) {
	database := migratedTestDB(t, "", nil)
	ctx := t.Context()
	id, ip := seedHostKnownAt(t, database, HostStatusDown)
	repo := NewHostRepository(database)
	snapshot, err := repo.ScanSnapshot(ctx)
	require.NoError(t, err)
	before := hostRow(t, database, id)

	_, err = repo.ForRemoteScan(snapshot, time.Time{}).UpsertForScan(ctx, ip, HostStatusUp, "", "", time.Time{})

	require.ErrorIs(t, err, ErrHostHeld)
	assert.JSONEq(t, before, hostRow(t, database, id))

	upID, upIP := seedHostKnownAt(t, database, HostStatusUp)
	snapshot, err = repo.ScanSnapshot(ctx)
	require.NoError(t, err)
	before = hostRow(t, database, upID)

	require.NoError(t, repo.ForRemoteScan(snapshot, time.Time{}).MarkDownForScan(ctx, upIP))

	assert.JSONEq(t, before, hostRow(t, database, upID), "a host is not marked down by a scan without a time")
}

// Unlike a remote report, a local result for the same owner can still
// contribute its observation and ports after a newer status change or miss.
func TestScanWrite_KeepsNewerState(t *testing.T) {
	database := migratedTestDB(t, "", nil)
	repo := NewHostRepository(database)
	// nmap reports whole seconds. A change a fraction of a second later
	// must still win, even when both times fall in the same second.
	answer := remoteSeenAt
	later := answer.Add(250 * time.Millisecond)
	earlier := answer.Add(-time.Minute)
	for _, tc := range []struct {
		name, status string
		changed      time.Time
		missed       *time.Time
		untimed      bool
	}{
		{"found down since", HostStatusDown, later, nil, false},
		{"marked gone since", HostStatusGone, later, &later, false},
		{"gone before, missed again since", HostStatusGone, earlier, &later, false},
		{"still up, missed since", HostStatusUp, earlier, &later, false},
		{"untimed, down", HostStatusDown, earlier, nil, true},
		{"untimed, gone", HostStatusGone, earlier, &earlier, true},
		{"untimed, still up with misses", HostStatusUp, earlier, &earlier, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			id, ip := seedHostKnownAt(t, database, tc.status)
			misses := 0
			if tc.missed != nil {
				misses = 2
			}
			_, err := database.ExecContext(ctx, `
				UPDATE hosts SET status_changed_at = $2, last_timeout_at = $3, timeout_count = $4
				WHERE id = $1`, id, tc.changed, tc.missed, misses)
			require.NoError(t, err)
			snapshot, err := repo.ScanSnapshot(ctx)
			require.NoError(t, err)
			scan := repo.ForScan(snapshot, id)
			probe, wantSeen := answer, answer
			if tc.untimed {
				probe = time.Time{}
				wantSeen = time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
			}
			host, err := scan.UpsertForScan(ctx, ip, HostStatusUp, "", "", probe)
			require.NoError(t, err)
			assert.Equal(t, id, host.ID)
			assert.Equal(t, tc.status, host.Status)
			assert.True(t, host.LastSeen.Equal(wantSeen), "last seen %s", host.LastSeen)

			stored, err := repo.GetHost(ctx, id)
			require.NoError(t, err)
			require.NotNil(t, stored.StatusChangedAt)
			assert.True(t, stored.StatusChangedAt.Equal(tc.changed))
			assert.Nil(t, stored.PreviousStatus)
			assert.Equal(t, misses, stored.TimeoutCount)
			var events int
			require.NoError(t, database.GetContext(ctx, &events,
				`SELECT COUNT(*) FROM host_status_events WHERE host_id = $1`, id))
			assert.Zero(t, events, "a late answer creates no status history")
		})
	}
}

func TestScanWrite_FreshAnswerEndsMisses(t *testing.T) {
	database := migratedTestDB(t, "", nil)
	ctx := t.Context()
	id, ip := seedHostKnownAt(t, database, HostStatusGone,
		`UPDATE hosts SET timeout_count = 3, last_timeout_at = '2026-02-28' WHERE id = $1`)
	repo := NewHostRepository(database)
	snapshot, err := repo.ScanSnapshot(ctx)
	require.NoError(t, err)
	host, err := repo.ForScan(snapshot, id).UpsertForScan(ctx, ip, HostStatusUp, "", "", remoteSeenAt)
	require.NoError(t, err)
	assert.Equal(t, HostStatusUp, host.Status)
	stored, err := repo.GetHost(ctx, id)
	require.NoError(t, err)
	assert.Zero(t, stored.TimeoutCount)
	assert.True(t, stored.LastSeen.Equal(remoteSeenAt))
	require.NotNil(t, stored.PreviousStatus)
	assert.Equal(t, HostStatusGone, *stored.PreviousStatus)
	var events int
	require.NoError(t, database.GetContext(ctx, &events, `
		SELECT COUNT(*) FROM host_status_events WHERE host_id = $1 AND from_status = 'gone' AND to_status = 'up'`, id))
	assert.Equal(t, 1, events)
}

// Writing ports is never a sighting, regardless of where the scan ran.
func TestScanPorts_DoNotMoveLastSeen(t *testing.T) {
	database := migratedTestDB(t, "", nil)
	for _, tc := range []struct {
		name   string
		source any
	}{
		{"a report another machine sent", ScanSourceRemote},
		{"a scan started through the API", ScanSourceAPI},
		{"a scan without a source", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			id, _ := seedHostKnownAt(t, database, HostStatusUp)
			jobID := uuid.New()
			_, err := database.ExecContext(ctx,
				`INSERT INTO scan_jobs (id, status, started_at, source) VALUES ($1, 'running', NOW(), $2)`,
				jobID, tc.source)
			require.NoError(t, err)

			_, err = database.ExecContext(ctx,
				`INSERT INTO port_scans (job_id, host_id, port, state) VALUES ($1, $2, 22, 'open')`, jobID, id)
			require.NoError(t, err)

			var moved bool
			require.NoError(t, database.QueryRowContext(ctx,
				`SELECT last_seen <> '2026-02-01' FROM hosts WHERE id = $1`, id).Scan(&moved))
			assert.False(t, moved)
		})
	}
}
