//go:build integration

package enrichment

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	internaldns "github.com/anstrom/scanorama/internal/dns"
	"github.com/anstrom/scanorama/test/helpers"
)

// The names differ per run: the DNS cache they are stored in is shared.
var (
	oldPTRName = "old-" + uuid.NewString()[:8] + ".example.com"
	newPTRName = "new-" + uuid.NewString()[:8] + ".example.com"
)

// ptrHost is a stored host whose PTR lookups give the answer a test sets.
type ptrHost struct {
	t        *testing.T
	database *db.DB
	id       uuid.UUID
	ip       string

	names []string // the live PTR answer
	err   error
	live  int // live PTR lookups made

	onForward func() // runs during the forward lookup of the PTR name
}

// newPTRHost stores a host with the custom name "custom" and the given
// hostname and source; an empty one is stored as NULL.
func newPTRHost(t *testing.T, hostname, source string) *ptrHost {
	t.Helper()
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	database, _, err := helpers.ConnectToTestDatabase(context.Background())
	if err != nil {
		t.Skipf("test database unavailable: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return newPTRHostIn(t, database, hostname, source)
}

func newPTRHostIn(t *testing.T, database *db.DB, hostname, source string) *ptrHost {
	t.Helper()
	ctx := context.Background()
	id := uuid.New()
	ip := net.ParseIP("2001:db8:" + id.String()[:4] + ":" + id.String()[4:8] + "::53").String()
	_, err := database.ExecContext(ctx, `
		INSERT INTO hosts (id, ip_address, custom_name, hostname, hostname_source)
		VALUES ($1, $2, 'custom', NULLIF($3, ''), NULLIF($4, ''))`, id, ip, hostname, source)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := database.ExecContext(ctx, `DELETE FROM hosts WHERE id = $1`, id)
		assert.NoError(t, err)
		_, err = database.ExecContext(ctx,
			`DELETE FROM dns_cache WHERE lookup_key IN ($1, $2, $3)`, ip, oldPTRName, newPTRName)
		assert.NoError(t, err)
		_, err = database.ExecContext(ctx, `DELETE FROM reverse_name_observations WHERE ip_address = $1`, ip)
		assert.NoError(t, err)
	})
	written, err := db.NewDNSRepository(database).UpsertDNSRecords(ctx, id,
		db.IPAddr{IP: net.ParseIP(ip)}, []db.DNSRecord{{RecordType: "PTR", Value: oldPTRName}})
	require.NoError(t, err)
	require.True(t, written)
	return &ptrHost{t: t, database: database, id: id, ip: ip}
}

// cache stores a fresh PTR answer; an empty name means "no records".
func (h *ptrHost) cache(name string) {
	h.t.Helper()
	cache := db.NewDNSCacheRepository(h.database)
	read, err := cache.BeginRead(h.t.Context())
	require.NoError(h.t, err)
	answer := &db.DNSCacheAnswer{
		StartedAt: read.ObservedAt, Snapshot: read.Snapshot,
		Direction: string(internaldns.DirectionReverse), LookupKey: h.ip, TTLSeconds: 3600, MaxTTLSeconds: 3600,
	}
	if name != "" {
		answer.Values = []string{name}
	}
	require.NoError(h.t, cache.Replace(h.t.Context(), answer))
}

// scan stores the host the way a scan that found the PTR name does, and returns
// it as the scan hands it to enrichment.
func (h *ptrHost) scan(ptrName string) *db.Host {
	h.t.Helper()
	host, err := db.NewHostRepository(h.database).UpsertForScanWithPTR(
		context.Background(), db.IPAddr{IP: net.ParseIP(h.ip)}, db.HostStatusUp, ptrName, "", time.Time{})
	require.NoError(h.t, err)
	return host
}

// load reads the host the way post-discovery enrichment does.
func (h *ptrHost) load() *db.Host {
	h.t.Helper()
	host, err := db.NewHostRepository(h.database).GetByIP(context.Background(), db.IPAddr{IP: net.ParseIP(h.ip)})
	require.NoError(h.t, err)
	return host
}

