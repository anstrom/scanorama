//go:build integration

package db

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

// everything reads each row a merge can reach, so that a test can tell whether
// a failed one left any trace.
func (f *mergeFixture) everything(t *testing.T) map[string]string {
	t.Helper()
	tables := f.texts(t, `SELECT DISTINCT c.table_name::text FROM information_schema.columns c
		JOIN information_schema.tables USING (table_schema, table_name)
		WHERE table_schema = 'public' AND table_type = 'BASE TABLE' AND (column_name IN ('host_id', 'host_low')
			OR table_name IN ('hosts', 'networks', 'identity_runs', 'scan_address_changes'))`)
	require.Contains(t, tables, "hosts")
	contents := make(map[string]string, len(tables))
	for _, table := range tables {
		var rows string
		require.NoError(t, f.db.QueryRowContext(f.ctx, `SELECT COALESCE(string_agg(to_jsonb(r)::text, E'\n'
			ORDER BY to_jsonb(r)::text), '') FROM `+table+` r`).Scan(&rows))
		contents[table] = rows
	}
	return contents
}

// A merge that fails at any point leaves every row as it was. Each case makes
// the database refuse one write of the merge.
func TestMergeHosts_FailureRollsBack(t *testing.T) {
	f := newMergeFixture(t)
	f.exec(`INSERT INTO networks (name, cidr) VALUES ('merge', '192.0.2.0/24')`)
	const mac = `mac_address = '02:00:00:00:00:`
	target := f.record(t, mergeIPA, mac+`a1', notes = 'a', os_name = 'Debian'`)
	source := f.record(t, mergeIPB, mac+`b1', notes = 'b', os_name = 'Ubuntu'`)
	job := f.job("completed", 2, "both")
	for i, id := range []uuid.UUID{target, source} {
		f.decided(t, id, hardwareChoice("phone"))
		own := 8001 + i
		f.port(job, id, 443, "open", "1")
		f.port(job, id, own, "open", "1")
		f.timing(f.job("completed", 3, "own"), id, 100, 10)
		f.exec(`INSERT INTO certificates (host_id, port) VALUES ($1, 443), ($1, $2)`, id, own)
		f.exec(`INSERT INTO port_banners (host_id, port) VALUES ($1, 443), ($1, $2)`, id, own)
		f.exec(`INSERT INTO host_dns_records (host_id, record_type, value) VALUES ($1, 'PTR', 'x.example')`, id)
		f.exec(`INSERT INTO host_history (host_id, job_id, event_type) VALUES ($1, $2, 'seen')`, id, job)
		f.exec(`INSERT INTO host_timeout_events (host_id) VALUES ($1)`, id)
		f.exec(`INSERT INTO host_status_events (host_id, from_status, to_status) VALUES ($1, 'down', 'up')`, id)
		f.exec(`INSERT INTO alert_rules (host_id, trigger, channel_url)
			SELECT $1, (enum_range(NULL::alert_trigger))[1], 'https://example.com/hook'`, id)
		f.exec(`INSERT INTO retained_port_states (host_id, id, port, protocol, state, scanned_at)
			VALUES ($1, uuid_generate_v4(), $2, 'tcp', 'open', now())`, id, own)
		f.exec(`INSERT INTO retained_host_history (host_id, first_job_id, first_scanned_at)
			VALUES ($1, uuid_generate_v4(), now())`, id)
		f.exec(`INSERT INTO identity_port_closures (host_id, address, port, transport, observed_at)
			VALUES ($1, $2, 22, 'tcp', now())`, id, []string{mergeIPA, mergeIPB}[i])
		f.exec(`INSERT INTO host_known_macs (host_id, mac_address)
			SELECT id, mac_address FROM hosts WHERE id = $1`, id)
		f.exec(`INSERT INTO host_mac_conflicts (host_id, reported_mac) VALUES ($1, '02:00:00:00:00:c1')`, id)
	}
	f.detectedOS(source, "Ubuntu")
	f.exec(`INSERT INTO host_mac_conflicts (host_id, reported_mac) VALUES ($1, '02:00:00:00:00:b1')`, target)
	f.exec(`INSERT INTO host_snmp_data (host_id) VALUES ($1)`, source)
	f.exec(`WITH g AS (INSERT INTO host_groups (name) VALUES ('merge') RETURNING id)
		INSERT INTO host_group_members (group_id, host_id) SELECT id, $1 FROM g`, source)
	_, err := NewIdentityRepository(f.db).Host(f.ctx, source, nil) // publish claims
	require.NoError(t, err)
	f.exec(`INSERT INTO identity_reviews (host_id, findings) VALUES ($1, '[{"id": "f", "events": []}]')`, source)
	f.exec(`CREATE FUNCTION refuse_merge() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'refused'; END $$`)

	type write struct{ name, event, table, when string }
	refuse := func(t *testing.T, writes []write) {
		t.Helper()
		before := f.everything(t)
		for _, tc := range writes {
			ok := t.Run(tc.name, func(t *testing.T) {
				when := ""
				if tc.when != "" {
					when = " WHEN (" + tc.when + ")"
				}
				f.exec(`CREATE TRIGGER refuse_merge BEFORE ` + tc.event + ` ON ` + tc.table + ` FOR EACH ROW` + when +
					` EXECUTE FUNCTION refuse_merge()`)
				_, err := f.hosts.MergeHosts(f.ctx, target, source)
				f.exec(`DROP TRIGGER refuse_merge ON ` + tc.table)
				require.Error(t, err)
				assert.Equal(t, before, f.everything(t))
			})
			require.True(t, ok, "the records are not as they were for the next case")
		}
	}

	f.set(target, mergeRoleStale)
	refuse(t, []write{
		{"decisions", "UPDATE", "identity_decisions", ""},
		{"address history", "INSERT", "host_ip_history", ""},
		{"known MACs", "INSERT", "host_known_macs", ""},
		{"port scans", "UPDATE", "port_scans", ""},
		{"certificates", "UPDATE", "certificates", ""},
		{"banners", "UPDATE", "port_banners", ""},
		{"SNMP", "UPDATE", "host_snmp_data", ""},
		{"scan timings", "UPDATE", "host_scan_timings", ""},
		{"groups", "INSERT", "host_group_members", ""},
		{"DNS records", "UPDATE", "host_dns_records", ""},
		{"history", "UPDATE", "host_history", ""},
		{"status events", "UPDATE", "host_status_events", ""},
		{"timeouts", "UPDATE", "host_timeout_events", ""},
		{"alert rules", "UPDATE", "alert_rules", ""},
		{"retained ports", "INSERT", "retained_port_states", ""},
		{"retained history", "INSERT", "retained_host_history", ""},
		{"claims", "UPDATE", "identity_runs", ""},
		{"observations", "UPDATE", "identity_observations", ""},
		{"closures", "INSERT", "identity_port_closures", ""},
		{"reviews", "INSERT", "identity_reviews", ""},
		{"retired address", "INSERT", "identity_observations", ""},
		{"release of the source's address", "UPDATE", "hosts", "NEW.id = '" + source.String() + "'"},
		{"fields", "UPDATE", "hosts", "NEW.id = '" + target.String() + "'"},
		{"current address", "UPDATE", "host_ip_history", "NEW.is_current AND NOT OLD.is_current"},
		{"MAC conflicts dropped", "DELETE", "host_mac_conflicts", ""},
		{"MAC conflicts moved", "INSERT", "host_mac_conflicts", ""},
		{"deletion of the source", "DELETE", "hosts", ""},
	})
	t.Run("commit", func(t *testing.T) {
		before := f.everything(t)
		f.exec(`CREATE CONSTRAINT TRIGGER refuse_merge AFTER DELETE ON hosts
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION refuse_merge()`)
		for _, pair := range [][2]uuid.UUID{{target, source}, {source, target}} {
			_, err := f.hosts.MergeHosts(f.ctx, pair[0], pair[1])
			require.Error(t, err)
			assert.Equal(t, before, f.everything(t))
		}
		f.exec(`DROP TRIGGER refuse_merge ON hosts`)
	})

	// A target that keeps its address writes these instead. No trigger retires
	// the address of a source that is deleted.
	f.set(target, mergeRoleUp)
	refuse(t, []write{
		{"address kept, source's retired", "INSERT", "identity_observations",
			"NEW.state = 'retired' AND NEW.address = '" + mergeIPB + "'"},
		{"address kept, fields", "UPDATE", "hosts", "NEW.id = '" + target.String() + "'"},
		{"address kept, conflict over the source's MAC dropped", "DELETE", "host_mac_conflicts",
			"OLD.reported_mac = '02:00:00:00:00:b1'"},
		{"address kept, deletion of the source", "DELETE", "hosts", ""},
	})
	f.merge(t, target, source) // nothing else was in the way
}

