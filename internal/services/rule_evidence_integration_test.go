//go:build integration

package services

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/evidencerules"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/lifecycle"
	"github.com/anstrom/scanorama/internal/productcatalog"
	"github.com/anstrom/scanorama/test/helpers"
)

const (
	storedPort     = 8899
	storedMAC      = "02:00:00:00:00:0a"
	storedOtherMAC = "02:00:00:00:00:0b"
	storedDay      = 24 * time.Hour
)

// storedRules name hardware by a title, software by a banner and an OS by an
// announced service.
var storedRules = []evidencerules.LocalRule{
	{ID: "local-player", YAML: `
product: {kind: hardware, id: local-player, name: Lab player, vendor: Example Labs}
rules:
  - {signal: http_title, operator: exact, pattern: Lab player}
  - {signal: port, operator: exact, pattern: 8899/tcp}`},
	{ID: "local-console", YAML: `
product: {kind: software, id: local-console, name: Lab console, vendor: Example Labs}
rules: [{signal: service_banner, operator: contains, pattern: LabConsole}]`},
	{ID: "local-lab-os", YAML: `
product: {kind: os, id: local-lab-os, name: Lab OS, vendor: Example Labs}
rules: [{signal: mdns_service, operator: exact, pattern: _lab._tcp}]`},
}

// storedInventory is a migrated database of its own, since a preview reads every
// host there is, with services that read it.
type storedInventory struct {
	*LocalRuleService
	t     testing.TB
	db    *db.DB
	hosts *db.HostRepository
}

func newStoredInventory(t testing.TB) *storedInventory {
	t.Helper()
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	cfg := &db.Config{
		Host: getEnvOrDefault("TEST_DB_HOST", "localhost"), Port: getEnvIntOrDefault("TEST_DB_PORT", 5433),
		Database: getEnvOrDefault("TEST_DB_NAME", "scanorama_test"),
		Username: getEnvOrDefault("TEST_DB_USER", "test_user"),
		Password: getEnvOrDefault("TEST_DB_PASSWORD", "test_password"), SSLMode: "disable",
	}
	admin, err := db.Connect(t.Context(), cfg)
	if err != nil {
		t.Skipf("could not connect to the test database: %v", err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	scratch := *cfg
	scratch.Database = "scanorama_test_rules_" + uuid.NewString()
	_, err = admin.ExecContext(t.Context(), "CREATE DATABASE "+pq.QuoteIdentifier(scratch.Database))
	require.NoError(t, err)
	t.Cleanup(func() { helpers.DropScratchDatabase(admin, scratch.Database, t.Errorf) })
	database, err := db.ConnectAndMigrate(t.Context(), &scratch)
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })

	store, err := evidencerules.OpenStore(t.TempDir(), t.TempDir())
	require.NoError(t, err)
	hosts := db.NewHostRepository(database)
	reader := NewLocalRuleReader(hosts, db.NewIdentityRepository(database))
	return &storedInventory{NewLocalRuleService(store, reader), t, database, hosts}
}

// withRules saves the rules, before there are hosts for them to affect.
func (s *storedInventory) withRules(rules ...evidencerules.LocalRule) *storedInventory {
	s.t.Helper()
	for i := range rules {
		proposal, err := s.Preview(s.t.Context(), "user-1", LocalRuleRequest{
			Action: LocalRuleUpsert, Rule: &rules[i], Revision: s.List().Revision,
		})
		require.NoError(s.t, err)
		require.NoError(s.t, s.Confirm(s.t.Context(), "user-1", proposal.Handle))
	}
	return s
}

func (s *storedInventory) exec(query string, args ...any) {
	s.t.Helper()
	_, err := s.db.ExecContext(s.t.Context(), query, args...)
	require.NoError(s.t, err)
}

func (s *storedInventory) host(ip string) uuid.UUID {
	s.t.Helper()
	id := uuid.New()
	s.exec(`INSERT INTO hosts(id,ip_address,mac_address,status) VALUES($1,$2::inet,$3,'up')`, id, ip, storedMAC)
	return id
}

