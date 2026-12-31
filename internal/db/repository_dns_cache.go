// Package db provides typed repository for the DNS lookup cache.
package db

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

// DNSCacheEntry is one row of the dns_cache table: one resolved value for a
// lookup key in one direction. An empty ResolvedValue means the lookup gave no
// value: it failed with LastError or, when that is nil, there are no records.
type DNSCacheEntry struct {
	ID            uuid.UUID
	Direction     string
	LookupKey     string
	ResolvedValue string
	ResolvedAt    time.Time
	TTLSeconds    int
	LastError     *string
}

// DNSCacheAnswer is the complete result of one lookup. Without Values the key
// has no records or, with a LastError, the lookup failed. The TTL of such an
// answer doubles each time it follows an expired one, up to MaxTTLSeconds.
type DNSCacheAnswer struct {
	StartedAt     time.Time
	Snapshot      string // database snapshot from before a live reverse lookup
	Direction     string
	LookupKey     string
	Values        []string
	TTLSeconds    int
	MaxTTLSeconds int
	LastError     *string
}

// DNSCacheKey identifies what was looked up: a name or an address.
type DNSCacheKey struct {
	Direction string
	LookupKey string
	NoAnswer  bool // the last lookup gave no records or failed
}

// dnsCacheKeyInUse is true for a dns_cache row whose key is the address, the
// hostname or the PTR name of a current host.
const dnsCacheKeyInUse = `CASE direction
		    WHEN 'reverse' THEN lookup_key IN (
		        SELECT host(ip_address) FROM hosts WHERE NOT ip_vacated)
		    ELSE lookup_key IN (
		        SELECT lower(hostname) FROM hosts WHERE hostname IS NOT NULL AND NOT ip_vacated
		        UNION ALL
		        SELECT lower(r.value) FROM host_dns_records r
		        JOIN hosts h ON h.id = r.host_id
		        WHERE r.record_type = 'PTR' AND NOT h.ip_vacated)
		    END`

// DNSCacheRepository stores and retrieves cached DNS lookups.
type DNSCacheRepository struct {
	db *DB
}

// NewDNSCacheRepository creates a new DNSCacheRepository.
func NewDNSCacheRepository(db *DB) *DNSCacheRepository {
	return &DNSCacheRepository{db: db}
}

// BeginRead captures address ownership before a reverse lookup.
func (r *DNSCacheRepository) BeginRead(ctx context.Context) (EvidenceRead, error) {
	return r.db.beginRead(ctx)
}