// The tests below hold a merge or a discovery write at a known statement by
// locking a row that it needs, and go on when PostgreSQL reports it as waiting.

const (
	mergeLowID  = "00000000-0000-4000-8000-000000002097"
	mergeHighID = "ffffffff-ffff-4fff-bfff-ffffffff2097"
	mergeMACA   = "02:00:00:00:20:a1" // locally administered, but discovery is told it may move
	mergeMACB   = "02:00:00:00:20:b1"
	mergeSubnet = "192.0.2.0/24"
)

// newMergeRace allows two writers, the transaction that holds them and a poll.
func newMergeRace(t *testing.T) (*mergeFixture, context.Context) {
	t.Helper()
	f := newMergeFixture(t)
	f.db.SetMaxOpenConns(5)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	return f, ctx
}

// raceRecord stores a host with a chosen ID, the MAC and a history row.
func (f *mergeFixture) raceRecord(t *testing.T, id uuid.UUID, ip, mac, assignments string) {
	t.Helper()
	f.exec(`INSERT INTO hosts (id, ip_address, mac_address, status, last_seen)
		VALUES ($1, $2, $3, 'up', now() - interval '1 hour')`, id, ip, mac)
	f.exec(`INSERT INTO host_ip_history (host_id, ip_address) VALUES ($1, $2)`, id, ip)
	f.exec(`INSERT INTO host_known_macs (host_id, mac_address) VALUES ($1, $2)`, id, mac)
	f.set(id, assignments)
}