// port records the state in which a scan found a TCP port.
func (s *storedInventory) port(id uuid.UUID, state string, at time.Time) {
	s.t.Helper()
	s.portState(id, storedPort, state, at)
}

func (s *storedInventory) portState(id uuid.UUID, port int, state string, at time.Time) {
	s.t.Helper()
	job := uuid.New()
	s.exec(`INSERT INTO scan_jobs(id,status,created_at,started_at,completed_at)
		VALUES($1,'completed',$2,$2,$2)`, job, at)
	s.exec(`INSERT INTO port_scans(job_id,host_id,port,protocol,state,scanned_at,origin)
		SELECT $1,id,$3,'tcp',$4,$5,ROW(ip_address,mac_address,$5,address_period(ip_address))::evidence_origin
		FROM hosts WHERE id=$2`, job, id, port, state, at)
	// This fixture stores a representative result from a regular port scan.
	s.exec(`UPDATE hosts SET regular_port_scan = ROW(ip_address,mac_address,$2::timestamptz,
		address_period(ip_address))::evidence_origin
		WHERE id=$1 AND (regular_port_scan).observed_at IS NULL`, id, at)
}

func (s *storedInventory) began(at time.Time) db.EvidenceRead {
	s.t.Helper()
	read, err := db.NewBannerRepository(s.db).BeginRead(s.t.Context())
	require.NoError(s.t, err)
	read.ObservedAt = at
	return read
}

func (s *storedInventory) banner(id uuid.UUID, at time.Time, banner, title string) *db.PortBanner {
	b := &db.PortBanner{HostID: id, Port: storedPort, Protocol: db.ProtocolTCP, Read: s.began(at)}
	if banner != "" {
		b.RawBanner = &banner
	}
	if title != "" {
		b.HTTPTitle = &title
	}
	return b
}

func (s *storedInventory) saved(ok bool, err error) {
	s.t.Helper()
	require.NoError(s.t, err)
	require.True(s.t, ok)
}

// observe stores one of each kind of evidence, all found at one time.
func (s *storedInventory) observe(id uuid.UUID, ip string, at time.Time) {
	s.t.Helper()
	ctx, banners := s.t.Context(), db.NewBannerRepository(s.db)
	s.port(id, db.PortStateOpen, at)
	b := s.banner(id, at, "LabConsole/2", "Lab player")
	b.HTTPResponseHeaders = db.JSONB(`{"Server":"Linkplay/1.0"}`)
	s.saved(banners.UpsertPortBanner(ctx, ip, b))
	name := "WiiM Pro"
	s.saved(banners.UpsertCertificate(ctx, ip, &db.Certificate{
		HostID: id, Port: storedPort, SubjectCN: &name, SANs: []string{"www.linkplay.com"}, Read: s.began(at),
	}))
	s.saved(s.hosts.SaveMDNSServices(ctx, ip, s.began(at).Snapshot, at,
		[]db.MDNSService{{Type: "_lab._tcp", Port: storedPort}, {Type: "_http._tcp", Port: storedPort}}))
}

func (s *storedInventory) evidence(id uuid.UUID, at time.Time) HostRuleEvidence {
	s.t.Helper()
	host, err := hostRuleEvidence(s.t.Context(), s.LocalRuleService.evidence, id, at)
	require.NoError(s.t, err)
	return host
}

// signals lists what counts as "source signal", sorted.
func (s *storedInventory) signals(id uuid.UUID) []string {
	s.t.Helper()
	out := []string{}
	observations := s.evidence(id, time.Now()).Observations
	for i := range observations {
		for signal := range observations[i].Signals {
			out = append(out, observations[i].Source+" "+string(signal))
		}
	}
	slices.Sort(out)
	return out
}

