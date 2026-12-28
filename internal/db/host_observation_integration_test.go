//go:build integration

package db

import (
	"context"
	"database/sql"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	obsSubnet = "198.18.200.0/24"
	obsIP1    = "198.18.200.61"
	obsIP2    = "198.18.200.62"
	obsIP3    = "198.18.200.63"
	obsMAC1   = "00:11:22:33:48:01"
	obsMAC2   = "00:11:22:33:48:02"
)

// obsFixture stores hosts for the observation tests and reads their two
// observation times back as minutes ago, nil for NULL.
type obsFixture struct {
	t         *testing.T
	database  *DB
	hosts     *HostRepository
	discovery *DiscoveryRepository
}

// newHostScratchDB isolates fixtures that upsert or merge hosts at fixed addresses.
func newHostScratchDB(t *testing.T) *DB {
	t.Helper()
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := t.Context()
	database, cleanup, err := setupCleanMigrationDatabase(ctx, testDBConfig(), t)
	require.NoError(t, err)
	t.Cleanup(cleanup)
	require.NoError(t, NewMigrator(database.DB).Up(ctx))
	return database
}

func newObsFixture(t *testing.T) *obsFixture {
	t.Helper()
	database := newHostScratchDB(t)
	return &obsFixture{
		t: t, database: database,
		hosts: NewHostRepository(database), discovery: NewDiscoveryRepository(database),
	}
}

// minutes is a time that many minutes ago; negative is none.
type minutes = int

const none minutes = -1

func ago(m minutes) any {
	if m == none {
		return nil
	}
	return m
}

// host stores a host seen lastSeen minutes ago, with the given observation
// times, past the repository.
func (f *obsFixture) host(ip string, observed, unobserved, lastSeen minutes) uuid.UUID {
	f.t.Helper()
	var id uuid.UUID
	require.NoError(f.t, f.database.QueryRowContext(context.Background(), `
		INSERT INTO hosts (ip_address, status, first_seen, last_seen, last_observed_at, last_unobserved_seen_at)
		VALUES ($1, 'up', NOW() - INTERVAL '30 days', NOW() - $2::int * INTERVAL '1 minute',
		        NOW() - $3::int * INTERVAL '1 minute', NOW() - $4::int * INTERVAL '1 minute')
		RETURNING id`, ip, lastSeen, ago(observed), ago(unobserved)).Scan(&id))
	return id
}

// state is a host's observation, its unobserved bound and last_seen.
type obsState struct{ Observed, Unobserved, LastSeen minutes }

func (f *obsFixture) state(id uuid.UUID) obsState {
	f.t.Helper()
	var observed, unobserved, lastSeen sql.NullInt64
	require.NoError(f.t, f.database.QueryRowContext(context.Background(), `
		SELECT ROUND(EXTRACT(EPOCH FROM (NOW() - last_observed_at)) / 60)::int,
		       ROUND(EXTRACT(EPOCH FROM (NOW() - last_unobserved_seen_at)) / 60)::int,
		       ROUND(EXTRACT(EPOCH FROM (NOW() - last_seen)) / 60)::int
		FROM hosts WHERE id = $1`, id).Scan(&observed, &unobserved, &lastSeen))
	toMinutes := func(v sql.NullInt64) minutes {
		if !v.Valid {
			return none
		}
		return int(v.Int64)
	}
	return obsState{toMinutes(observed), toMinutes(unobserved), toMinutes(lastSeen)}
}

// at returns the time m minutes ago by the database's clock, which is the one
// state reads against; the zero time for none.
func (f *obsFixture) at(m minutes) time.Time {
	f.t.Helper()
	if m == none {
		return time.Time{}
	}
	var at time.Time
	require.NoError(f.t, f.database.QueryRowContext(context.Background(),
		`SELECT NOW() - $1::int * INTERVAL '1 minute'`, m).Scan(&at))
	return at
}

func (f *obsFixture) byIP(ip string) uuid.UUID {
	f.t.Helper()
	host, err := f.hosts.GetByIP(context.Background(), IPAddr{IP: net.ParseIP(ip)})
	require.NoError(f.t, err, "GetByIP reads a hosts row with the observation columns")
	return host.ID
}

