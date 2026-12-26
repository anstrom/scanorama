// Package dns provides cached DNS resolution for scanorama.
//
// It supports both forward lookups (hostname → []IP) and reverse lookups
// (IP → hostname) backed by the dns_cache database table.  Every result —
// including negative ones — is stored so that repeated queries hit the
// database instead of the OS resolver.
//
// TTL behavior
// -------------
// Each answer replaces all rows of its key.  Each cache row carries its own
// ttl_seconds value, which depends on the result:
//
//   - Records                      — TTL (default 1 h).
//   - No records (NXDOMAIN, empty) — 15 min, doubling to 24 h.
//   - Failure (timeout, SERVFAIL)  — 5 min, doubling to 6 h.
//
// The TTL doubles each time an expired key gives no records or fails again,
// and starts over once it resolves.  It varies by 10 % so that keys do not all
// expire together.  A lookup cut short by the caller's context is not cached.
//
// WithTTL and WithNegativeTTL override the first two starting values.
//
// Cache invalidation
// ------------------
// Entries expire passively when their TTL window closes; the next lookup for
// that key then triggers a fresh network query.  Two explicit invalidation
// methods are also provided:
//
//   - Invalidate(ctx, direction, key) — removes all rows for one key.
//   - InvalidateAll(ctx)              — truncates the entire dns_cache table.
//
// RefreshStale can be called from a background goroutine or scheduled job to
// proactively re-resolve entries whose TTL has already expired.
//
// Concurrency
// -----------
// Resolver is safe for concurrent use.  A singleflight group ensures that
// simultaneous callers for the same key share one in-flight network lookup.
package dns

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	// Only spreads out cache lookups; nothing here needs to be unpredictable.
	"math/rand/v2" // nosemgrep: go.lang.security.audit.crypto.math_random.math-random-used
	"net"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
)

// Direction distinguishes the two lookup directions stored in dns_cache.
type Direction string

const (
	DirectionForward Direction = "forward" // hostname → IP
	DirectionReverse Direction = "reverse" // IP       → hostname
)

// DefaultTTL is used for successful positive cache entries when the caller
// does not supply an explicit TTL via WithTTL.
const DefaultTTL = time.Hour

// DefaultNegativeTTL is how long the first "no records" answer is cached.
const DefaultNegativeTTL = 15 * time.Minute

const (
	// maxNegativeTTL limits the doubling of the TTL of "no records" answers.
	maxNegativeTTL = 24 * time.Hour
	// failureTTL is how long the first failed lookup is cached, and
	// maxFailureTTL limits its doubling.
	failureTTL    = 5 * time.Minute
	maxFailureTTL = 6 * time.Hour
	// ttlJitter is how far the TTL of such entries varies, as a fraction.
	ttlJitter = 0.1
)

// ErrNoRecords is returned by a Lookup method when DNS answered that there are
// no records (NXDOMAIN / empty answer section).  A lookup that got no answer
// (timeout, SERVFAIL, refused) returns another error, also from the cache.
var ErrNoRecords = errors.New("dns: lookup returned no records")

// entry is one row from the dns_cache table.
type entry struct {
	ID            uuid.UUID `db:"id"`
	Direction     Direction `db:"direction"`
	LookupKey     string    `db:"lookup_key"`
	ResolvedValue string    `db:"resolved_value"`
	ResolvedAt    time.Time `db:"resolved_at"`
	TTLSeconds    int       `db:"ttl_seconds"`
	LastError     *string   `db:"last_error"`
}

// fresh reports whether the entry is still within its TTL window.
func (e *entry) fresh() bool {
	return time.Since(e.ResolvedAt) < time.Duration(e.TTLSeconds)*time.Second
}

// Resolver performs cached DNS lookups.
type Resolver struct {
	cache       *db.DNSCacheRepository
	net         *net.Resolver // injectable for tests
	logger      *slog.Logger
	ttl         time.Duration
	negativeTTL time.Duration

	// lookupHostFn and lookupAddrFn can be replaced in tests to avoid
	// touching the network. When nil the real net.Resolver is used.
	lookupHostFn func(ctx context.Context, host string) ([]string, error)
	lookupAddrFn func(ctx context.Context, ip string) ([]string, error)

	// jitter returns a random TTL factor around 1; replaceable in tests.
	jitter func() float64

	// singleflight: sfKey → *call
	mu    sync.Mutex
	calls map[string]*call
}

