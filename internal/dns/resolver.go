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
// re-resolve the expired names and addresses of current hosts and to delete
// entries no host uses.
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

	// unusedEntryAge is how long an entry that no host uses is kept.
	unusedEntryAge = 3 * 24 * time.Hour
	// resolverDownAfter is how many lookups in a row must fail during a refresh
	// to conclude that the resolver is down.
	resolverDownAfter = 3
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
		return r.resolve(ctx, DirectionForward, host, resolvedBefore(cached))
	})
}

// LookupAddr performs a reverse PTR lookup for the given IP address and
// returns the first hostname (trailing dot stripped).
// Results are cached; ErrNoRecords is returned for empty / NXDOMAIN responses.
func (r *Resolver) LookupAddr(ctx context.Context, ip string) (string, error) {
	names, _, err := r.LookupAddrNames(ctx, ip)
	if err != nil {
		return "", err
	}
	return names[0], nil
}

// LookupAddrNames is LookupAddr for every name of the address, at least one
// when err is nil.  It also reports whether the answer, which may be an error,
// came from the cache.
func (r *Resolver) LookupAddrNames(ctx context.Context, ip string) (names []string, fromCache bool, err error) {
	ip = strings.TrimSpace(ip)
	if net.ParseIP(ip) == nil {
		return nil, false, fmt.Errorf("dns: %q is not a valid IP address", ip)
	}

	// Fast path: check cache.
	cached, err := r.getCachedEntries(ctx, DirectionReverse, ip)
	if err != nil {
		r.logger.Warn("dns cache read failed", "direction", "reverse", "key", ip, "error", err)
	}
	if vals, ok, cachedErr := cachedAnswer(cached); ok {
		return vals, true, cachedErr
	}

	// Slow path.
	names, err = r.resolveAddr(ctx, ip, resolvedBefore(cached))
	return names, false, err
}

// LookupAddrLive is LookupAddrNames without reading the cache, for a caller
// that knows of a name the cached answer does not have.  The answer is cached,
// so asking again needs a new reason: a caller that repeats it for the same
// name defeats the back-off of negative answers.
func (r *Resolver) LookupAddrLive(ctx context.Context, ip string) ([]string, error) {
	ip = strings.TrimSpace(ip)
	if net.ParseIP(ip) == nil {
		return nil, fmt.Errorf("dns: %q is not a valid IP address", ip)
	}
	return r.resolveAddr(ctx, ip, true)
}