func (f *obsFixture) sight(ip, mac, method, status string) SightingOutcome {
	f.t.Helper()
	outcome, err := f.discovery.RecordDiscoveredHost(context.Background(), &DiscoveredHost{
		IPAddress: ip, Status: status, Method: method, MACAddress: mac,
	}, obsSubnet, nil, true)
	require.NoError(f.t, err)
	return outcome
}

// A host inserted without an observation gets the bound an observation has to
// reach, whoever inserts it. One inserted with an observation has none.
func TestHostObservation_Insert(t *testing.T) {
	f := newObsFixture(t)
	ctx := context.Background()

	assert.Equal(t, obsState{none, 20, 20}, f.state(f.host(obsIP1, none, none, 20)), "unobserved")
	assert.Equal(t, obsState{5, none, 20}, f.state(f.host(obsIP2, 5, none, 20)), "observed")
	assert.Equal(t, obsState{5, none, 20}, f.state(f.host(obsIP3, 5, 5, 20)), "a bound the observation reaches")

	var up uuid.UUID
	require.NoError(t, f.database.QueryRowContext(ctx, `
		INSERT INTO hosts (ip_address, status) VALUES ('192.0.2.64', 'up') RETURNING id`).Scan(&up))
	assert.Equal(t, obsState{none, 0, 0}, f.state(up), "default last_seen")

	created, err := f.hosts.CreateHost(ctx, CreateHostInput{IPAddress: "198.18.200.66"})
	require.NoError(t, err)
	assert.Equal(t, obsState{none, 0, 0}, f.state(created.ID), "added by a user")

	// Neither time, and a bound an observation has reached, cannot be stored.
	_, err = f.database.ExecContext(ctx,
		`UPDATE hosts SET last_observed_at = NULL, last_unobserved_seen_at = NULL WHERE id = $1`, up)
	require.ErrorContains(t, err, "hosts_observation_evidence")
	_, err = f.database.ExecContext(ctx,
		`UPDATE hosts SET last_observed_at = NOW(), last_unobserved_seen_at = NOW() WHERE id = $1`, up)
	require.ErrorContains(t, err, "hosts_observation_evidence")
}

