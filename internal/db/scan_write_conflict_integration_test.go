//go:build integration

package db

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	scanWriteMAC      = "02:00:00:00:00:10"
	scanWriteKnownMAC = "02:00:00:00:00:11"

	recordKnownMAC = `INSERT INTO host_known_macs (host_id, mac_address)
		SELECT id, '` + scanWriteKnownMAC + `' FROM hosts WHERE id = $1`
)

// scanWrite is a status write of a scan. The host starts with the opposite status.
type scanWrite struct {
	from, to string
	seenMAC  string
	noMAC    bool // the host has no MAC address stored
}

func (w scanWrite) run(ctx context.Context, repo *HostRepository, ip IPAddr) error {
	if w.to == HostStatusDown {
		return repo.MarkDownForScan(ctx, ip)
	}
	_, err := repo.UpsertForScan(ctx, ip, w.to, "", w.seenMAC, time.Now())
	return err
}

// migratedTestDB returns a private database with the current schema. With
// before set, it is upgraded from the schema before that migration, and seed
// runs on the old schema.
func migratedTestDB(t *testing.T, before string, seed func(*DB)) *DB {
	t.Helper()
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := t.Context()
	database, cleanup, err := setupCleanMigrationDatabase(ctx, testDBConfig(), t)
	require.NoError(t, err)
	t.Cleanup(cleanup)
	var migrator interface{ Up(context.Context) error } = NewMigrator(database.DB)
	if before != "" {
		migrator = applyMigrationsBefore(ctx, t, database, before)
		seed(database)
	}
	require.NoError(t, migrator.Up(ctx))
	database.SetMaxOpenConns(3) // discovery, the scan and the check for the lock
	return database
}

func seedScanHost(t *testing.T, database *DB, status string, noMAC bool) (uuid.UUID, IPAddr) {
	t.Helper()
	id := uuid.New()
	ip := "2001:db8:" + id.String()[:4] + ":" + id.String()[4:8] + "::90"
	mac := any(scanWriteMAC)
	if noMAC {
		mac = nil
	}
	_, err := database.ExecContext(t.Context(),
		`INSERT INTO hosts (id, ip_address, status, mac_address) VALUES ($1, $2, $3, $4)`, id, ip, status, mac)
	require.NoError(t, err)
	return id, IPAddr{IP: net.ParseIP(ip)}
}

func hostRow(t *testing.T, database *DB, id uuid.UUID) string {
	t.Helper()
	var row string
	require.NoError(t, database.QueryRowContext(t.Context(),
		`SELECT to_jsonb(h)::text FROM hosts h WHERE id = $1`, id).Scan(&row))
	return row
}

func requireScanOutcome(
	t *testing.T, database *DB, id uuid.UUID, w scanWrite, err error, written bool, before string,
) {
	t.Helper()
	if written {
		require.NoError(t, err)
		var status string
		require.NoError(t, database.QueryRowContext(t.Context(),
			`SELECT status FROM hosts WHERE id = $1`, id).Scan(&status))
		assert.Equal(t, w.to, status)
		return
	}
	if w.to == HostStatusUp {
		require.ErrorIs(t, err, ErrHostHeld)
	} else {
		require.NoError(t, err)
	}
	assert.JSONEq(t, before, hostRow(t, database, id), "a held host must be left alone")
}

// waitingScanWrite runs w while another transaction holds the host with
// changes, and ends that transaction only once PostgreSQL reports the write as
// blocked by it.
func waitingScanWrite(
	t *testing.T, database *DB, id uuid.UUID, ip IPAddr, w scanWrite, changes []string, commit bool,
) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	discovery, err := database.BeginTx(ctx)
	require.NoError(t, err)
	defer func() { _ = discovery.Rollback() }()
	var pid int
	require.NoError(t, discovery.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&pid))
	_, err = discovery.ExecContext(ctx, `SELECT id FROM hosts WHERE id = $1 FOR UPDATE`, id)
	require.NoError(t, err)
	for _, change := range changes {
		_, err = discovery.ExecContext(ctx, change, id)
		require.NoError(t, err)
	}

	done := make(chan error, 1)
	go func() { done <- w.run(ctx, NewHostRepository(database), ip) }()
	require.Eventually(t, func() bool {
		var waiting bool
		err := database.QueryRowContext(ctx, `
			SELECT EXISTS (SELECT 1 FROM pg_stat_activity
				WHERE $1 = ANY(pg_blocking_pids(pid)) AND query ~ 'scan_(write|sighting)_owner')`,
			pid).Scan(&waiting)
		return err == nil && waiting
	}, 10*time.Second, 5*time.Millisecond, "the scan write must wait for discovery")

	if commit {
		require.NoError(t, discovery.Commit())
	} else {
		require.NoError(t, discovery.Rollback())
	}
	return <-done
}

