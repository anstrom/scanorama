//go:build integration

package scanning

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/Ullaakut/nmap/v4"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/nmapexec"
)

// The fake runner changes ownership after the probe, before storage. Nmap
// supplies no per-host time. Neither a selected ID nor a previously seen
// host/address pair proves that the owner stayed throughout the scan.
func TestScanAddressChange(t *testing.T) {
	const ip = "10.48.206.1"
	for _, tc := range []struct {
		name, target            string
		selected, returns, down bool
	}{
		{"address", ip, false, false, false},
		{"selected", ip, true, false, false},
		{"CIDR with returning owner", "10.48.206.0/28", false, true, false},
		{"selected returning owner", ip, true, true, false},
		{"down", ip, false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			database := setupTestDB(t)
			ctx := t.Context()
			job := uuid.New()
			createScanJobForTest(t, ctx, database, job, "10.48.206.0/28")
			a, b := uuid.New(), uuid.New()
			exec := func(query string, args ...any) {
				t.Helper()
				_, err := database.ExecContext(ctx, query, args...)
				require.NoError(t, err)
			}
			const insert = `INSERT INTO hosts(id,ip_address,status,hostname,timeout_count,last_seen)
				VALUES ($1,$2,'up','unchanged',3,'2020-01-01')`
			exec(insert, a, ip)
			cfg := &ScanConfig{Targets: []string{tc.target}, Ports: "22", ScanType: scanTypeConnect, ScanID: &job}
			if tc.selected {
				cfg.TargetHostIDs = map[string]uuid.UUID{ip: a}
			}
			nmapexec.SetForTest(t, func(context.Context, string, ...nmap.Option) (*nmapexec.Report, []string, error) {
				host := storageTestHost(ip, nmap.Port{ID: 22, Protocol: "tcp", State: nmap.State{State: portStateOpen}})
				if tc.down {
					host.Status.State = db.HostStatusDown
				}
				exec("UPDATE hosts SET ip_vacated=true WHERE id=$1", a)
				exec(insert, b, ip)
				if tc.returns {
					exec("UPDATE hosts SET ip_vacated=true WHERE id=$1", b)
					exec("UPDATE hosts SET ip_vacated=false WHERE id=$1", a)
				}
				return &nmapexec.Report{Run: nmap.Run{Hosts: []nmap.Host{host}}}, nil, nil
			})
			_, err := RunScanWithContext(ctx, cfg, database)
			require.NoError(t, err)
			var untouched int
			require.NoError(t, database.GetContext(ctx, &untouched, `SELECT count(*) FROM hosts
				WHERE ip_address=$1 AND hostname='unchanged' AND status='up' AND timeout_count=3
				AND last_seen='2020-01-01' AND last_observed_at IS NULL
				AND NOT EXISTS (SELECT 1 FROM port_scans WHERE job_id=$2)`, ip, job))
			require.Equal(t, 2, untouched)
		})
	}
}

// A later miss changes the status, but the same owner keeps the port results.
func TestScanOwnership_LateAnswerKeepsPorts(t *testing.T) {
	database := setupTestDB(t)
	ctx := t.Context()
	const ip = "192.0.2.22"
	job, id := uuid.New(), uuid.New()
	createScanJobForTest(t, ctx, database, job, ip+"/32")
	_, err := database.ExecContext(ctx, `
		INSERT INTO hosts (id, ip_address, status, last_seen)
		VALUES ($1, $2, 'up', NOW() - INTERVAL '1 day')`, id, ip)
	require.NoError(t, err)
	snapshot, err := db.NewHostRepository(database).ScanSnapshot(ctx)
	require.NoError(t, err)
	answer := time.Now().Add(-time.Hour).Truncate(time.Second)
	_, err = database.ExecContext(ctx, `
		UPDATE hosts SET status = 'gone', timeout_count = 3, last_timeout_at = NOW() WHERE id = $1`, id)
	require.NoError(t, err)

	stored, _, err := storeHostResults(ctx, database, job, []Host{{
		Address: ip, Status: db.HostStatusUp, answeredAt: answer, ownershipSnapshot: snapshot,
		PortCount: 1, Ports: []Port{{Number: 22, Protocol: "tcp", State: portStateOpen}},
	}})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	require.Equal(t, id, stored[0].ID)
	var matches int
	require.NoError(t, database.GetContext(ctx, &matches, `
		SELECT count(*) FROM hosts h JOIN port_scans p ON p.host_id = h.id
		WHERE h.id = $1 AND p.job_id = $2 AND p.port = 22 AND h.status = 'gone' AND h.timeout_count = 3
		  AND h.last_seen = $3 AND h.last_observed_at = $3 AND h.last_port_scan_at = $3`, id, job, answer))
	require.Equal(t, 1, matches)
}