// Only a sweep in which the host itself answered is an observation. A DNS sweep
// finds a PTR record, which outlives the device at the address.
func TestHostObservation_Discovery(t *testing.T) {
	t.Run("a new host that answered", func(t *testing.T) {
		f := newObsFixture(t)
		require.True(t, f.sight(obsIP1, obsMAC1, DiscoveryMethodARP, HostStatusUp).Created)
		assert.Equal(t, obsState{0, none, 0}, f.state(f.byIP(obsIP1)))
	})
	t.Run("a new host from a PTR record", func(t *testing.T) {
		f := newObsFixture(t)
		require.True(t, f.sight(obsIP1, "", DiscoveryMethodDNS, HostStatusUp).Created)
		assert.Equal(t, obsState{none, 0, 0}, f.state(f.byIP(obsIP1)))
	})
	t.Run("a known host answers", func(t *testing.T) {
		f := newObsFixture(t)
		id := f.host(obsIP1, none, 20, 20)
		f.sight(obsIP1, "", DiscoveryMethodPing, HostStatusUp)
		assert.Equal(t, obsState{0, none, 0}, f.state(id))
	})
	t.Run("a PTR record for a host not observed yet", func(t *testing.T) {
		f := newObsFixture(t)
		id := f.host(obsIP1, none, 20, 20)
		f.sight(obsIP1, "", DiscoveryMethodDNS, HostStatusUp)
		assert.Equal(t, obsState{none, 20, 0}, f.state(id), "last_seen moves, the bound stays")
	})
	t.Run("a PTR record for an observed host", func(t *testing.T) {
		f := newObsFixture(t)
		id := f.host(obsIP1, 20, none, 20)
		f.sight(obsIP1, "", DiscoveryMethodDNS, HostStatusUp)
		assert.Equal(t, obsState{20, none, 0}, f.state(id), "a stale record does not extend the observation")
	})
	t.Run("a result that is not up", func(t *testing.T) {
		f := newObsFixture(t)
		id := f.host(obsIP1, 20, none, 20)
		f.sight(obsIP1, "", DiscoveryMethodPing, HostStatusDown)
		assert.Equal(t, 20, f.state(id).Observed)
	})
	t.Run("an observation another transaction stored later", func(t *testing.T) {
		// NOW() is the start of the transaction, so a sweep that started
		// earlier can write after one that started later.
		f := newObsFixture(t)
		id := f.host(obsIP1, -3, none, 0)
		f.sight(obsIP1, "", DiscoveryMethodPing, HostStatusUp)
		assert.Equal(t, -3, f.state(id).Observed)
	})
	t.Run("a host that moved to a new address", func(t *testing.T) {
		f := newObsFixture(t)
		id := f.host(obsIP1, none, 20, 20)
		_, err := f.database.ExecContext(context.Background(),
			`UPDATE hosts SET mac_address = $2 WHERE id = $1`, id, obsMAC1)
		require.NoError(t, err)
		require.Equal(t, obsIP1, f.sight(obsIP2, obsMAC1, DiscoveryMethodARP, HostStatusUp).MovedFromIP)
		assert.Equal(t, obsState{0, none, 0}, f.state(id))
	})
	t.Run("another MAC at the address of a host", func(t *testing.T) {
		f := newObsFixture(t)
		id := f.host(obsIP1, 20, none, 20)
		_, err := f.database.ExecContext(context.Background(),
			`UPDATE hosts SET mac_address = $2 WHERE id = $1`, id, obsMAC1)
		require.NoError(t, err)
		require.True(t, f.sight(obsIP1, obsMAC2, DiscoveryMethodARP, HostStatusUp).RecordedConflict)
		assert.Equal(t, obsState{20, none, 20}, f.state(id), "what answered is not known to be the host")
	})
	t.Run("the older statements", func(t *testing.T) {
		f := newObsFixture(t)
		ctx := context.Background()
		require.NoError(t, f.discovery.InsertDiscoveredHost(ctx,
			&DiscoveredHost{IPAddress: obsIP1, Status: HostStatusUp, Method: DiscoveryMethodPing}))
		require.NoError(t, f.discovery.InsertDiscoveredHost(ctx,
			&DiscoveredHost{IPAddress: obsIP2, Status: HostStatusUp, Method: DiscoveryMethodDNS}))
		assert.Equal(t, obsState{0, none, 0}, f.state(f.byIP(obsIP1)))
		assert.Equal(t, obsState{none, 0, 0}, f.state(f.byIP(obsIP2)))

		answered, fromPTR := f.host(obsIP3, none, 20, 20), f.host("198.18.200.64", none, 20, 20)
		require.NoError(t, f.discovery.UpdateDiscoveredHost(ctx,
			&DiscoveredHost{IPAddress: obsIP3, Status: HostStatusUp, Method: DiscoveryMethodPing}))
		require.NoError(t, f.discovery.UpdateDiscoveredHost(ctx,
			&DiscoveredHost{IPAddress: "198.18.200.64", Status: HostStatusUp, Method: DiscoveryMethodDNS}))
		assert.Equal(t, obsState{0, none, 0}, f.state(answered))
		assert.Equal(t, obsState{none, 20, 0}, f.state(fromPTR))
	})
}