// heldLock is a transaction that others have to wait for.
type heldLock struct {
	release func()
	pid     int
}

func (f *mergeFixture) lockRows(ctx context.Context, t *testing.T, query string, args ...any) heldLock {
	t.Helper()
	tx, err := f.db.BeginTx(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })
	var held heldLock
	require.NoError(t, tx.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&held.pid))
	result, err := tx.ExecContext(ctx, query+` FOR UPDATE`, args...)
	require.NoError(t, err)
	n, err := result.RowsAffected()
	require.NoError(t, err)
	require.NotZero(t, n, "nothing to hold")
	held.release = func() { require.NoError(t, tx.Commit()) }
	return held
}

// waiting returns the session blocked by pid once it starts waiting.
func (f *mergeFixture) waiting(ctx context.Context, t *testing.T, pid int) int {
	t.Helper()
	var blocked pq.Int64Array
	require.Eventually(t, func() bool {
		err := f.db.QueryRowContext(ctx, `SELECT COALESCE(array_agg(pid), '{}') FROM pg_stat_activity
			WHERE $1 = ANY(pg_blocking_pids(pid))`, pid).Scan(&blocked)
		return err == nil && len(blocked) == 1
	}, 15*time.Second, 2*time.Millisecond, "expected a session to wait for %d", pid)
	return int(blocked[0])
}

func (f *mergeFixture) startMerge(ctx context.Context, target, source uuid.UUID) <-chan error {
	done := make(chan error, 1)
	go func() {
		_, err := f.hosts.MergeHosts(ctx, target, source)
		done <- err
	}()
	return done
}

type sightingResult struct {
	outcome SightingOutcome
	err     error
}

func (f *mergeFixture) startSighting(ctx context.Context, ip, mac string) <-chan sightingResult {
	done := make(chan sightingResult, 1)
	go func() {
		outcome, err := NewDiscoveryRepository(f.db).RecordDiscoveredHost(ctx, &DiscoveredHost{
			IPAddress: ip, MACAddress: mac, Method: DiscoveryMethodARP, Status: HostStatusUp,
		}, mergeSubnet, nil, true)
		done <- sightingResult{outcome, err}
	}()
	return done
}

func eachMergeOrder(t *testing.T, test func(t *testing.T, target, source uuid.UUID)) {
	t.Helper()
	low, high := uuid.MustParse(mergeLowID), uuid.MustParse(mergeHighID)
	t.Run("lower target", func(t *testing.T) { test(t, low, high) })
	t.Run("lower source", func(t *testing.T) { test(t, high, low) })
}

// While a merge waits for the lower ID it does not hold the higher one yet,
// whichever of them is the target. The other writers rely on that order.
func TestMergeHosts_LocksLowerIDFirst(t *testing.T) {
	f, ctx := newMergeRace(t)
	eachMergeOrder(t, func(t *testing.T, target, source uuid.UUID) {
		// Stored so that a scan in table order would find the higher ID first.
		f.raceRecord(t, uuid.MustParse(mergeHighID), mergeIPB, mergeMACB, "")
		f.raceRecord(t, uuid.MustParse(mergeLowID), mergeIPA, mergeMACA, "")
		t.Cleanup(func() { f.exec(`DELETE FROM hosts`) })
		held := f.lockRows(ctx, t, `SELECT FROM hosts WHERE id = $1`, mergeLowID)
		merged := f.startMerge(ctx, target, source)
		f.waiting(ctx, t, held.pid)
		_, err := f.db.ExecContext(ctx, `SELECT FROM hosts WHERE id = $1 FOR UPDATE NOWAIT`, mergeHighID)
		require.NoError(t, err, "the merge must not hold the higher ID")
		held.release()
		require.NoError(t, <-merged)
	})
}