// resolveAddr performs a live reverse lookup shared by concurrent callers.
func (r *Resolver) resolveAddr(ctx context.Context, ip string, resolvedBefore bool) ([]string, error) {
	return r.do("reverse:"+ip, func() ([]string, error) {
		return r.resolve(ctx, DirectionReverse, ip, resolvedBefore)
	})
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

// RefreshStale re-resolves the expired names and addresses of current hosts and
// deletes old entries that no host uses.  It is intended to be called from a
// background goroutine or scheduled job; it respects the supplied context for
// cancellation.
//
// Of the keys without an answer, only addresses of hosts that are up are asked
// for again. Previously answered keys go first so they can detect an outage.
// In the second group each failure is cached before checking the stop threshold.
func (r *Resolver) RefreshStale(ctx context.Context) error {
	removed, err := r.cache.DeleteUnused(ctx, unusedEntryAge)
	if err != nil {
		return fmt.Errorf("dns: %w", err)
	}
	keys, err := r.cache.ListRefreshable(ctx)
	if err != nil {
		return fmt.Errorf("dns: failed to query stale entries: %w", err)
	}
	// ListRefreshable places previously answered keys first.
	split := len(keys)
	for i, key := range keys {
		if key.NoAnswer {
			split = i
			break
		}
	}

	run := refreshRun{resolver: r}
	for _, group := range [][]db.DNSCacheKey{keys[:split], keys[split:]} {
		failure, err := run.refresh(ctx, group)
		if err != nil {
			return err
		}
		if failure != nil {
			r.logger.Warn("dns: cache refresh stopped, the resolver does not answer",
				"refreshed", run.refreshed, "no_records", run.noRecords, "failed", run.failed, "removed", removed,
				"left", len(keys)-run.refreshed-run.noRecords-run.failed, "error", failure)
			return nil
		}
	}
	r.logger.Info("dns: cache refreshed",
		"refreshed", run.refreshed, "no_records", run.noRecords, "failed", run.failed, "removed", removed)
	return nil
}

// refreshRun counts the results of one RefreshStale run. Failures of previously
// answered keys are held back until another lookup is answered.
type refreshRun struct {
	resolver    *Resolver
	unconfirmed []lookupResult

	refreshed, noRecords, failed int
}

// refresh returns a lookup failure when its group stops and a context error
// when the refresh is canceled.
func (run *refreshRun) refresh(ctx context.Context, keys []db.DNSCacheKey) (failure, canceled error) {
	rand.Shuffle(len(keys), func(i, j int) { keys[i], keys[j] = keys[j], keys[i] })
	consecutiveFailures := 0
	for _, key := range keys {
		if err := contextErr(ctx); err != nil {
			return nil, err
		}
		res := run.resolver.lookup(ctx, Direction(key.Direction), key.LookupKey)
		res.resolvedBefore = !key.NoAnswer
		if err := contextErr(ctx); err != nil {
			return nil, err
		}
		if key.NoAnswer {
			run.store(ctx, res)
		} else {
			run.add(ctx, res)
		}
		if !res.failed() {
			consecutiveFailures = 0
			continue
		}
		consecutiveFailures++
		if consecutiveFailures >= resolverDownAfter {
			return res.err, nil
		}
	}
	run.flush(ctx)
	return nil, nil
}

func (run *refreshRun) add(ctx context.Context, res lookupResult) {
	if res.failed() {
		run.unconfirmed = append(run.unconfirmed, res)
		return
	}
	run.flush(ctx)
	run.store(ctx, res)
}

// flush stores the failures held back so far.
func (run *refreshRun) flush(ctx context.Context) {
	for _, res := range run.unconfirmed {
		run.store(ctx, res)
	}
	run.unconfirmed = nil
}

func (run *refreshRun) store(ctx context.Context, res lookupResult) {
	switch {
	case res.err == nil:
		run.refreshed++
	case res.failed():
		run.failed++
	default:
		run.noRecords++
	}
	run.resolver.store(ctx, res)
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
	startedAt time.Time
	snapshot  string
	direction Direction
	key       string
	values    []string
	err       error

	resolvedBefore bool // the previous answer had values
}

// failed reports whether the lookup got no answer.
func (res *lookupResult) failed() bool {
	return res.err != nil && !errors.Is(res.err, ErrNoRecords)
}

// resolve performs a live lookup and caches the result.
func (r *Resolver) resolve(ctx context.Context, dir Direction, key string, resolvedBefore bool) ([]string, error) {
	res := r.lookup(ctx, dir, key)
	// The caller giving up says nothing about the key.
	if contextErr(ctx) == nil {
		res.resolvedBefore = resolvedBefore
		r.store(ctx, res)
	}
	return res.values, res.err
}

// lookup performs a live lookup: every address of a name, or every name of an
// address.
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
	// A reverse lookup belongs to the holder at the start of the lookup.
	// The address can change hands before this result reaches the cache.
	var snapshot string
	if dir == DirectionReverse {
		read, err := r.cache.BeginRead(ctx)
		if err != nil {
			r.logger.Debug("dns: could not capture reverse lookup ownership", "ip", key, "error", err)
		}
		snapshot = read.Snapshot
	}
	startedAt := time.Now().UTC().Truncate(time.Microsecond)
	values, err := lookupFn(ctx, key)

	if dir == DirectionReverse {
		// Some resolvers leave a trailing dot on PTR records.
		names := make([]string, 0, len(values))
		for _, value := range values {
			if name := strings.TrimSuffix(value, "."); name != "" {
				names = append(names, name)
			}
		}
		values = names
	}

	res := lookupResult{direction: dir, key: key, startedAt: startedAt, snapshot: snapshot}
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

// store replaces the cached rows of a key with the result of a live lookup and
// warns when a key that resolved before no longer does.  A cache write failure
// is only logged.
func (r *Resolver) store(ctx context.Context, res lookupResult) {
	answer := db.DNSCacheAnswer{
		StartedAt: res.startedAt,
		Snapshot:  res.snapshot,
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
	if res.err != nil && res.resolvedBefore {
		r.logger.Warn("dns: name or address no longer resolves",
			"direction", res.direction, "key", res.key, "error", res.err)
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

// resolvedBefore reports whether the newest of a key's cache rows has a value.
func resolvedBefore(entries []*entry) bool {
	return len(entries) > 0 && entries[0].ResolvedValue != ""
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