// List returns every cached entry for direction and key, freshest first and
// the values of one answer in its order.
func (r *DNSCacheRepository) List(ctx context.Context, direction, key string) ([]DNSCacheEntry, error) {
	const query = `
		SELECT id, direction, lookup_key, resolved_value, resolved_at,
		       ttl_seconds, last_error
		FROM dns_cache
		WHERE direction = $1 AND lookup_key = $2
		ORDER BY resolved_at DESC`

	rows, err := r.db.QueryContext(ctx, query, direction, key)
	if err != nil {
		return nil, fmt.Errorf("list dns cache entries: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var entries []DNSCacheEntry
	for rows.Next() {
		var e DNSCacheEntry
		if err := rows.Scan(
			&e.ID, &e.Direction, &e.LookupKey, &e.ResolvedValue,
			&e.ResolvedAt, &e.TTLSeconds, &e.LastError,
		); err != nil {
			return nil, fmt.Errorf("list dns cache entries: scan row: %w", err)
		}
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list dns cache entries: %w", err)
	}
	return entries, nil
}

// ListRefreshable returns up to 500 keys of current hosts whose TTL has expired,
// with resolved keys first, then addresses without a name whose host is
// up. Many routers name a device only while it is connected. Other keys without
// an answer are left to the next lookup that asks for them. Each group is oldest first.
func (r *DNSCacheRepository) ListRefreshable(ctx context.Context) ([]DNSCacheKey, error) {
	const query = `
		SELECT direction, lookup_key, BOOL_AND(resolved_value = '') AS no_answer
		FROM dns_cache
		WHERE (resolved_value <> '' OR direction = 'reverse' AND lookup_key IN (
		        SELECT host(ip_address) FROM hosts WHERE status = 'up' AND NOT ip_vacated))
		  AND resolved_at + (ttl_seconds * interval '1 second') < NOW()
		  AND ` + dnsCacheKeyInUse + `
		GROUP BY direction, lookup_key
		ORDER BY no_answer, MIN(resolved_at)
		LIMIT 500`

	rows, err := r.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("list refreshable dns cache keys: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var keys []DNSCacheKey
	for rows.Next() {
		var k DNSCacheKey
		if err := rows.Scan(&k.Direction, &k.LookupKey, &k.NoAnswer); err != nil {
			return nil, fmt.Errorf("list refreshable dns cache keys: scan row: %w", err)
		}
		keys = append(keys, k)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list refreshable dns cache keys: %w", err)
	}
	return keys, nil
}

// DeleteUnused deletes the entries that were last looked up more than maxAge
// ago and whose key no current host uses, and returns how many there were.
// It also removes reverse name observations for addresses without a holder.
func (r *DNSCacheRepository) DeleteUnused(ctx context.Context, maxAge time.Duration) (int64, error) {
	const query = `
		WITH expired_names AS (
		    DELETE FROM reverse_name_observations dns
		    WHERE NOT EXISTS (SELECT 1 FROM hosts WHERE ip_address = dns.ip_address AND NOT ip_vacated)
		)
		DELETE FROM dns_cache
		WHERE resolved_at < NOW() - ($1::bigint * interval '1 second')
		  AND NOT (` + dnsCacheKeyInUse + `)`

	res, err := r.db.ExecContext(ctx, query, int64(maxAge.Seconds()))
	if err != nil {
		return 0, fmt.Errorf("delete unused dns cache entries: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("delete unused dns cache entries: %w", err)
	}
	return n, nil
}

// Replace stores answer as the only one for its direction and key: values the
// answer does not contain are deleted, the others are inserted or refreshed.
// One statement does both, so readers never see a partial answer. Writers of the
// same key take turns, so the rows of two answers never mix. resolved_at keeps
// the order of the values.
//
// An answer without values doubles the TTL of an expired one before it, and
// keeps the TTL of one that has not expired, which a concurrent lookup stored.
// An answer with values deletes that row, so the next one starts over.
// Positive reverse answers also update the address's name evidence in the same
// transaction.
func (r *DNSCacheRepository) Replace(ctx context.Context, answer *DNSCacheAnswer) error {
	// The lock is a statement of its own: the next one then sees the rows that
	// the previous holder committed.
	const lock = `SELECT pg_advisory_xact_lock(hashtextextended($1::text || ':' || $2::text, 0))`
	const query = `
		WITH superseded AS (
		    DELETE FROM dns_cache
		    WHERE direction = $1::text AND lookup_key = $2::text
		      AND resolved_value <> ALL($3::text[])
		)
		INSERT INTO dns_cache
		    (direction, lookup_key, resolved_value, resolved_at, ttl_seconds, last_error)
		SELECT $1::text, $2::text, v, $7::timestamptz - (MIN(n) - 1) * interval '1 microsecond', $4::int, $5::text
		FROM unnest($3::text[]) WITH ORDINALITY AS answer(v, n)
		GROUP BY v
		ON CONFLICT ON CONSTRAINT uq_dns_cache_entry DO UPDATE SET
		    resolved_at  = EXCLUDED.resolved_at,
		    ttl_seconds  = CASE
		        WHEN EXCLUDED.resolved_value <> '' THEN EXCLUDED.ttl_seconds
		        WHEN dns_cache.resolved_at + (dns_cache.ttl_seconds * interval '1 second') > NOW()
		            THEN GREATEST(EXCLUDED.ttl_seconds, LEAST(dns_cache.ttl_seconds, $6::int))
		        ELSE GREATEST(EXCLUDED.ttl_seconds, LEAST(dns_cache.ttl_seconds * 2, $6::int))
		        END,
		    last_error   = EXCLUDED.last_error`

	values := answer.Values
	if len(values) == 0 {
		values = []string{""}
	}
	tx, err := r.db.BeginTx(ctx)
	if err != nil {
		return fmt.Errorf("replace dns cache entries: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, lock, answer.Direction, answer.LookupKey); err != nil {
		return fmt.Errorf("replace dns cache entries: lock key: %w", err)
	}
	if _, err := tx.ExecContext(ctx, query,
		answer.Direction, answer.LookupKey, pq.Array(values), answer.TTLSeconds, answer.LastError,
		answer.MaxTTLSeconds, answer.StartedAt,
	); err != nil {
		return fmt.Errorf("replace dns cache entries: %w", err)
	}
	if answer.Direction == "reverse" && answer.Snapshot != "" && answer.LastError == nil && len(answer.Values) != 0 {
		read := EvidenceRead{Snapshot: answer.Snapshot, ObservedAt: answer.StartedAt}
		if _, err := tx.ExecContext(ctx, storeReverseNamesSQL,
			evidenceArgs(uuid.Nil, answer.LookupKey, read, time.Now(), pq.Array(answer.Values))...); err != nil {
			return fmt.Errorf("store reverse name observations: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("replace dns cache entries: commit: %w", err)
	}
	return nil
}

// Store a whole positive answer, with a common lookup time for all names.
// The ownership check rejects changed address periods and pending MAC conflicts.
// A slow older lookup cannot replace a newer observation.
const storeReverseNamesSQL = withEvidence + `
	INSERT INTO reverse_name_observations (ip_address, period, observed_at, names)
	SELECT (held.origin).address, (held.origin).period, (held.origin).observed_at, names.ptr_names
	FROM held
	CROSS JOIN (
	    SELECT array_agg(DISTINCT name ORDER BY name) AS ptr_names
	    FROM unnest($6::text[]) AS answer(name) WHERE name <> ''
	) names
	WHERE (held.origin).observed_at IS NOT NULL AND names.ptr_names IS NOT NULL
	ON CONFLICT (ip_address) DO UPDATE SET
	    period = EXCLUDED.period, observed_at = EXCLUDED.observed_at, names = EXCLUDED.names
	WHERE (reverse_name_observations.period, reverse_name_observations.observed_at)
	    < (EXCLUDED.period, EXCLUDED.observed_at)`

// Delete removes every entry for direction and key.
func (r *DNSCacheRepository) Delete(ctx context.Context, direction, key string) error {
	if _, err := r.db.ExecContext(ctx,
		`DELETE FROM dns_cache WHERE direction = $1 AND lookup_key = $2`, direction, key,
	); err != nil {
		return fmt.Errorf("delete dns cache entries: %w", err)
	}
	return nil
}

// DeleteAll empties the cache.
func (r *DNSCacheRepository) DeleteAll(ctx context.Context) error {
	if _, err := r.db.ExecContext(ctx, `DELETE FROM dns_cache`); err != nil {
		return fmt.Errorf("delete all dns cache entries: %w", err)
	}
	return nil
}