// Discovery finds the pair swapping addresses while a merge of it is underway.
// It waits, looks again, and finds one host that has both MACs.
func TestMergeHosts_DiscoverySwapWaits(t *testing.T) {
	f, ctx := newMergeRace(t)
	for name, tc := range map[string]struct{ role, wantIP string }{
		"address kept": {"", mergeIPA}, "address adopted": {mergeRoleStale, mergeIPB},
	} {
		t.Run(name, func(t *testing.T) {
			eachMergeOrder(t, func(t *testing.T, target, source uuid.UUID) {
				f.raceRecord(t, target, mergeIPA, mergeMACA, tc.role)
				f.raceRecord(t, source, mergeIPB, mergeMACB, "")
				t.Cleanup(func() { f.exec(`DELETE FROM hosts`) })
				held := f.lockRows(ctx, t, `SELECT FROM host_ip_history WHERE host_id = $1`, target)
				merged := f.startMerge(ctx, target, source)
				merge := f.waiting(ctx, t, held.pid)
				// The other record's MAC answers at the address that survives.
				mac := mergeMACB
				if tc.wantIP == mergeIPB {
					mac = mergeMACA
				}
				seen := f.startSighting(ctx, tc.wantIP, mac)
				f.waiting(ctx, t, merge)
				held.release()

				require.NoError(t, <-merged)
				got := <-seen
				require.NoError(t, got.err)
				assert.Equal(t, SightingOutcome{}, got.outcome, "the merged host answered")
				assert.Equal(t, []string{target.String()}, f.texts(t, `SELECT id::text FROM hosts`))
				address := f.address(t, target)
				assert.Equal(t, tc.wantIP, address.IP)
				assert.Equal(t, []string{tc.wantIP}, address.Current)
				assert.Equal(t, []string{"a1", "b1"}, address.Known)
			})
		})
	}
}

// Discovery has moved the source onto the target's address when the merge gets
// its locks. The merge decides by the addresses after the move: the vacated
// record takes the address back, and the mover keeps it.
func TestMergeHosts_WaitsForDiscoverySwap(t *testing.T) {
	f, ctx := newMergeRace(t)
	for name, moverIsTarget := range map[string]bool{"into the vacated host": false, "into the mover": true} {
		t.Run(name, func(t *testing.T) {
			eachMergeOrder(t, func(t *testing.T, target, source uuid.UUID) {
				mover, incumbent := source, target
				if moverIsTarget {
					mover, incumbent = target, source
				}
				f.raceRecord(t, incumbent, mergeIPA, mergeMACA, "")
				f.raceRecord(t, mover, mergeIPB, mergeMACB, "")
				t.Cleanup(func() { f.exec(`DELETE FROM hosts`) })
				held := f.lockRows(ctx, t, `SELECT FROM host_ip_history WHERE host_id = $1`, incumbent)
				seen := f.startSighting(ctx, mergeIPA, mergeMACB)
				discovery := f.waiting(ctx, t, held.pid)
				merged := f.startMerge(ctx, target, source)
				f.waiting(ctx, t, discovery)
				held.release()

				got := <-seen
				require.NoError(t, got.err)
				assert.Equal(t, SightingOutcome{VacatedHostID: incumbent, MovedFromIP: mergeIPB}, got.outcome)
				require.NoError(t, <-merged)
				address := f.address(t, target)
				assert.Equal(t, mergeIPA, address.IP)
				assert.False(t, address.Vacated)
				assert.Equal(t, []string{mergeIPA}, address.Current)
				assert.Equal(t, []string{mergeIPB}, address.Past)
				assert.Equal(t, 1, f.count(`SELECT count(*) FROM hosts`))
			})
		})
	}
}