// A scan stores the time it had the host's answer, never the time of the
// write, and only raises what is stored.
func TestHostObservation_ScanUpsert(t *testing.T) {
	tests := []struct {
		name                 string
		observed, unobserved minutes // stored before, none for a new host
		exists               bool
		scan                 minutes
		want                 obsState
	}{
		{name: "a new host", scan: 30, want: obsState{30, none, 30}},
		{name: "a new host, no time from the scan", scan: none, want: obsState{none, 0, 0}},
		{name: "not observed yet, the scan is older than the bound", exists: true,
			observed: none, unobserved: 20, scan: 30, want: obsState{30, 20, 20}},
		{name: "not observed yet, the scan reaches the bound", exists: true,
			observed: none, unobserved: 20, scan: 10, want: obsState{10, none, 10}},
		{name: "not observed yet, no time from the scan", exists: true,
			observed: none, unobserved: 20, scan: none, want: obsState{none, 20, 20}},
		{name: "observed, a later scan", exists: true,
			observed: 20, unobserved: none, scan: 10, want: obsState{10, none, 10}},
		{name: "observed, a scan that started before", exists: true,
			observed: 20, unobserved: none, scan: 90, want: obsState{20, none, 20}},
		{name: "observed, the same scan again", exists: true,
			observed: 20, unobserved: none, scan: 20, want: obsState{20, none, 20}},
		{name: "observed, no time from the scan", exists: true,
			observed: 20, unobserved: none, scan: none, want: obsState{20, none, 20}},
		{name: "observed with an older bound open, a scan between them", exists: true,
			observed: 50, unobserved: 20, scan: 30, want: obsState{30, 20, 20}},
	}
	for _, withPTR := range []bool{false, true} {
		for _, tc := range tests {
			name := tc.name
			if withPTR {
				name += ", name from a PTR record"
			}
			t.Run(name, func(t *testing.T) {
				f := newObsFixture(t)
				if tc.exists {
					f.host(obsIP1, tc.observed, tc.unobserved, 20)
				}
				upsert := f.hosts.UpsertForScan
				if withPTR {
					upsert = f.hosts.UpsertForScanWithPTR
				}
				host, err := upsert(context.Background(),
					IPAddr{IP: net.ParseIP(obsIP1)}, HostStatusUp, "", "", f.at(tc.scan))
				require.NoError(t, err)
				assert.Equal(t, tc.want, f.state(host.ID))
			})
		}
	}

	t.Run("answers before inventory creation", func(t *testing.T) {
		f := newObsFixture(t)
		ip := IPAddr{IP: net.ParseIP("192.0.2.1")}
		older, newer := f.at(90), f.at(30)
		before := f.at(0)
		created, err := f.hosts.UpsertForScan(t.Context(), ip, HostStatusUp, "", "", older)
		require.NoError(t, err)
		assert.False(t, created.FirstSeen.Before(before))
		assert.False(t, created.FirstSeen.After(f.at(0)))
		assert.True(t, created.LastSeen.Equal(older))

		for _, answer := range []time.Time{newer, older} {
			host, err := f.hosts.UpsertForScan(t.Context(), ip, HostStatusUp, "", "", answer)
			require.NoError(t, err)
			assert.Equal(t, created.FirstSeen, host.FirstSeen)
			assert.True(t, host.LastSeen.Equal(newer), "last seen %s, expected %s", host.LastSeen, newer)
		}
	})

	t.Run("a host held by a MAC conflict", func(t *testing.T) {
		f := newObsFixture(t)
		ctx := context.Background()
		id := f.host(obsIP1, 20, none, 20)
		_, err := f.database.ExecContext(ctx, `UPDATE hosts SET mac_address = $2 WHERE id = $1`, id, obsMAC1)
		require.NoError(t, err)
		require.True(t, f.sight(obsIP1, obsMAC2, DiscoveryMethodARP, HostStatusUp).RecordedConflict)
		_, err = f.hosts.UpsertForScan(ctx, IPAddr{IP: net.ParseIP(obsIP1)}, HostStatusUp, "", "", f.at(5))
		require.ErrorIs(t, err, ErrHostHeld)
		assert.Equal(t, obsState{20, none, 20}, f.state(id))
	})
}

// Writes that are not an observation leave both times alone: a scan that found
// the host down, and one that stores its ports.
func TestHostObservation_StorageWrites(t *testing.T) {
	f := newObsFixture(t)
	ctx := context.Background()
	id := f.host(obsIP1, 50, 20, 20)

	require.NoError(t, f.hosts.MarkDownForScan(ctx, IPAddr{IP: net.ParseIP(obsIP1)}))
	assert.Equal(t, obsState{50, 20, 20}, f.state(id), "found down")

	jobID := uuid.New()
	_, err := f.database.ExecContext(ctx,
		`INSERT INTO scan_jobs (id, status, started_at) VALUES ($1, 'running', NOW())`, jobID)
	require.NoError(t, err)
	requireHeld(t)(NewPortScanRepository(f.database).CreateBatch(ctx, id, obsIP1, EvidenceRead{},
		[]*PortScan{{JobID: jobID, Port: 22, Protocol: "tcp", State: "open"}}))
	assert.Equal(t, obsState{50, 20, 20}, f.state(id), "ports stored")
}