// identity is what the resolver makes of the host with the reports of the local rules.
func (s *storedInventory) identity(id uuid.UUID, ip string) identity.HostIdentity {
	s.t.Helper()
	at := time.Now()
	reports, err := s.Reports(s.t.Context(), []uuid.UUID{id}, at)
	require.NoError(s.t, err)
	var period int64
	require.NoError(s.t, s.db.GetContext(s.t.Context(), &period, `SELECT address_period($1::inet)`, ip))
	resolver := identity.Resolver{
		Products: reports.Products,
		Assess: func(lifecycle.Input) lifecycle.Result {
			s.t.Error("a private suggestion has no support assessment")
			return lifecycle.Result{}
		},
	}
	return resolver.Resolve(&identity.ResolverInput{
		Host: identity.HostFacts{Address: ip, Period: period}, Reports: reports.Hosts[id],
	}, at).Identity
}

// The rules use what HostEvidence finds eligible, and nothing else.
func TestStoredRuleEvidence(t *testing.T) {
	s := newStoredInventory(t).withRules(storedRules...)
	seen := time.Now().Add(-time.Hour).Truncate(time.Microsecond)
	later := seen.Add(time.Minute)
	scan := []string{"port-scan port", "port-scan port_category"}
	reads := []string{"banner-grab http_server", "banner-grab http_title", "banner-grab service_banner",
		"certificate tls_product"}
	announced := []string{"mdns.service mdns_service", "mdns.service mdns_service"}
	all := slices.Sorted(slices.Values(slices.Concat(reads, announced, scan)))

	for i, tc := range []struct {
		name  string
		seen  time.Time
		event func(id uuid.UUID)
		want  []string
	}{
		{name: "eligible", want: all},
		{name: "almost 30 days old", seen: time.Now().Add(-30*storedDay + time.Hour), want: all},
		{name: "expired", seen: time.Now().Add(-30 * storedDay)},
		{name: "ended period", event: func(id uuid.UUID) {
			s.exec(`UPDATE hosts SET mac_address=$2 WHERE id=$1`, id, storedOtherMAC)
		}},
		{name: "ended period, same device again", event: func(id uuid.UUID) {
			s.exec(`UPDATE hosts SET mac_address=$2 WHERE id=$1`, id, storedOtherMAC)
			s.exec(`UPDATE hosts SET mac_address=$2 WHERE id=$1`, id, storedMAC)
		}},
		{name: "vacated", event: func(id uuid.UUID) { s.exec(`UPDATE hosts SET ip_vacated=true WHERE id=$1`, id) }},
		{name: "pending MAC conflict", event: func(id uuid.UUID) {
			s.exec(`INSERT INTO host_mac_conflicts(host_id,reported_mac) VALUES($1,$2)`, id, storedOtherMAC)
		}},
		// Closing the advertised listener ends both DNS-SD claims too.
		{name: "closed port",
			event: func(id uuid.UUID) { s.port(id, "closed", later) }},
		// The reads still count, but the port is not known to be open.
		{name: "filtered port", want: slices.Concat(reads, announced),
			event: func(id uuid.UUID) { s.port(id, "filtered", later) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ip := fmt.Sprintf("192.0.2.%d", 10+i)
			at := tc.seen
			if at.IsZero() {
				at = seen
			}
			id := s.host(ip)
			s.observe(id, ip, at)
			if tc.event != nil {
				tc.event(id)
			}
			want := append([]string{}, tc.want...)
			assert.Equal(t, want, s.signals(id))

			got := s.identity(id, ip)
			state := func(signal string) identity.SuggestionState {
				if slices.Contains(want, signal) {
					return identity.SuggestionsAvailable
				}
				return identity.SuggestionsEmpty
			}
			assert.Equal(t, state("banner-grab http_title"), got.Hardware.SuggestionState)
			assert.Equal(t, state("mdns.service mdns_service"), got.OS.SuggestionState)
			software := 0
			if slices.Contains(want, "banner-grab service_banner") {
				software = 1
			}
			assert.Len(t, got.Software, software)
		})
	}
}