// Delayed storage keeps observations and NSE output paired with the hosts
// that passed the ownership check, even when another host was dropped.
func TestScanOwnershipBatch(t *testing.T) {
	database := setupTestDB(t)
	ctx := t.Context()
	const (
		stable     = "10.48.206.2"
		moved      = "10.48.206.3"
		fresh      = "10.48.206.4"
		mismatched = "10.48.206.5"
		vacant     = "10.48.206.7"
	)

	job := uuid.New()
	createScanJobForTest(t, ctx, database, job, "10.48.206.0/28")
	id := uuid.New()
	_, err := database.ExecContext(ctx, `INSERT INTO hosts(id,ip_address,status) VALUES
		($1,$2,'down'),(gen_random_uuid(),$3,'down'),(gen_random_uuid(),$4,'down')`, id, stable, moved, mismatched)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `INSERT INTO hosts(ip_address,status) VALUES ($1,'down')`, vacant)
	require.NoError(t, err)
	snapshot, err := db.NewHostRepository(database).ScanSnapshot(ctx)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `DELETE FROM hosts WHERE ip_address=$1`, vacant)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `
		UPDATE hosts SET ip_vacated = (ip_address=$1), vendor='updated' WHERE ip_address IN ($1,$2)`, moved, stable)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `INSERT INTO hosts(ip_address,status) VALUES ($1,'down')`, moved)
	require.NoError(t, err)
	answer := time.Now().UTC().Add(-24 * time.Hour).Truncate(time.Second)
	ms := 300
	result := func(ip string, selected uuid.UUID) Host {
		return Host{Address: ip, Status: "up", Hostname: "scan.test", OSName: "Linux", OSFamily: "Linux",
			ownershipSnapshot: snapshot, selectedHost: selected, answeredAt: answer, observedAt: answer,
			ScanDurationMs: &ms, PortCount: 1,
			Ports: []Port{{Number: 80, Protocol: "tcp", State: "open", Service: "http", NSE: &NSEData{HTTPTitle: ip}}}}
	}
	stored, obs, err := storeHostResults(ctx, database, job, []Host{
		result(moved, uuid.Nil), result(stable, id), result(mismatched, id), result(fresh, uuid.Nil),
		result(vacant, uuid.Nil),
	})
	require.NoError(t, err)
	require.Len(t, stored, 2)
	require.Len(t, obs, 2)
	require.Equal(t, id, stored[0].ID)
	require.Equal(t, stable, obs[0].Address)
	require.Equal(t, fresh, obs[1].Address)
	runNSEDataStorage(database, stored, obs)
	for i, h := range stored {
		banners, err := db.NewBannerRepository(database).ListPortBanners(ctx, h.ID)
		require.NoError(t, err)
		require.Len(t, banners, 1)
		require.Equal(t, &obs[i].Address, banners[0].HTTPTitle)
		require.Equal(t, obs[i].Address, h.IPAddress.String())
	}
	var count int
	require.NoError(t, database.GetContext(ctx, &count, `SELECT count(*) FROM hosts h
		JOIN port_scans p ON p.host_id=h.id JOIN host_scan_timings t ON t.host_id=h.id AND t.job_id=p.job_id
		WHERE p.job_id=$1 AND h.last_observed_at=$2 AND h.os_name='Linux' AND p.service_name='http'`, job, answer))
	require.Equal(t, 2, count)
	require.NoError(t, database.GetContext(ctx, &count, `SELECT count(*) FROM hosts h
		WHERE ip_address IN ($1,$2) AND status='down' AND hostname IS NULL AND os_name IS NULL
		AND last_observed_at IS NULL AND NOT EXISTS (SELECT 1 FROM port_scans WHERE host_id=h.id)
		AND NOT EXISTS (SELECT 1 FROM host_scan_timings WHERE host_id=h.id)`, moved, mismatched))
	require.Equal(t, 3, count)
	require.NoError(t, database.GetContext(ctx, &count, `SELECT count(*) FROM hosts WHERE ip_address=$1`, vacant))
	require.Zero(t, count)
}