func (h *ptrHost) enrich(host *db.Host) {
	h.t.Helper()
	resolver := internaldns.New(h.database,
		internaldns.WithLookupAddrFn(func(context.Context, string) ([]string, error) {
			h.live++
			return h.names, h.err
		}),
		internaldns.WithLookupHostFn(func(context.Context, string) ([]string, error) {
			if h.onForward != nil {
				h.onForward()
			}
			return []string{h.ip}, nil
		}),
	)
	enricher := NewDNSEnricher(resolver, db.NewDNSRepository(h.database), db.NewHostRepository(h.database)).
		WithNetResolver(&fakeNetResolver{})
	require.NoError(h.t, enricher.EnrichHost(context.Background(), host))
}

// assertName checks the stored hostname and source, "" for NULL, and that the
// custom name is untouched.
func (h *ptrHost) assertName(hostname, source string) {
	h.t.Helper()
	host, err := db.NewHostRepository(h.database).GetHost(context.Background(), h.id)
	require.NoError(h.t, err)
	value := func(s *string) string {
		if s == nil {
			return ""
		}
		assert.NotEmpty(h.t, *s, "an absent name is stored as NULL")
		return *s
	}
	assert.Equal(h.t, hostname, value(host.Hostname), "hostname")
	assert.Equal(h.t, source, value(host.HostnameSource), "hostname source")
	assert.Equal(h.t, "custom", value(host.CustomName), "custom name")
}

func (h *ptrHost) assertPTRRecords(want ...string) {
	h.t.Helper()
	records, err := db.NewDNSRepository(h.database).ListDNSRecords(context.Background(), h.id)
	require.NoError(h.t, err)
	got := make([]string, 0)
	for _, r := range records {
		if r.RecordType == "PTR" {
			got = append(got, r.Value)
		}
	}
	assert.ElementsMatch(h.t, want, got, "PTR records")
}

// keptSources are the hostname sources DNS enrichment leaves alone; "" is a
// name without a recorded source.
var keptSources = []string{"manual", "mdns", "snmp", "cert", ""}

func TestEnrichHost_PTRRemovedWithoutObservation(t *testing.T) {
	t.Run("ptr", func(t *testing.T) {
		h := newPTRHost(t, oldPTRName, "ptr")
		h.err = internaldns.ErrNoRecords
		h.enrich(h.load())
		h.assertName("", "")
		h.assertPTRRecords()

		// The host is free for the next name.
		h.names, h.err = []string{newPTRName}, nil
		h.cache(newPTRName)
		h.enrich(h.load())
		h.assertName(newPTRName, "ptr")
	})
	for _, source := range keptSources {
		t.Run("source "+source, func(t *testing.T) {
			h := newPTRHost(t, oldPTRName, source)
			h.err = internaldns.ErrNoRecords
			h.enrich(h.load())
			h.assertName(oldPTRName, source)
			h.assertPTRRecords()
		})
	}
}

func TestEnrichHost_KeepsObservedPTRThroughEmptyAnswer(t *testing.T) {
	h := newPTRHost(t, "", "")
	h.names = []string{newPTRName}
	h.enrich(h.load())
	h.assertName(newPTRName, "ptr")
	repo := db.NewHostRepository(h.database)
	readNames := func() []db.ObservedName {
		h.t.Helper()
		evidence, err := repo.HostEvidence(t.Context(), []uuid.UUID{h.id}, time.Now())
		require.NoError(t, err)
		require.Contains(t, evidence, h.id)
		return evidence[h.id].ReverseNames
	}
	observed := readNames()
	require.Len(t, observed, 1)
	require.Equal(t, newPTRName, observed[0].Name)

	require.NoError(t, db.NewDNSCacheRepository(h.database).Delete(t.Context(), "reverse", h.ip))
	h.names, h.err = nil, internaldns.ErrNoRecords
	h.enrich(h.load())
	h.enrich(h.load())
	assert.Equal(t, 2, h.live, "the next enrichment honors the negative cache")
	h.assertName(newPTRName, "ptr")
	h.assertPTRRecords(newPTRName)
	assert.Equal(t, observed, readNames())

	_, err := h.database.ExecContext(t.Context(), `
		WITH past AS (
			UPDATE address_periods SET changed_at = now() - interval '32 days' WHERE ip_address = $1
		)
		UPDATE reverse_name_observations SET observed_at = now() - interval '31 days' WHERE ip_address = $1`, h.ip)
	require.NoError(t, err)
	h.enrich(h.load())
	h.assertName("", "")
	h.assertPTRRecords()
	assert.Empty(t, readNames())
}