// Merging keeps the later observation and the later bound, and drops a bound
// the observation has reached. The result is the same in any order, also with
// an observation between two merges.
func TestHostObservation_Merge(t *testing.T) {
	type rec struct{ observed, unobserved, lastSeen minutes }
	tests := []struct {
		name    string
		x, y, z rec
		want    obsState
	}{
		{
			name: "a bound that a third record's observation reaches",
			x:    rec{240, none, 0}, y: rec{none, 180, 180}, z: rec{120, none, 120},
			want: obsState{120, none, 0},
		},
		{
			name: "a bound no observation reaches",
			x:    rec{240, 30, 0}, y: rec{none, 180, 180}, z: rec{120, none, 120},
			want: obsState{120, 30, 0},
		},
		{
			name: "a bound equal to an observation",
			x:    rec{none, 120, 120}, y: rec{120, none, 120}, z: rec{none, 300, 300},
			want: obsState{120, none, 120},
		},
		{
			name: "no record was observed",
			x:    rec{none, 60, 60}, y: rec{none, 180, 180}, z: rec{none, 120, 120},
			want: obsState{none, 60, 60},
		},
	}
	orders := map[string]func(f *obsFixture, x, y, z uuid.UUID) uuid.UUID{
		"(x+y)+z": func(f *obsFixture, x, y, z uuid.UUID) uuid.UUID {
			f.merge(x, y)
			f.merge(x, z)
			return x
		},
		"x+(y+z)": func(f *obsFixture, x, y, z uuid.UUID) uuid.UUID {
			f.merge(y, z)
			f.merge(x, y)
			return x
		},
		"(z+x)+y, kept host gone": func(f *obsFixture, x, y, z uuid.UUID) uuid.UUID {
			_, err := f.database.ExecContext(context.Background(), `UPDATE hosts SET status = 'gone' WHERE id = $1`, z)
			require.NoError(f.t, err)
			f.merge(z, x)
			f.merge(z, y)
			return z
		},
	}
	for _, tc := range tests {
		for order, merge := range orders {
			t.Run(tc.name+", "+order, func(t *testing.T) {
				f := newObsFixture(t)
				x := f.host(obsIP1, tc.x.observed, tc.x.unobserved, tc.x.lastSeen)
				y := f.host(obsIP2, tc.y.observed, tc.y.unobserved, tc.y.lastSeen)
				z := f.host(obsIP3, tc.z.observed, tc.z.unobserved, tc.z.lastSeen)
				assert.Equal(t, tc.want, f.state(merge(f, x, y, z)))
			})
		}
	}

	t.Run("a bound exactly at the other record's observation", func(t *testing.T) {
		f := newObsFixture(t)
		x, y := f.host(obsIP1, none, 120, 120), f.host(obsIP2, 120, none, 120)
		_, err := f.database.ExecContext(context.Background(), `
			UPDATE hosts SET last_observed_at = (SELECT last_unobserved_seen_at FROM hosts WHERE id = $2)
			WHERE id = $1`, y, x)
		require.NoError(t, err)
		f.merge(x, y)
		assert.Equal(t, obsState{120, none, 120}, f.state(x))
	})

	t.Run("an observation between two merges", func(t *testing.T) {
		for _, order := range []string{"(x+y), seen, +z", "(x+z), seen, +y"} {
			f := newObsFixture(t)
			x, y, z := f.host(obsIP1, 240, none, 240), f.host(obsIP2, none, 180, 180), f.host(obsIP3, none, 60, 60)
			first, second := y, z
			if order == "(x+z), seen, +y" {
				first, second = z, y
			}
			f.merge(x, first)
			_, err := f.hosts.UpsertForScan(context.Background(), IPAddr{IP: net.ParseIP(obsIP1)},
				HostStatusUp, "", "", f.at(100))
			require.NoError(t, err)
			f.merge(x, second)
			assert.Equal(t, obsState{100, 60, 60}, f.state(x), order)
		}
	})
}

func (f *obsFixture) merge(target, source uuid.UUID) {
	f.t.Helper()
	_, err := f.hosts.MergeHosts(context.Background(), target, source)
	require.NoError(f.t, err)
}

// rollbackHostObservationTimes is the documented way back to a version from
// before migration 085, run with every scanorama process stopped. It discards
// the observations stored since the upgrade. The row in schema_migrations goes
// too, or the next upgrade would skip the migration.
const rollbackHostObservationTimes = `
	BEGIN;
	DROP TRIGGER IF EXISTS host_unobserved_seen ON hosts;
	DROP FUNCTION IF EXISTS set_host_unobserved_seen();
	ALTER TABLE hosts
		DROP CONSTRAINT IF EXISTS hosts_observation_evidence,
		DROP COLUMN IF EXISTS last_observed_at,
		DROP COLUMN IF EXISTS last_unobserved_seen_at;
	DELETE FROM schema_migrations WHERE name = '085_host_observation_times';
	COMMIT;`

