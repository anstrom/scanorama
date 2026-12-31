//go:build integration

package db

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDNSCacheReplace_Integration runs a key through changing answers against
// Postgres: each one replaces the rows of the one before and no other key's.
func TestDNSCacheReplace_Integration(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewDNSCacheRepository(database)
	key := "dns-cache-it-" + uuid.NewString()[:8] + ".example"
	other := "other." + key
	t.Cleanup(func() {
		_ = repo.Delete(ctx, "forward", key)
		_ = repo.Delete(ctx, "forward", other)
	})

	replace := func(key string, lastErr *string, values ...string) {
		t.Helper()
		require.NoError(t, repo.Replace(ctx, &DNSCacheAnswer{
			StartedAt: time.Now(),
			Direction: "forward", LookupKey: key, Values: values, TTLSeconds: 60, LastError: lastErr,
		}))
	}
	cached := func(key string) []string {
		t.Helper()
		entries, err := repo.List(ctx, "forward", key)
		require.NoError(t, err)
		values := make([]string, 0, len(entries))
		for i := range entries {
			values = append(values, entries[i].ResolvedValue)
		}
		return values
	}

	replace(other, nil, "192.0.2.99")
	replace(key, nil, "192.0.2.12", "192.0.2.10", "192.0.2.11", "192.0.2.12")
	assert.Equal(t, []string{"192.0.2.12", "192.0.2.10", "192.0.2.11"}, cached(key),
		"in the order of the answer, a repeated value once")

	replace(key, nil, "192.0.2.11", "192.0.2.20")
	assert.Equal(t, []string{"192.0.2.11", "192.0.2.20"}, cached(key))

	failure := "server misbehaving"
	replace(key, &failure)
	entries, err := repo.List(ctx, "forward", key)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Empty(t, entries[0].ResolvedValue)
	require.NotNil(t, entries[0].LastError)
	assert.Equal(t, failure, *entries[0].LastError)

	replace(key, nil, "192.0.2.20")
	assert.Equal(t, []string{"192.0.2.20"}, cached(key))
	assert.Equal(t, []string{"192.0.2.99"}, cached(other))
}

// TestDNSCacheReplaceConcurrent_Integration has two writers store different
// answers for one key at the same time: neither fails and one answer remains.
func TestDNSCacheReplaceConcurrent_Integration(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewDNSCacheRepository(database)
	key := "dns-concurrent-it-" + uuid.NewString()[:8] + ".example"
	t.Cleanup(func() { _ = repo.Delete(ctx, "forward", key) })

	// The answers overlap: writers that do not take turns mix or deadlock.
	answers := [][]string{
		{"192.0.2.10", "192.0.2.11", "192.0.2.12"},
		{"192.0.2.12", "192.0.2.20", "192.0.2.10"},
	}
	const rounds = 100
	for range rounds {
		errs := make([]error, len(answers))
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i, values := range answers {
			wg.Go(func() {
				<-start
				errs[i] = repo.Replace(ctx, &DNSCacheAnswer{
					StartedAt: time.Now(),
					Direction: "forward", LookupKey: key, Values: values, TTLSeconds: 60,
				})
			})
		}
		close(start)
		wg.Wait()
		for _, err := range errs {
			require.NoError(t, err)
		}

		entries, err := repo.List(ctx, "forward", key)
		require.NoError(t, err)
		require.Len(t, entries, 3, "rows of both answers were kept")
	}
}

// TestDNSCacheBackOff_Integration checks the TTL that Replace stores: it doubles
// for each answer without values that follows an expired one, up to the maximum,
// and starts over after one with values.
func TestDNSCacheBackOff_Integration(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewDNSCacheRepository(database)
	key := "dns-backoff-it-" + uuid.NewString()[:8] + ".example"
	t.Cleanup(func() { _ = repo.Delete(ctx, "forward", key) })

	ttlAfter := func(ttl, maxTTL int, values ...string) int {
		t.Helper()
		require.NoError(t, repo.Replace(ctx, &DNSCacheAnswer{
			StartedAt: time.Now(),
			Direction: "forward", LookupKey: key, Values: values, TTLSeconds: ttl, MaxTTLSeconds: maxTTL,
		}))
		entries, err := repo.List(ctx, "forward", key)
		require.NoError(t, err)
		require.Len(t, entries, 1)
		return entries[0].TTLSeconds
	}

	expired := func(ttl, maxTTL int, values ...string) int {
		t.Helper()
		_, err := database.ExecContext(ctx, `
			UPDATE dns_cache SET resolved_at = NOW() - (ttl_seconds + 1) * interval '1 second'
			WHERE direction = 'forward' AND lookup_key = $1`, key)
		require.NoError(t, err)
		return ttlAfter(ttl, maxTTL, values...)
	}

	assert.Equal(t, 900, ttlAfter(900, 3000))
	assert.Equal(t, 900, ttlAfter(900, 3000), "a concurrent lookup does not double it")
	assert.Equal(t, 1800, expired(900, 3000))
	assert.Equal(t, 1800, ttlAfter(900, 3000), "a concurrent lookup does not reset it")
	assert.Equal(t, 3000, expired(900, 3000), "limited to the maximum")
	assert.Equal(t, 3000, expired(900, 3000))
	assert.Equal(t, 1000, expired(300, 1000), "another kind of result has its own maximum")
	assert.Equal(t, 3600, ttlAfter(3600, 3600, "192.0.2.10"))
	assert.Equal(t, 3600, expired(3600, 3600, "192.0.2.10"), "an answer with values is not backed off")
	assert.Equal(t, 900, expired(900, 3000), "starts over after the key resolved")
	assert.Equal(t, 900, expired(900, 100), "never below the starting value")
}