// Each observation has the time and endpoint of its own read.
func TestStoredObservations(t *testing.T) {
	s := newStoredInventory(t)
	const ip = "192.0.2.10"
	now := time.Now().Truncate(time.Microsecond)
	id := s.host(ip)
	scanned, grabbed, scripted := now.Add(-3*time.Hour), now.Add(-2*time.Hour), now.Add(-time.Hour)
	s.port(id, db.PortStateOpen, scanned)
	banners := db.NewBannerRepository(s.db)
	guess := "http"
	b := s.banner(id, grabbed, "", "First page")
	b.Service, b.ServiceGuessed = &guess, true
	s.saved(banners.UpsertPortBanner(t.Context(), ip, b))
	s.saved(banners.UpsertNSEPortData(t.Context(), ip, s.banner(id, scripted, "Second banner", "Second page")))

	host := s.evidence(id, now)
	subject := identity.Subject{
		Scope: "local", HostID: id.String(), Address: ip, Transport: "tcp", Port: storedPort,
	}
	assert.Equal(t, []evidencerules.Observation{
		{ID: "port-scan-0", Subject: subject, ObservedAt: scanned.UTC(), Source: "port-scan",
			Signals: evidencerules.Signals{
				evidencerules.SignalPort: {"8899/tcp"}, evidencerules.SignalPortCategory: {"camera"},
			}},
		{ID: "banner-grab-1", Subject: subject, ObservedAt: grabbed.UTC(), Source: "banner-grab",
			Signals: evidencerules.Signals{evidencerules.SignalHTTPTitle: {"First page"}}},
		{ID: "nmap-script-2", Subject: subject, ObservedAt: scripted.UTC(), Source: "nmap-script",
			Signals: evidencerules.Signals{
				evidencerules.SignalHTTPTitle:     {"Second page"},
				evidencerules.SignalServiceBanner: {"Second banner"},
			}},
	}, host.Observations, "two reads stay two observations, and a guessed service is none")

	// The cutoff is the given time, not the time of the read.
	for _, tc := range []struct {
		at    time.Time
		count int
	}{{scanned.Add(-time.Second), 0}, {grabbed.Add(-time.Second), 1}, {grabbed.Add(time.Second), 2}} {
		assert.Len(t, s.evidence(id, tc.at).Observations, tc.count)
	}
}

// The longest values that the database returns must not make a host unusable.
func TestStoredValuesFitTheRules(t *testing.T) {
	s := newStoredInventory(t).withRules(storedRules...)
	const ip = "192.0.2.10"
	id := s.host(ip)
	service, version := strings.Repeat("\U0001F600", 100), strings.Repeat("\U0001F600", 100)
	text := strings.Repeat("\U0001F600", 5000)
	b := s.banner(id, time.Now().Add(-time.Minute), text, text)
	b.Service, b.Version = &service, &version
	s.saved(db.NewBannerRepository(s.db).UpsertPortBanner(t.Context(), ip, b))
	_, err := s.Lookup(t.Context(), id)
	require.NoError(t, err)
	require.Len(t, s.evidence(id, time.Now()).Observations, 1)
}