// call represents an in-flight or recently completed singleflight lookup.
type call struct {
	wg  sync.WaitGroup
	val []string
	err error
}

// Option configures a Resolver.
type Option func(*Resolver)

// WithTTL overrides the default TTL for successful positive cache entries.
func WithTTL(d time.Duration) Option {
	return func(r *Resolver) { r.ttl = d }
}

// WithNegativeTTL overrides the TTL of the first "no records" answer.
func WithNegativeTTL(d time.Duration) Option {
	return func(r *Resolver) { r.negativeTTL = d }
}

// WithNetResolver replaces the underlying net.Resolver (useful in tests that
// want to verify the Option wiring without injecting lookupHostFn directly).
func WithNetResolver(nr *net.Resolver) Option {
	return func(r *Resolver) { r.net = nr }
}

// WithLogger sets the structured logger used for warnings and debug output.
func WithLogger(l *slog.Logger) Option {
	return func(r *Resolver) { r.logger = l }
}

// WithLookupAddrFn replaces the reverse-lookup function used by LookupAddr.
// Intended for testing so callers outside the dns package can inject a fake
// resolver without hitting the network.
func WithLookupAddrFn(fn func(ctx context.Context, ip string) ([]string, error)) Option {
	return func(r *Resolver) { r.lookupAddrFn = fn }
}

// WithLookupHostFn replaces the forward-lookup function used by LookupHost.
// Intended for testing so callers outside the dns package can inject a fake
// resolver without hitting the network.
func WithLookupHostFn(fn func(ctx context.Context, host string) ([]string, error)) Option {
	return func(r *Resolver) { r.lookupHostFn = fn }
}

// New creates a Resolver backed by the given database connection.
func New(database *db.DB, opts ...Option) *Resolver {
	r := &Resolver{
		cache:       db.NewDNSCacheRepository(database),
		net:         net.DefaultResolver,
		logger:      slog.Default(),
		ttl:         DefaultTTL,
		negativeTTL: DefaultNegativeTTL,
		jitter:      randomJitter,
		calls:       make(map[string]*call),
	}
	for _, o := range opts {
		o(r)
	}
	return r
}

// ─── public API ───────────────────────────────────────────────────────────────

// LookupHost resolves a hostname to one or more IP address strings.
// The cache is consulted first; a live lookup is only performed when all
// cached entries are stale or absent.
//
// On success the returned slice contains at least one element.
// ErrNoRecords is returned when the resolver returned an empty answer.
func (r *Resolver) LookupHost(ctx context.Context, host string) ([]string, error) {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return nil, fmt.Errorf("dns: empty hostname")
	}

	// Fast path: check cache.
	cached, err := r.getCachedEntries(ctx, DirectionForward, host)
	if err != nil {
		r.logger.Warn("dns cache read failed", "direction", "forward", "key", host, "error", err)
		// Non-fatal: fall through to live lookup.
	}
	if vals, ok, cachedErr := cachedAnswer(cached); ok {
		return vals, cachedErr
	}

	// Slow path: deduplicate concurrent callers via singleflight.
	sfKey := "forward:" + host
	return r.do(sfKey, func() ([]string, error) {
		return r.resolve(ctx, DirectionForward, host)
	})
}

// LookupAddr performs a reverse PTR lookup for the given IP address and
// returns the first hostname (trailing dot stripped).
// Results are cached; ErrNoRecords is returned for empty / NXDOMAIN responses.
func (r *Resolver) LookupAddr(ctx context.Context, ip string) (string, error) {
	ip = strings.TrimSpace(ip)
	if net.ParseIP(ip) == nil {
		return "", fmt.Errorf("dns: %q is not a valid IP address", ip)
	}

	// Fast path: check cache.
	cached, err := r.getCachedEntries(ctx, DirectionReverse, ip)
	if err != nil {
		r.logger.Warn("dns cache read failed", "direction", "reverse", "key", ip, "error", err)
	}
	if vals, ok, cachedErr := cachedAnswer(cached); ok {
		if cachedErr != nil {
			return "", cachedErr
		}
		return vals[0], nil
	}

	// Slow path.
	sfKey := "reverse:" + ip
	results, err := r.do(sfKey, func() ([]string, error) {
		return r.resolve(ctx, DirectionReverse, ip)
	})
	if err != nil {
		return "", err
	}
	// resolve returns either (nil, err) or ([]string{primary}, nil) here,
	// so results is guaranteed non-empty here.
	return results[0], nil
}