// Discovery records a MAC conflict without changing the host row or its
// address. A scan write that waited for it must still see the conflict (#2040).
func TestScanWrites_WaitForMACConflict(t *testing.T) {
	writes := map[string]scanWrite{
		"up without MAC":   {from: HostStatusDown, to: HostStatusUp},
		"up, unknown MAC":  {from: HostStatusDown, to: HostStatusUp, seenMAC: "02:00:00:00:00:01"},
		"up, host no MAC":  {from: HostStatusDown, to: HostStatusUp, noMAC: true},
		"down":             {from: HostStatusUp, to: HostStatusDown},
		"down, host noMAC": {from: HostStatusUp, to: HostStatusDown, noMAC: true},
	}
	for schema, before := range map[string]string{"fresh": "", "upgraded": "090"} {
		t.Run(schema, func(t *testing.T) {
			// On an upgrade, the first host of each write is from the old schema.
			type host struct {
				id uuid.UUID
				ip IPAddr
			}
			old := map[string]host{}
			database := migratedTestDB(t, before, func(database *DB) {
				for name, w := range writes {
					id, ip := seedScanHost(t, database, w.from, w.noMAC)
					_, err := database.ExecContext(t.Context(), recordProbeConflict, id)
					require.NoError(t, err)
					old[name] = host{id, ip}
				}
			})
			for name, w := range writes {
				t.Run(name+"/committed before", func(t *testing.T) {
					h, seeded := old[name]
					if !seeded {
						h.id, h.ip = seedScanHost(t, database, w.from, w.noMAC)
						_, err := database.ExecContext(t.Context(), recordProbeConflict, h.id)
						require.NoError(t, err)
					}
					row := hostRow(t, database, h.id)
					err := w.run(t.Context(), NewHostRepository(database), h.ip)
					requireScanOutcome(t, database, h.id, w, err, false, row)
				})
				for outcome, commit := range map[string]bool{"committed": true, "rolled back": false} {
					t.Run(name+"/"+outcome, func(t *testing.T) {
						id, ip := seedScanHost(t, database, w.from, w.noMAC)
						row := hostRow(t, database, id)
						err := waitingScanWrite(t, database, id, ip, w, []string{recordProbeConflict}, commit)
						// An unknown MAC is that of another device, also without a conflict.
						requireScanOutcome(t, database, id, w, err, !commit && w.seenMAC == "", row)
					})
				}
			}
		})
	}
}

// The exceptions to the conflict check go by what is stored after the wait too.
func TestScanWrites_ConflictExceptionsAfterWait(t *testing.T) {
	database := migratedTestDB(t, "", nil)
	up := scanWrite{from: HostStatusDown, to: HostStatusUp}
	upOwn := scanWrite{from: HostStatusDown, to: HostStatusUp, seenMAC: scanWriteMAC}
	upKnown := scanWrite{from: HostStatusDown, to: HostStatusUp, seenMAC: scanWriteKnownMAC}
	down := scanWrite{from: HostStatusUp, to: HostStatusDown}
	const (
		makeVIP       = `UPDATE hosts SET is_vip = TRUE WHERE id = $1`
		endVIP        = `UPDATE hosts SET is_vip = FALSE WHERE id = $1`
		clearConflict = `DELETE FROM host_mac_conflicts WHERE host_id = $1`
		dropMACs      = `DELETE FROM host_known_macs WHERE host_id = $1`
	)
	for name, tc := range map[string]struct {
		write   scanWrite
		setup   []string
		changes []string
		written bool
	}{
		"own MAC":                 {upOwn, nil, []string{recordProbeConflict}, true},
		"known MAC":               {upKnown, []string{recordKnownMAC}, []string{recordProbeConflict}, true},
		"MAC became known":        {upKnown, []string{recordProbeConflict}, []string{recordKnownMAC}, true},
		"MAC forgotten":           {upKnown, []string{recordProbeConflict, recordKnownMAC}, []string{dropMACs}, false},
		"up, floating":            {up, []string{makeVIP}, []string{recordProbeConflict}, true},
		"down, floating":          {down, []string{makeVIP}, []string{recordProbeConflict}, true},
		"up, became floating":     {up, []string{recordProbeConflict}, []string{makeVIP}, true},
		"down, became floating":   {down, []string{recordProbeConflict}, []string{makeVIP}, true},
		"up, no longer floating":  {up, []string{makeVIP, recordProbeConflict}, []string{endVIP}, false},
		"down, not floating now":  {down, []string{makeVIP, recordProbeConflict}, []string{endVIP}, false},
		"up, conflict resolved":   {up, []string{recordProbeConflict}, []string{clearConflict}, true},
		"down, conflict resolved": {down, []string{recordProbeConflict}, []string{clearConflict}, true},
	} {
		t.Run(name, func(t *testing.T) {
			id, ip := seedScanHost(t, database, tc.write.from, false)
			for _, stmt := range tc.setup {
				_, err := database.ExecContext(t.Context(), stmt, id)
				require.NoError(t, err)
			}
			err := waitingScanWrite(t, database, id, ip, tc.write, tc.changes, true)
			if tc.written {
				requireScanOutcome(t, database, id, tc.write, err, true, "")
				return
			}
			// The other transaction changed the row itself, so check the status only.
			if tc.write.to == HostStatusUp {
				require.ErrorIs(t, err, ErrHostHeld)
			} else {
				require.NoError(t, err)
			}
			var status string
			require.NoError(t, database.QueryRowContext(t.Context(),
				`SELECT status FROM hosts WHERE id = $1`, id).Scan(&status))
			assert.Equal(t, tc.write.from, status)
		})
	}
}