// Two rules that read different hardware from one port disagree, whichever read
// is newer. A report names the period, so one of an earlier owner never counts.
func TestReportsOfStoredEvidence(t *testing.T) {
	other := evidencerules.LocalRule{ID: "local-other", YAML: `
product: {kind: hardware, id: local-other, name: Other player, vendor: Example Labs}
rules: [{signal: http_title, operator: exact, pattern: Other player}]`}
	s := newStoredInventory(t).withRules(append(slices.Clone(storedRules), other)...)
	const ip = "192.0.2.10"
	id, silent := s.host(ip), s.host("192.0.2.11")
	at := time.Now().Add(-time.Hour).Truncate(time.Microsecond)
	s.observe(id, ip, at)

	reports, err := s.Reports(t.Context(), []uuid.UUID{id, silent, uuid.New()}, time.Now())
	require.NoError(t, err)
	assert.Len(t, reports.Hosts, 1)
	endpoint := identity.Endpoint{Address: ip, Transport: "tcp", Port: storedPort}
	want := []identity.Report{
		{Kind: productcatalog.Hardware, Endpoint: endpoint, Target: identity.Target{ProductID: "local-player"}},
		{Kind: productcatalog.OS, Endpoint: identity.Endpoint{Address: ip},
			Target: identity.Target{ProductID: "local-lab-os"}},
		{Kind: productcatalog.Software, Endpoint: endpoint, Target: identity.Target{ProductID: "local-console"}},
	}
	got := slices.Clone(reports.Hosts[id])
	for i := range got {
		assert.NotEmpty(t, got[i].ID)
		got[i].ID = ""
	}
	for i := range want {
		want[i].Service, want[i].ObservedAt = want[i].Target.ProductID, at.UTC()
		want[i].Source = db.SourceBannerGrab
		if want[i].Kind == productcatalog.OS {
			want[i].Source = "mdns.service"
		}
		want[i].Strength = identity.StrengthPrivate
	}
	assert.ElementsMatch(t, want, got, "shared text of the platform and the port report nothing")

	hardware := s.identity(id, ip).Hardware
	assert.Equal(t, identity.AnswerUnidentified, hardware.State)
	s.saved(db.NewBannerRepository(s.db).UpsertNSEPortData(t.Context(), ip,
		s.banner(id, at.Add(time.Minute), "", "Other player")))
	assert.Equal(t, identity.SuggestionsConflicting, s.identity(id, ip).Hardware.SuggestionState)

	// Another device takes the address and shows the same page.
	s.exec(`UPDATE hosts SET mac_address=$2 WHERE id=$1`, id, storedOtherMAC)
	before := reports.Hosts[id][0].Period
	s.observe(id, ip, time.Now().Add(-time.Second))
	renewed, err := s.Reports(t.Context(), []uuid.UUID{id}, time.Now())
	require.NoError(t, err)
	require.NotEmpty(t, renewed.Hosts[id])
	assert.Greater(t, renewed.Hosts[id][0].Period, before)
}

// A contribution must not publish any name that the inventory knows of a host.
func TestStoredHostNames(t *testing.T) {
	s := newStoredInventory(t)
	id, other := s.host("192.0.2.10"), s.host("192.0.2.11")
	s.exec(`UPDATE hosts SET hostname='player.example.test', mdns_name='player.local', custom_name='Kitchen player',
		device_type='tv_media', device_type_source='manual' WHERE id=$1`, id)
	s.exec(`INSERT INTO host_snmp_data(host_id,sys_name) VALUES($1,'player-snmp')`, id)
	s.exec(`INSERT INTO host_dns_records(host_id,record_type,value) VALUES($1,'PTR','ptr.example.test')`, id)
	s.exec(`INSERT INTO host_ip_history(host_id,ip_address,is_current) VALUES($1,'192.0.2.99',false)
		ON CONFLICT DO NOTHING`, id)
	host := s.evidence(id, time.Now())
	names := slices.Compact(slices.Sorted(slices.Values(host.Names)))
	assert.Equal(t, []string{"192.0.2.10", "192.0.2.99", "Kitchen player",
		"player-snmp", "player.example.test", "player.local", "ptr.example.test"}, names)
	assert.True(t, host.UserDecided)
	assert.Empty(t, host.Observations, "no name has a known time and owner of the address")
	assert.Equal(t, []string{"192.0.2.11"}, slices.Compact(s.evidence(other, time.Now()).Names))
}