// TestDNSCacheKeysInUse_Integration checks which entries are refreshed and which
// are deleted, by whether a current host uses the key.
func TestDNSCacheKeysInUse_Integration(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewDNSCacheRepository(database)
	suffix := "." + uuid.NewString()[:8] + ".example"
	hostname, ptrName, unusedName, missingName := "Host"+suffix, "Ptr"+suffix, "unused"+suffix, "missing"+suffix

	hostID, vacatedID, namelessID, sleepingID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	for id, ip := range map[uuid.UUID]string{
		hostID: "100.64.249.10", vacatedID: "100.64.249.11", namelessID: "100.64.249.12",
		sleepingID: "100.64.249.14",
		uuid.New(): "192.0.2.138",
		uuid.New(): "192.0.2.139",
	} {
		_, err := database.ExecContext(ctx,
			`INSERT INTO hosts (id, ip_address, status, ip_vacated) VALUES ($1, $2, 'up', $3)`,
			id, net.ParseIP(ip).String(), id == vacatedID)
		require.NoError(t, err)
		t.Cleanup(func() { _, _ = database.ExecContext(ctx, `DELETE FROM hosts WHERE id = $1`, id) })
	}
	_, err := database.ExecContext(ctx, `UPDATE hosts SET hostname = $2 WHERE id = $1`, hostID, hostname)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `UPDATE hosts SET status = 'gone' WHERE id = $1`, sleepingID)
	require.NoError(t, err)
	written, err := NewDNSRepository(database).UpsertDNSRecords(ctx, hostID,
		IPAddr{IP: net.ParseIP("100.64.249.10")}, []DNSRecord{{RecordType: "PTR", Value: ptrName}})
	require.NoError(t, err)
	require.True(t, written)

	type row struct {
		direction, key, value string
		age                   time.Duration
	}
	const day = 24 * time.Hour
	lowerHostname, lowerPTR := "host"+suffix, "ptr"+suffix
	rows := []row{
		{"reverse", "100.64.249.10", ptrName, 10 * day},
		{"forward", lowerHostname, "100.64.249.10", 9 * day},
		{"forward", lowerPTR, "100.64.249.10", 8 * day},
		{"forward", lowerPTR, "100.64.249.99", 8 * day},
		{"reverse", "100.64.249.12", "", 7 * day},
		{"reverse", "100.64.249.11", "vacated" + suffix, 8 * day},
		{"reverse", "100.64.249.13", "", 8 * day},
		{"reverse", "100.64.249.14", "", 8 * day},
		{"forward", unusedName, "100.64.249.10", 8 * day},
		{"forward", missingName, "", time.Hour},
		{"reverse", "192.0.2.138", "", 11 * day},
		{"reverse", "192.0.2.139", "", 0},
	}
	for _, r := range rows {
		_, err := database.ExecContext(ctx, `
			INSERT INTO dns_cache (direction, lookup_key, resolved_value, resolved_at, ttl_seconds, last_error)
			VALUES ($1, $2, $3, NOW() - $4::bigint * interval '1 second', 60,
			        CASE WHEN $2 = '192.0.2.138' THEN 'test DNS failure' END)`,
			r.direction, r.key, r.value, int64(r.age.Seconds()))
		require.NoError(t, err)
		t.Cleanup(func() { _ = repo.Delete(ctx, r.direction, r.key) })
	}
	mine := make(map[DNSCacheKey]bool)
	for _, r := range rows {
		mine[DNSCacheKey{Direction: r.direction, LookupKey: r.key}] = true
	}

	listed, err := repo.ListRefreshable(ctx)
	require.NoError(t, err)
	refreshable := make([]DNSCacheKey, 0, len(listed))
	for _, k := range listed {
		if mine[DNSCacheKey{Direction: k.Direction, LookupKey: k.LookupKey}] {
			refreshable = append(refreshable, k)
		}
	}
	assert.Equal(t, []DNSCacheKey{
		{Direction: "reverse", LookupKey: "100.64.249.10"}, {Direction: "forward", LookupKey: lowerHostname},
		{Direction: "forward", LookupKey: lowerPTR}, {Direction: "reverse", LookupKey: "192.0.2.138", NoAnswer: true},
		{Direction: "reverse", LookupKey: "100.64.249.12", NoAnswer: true},
	}, refreshable, "expired keys that resolved and nameless hosts that are up, each once, oldest first")

	_, err = repo.DeleteUnused(ctx, 3*day)
	require.NoError(t, err)
	kept := make([]DNSCacheKey, 0, len(mine))
	for k := range mine {
		entries, err := repo.List(ctx, k.Direction, k.LookupKey)
		require.NoError(t, err)
		if len(entries) > 0 {
			kept = append(kept, k)
		}
	}
	assert.ElementsMatch(t, []DNSCacheKey{
		{Direction: "reverse", LookupKey: "100.64.249.10"}, {Direction: "forward", LookupKey: lowerHostname},
		{Direction: "forward", LookupKey: lowerPTR}, {Direction: "reverse", LookupKey: "100.64.249.12"},
		{Direction: "reverse", LookupKey: "100.64.249.14"}, {Direction: "forward", LookupKey: missingName},
		{Direction: "reverse", LookupKey: "192.0.2.138"}, {Direction: "reverse", LookupKey: "192.0.2.139"},
	}, kept, "entries of current hosts and recent ones stay")
}