func TestEnrichHost_RevivesKeptNameAndConfirmsNewScanName(t *testing.T) {
	h := newPTRHost(t, "", "")
	h.cache(oldPTRName)
	h.cache("")
	h.enrich(h.load())
	h.assertName(oldPTRName, "ptr")
	h.assertPTRRecords(oldPTRName)
	assert.Zero(t, h.live)

	h.names = []string{newPTRName}
	h.enrich(h.scan(newPTRName))
	h.assertName(newPTRName, "ptr")
	h.assertPTRRecords(newPTRName)
	assert.Equal(t, 1, h.live, "a name outside the kept answer needs confirmation")
}

func TestEnrichHost_KeptNameReplacesUnconfirmedScanName(t *testing.T) {
	h := newPTRHost(t, "", "")
	h.cache(oldPTRName)
	h.cache("")
	h.err = internaldns.ErrNoRecords
	h.enrich(h.scan(newPTRName))
	assert.Equal(t, 1, h.live)
	h.assertName(oldPTRName, "ptr")
	h.assertPTRRecords(oldPTRName)
}

func TestEnrichHost_RejectsUnownedWarmPTR(t *testing.T) {
	for _, mode := range []string{"before first holder", "transfer", "delete and recreate"} {
		t.Run(mode, func(t *testing.T) {
			h := newPTRHost(t, "", "")
			ctx := t.Context()
			if mode == "before first holder" {
				_, err := h.database.ExecContext(ctx, "UPDATE hosts SET ip_vacated=true WHERE id=$1", h.id)
				require.NoError(t, err)
			}
			h.cache(oldPTRName)

			if mode == "delete and recreate" {
				_, err := h.database.ExecContext(ctx, "DELETE FROM hosts WHERE id=$1", h.id)
				require.NoError(t, err)
			} else {
				_, err := h.database.ExecContext(ctx, "UPDATE hosts SET ip_vacated=true WHERE id=$1", h.id)
				require.NoError(t, err)
			}
			next := uuid.New()
			_, err := h.database.ExecContext(ctx,
				"INSERT INTO hosts (id, ip_address, custom_name) VALUES ($1,$2,'custom')", next, h.ip)
			require.NoError(t, err)
			t.Cleanup(func() {
				_, err := h.database.ExecContext(context.Background(), "DELETE FROM hosts WHERE id=$1", next)
				assert.NoError(t, err)
			})
			h.id = next
			h.names = []string{newPTRName}
			h.enrich(h.load())
			h.assertName(newPTRName, "ptr")
			h.assertPTRRecords(newPTRName)
			assert.Equal(t, 1, h.live)
		})
	}
}

func TestEnrichHost_PTRChanged(t *testing.T) {
	t.Run("ptr", func(t *testing.T) {
		h := newPTRHost(t, oldPTRName, "ptr")
		h.names = []string{newPTRName}
		h.enrich(h.load())
		h.assertName(newPTRName, "ptr")
		h.assertPTRRecords(newPTRName)
	})
	for _, source := range keptSources {
		t.Run("source "+source, func(t *testing.T) {
			h := newPTRHost(t, oldPTRName, source)
			h.names = []string{newPTRName}
			h.enrich(h.load())
			h.assertName(oldPTRName, source)
			h.assertPTRRecords(newPTRName)
		})
	}
}