// Two merges of one pair in opposite directions: the second finds its target
// gone instead of merging into a deleted host or deadlocking.
func TestMergeHosts_OppositeMerges(t *testing.T) {
	f, ctx := newMergeRace(t)
	eachMergeOrder(t, func(t *testing.T, target, source uuid.UUID) {
		f.raceRecord(t, target, mergeIPA, mergeMACA, "")
		f.raceRecord(t, source, mergeIPB, mergeMACB, "")
		t.Cleanup(func() { f.exec(`DELETE FROM hosts`) })
		held := f.lockRows(ctx, t, `SELECT FROM host_ip_history WHERE host_id = $1`, target)
		first := f.startMerge(ctx, target, source)
		merge := f.waiting(ctx, t, held.pid)
		second := f.startMerge(ctx, source, target)
		f.waiting(ctx, t, merge)
		held.release()

		require.NoError(t, <-first)
		assert.True(t, apierrors.IsNotFound(<-second))
		assert.Equal(t, []string{target.String()}, f.texts(t, `SELECT id::text FROM hosts`))
	})
}

// Moving hosts across the same two networks in opposite directions used
// to deadlock when the triggers took the counts in opposite orders.
func TestMergeHosts_NetworkCounts(t *testing.T) {
	f, ctx := newMergeRace(t)
	f.exec(`INSERT INTO networks (name, cidr) VALUES ('x', '192.0.2.0/24'), ('y', '198.51.100.0/24')`)
	const x1, x2, y1, y2 = "192.0.2.51", "192.0.2.52", "198.51.100.51", "198.51.100.52"
	pairs := [][2]uuid.UUID{
		{f.record(t, y1, mergeRoleStale), f.record(t, x1, mergeRoleUp)},
		{f.record(t, x2, mergeRoleStale), f.record(t, y2, mergeRoleUp)},
	}
	// Stop the first merge at its target after releasing its source. The
	// second must already wait for it before either trigger can take a count.
	held := f.lockRows(ctx, t, `SELECT FROM scan_address_changes WHERE ip_address = $1`, y1)
	first := f.startMerge(ctx, pairs[0][0], pairs[0][1])
	merge := f.waiting(ctx, t, held.pid)
	second := f.startMerge(ctx, pairs[1][0], pairs[1][1])
	f.waiting(ctx, t, merge)
	held.release()
	require.NoError(t, <-first)
	require.NoError(t, <-second)
	assert.Equal(t, []string{"x 1", "y 1"}, f.texts(t, `SELECT name || ' ' || host_count FROM networks ORDER BY name`))
}

// A writer that looked up the live host before the merge waits for it. If
// the host ID changed, the same address alone does not authorize a write.
func TestMergeHosts_EvidenceWriterWaits(t *testing.T) {
	f, ctx := newMergeRace(t)
	for _, writer := range []string{"ports", "mdns"} {
		t.Run(writer, func(t *testing.T) {
			eachMergeOrder(t, func(t *testing.T, target, source uuid.UUID) {
				live, old := uuid.MustParse(mergeLowID), uuid.MustParse(mergeHighID)
				f.raceRecord(t, live, mergeIPA, mergeMACA, "")
				f.raceRecord(t, old, mergeIPB, mergeMACB, mergeRoleStale)
				t.Cleanup(func() { f.exec(`DELETE FROM hosts`) })
				read := f.read(time.Now().Truncate(time.Microsecond))
				job := f.job("completed", 1, "merge")
				held := f.lockRows(ctx, t, `SELECT FROM host_ip_history WHERE host_id = $1`, target)
				merged := f.startMerge(ctx, target, source)
				merge := f.waiting(ctx, t, held.pid)
				type result struct {
					ok  bool
					err error
				}
				done := make(chan result, 1)
				go func() {
					var r result
					if writer == "ports" {
						scan := product(443, "GitLab")
						scan.JobID, scan.Protocol = job, ProtocolTCP
						r.ok, r.err = NewPortScanRepository(f.db).CreateBatch(ctx, live, mergeIPA,
							read, []*PortScan{&scan})
					} else {
						r.ok, r.err = f.hosts.UpdateMDNSInfo(ctx, live, IPAddr{IP: net.ParseIP(mergeIPA)},
							MDNSInfo{Name: "printer.local", ObservedAt: read.ObservedAt, Snapshot: read.Snapshot})
					}
					done <- r
				}()
				f.waiting(ctx, t, merge)
				held.release()
				require.NoError(t, <-merged)
				got := <-done
				require.NoError(t, got.err)
				assert.Equal(t, target == live, got.ok)
				want := 0
				if target == live {
					want = 1
				}
				assert.Equal(t, want, f.count(`SELECT count(*) FROM identity_observations
					WHERE host_id = $1 AND source IN ('port-scan', 'mdns.name')`, target))
			})
		})
	}
}