// The first write starts while a takeover is uncommitted. Make sure it
// actually waits on the other transaction before committing that change.
func TestScanOwnershipConcurrentChange(t *testing.T) {
	for name, occupied := range map[string]bool{"occupied": true, "first discovery": false} {
		t.Run(name, func(t *testing.T) {
			database := setupTestDB(t)
			ctx := t.Context()
			const ip = "10.48.206.6"
			const insert = `INSERT INTO hosts(ip_address,status) VALUES ($1,'down')`
			if occupied {
				_, err := database.ExecContext(ctx, insert, ip)
				require.NoError(t, err)
			}
			tx, err := database.BeginTx(ctx)
			require.NoError(t, err)
			defer func() { _ = tx.Rollback() }()
			_, err = tx.ExecContext(ctx, "UPDATE hosts SET ip_vacated=true WHERE ip_address=$1", ip)
			require.NoError(t, err)
			_, err = tx.ExecContext(ctx, insert, ip)
			require.NoError(t, err)
			repo := db.NewHostRepository(database)
			snapshot, err := repo.ScanSnapshot(ctx)
			require.NoError(t, err)
			done := make(chan error, 1)
			go func() {
				_, err := repo.ForScan(snapshot, uuid.Nil).UpsertForScan(
					ctx, db.IPAddr{IP: net.ParseIP(ip)}, "up", "stale", "", time.Time{})
				done <- err
			}()
			require.Eventually(t, func() bool {
				var waiting bool
				err := tx.GetContext(ctx, &waiting, `SELECT EXISTS (
					SELECT 1 FROM pg_stat_activity WHERE pg_backend_pid() = ANY(pg_blocking_pids(pid)))`)
				return err == nil && waiting
			}, 5*time.Second, 5*time.Millisecond)
			require.NoError(t, tx.Commit())
			require.ErrorIs(t, <-done, db.ErrHostHeld)
			var unchanged bool
			require.NoError(t, database.GetContext(ctx, &unchanged, `SELECT status='down' AND hostname IS NULL
				FROM hosts WHERE ip_address=$1 AND NOT ip_vacated`, ip))
			require.True(t, unchanged)
		})
	}
}

func TestResolveScannerInterfaceConflictTracksDiscovery(t *testing.T) {
	for _, tc := range []struct {
		name  string
		count int
	}{{"scan only", 0}, {"also discovered", 1}} {
		t.Run(tc.name, func(t *testing.T) {
			database := setupTestDB(t)
			ctx := t.Context()
			const ip, mac = "192.0.2.59", "bc:24:11:00:59:01"
			job, incumbent := uuid.New(), uuid.New()
			createScanJobForTest(t, ctx, database, job, ip+"/32")
			_, err := database.ExecContext(ctx, `INSERT INTO hosts (id,ip_address,status,mac_address)
				VALUES ($1,$2,'up','bc:24:11:00:59:02')`, incumbent, ip)
			require.NoError(t, err)
			repo := db.NewHostRepository(database)
			snapshot, err := repo.ScanSnapshot(ctx)
			require.NoError(t, err)
			found := Host{Address: ip, MACAddress: mac, Status: db.HostStatusUp,
				ownershipSnapshot: snapshot, answeredAt: time.Now(), localInterfaceMAC: true}
			stored, _, err := storeHostResults(ctx, database, job, []Host{found})
			require.NoError(t, err)
			require.Empty(t, stored)
			found.localInterfaceMAC = false
			_, _, err = storeHostResults(ctx, database, job, []Host{found})
			require.NoError(t, err)
			if tc.count == 1 {
				_, err = db.NewDiscoveryRepository(database).RecordDiscoveredHost(ctx, &db.DiscoveredHost{
					IPAddress: ip, MACAddress: mac, Status: db.HostStatusUp, Method: db.DiscoveryMethodARP,
				}, "", nil, false)
				require.NoError(t, err)
			}
			var source string
			require.NoError(t, database.GetContext(ctx, &source,
				"SELECT mac_source FROM host_mac_conflicts WHERE host_id=$1 AND reported_mac=$2", incumbent, mac))
			require.Equal(t, db.MACSourceInterface, source)

			newHost, err := repo.ResolveHostMACConflict(ctx, incumbent, mac, db.MACConflictActionNewHost)
			require.NoError(t, err)
			require.NotNil(t, newHost.NewHostID)
			var count int
			require.NoError(t, database.QueryRowContext(ctx,
				"SELECT mac_source, discovery_count FROM hosts WHERE id=$1", *newHost.NewHostID).Scan(&source, &count))
			require.Equal(t, db.MACSourceInterface, source)
			require.Equal(t, tc.count, count)
		})
	}
}