func TestDNSCacheRefreshLimitPrioritizesAnsweredKeys(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const answered = "192.0.2.145"
	f.host(answered)
	f.exec(`INSERT INTO hosts (ip_address, status)
		SELECT '2001:db8:2356::'::inet + n, 'up' FROM generate_series(1,500) n`)
	f.exec(`INSERT INTO dns_cache (direction, lookup_key, resolved_value, resolved_at, ttl_seconds)
		SELECT 'reverse', host(ip_address), '', now() - interval '2 hours', 60 FROM hosts WHERE ip_address <> $1
		UNION ALL SELECT 'reverse', host($1::inet), 'answer.example.test', now() - interval '1 hour', 60`, answered)

	keys, err := NewDNSCacheRepository(f.db).ListRefreshable(f.ctx)
	require.NoError(t, err)
	require.Len(t, keys, 500)
	assert.Equal(t, DNSCacheKey{Direction: "reverse", LookupKey: answered}, keys[0])
	assert.True(t, keys[len(keys)-1].NoAnswer)
}

func TestReverseLookupAcrossAddressChange(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.70"
	id := f.host(ip)
	repo := NewDNSCacheRepository(f.db)
	answer := DNSCacheAnswer{Direction: "reverse", LookupKey: ip, Values: []string{"previous.example"},
		TTLSeconds: 60, StartedAt: time.Now().UTC().Truncate(time.Microsecond), Snapshot: f.read(time.Now()).Snapshot}
	require.NoError(t, repo.Replace(f.ctx, &answer))
	require.Len(t, f.evidence(id).ReverseNames, 1)
	f.exec(`UPDATE hosts SET ip_address = '192.0.2.71' WHERE id = $1`, id)
	next := f.host(ip)
	require.NoError(t, repo.Replace(f.ctx, &answer))
	assert.Empty(t, f.evidence(id).ReverseNames)
	assert.Empty(t, f.evidence(next).ReverseNames)
	answer.StartedAt = time.Now().UTC().Truncate(time.Microsecond)
	answer.Snapshot = f.read(answer.StartedAt).Snapshot
	answer.Values = []string{"current.example"}
	require.NoError(t, repo.Replace(f.ctx, &answer))
	names := f.evidence(next).ReverseNames
	require.Len(t, names, 1)
	got := names[0]
	assert.Equal(t, "current.example", got.Name)
	assert.True(t, answer.StartedAt.Equal(got.ObservedAt))
}