// One change renames the target and replaces its title while its evidence is read.
// The old title with the new name would hide that the title names a host.
func TestNamesAreFromTheReadOfTheEvidence(t *testing.T) {
	s := newStoredInventory(t)
	const ip, label = "192.0.2.10", "Example Labs Orbit R9"
	id := s.host(ip)
	s.exec(`UPDATE hosts SET custom_name=$2 WHERE id=$1`, id, label)
	s.saved(db.NewBannerRepository(s.db).UpsertPortBanner(t.Context(), ip,
		s.banner(id, time.Now().Add(-time.Hour), "", label)))

	// Certificates are the last evidence to be read, after the titles.
	change, err := s.db.BeginTx(t.Context())
	require.NoError(t, err)
	defer func() { _ = change.Rollback() }()
	_, err = change.ExecContext(t.Context(), `LOCK TABLE certificates IN ACCESS EXCLUSIVE MODE`)
	require.NoError(t, err)
	type outcome struct {
		report RuleContributionReport
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		reader := NewLocalRuleReader(s.hosts, db.NewIdentityRepository(s.db))
		report, err := NewRuleContributionService(reader).Report(t.Context(),
			RuleContributionRequest{
				Target: id, Kind: productcatalog.Hardware, Vendor: "Example Labs", Product: "Orbit R9",
				ConfirmedPublicIdentity: true,
			})
		done <- outcome{report, err}
	}()
	require.Eventually(t, func() bool {
		var waiting bool
		err := s.db.GetContext(t.Context(), &waiting, `SELECT EXISTS (SELECT 1 FROM pg_locks
			WHERE NOT granted AND relation = 'certificates'::regclass
			  AND database = (SELECT oid FROM pg_database WHERE datname = current_database()))`)
		return err == nil && waiting
	}, 10*time.Second, 10*time.Millisecond)
	for _, query := range []string{
		`UPDATE hosts SET custom_name='Kitchen' WHERE id=$1`, `UPDATE port_banners SET http_title='x' WHERE host_id=$1`,
	} {
		_, err = change.ExecContext(t.Context(), query, id)
		require.NoError(t, err)
	}
	_, err = change.ExecContext(t.Context(), "DELETE FROM hosts WHERE id=$1", id)
	require.NoError(t, err)
	require.NoError(t, change.Commit())

	got := <-done
	require.NoError(t, got.err)
	assert.Equal(t, evidencerules.ContributionKeepLocal, got.report.Decision)
	assert.Contains(t, got.report.LocalNames, label)
	assert.Nil(t, got.report.Export)
}

// Neither the usual service of a port nor the SSH greeting tells products apart,
// whatever the collectors put in front of it.
func TestSharedReadsSuggestNothing(t *testing.T) {
	software := func(id, name, pattern string) evidencerules.LocalRule {
		return evidencerules.LocalRule{ID: id, YAML: fmt.Sprintf(`
product: {kind: software, id: %s, name: %s, vendor: Example Labs}
rules: [{signal: service_banner, operator: contains, pattern: %s}]`, id, name, pattern)}
	}
	s := newStoredInventory(t).withRules(
		software("local-mysql", "Lab MySQL", "MySQL"), software("local-ssh", "Lab shell", "LabShell"))
	for i, tc := range []struct {
		name                     string
		service, version, banner string
		guessed                  bool
		software                 int
	}{
		{name: "silent listener", service: "MySQL", guessed: true},
		{name: "unrelated banner", service: "MySQL", banner: "unrelated", guessed: true},
		{name: "named by its banner", service: "MySQL", banner: "5.5.5-MariaDB", software: 1},
		{name: "SSH greeting", banner: "SSH-2.0-LabShell_1"},
		{name: "SSH greeting with a service", service: "OpenSSH", banner: "SSH-2.0-LabShell_1"},
		{name: "SSH handshake", service: "ssh", version: "LabShell_1", banner: "SSH LabShell_1 SHA256:abc"},
		{name: "SSH handshake without a version", service: "ssh", banner: "SSH SHA256:LabShell"},
		{name: "other protocol", service: "custom", banner: "LabShell SSH-2.0", software: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ip := fmt.Sprintf("192.0.2.%d", 10+i)
			id := s.host(ip)
			b := s.banner(id, time.Now().Add(-time.Hour), tc.banner, "")
			b.Service, b.Version, b.ServiceGuessed = &tc.service, &tc.version, tc.guessed
			s.saved(db.NewBannerRepository(s.db).UpsertPortBanner(t.Context(), ip, b))
			assert.Len(t, s.identity(id, ip).Software, tc.software)
		})
	}
}