// Invalidate removes all dns_cache entries for the given direction and key,
// forcing the next lookup to perform a fresh network query.
//
// This is useful when an external event (e.g. a DHCP lease change or a manual
// host update) makes the cached value known-stale before its TTL expires.
func (r *Resolver) Invalidate(ctx context.Context, direction Direction, key string) error {
	if err := r.cache.Delete(ctx, string(direction), key); err != nil {
		return fmt.Errorf("dns: invalidate %s %q: %w", direction, key, err)
	}
	r.logger.Debug("dns: invalidated cache entry", "direction", direction, "key", key)
	return nil
}

// InvalidateAll truncates the entire dns_cache table.  All subsequent lookups
// will hit the network until their results are re-cached.
//
// Use with care — this is a heavy operation intended for administrative
// resets, not routine use.
func (r *Resolver) InvalidateAll(ctx context.Context) error {
	if err := r.cache.DeleteAll(ctx); err != nil {
		return fmt.Errorf("dns: invalidate all: %w", err)
	}
	r.logger.Info("dns: entire cache invalidated")
	return nil
}

// RefreshStale finds all dns_cache rows whose TTL has expired and
// re-resolves them.  It is intended to be called from a background goroutine
// or scheduled job; it respects the supplied context for cancellation.
func (r *Resolver) RefreshStale(ctx context.Context) error {
	stale, err := r.cache.ListStale(ctx)
	if err != nil {
		return fmt.Errorf("dns: failed to query stale entries: %w", err)
	}

	// Collect unique (direction, lookup_key) pairs — a single hostname can
	// have multiple resolved_value rows (one per A record) and we only want
	// to re-resolve each key once.
	type workItem struct {
		direction Direction
		key       string
	}
	seen := make(map[string]struct{})
	var work []workItem

	for i := range stale {
		direction, key := Direction(stale[i].Direction), stale[i].LookupKey
		dedupeKey := stale[i].Direction + ":" + key
		if _, exists := seen[dedupeKey]; exists {
			continue
		}
		seen[dedupeKey] = struct{}{}
		work = append(work, workItem{direction, key})
	}

	for _, item := range work {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var lookupErr error
		switch item.direction {
		case DirectionForward:
			_, lookupErr = r.LookupHost(ctx, item.key)
		case DirectionReverse:
			_, lookupErr = r.LookupAddr(ctx, item.key)
		}
		if lookupErr != nil && !errors.Is(lookupErr, ErrNoRecords) {
			r.logger.Warn("dns: stale refresh failed",
				"direction", item.direction, "key", item.key, "error", lookupErr)
		}
	}
	return nil
}

// ─── internal helpers ─────────────────────────────────────────────────────────

// do deduplicates concurrent callers for the same sfKey via a lightweight
// singleflight: the first caller performs the work while subsequent callers
// block and share the result.
func (r *Resolver) do(sfKey string, fn func() ([]string, error)) ([]string, error) {
	r.mu.Lock()
	if c, ok := r.calls[sfKey]; ok {
		r.mu.Unlock()
		c.wg.Wait()
		return c.val, c.err
	}
	c := &call{}
	c.wg.Add(1)
	r.calls[sfKey] = c
	r.mu.Unlock()

	c.val, c.err = fn()
	c.wg.Done()

	r.mu.Lock()
	delete(r.calls, sfKey)
	r.mu.Unlock()

	return c.val, c.err
}

// lookupResult is the outcome of one live lookup.  err is nil when it gave
// values, ErrNoRecords when DNS answered that there are none, and another
// error when the lookup failed.
type lookupResult struct {
	direction Direction
	key       string
	values    []string
	err       error
}

// failed reports whether the lookup got no answer.
func (res *lookupResult) failed() bool {
	return res.err != nil && !errors.Is(res.err, ErrNoRecords)
}

// resolve performs a live lookup and caches the result.
func (r *Resolver) resolve(ctx context.Context, dir Direction, key string) ([]string, error) {
	res := r.lookup(ctx, dir, key)
	// The caller giving up says nothing about the key.
	if contextErr(ctx) == nil {
		r.store(ctx, res)
	}
	return res.values, res.err
}