// Migration 085 marks every existing host as not observed yet, also one without
// last_seen. The documented rollback leaves a schema the migration applies to
// again.
func TestHostObservationMigration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	database, cleanup, err := setupCleanMigrationDatabase(ctx, testDBConfig(), t)
	if err != nil {
		t.Skipf("cannot set up a clean migration database: %v", err)
	}
	t.Cleanup(cleanup)
	migrator := applyMigrationsBefore(ctx, t, database, "085")

	_, err = database.ExecContext(ctx, `
		INSERT INTO hosts (ip_address, status, last_seen, status_changed_at) VALUES
			('198.18.200.71', 'up',   NOW() - INTERVAL '20 minutes', NULL),
			('198.18.200.72', 'up',   NULL, NULL),
			('198.18.200.73', 'gone', NULL, NOW() - INTERVAL '40 minutes'),
			('198.18.200.74', 'gone', NOW() - INTERVAL '50 minutes', NOW() - INTERVAL '40 minutes')`)
	require.NoError(t, err)

	states := func() map[string]obsState {
		f := &obsFixture{t: t, database: database}
		var hosts []struct {
			ID uuid.UUID `db:"id"`
			IP string    `db:"ip"`
		}
		require.NoError(t, database.SelectContext(ctx, &hosts, `SELECT id, host(ip_address) AS ip FROM hosts`))
		found := make(map[string]obsState, len(hosts))
		for _, h := range hosts {
			found[h.IP] = f.state(h.ID)
		}
		return found
	}
	want := map[string]obsState{
		"198.18.200.71": {none, 20, 20},
		"198.18.200.72": {none, 0, 0},
		"198.18.200.73": {none, 40, 40},
		"198.18.200.74": {none, 50, 50},
	}

	require.NoError(t, migrator.Up(ctx))
	assert.Equal(t, want, states())

	// A host observed after the upgrade loses that with a rollback.
	_, err = database.ExecContext(ctx,
		`UPDATE hosts SET last_observed_at = NOW(), last_unobserved_seen_at = NULL WHERE ip_address = '198.18.200.71'`)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, rollbackHostObservationTimes)
	require.NoError(t, err)
	var columns int
	require.NoError(t, database.QueryRowContext(ctx, `
		SELECT count(*) FROM information_schema.columns
		WHERE table_name = 'hosts' AND column_name IN ('last_observed_at', 'last_unobserved_seen_at')`).Scan(&columns))
	require.Zero(t, columns)
	_, err = database.ExecContext(ctx, `INSERT INTO hosts (ip_address, status) VALUES ('198.18.200.75', 'up')`)
	require.NoError(t, err, "the older schema accepts hosts again")

	require.NoError(t, migrator.Up(ctx))
	want["198.18.200.75"] = obsState{none, 0, 0}
	assert.Equal(t, want, states())
}

func TestHostSeenTimesMigration(t *testing.T) {
	ctx := t.Context()
	database := migratedTestDB(t, "094", func(database *DB) {
		_, err := database.ExecContext(ctx, `
			INSERT INTO hosts (ip_address, first_seen, last_seen, last_observed_at, last_unobserved_seen_at) VALUES
				('192.0.2.1', NULL, '2020-01-03', '2020-01-01', NULL),
				('192.0.2.2', '2020-01-04', NULL, '2020-01-01', NULL),
				('192.0.2.3', NULL, NULL, '2020-01-01', '2020-01-02'),
				('192.0.2.4', '2020-01-04', '2020-01-03', NULL, NULL)`)
		require.NoError(t, err)
	})

	var matches int
	require.NoError(t, database.QueryRowContext(ctx, `
		SELECT count(*) FROM hosts WHERE (host(ip_address), first_seen::date, last_seen::date) IN (
			('192.0.2.1', DATE '2020-01-01', DATE '2020-01-03'),
			('192.0.2.2', DATE '2020-01-04', DATE '2020-01-01'),
			('192.0.2.3', DATE '2020-01-01', DATE '2020-01-02'),
			('192.0.2.4', DATE '2020-01-04', DATE '2020-01-03'))`).Scan(&matches))
	assert.Equal(t, 4, matches)
	_, err := database.ExecContext(ctx, `UPDATE hosts SET first_seen = NULL`)
	assert.ErrorContains(t, err, "first_seen")
	_, err = database.ExecContext(ctx, `UPDATE hosts SET last_seen = NULL`)
	assert.ErrorContains(t, err, "last_seen")
}