func TestReverseNameObservationLifetime(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.72"
	id := f.host(ip)
	repo := NewDNSCacheRepository(f.db)
	at := time.Now().UTC().Truncate(time.Microsecond)
	f.exec(`UPDATE address_periods SET changed_at = $1 WHERE ip_address = $2`, at.Add(-time.Hour), ip)
	seen := at.Add(-time.Minute)
	f.reverseAnswer(ip, seen, "first.example.test", "second.example.test", "second.example.test")
	want := []ObservedName{{Name: "first.example.test", ObservedAt: seen},
		{Name: "second.example.test", ObservedAt: seen}}
	check := func() {
		t.Helper()
		names := f.evidence(id).ReverseNames
		for i := range names {
			names[i].ObservedAt = names[i].ObservedAt.UTC()
		}
		assert.Equal(t, want, names)
	}
	check()
	f.reverseAnswer(ip, seen.Add(time.Second))
	check()
	require.NoError(t, repo.Replace(f.ctx, &DNSCacheAnswer{
		Direction: "reverse", LookupKey: ip, StartedAt: seen.Add(2 * time.Second),
		LastError: new("timeout"), TTLSeconds: 60, MaxTTLSeconds: 600,
	}))
	check()

	f.reverseAnswer(ip, at, "third.example.test", "second.example.test")
	want = []ObservedName{{Name: "second.example.test", ObservedAt: at},
		{Name: "third.example.test", ObservedAt: at}}
	check()
	// Old evidence can still explain a decision while the host holds the address.
	f.db.observationMaxAge = time.Microsecond
	assert.Empty(t, f.evidence(id).ReverseNames)
	_, err := repo.DeleteUnused(f.ctx, 72*time.Hour)
	require.NoError(t, err)
	assert.Equal(t, 1, f.count("SELECT count(*) FROM reverse_name_observations"))
	old := &HostSignals{}
	require.NoError(t, readReverseNames(f.ctx, f.db, []uuid.UUID{id}, evidenceWindow{until: at},
		map[uuid.UUID]*HostSignals{id: old}))
	assert.Len(t, old.ReverseNames, 2, "the historical resolver window can explain a decision")
	f.exec("DELETE FROM hosts WHERE id = $1", id)
	_, err = repo.DeleteUnused(f.ctx, 72*time.Hour)
	require.NoError(t, err)
	assert.Zero(t, f.count("SELECT count(*) FROM reverse_name_observations"))
}

func TestReverseNameObservationMigration(t *testing.T) {
	database := baselineDatabase(t)
	f := &retentionFixture{t: t, ctx: t.Context(), db: database}
	require.NoError(t, baselineOnly(t, database).Up(f.ctx))
	const currentIP, previousIP = "192.0.2.73", "192.0.2.74"
	current := f.host(currentIP)
	previous := f.host(previousIP)
	at := time.Now().UTC().Truncate(time.Microsecond)
	f.exec(`UPDATE address_periods SET changed_at = $1 WHERE ip_address = $2`, at.Add(-time.Minute), currentIP)
	f.exec(`INSERT INTO dns_cache (direction, lookup_key, resolved_value, resolved_at) VALUES
		('reverse', $1, 'fresh.example.test', $3::timestamptz),
		('reverse', $1, 'alias.example.test', $3 - interval '1 microsecond'),
		('reverse', $2, 'previous.example.test', $3 - interval '1 hour')`, currentIP, previousIP, at)
	f.exec(`INSERT INTO host_dns_records (host_id, record_type, value)
		VALUES ($1, 'PTR', 'copied.example.test')`, previous)
	require.NoError(t, NewMigrator(database.DB).Up(f.ctx))
	names := f.evidence(current).ReverseNames
	require.Len(t, names, 2)
	assert.Equal(t, "alias.example.test", names[0].Name)
	assert.Equal(t, "fresh.example.test", names[1].Name)
	assert.True(t, names[0].ObservedAt.Equal(at))
	assert.True(t, names[1].ObservedAt.Equal(at))
	assert.Empty(t, f.evidence(previous).ReverseNames)
}

func (f *retentionFixture) reverseAnswer(ip string, at time.Time, names ...string) {
	f.t.Helper()
	require.NoError(f.t, NewDNSCacheRepository(f.db).Replace(f.ctx, &DNSCacheAnswer{
		Direction: "reverse", LookupKey: ip, StartedAt: at.UTC().Truncate(time.Microsecond),
		Snapshot: f.read(at).Snapshot,
		Values:   names, TTLSeconds: 60, MaxTTLSeconds: 600,
	}))
}

func TestReverseLookupDuringMACConflict(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.75"
	id := f.host(ip)
	f.exec(`INSERT INTO host_mac_conflicts (host_id, reported_mac, mac_source)
		VALUES ($1, '02:00:5e:00:53:ab', 'arp')`, id)
	f.reverseAnswer(ip, time.Now(), "unowned.example.test")
	assert.Zero(t, f.count("SELECT count(*) FROM reverse_name_observations"))
}