// A name without a source stays unknown even while it equals the PTR name: a
// user may have typed it.
func TestEnrichHost_PTREqualsNameWithoutSource(t *testing.T) {
	h := newPTRHost(t, oldPTRName, "")
	h.names = []string{oldPTRName}
	h.enrich(h.load())
	h.assertName(oldPTRName, "")
}

func TestEnrichHost_PTRLookupFails(t *testing.T) {
	for name, err := range map[string]error{
		"timeout":        &net.DNSError{Err: "i/o timeout", IsTimeout: true},
		"server failure": &net.DNSError{Err: "server misbehaving", IsTemporary: true},
		"outage":         errors.New("network unreachable"),
	} {
		t.Run(name, func(t *testing.T) {
			h := newPTRHost(t, oldPTRName, "ptr")
			h.err = err
			h.enrich(h.load())
			h.assertName(oldPTRName, "ptr")
			h.assertPTRRecords(oldPTRName)
		})
	}
}

func TestEnrichHost_PTRNameRecordsSource(t *testing.T) {
	h := newPTRHost(t, "", "")
	h.names = []string{newPTRName}
	h.enrich(h.load())
	h.assertName(newPTRName, "ptr")
}

// A scan reads the PTR record itself, so the cached answer can be older than
// the host's name. It must not undo that name.
func TestEnrichHost_CachedPTRAnswerContradictsName(t *testing.T) {
	t.Run("the live answer has the name", func(t *testing.T) {
		for name, cached := range map[string]string{"no records cached": "", "former name cached": oldPTRName} {
			t.Run(name, func(t *testing.T) {
				h := newPTRHost(t, newPTRName, "ptr")
				h.cache(cached)
				h.names = []string{newPTRName}
				h.enrich(h.load())
				h.assertName(newPTRName, "ptr")
				h.assertPTRRecords(newPTRName)
				assert.Equal(t, 1, h.live)

				// The live answer is cached.
				h.enrich(h.load())
				h.assertName(newPTRName, "ptr")
				assert.Equal(t, 1, h.live)
			})
		}
	})
	t.Run("the live lookup fails", func(t *testing.T) {
		h := newPTRHost(t, oldPTRName, "ptr")
		h.cache("")
		h.err = &net.DNSError{Err: "i/o timeout", IsTimeout: true}
		h.enrich(h.load())
		h.assertName(oldPTRName, "ptr")
		h.assertPTRRecords(oldPTRName)
	})
}

// An address can have several PTR records, in varying order. The host keeps the
// one it has, also when the answer comes from the cache.
func TestEnrichHost_NameIsOneOfSeveralPTRNames(t *testing.T) {
	h := newPTRHost(t, oldPTRName, "ptr")
	h.names = []string{newPTRName, oldPTRName + "."}
	for range 3 {
		h.enrich(h.load())
		h.assertName(oldPTRName, "ptr")
		h.assertPTRRecords(oldPTRName)
	}
	assert.Equal(t, 1, h.live, "the cache holds every name")
}

// An answer that just came from the network is not looked up again.
func TestEnrichHost_LiveAnswerIsNotLookedUpAgain(t *testing.T) {
	for name, answer := range map[string][]string{"record changed": {newPTRName}, "record removed": nil} {
		t.Run(name, func(t *testing.T) {
			h := newPTRHost(t, oldPTRName, "ptr")
			h.names = answer
			h.enrich(h.load())
			assert.Equal(t, 1, h.live)
		})
	}
}