// The database returns the start of a long title, which must not pass for the
// title of another product.
func TestExactRuleOnACutTitle(t *testing.T) {
	short := strings.Repeat("x", 199)
	rule := func(id, title string) evidencerules.LocalRule {
		return evidencerules.LocalRule{ID: id, YAML: fmt.Sprintf(`
product: {kind: hardware, id: %s, name: %s, vendor: Example Labs}
rules: [{signal: http_title, operator: exact, pattern: %s}]`, id, id, title)}
	}
	s := newStoredInventory(t).withRules(rule("local-short", short), rule("local-long", short+"y"))
	for i, tc := range []struct {
		title string
		want  identity.SuggestionState
	}{{short, identity.SuggestionsAvailable}, {short + "yz", identity.SuggestionsEmpty}} {
		ip := fmt.Sprintf("192.0.2.%d", 10+i)
		id := s.host(ip)
		s.saved(db.NewBannerRepository(s.db).UpsertPortBanner(t.Context(), ip,
			s.banner(id, time.Now().Add(-time.Hour), "", tc.title)))
		assert.Equal(t, tc.want, s.identity(id, ip).Hardware.SuggestionState)
	}
}

// countingInventory records the pages that a preview reads.
type countingInventory struct {
	*db.HostRepository
	*db.IdentityRepository
	lists int
	pages []int
	times []time.Time
}

func (c *countingInventory) ListHostIDsAfter(ctx context.Context, after uuid.UUID, limit int) ([]uuid.UUID, error) {
	c.lists++
	return c.HostRepository.ListHostIDsAfter(ctx, after, limit)
}

func (c *countingInventory) ResolverInputs(
	ctx context.Context, ids []uuid.UUID, at time.Time, rules db.ResolverRules,
) (*db.ResolverPage, error) {
	c.pages, c.times = append(c.pages, len(ids)), append(c.times, at)
	return c.IdentityRepository.ResolverInputs(ctx, ids, at, rules)
}

// A preview reads 5,000 hosts in pages, and judges all of them at one time.
func TestPreviewOfStoredHosts(t *testing.T) {
	s := newStoredInventory(t)
	const hosts, every = 5000, 5
	s.exec(`INSERT INTO hosts(id,ip_address,status)
		SELECT gen_random_uuid(), '198.18.0.0'::inet + n, 'up' FROM generate_series(1,$1::int) n`, hosts)
	s.exec(`INSERT INTO port_banners(id,host_id,port,protocol,http_title,origin)
		SELECT gen_random_uuid(), id, $1, 'tcp',
			CASE WHEN (ip_address - '198.18.0.0'::inet) % $2 = 0 THEN 'Lab player' ELSE 'Something else' END,
			ROW(ip_address,mac_address,now() - interval '1 hour',address_period(ip_address))::evidence_origin
		FROM hosts`, storedPort, every)
	inventory := &countingInventory{HostRepository: s.hosts, IdentityRepository: db.NewIdentityRepository(s.db)}
	s.LocalRuleService.evidence = NewLocalRuleReader(inventory, inventory)

	proposal, err := s.Preview(t.Context(), "user-1", LocalRuleRequest{
		Action: LocalRuleUpsert, Rule: &storedRules[0], Revision: s.List().Revision,
	})
	require.NoError(t, err)
	assert.Equal(t, LocalRuleImpact{
		Evaluated: hosts, Affected: hosts / every, UnrelatedAffected: hosts / every,
	}, proposal.Impact)
	assert.Equal(t, slices.Repeat([]int{ruleEvidenceBatch}, hosts/ruleEvidenceBatch), inventory.pages)
	assert.Equal(t, hosts/ruleEvidenceBatch+1, inventory.lists)
	assert.Len(t, slices.Compact(inventory.times), 1, "one cutoff")
}