// lookup performs a live lookup: every address of a name, or the first name of
// an address.
func (r *Resolver) lookup(ctx context.Context, dir Direction, key string) lookupResult {
	lookupFn := r.lookupHostFn
	if dir == DirectionReverse {
		lookupFn = r.lookupAddrFn
	}
	if lookupFn == nil {
		lookupFn = r.net.LookupHost
		if dir == DirectionReverse {
			lookupFn = r.net.LookupAddr
		}
	}
	values, err := lookupFn(ctx, key)

	if dir == DirectionReverse && len(values) > 0 {
		// Some resolvers leave a trailing dot on PTR records.
		name := strings.TrimSuffix(values[0], ".")
		values = nil
		if name != "" {
			values = []string{name}
		}
	}

	res := lookupResult{direction: dir, key: key}
	switch {
	case isNoRecords(err), err == nil && len(values) == 0:
		res.err = ErrNoRecords
	case err != nil:
		res.err = fmt.Errorf("dns: %s lookup for %q: %w", dir, key, err)
	default:
		res.values = values
	}
	r.logger.Debug("dns: lookup complete", "direction", dir, "key", key, "values", res.values, "error", res.err)
	return res
}

// store replaces the cached rows of a key with the result of a live lookup.
// A cache write failure is only logged.
func (r *Resolver) store(ctx context.Context, res lookupResult) {
	answer := db.DNSCacheAnswer{
		Direction: string(res.direction),
		LookupKey: res.key,
		Values:    res.values,
	}
	jitter := r.jitter()
	seconds := func(d time.Duration) int { return max(1, int(d.Seconds()*jitter)) }
	switch {
	case res.err == nil:
		answer.TTLSeconds = int(r.ttl.Seconds())
		answer.MaxTTLSeconds = answer.TTLSeconds
	case res.failed():
		errStr := res.err.Error()
		answer.LastError = &errStr
		answer.TTLSeconds, answer.MaxTTLSeconds = seconds(failureTTL), seconds(maxFailureTTL)
	default:
		answer.TTLSeconds, answer.MaxTTLSeconds = seconds(r.negativeTTL), seconds(maxNegativeTTL)
	}

	if err := r.cache.Replace(ctx, &answer); err != nil {
		r.logger.Warn("dns: failed to cache answer", "direction", res.direction, "key", res.key, "error", err)
	}
}

// randomJitter returns a factor between 1-ttlJitter and 1+ttlJitter.
func randomJitter() float64 {
	return 1 - ttlJitter + 2*ttlJitter*rand.Float64() //nolint:gosec // not security-sensitive
}

// contextErr returns why ctx is done, or nil when it is not.  A lookup can time
// out at the deadline just before ctx itself reports it.
func contextErr(ctx context.Context) error {
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}
	return ctx.Err()
}

// isNoRecords reports whether a lookup error is DNS answering that the name
// does not exist or has no records, which net reports as an error.
func isNoRecords(err error) bool {
	var dnsErr *net.DNSError
	return errors.Is(err, ErrNoRecords) || (errors.As(err, &dnsErr) && dnsErr.IsNotFound)
}

// getCachedEntries returns all dns_cache rows matching direction + key,
// sorted by resolved_at descending so the freshest entry is first.
func (r *Resolver) getCachedEntries(ctx context.Context, dir Direction, key string) ([]*entry, error) {
	rows, err := r.cache.List(ctx, string(dir), key)
	if err != nil {
		return nil, err
	}
	var entries []*entry
	for i := range rows {
		entries = append(entries, &entry{
			ID:            rows[i].ID,
			Direction:     Direction(rows[i].Direction),
			LookupKey:     rows[i].LookupKey,
			ResolvedValue: rows[i].ResolvedValue,
			ResolvedAt:    rows[i].ResolvedAt,
			TTLSeconds:    rows[i].TTLSeconds,
			LastError:     rows[i].LastError,
		})
	}
	return entries, nil
}

// cachedAnswer returns the answer held by a key's cache rows, freshest first,
// and whether there is one that has not expired.  The error is ErrNoRecords
// for a cached "no records" answer and another one for a cached failure.
func cachedAnswer(entries []*entry) (values []string, ok bool, err error) {
	if len(entries) == 0 || !entries[0].fresh() {
		return nil, false, nil
	}
	if newest := entries[0]; newest.ResolvedValue == "" {
		if newest.LastError != nil {
			return nil, true, fmt.Errorf("dns: cached failure: %s", *newest.LastError)
		}
		return nil, true, ErrNoRecords
	}
	values = append(values, entries[0].ResolvedValue)
	for _, e := range entries[1:] {
		if e.ResolvedValue != "" && e.fresh() {
			values = append(values, e.ResolvedValue)
		}
	}
	return values, true, nil
}