// Looking up a cached "no records" answer again must not defeat its back-off:
// one lookup settles a contradiction, whatever its result, until the next scan
// stores a PTR name again.
func TestEnrichHost_LiveLookupsWithinBackOff(t *testing.T) {
	enrichTimes := func(h *ptrHost, host *db.Host) {
		h.enrich(host)
		for range 3 {
			h.enrich(h.load())
		}
	}
	t.Run("no records", func(t *testing.T) {
		h := newPTRHost(t, "", "")
		h.cache("")
		for scans := 1; scans <= 2; scans++ {
			enrichTimes(h, h.scan(newPTRName))
			h.assertName("", "")
			assert.Equal(t, scans, h.live, "one lookup per scan")
		}
		var ttl int
		require.NoError(t, h.database.QueryRowContext(context.Background(),
			`SELECT ttl_seconds FROM dns_cache WHERE direction = 'reverse' AND lookup_key = $1`, h.ip).Scan(&ttl))
		assert.Equal(t, 3600, ttl, "the back-off does not start over")
	})
	t.Run("failure", func(t *testing.T) {
		h := newPTRHost(t, "", "")
		h.cache("")
		h.err = &net.DNSError{Err: "i/o timeout", IsTimeout: true}
		for range 2 {
			enrichTimes(h, h.scan(newPTRName))
			h.assertName(newPTRName, "ptr")
		}
		assert.Equal(t, 1, h.live, "the failure is cached")
	})
}

// A scan can store a PTR name after enrichment read the host.
func TestEnrichHost_NameScannedDuringEnrichment(t *testing.T) {
	for name, cached := range map[string]string{"no records cached": "", "former name cached": oldPTRName} {
		t.Run(name, func(t *testing.T) {
			h := newPTRHost(t, "", "")
			h.cache(cached)
			loaded := h.load()
			h.scan(newPTRName)

			h.enrich(loaded)
			h.assertName(newPTRName, "ptr")
			h.assertPTRRecords(oldPTRName)
		})
	}
}

// A host can move to another address after enrichment read it. What the old
// address gives does not belong to the host then.
func TestEnrichHost_AddressChangedDuringEnrichment(t *testing.T) {
	for name, tc := range map[string]struct{ move, live string }{
		"moved, record changed": {`UPDATE hosts SET ip_address = ip_address + 1 WHERE id = $1`, newPTRName},
		"moved, record removed": {`UPDATE hosts SET ip_address = ip_address + 1 WHERE id = $1`, ""},
		"gave the address up":   {`UPDATE hosts SET ip_vacated = TRUE WHERE id = $1`, newPTRName},
		"gave it up, no record": {`UPDATE hosts SET ip_vacated = TRUE WHERE id = $1`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			h := newPTRHost(t, oldPTRName, "ptr")
			loaded := h.load()
			_, err := h.database.ExecContext(context.Background(), tc.move, h.id)
			require.NoError(t, err)

			if tc.live != "" {
				h.names = []string{tc.live}
			}
			h.enrich(loaded)
			h.assertName(oldPTRName, "ptr")
			h.assertPTRRecords(oldPTRName)
		})
	}
}

// The host can also move after its hostname was written, while the forward
// records are collected. They belong to the old address too.
func TestEnrichHost_AddressChangedDuringForwardLookups(t *testing.T) {
	for name, move := range map[string]string{
		"moved":               `UPDATE hosts SET ip_address = ip_address + 1 WHERE id = $1`,
		"gave the address up": `UPDATE hosts SET ip_vacated = TRUE WHERE id = $1`,
	} {
		t.Run(name, func(t *testing.T) {
			h := newPTRHost(t, oldPTRName, "ptr")
			h.names = []string{newPTRName}
			moves := 0
			h.onForward = func() {
				moves++
				h.assertName(newPTRName, "ptr")
				_, err := h.database.ExecContext(context.Background(), move, h.id)
				require.NoError(t, err)
			}
			h.enrich(h.load())
			assert.Equal(t, 1, moves)
			h.assertPTRRecords(oldPTRName)
		})
	}
}

// A user can rename the host while its enrichment runs.
func TestEnrichHost_NameEditedDuringEnrichment(t *testing.T) {
	h := newPTRHost(t, oldPTRName, "ptr")
	loaded := h.load()
	typed := "typed.example.com"
	_, err := db.NewHostRepository(h.database).UpdateHost(context.Background(), h.id,
		db.UpdateHostInput{Hostname: &typed})
	require.NoError(t, err)

	h.err = internaldns.ErrNoRecords
	h.enrich(loaded)
	h.assertName(typed, "manual")
	h.assertPTRRecords(oldPTRName)
}