func TestOSProjectionScale(t *testing.T) {
	s := newStoredInventory(t)
	ctx := t.Context()
	service := NewHostIdentityService(db.NewIdentityRepository(s.db), db.NewDecisionRepository(s.db), s.IdentityCatalog)
	reader := s.db.WithIdentityCatalog(service.SupportCatalog)
	stats := db.NewStatsRepository(reader)
	hosts := db.NewHostRepository(reader)
	for _, n := range []int{1000, 10000} {
		s.seedOSInventory(n)
		start := time.Now()
		got, err := stats.HostsByOSFamily(ctx)
		t.Log("family counts", n, time.Since(start))
		require.NoError(t, err)
		require.Len(t, got, 3, "undetermined hosts without a usable OS have no group")
		filters := &db.HostFilters{OSFamily: "Linux", SortBy: "os_family", SortOrder: "asc"}
		start = time.Now()
		page, total, err := hosts.ListHosts(ctx, filters, 50, 50)
		t.Log("filtered second page", n, time.Since(start))
		require.NoError(t, err)
		require.Len(t, page, 50)
		assert.EqualValues(t, n/4, total)
		for _, host := range page {
			assert.Equal(t, new("Linux"), host.OSFamily)
		}
	}
}

// Each named host has port history, a hardware report and two OS observations.
// The last group has a good match name but insufficient port evidence.
func (s *storedInventory) seedOSInventory(n int) {
	s.exec(`INSERT INTO hosts(ip_address,hostname,hostname_source,status,os_method,os_family,os_name)
		SELECT '2001:db8::'::inet+i, 'node-'||i||'.example.test','manual','up','nmap',
			(ARRAY['Linux','Windows','BSD','Android'])[1+i%4],
			(ARRAY['Ubuntu','Windows 10','FreeBSD 14','Android 12'])[1+i%4]
		FROM generate_series(1,$1::int) i ON CONFLICT DO NOTHING`, n)
	s.exec(`INSERT INTO identity_observations(host_id,observed_at,address,source,period,evidence)
		SELECT id,now()-age,ip_address,source,address_period(ip_address),evidence
		FROM hosts CROSS JOIN LATERAL (VALUES
			(interval '1 day','host-os',jsonb_build_array(jsonb_build_object('signal','os','name',os_name,
				'family',os_family,'open_and_closed_tcp',os_family<>'Android','accuracy',100))),
			(interval '3 days','host-os','[{"signal":"os","name":"Debian","family":"Linux"}]'::jsonb),
			(interval '2 days','inventory-import','[{"signal":"hardware","name":"Example model"}]'::jsonb)
		) o(age,source,evidence)
		WHERE NOT EXISTS (SELECT 1 FROM identity_observations WHERE host_id=hosts.id)`)
	s.exec(`INSERT INTO address_ports(ip_address,port,transport,period,state,service,observed_at,report_id)
		SELECT ip_address,p,'tcp',address_period(ip_address),state,service,now(),gen_random_uuid()
		FROM hosts CROSS JOIN (VALUES(443,'open','https'),(80,'closed','')) ports(p,state,service)
		ON CONFLICT DO NOTHING`)
}

func TestVersionEditRequiresAcceptedFamily(t *testing.T) {
	s := newStoredInventory(t)
	const ip = "192.0.2.94"
	id := s.host(ip)
	at := time.Now().Add(-time.Hour)
	s.saved(s.hosts.UpdateDetectedOS(t.Context(), ip, s.began(at), &db.Host{
		ID: id, OSName: new("Ubuntu"), OSFamily: new("Linux"), OSDetectedAt: &at,
		OSConfidence: new(100), OSDetails: db.JSONB(`{"open_and_closed_tcp":false}`),
	}))
	service := NewHostService(s.hosts, nil)
	_, err := service.UpdateHost(t.Context(), id, db.UpdateHostInput{OSVersion: new("24")})
	require.ErrorContains(t, err, "no OS family")
	host, err := s.hosts.GetHost(t.Context(), id)
	require.NoError(t, err)
	assert.Nil(t, host.OSSource)
}
