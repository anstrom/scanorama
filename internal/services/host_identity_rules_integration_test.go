//go:build integration

package services

import (
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/evidencerules"
	"github.com/anstrom/scanorama/internal/identity"
)

func TestBundledServiceAndTitleAgree(t *testing.T) {
	ctx := t.Context()
	s := newStoredInventory(t)
	service := NewHostIdentityService(db.NewIdentityRepository(s.db), db.NewDecisionRepository(s.db),
		s.IdentityCatalog)
	const ip = "192.0.2.42"
	id := s.host(ip)
	read := func() identity.HostIdentity {
		hosts, err := service.Identities(ctx, []uuid.UUID{id}, time.Now())
		require.NoError(t, err)
		return hosts[id]
	}
	at := time.Now().Add(-time.Minute)
	s.port(id, db.PortStateOpen, at)
	s.saved(db.NewBannerRepository(s.db).UpsertPortBanner(ctx, ip, s.banner(id, at, "", "Home Assistant")))
	software := read().Software
	require.Len(t, software, 1)
	require.Equal(t, identity.AnswerUnidentified, software[0].State)
	require.Equal(t, "home-assistant", *software[0].Suggestions[0].ProductID)

	later := at.Add(time.Second)
	s.saved(s.hosts.SaveMDNSServices(ctx, ip, s.began(later).Snapshot, later, []db.MDNSService{
		{Type: "_home-assistant._tcp", Port: storedPort},
		{Type: "_hue._tcp", Port: 80},
		{Type: "_hap._tcp", Port: 12345, Model: "BSB002"},
	}))
	got := read()
	require.Len(t, got.Software, 1)
	require.Equal(t, identity.AnswerAccepted, got.Software[0].State)
	require.Equal(t, "home-assistant", *got.Software[0].ProductID)
	require.Equal(t, storedPort, got.Software[0].Scope.Port)
	require.Empty(t, got.Software[0].Suggestions)
	require.Equal(t, "signify-hue-bridge-v2", *got.Hardware.ProductID)
	require.Empty(t, got.Hardware.Suggestions)

	s.port(id, db.PortStateOpen, later.Add(time.Second))
	got = read()
	require.Len(t, got.Software, 1, "a later scan of the open port keeps the announcement")
	require.Equal(t, identity.AnswerAccepted, got.Software[0].State)
	s.port(id, db.PortStateClosed, later.Add(2*time.Second))
	require.Empty(t, read().Software)
	s.port(id, db.PortStateOpen, later.Add(3*time.Second))
	require.Empty(t, read().Software, "old advertisement cannot identify a reopened port")
}

func TestRulePreviewMatchesHostIdentity(t *testing.T) {
	for _, scenario := range []string{"wins", "stronger device evidence", "conflict", "operator choice"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			s := newStoredInventory(t)
			service := NewHostIdentityService(db.NewIdentityRepository(s.db), db.NewDecisionRepository(s.db),
				s.IdentityCatalog)
			const ip = "192.0.2.10"
			id := s.host(ip)
			seen := time.Now().Add(-time.Hour)
			s.saved(db.NewBannerRepository(s.db).UpsertPortBanner(ctx, ip, s.banner(id, seen, "", "Lab player")))
			rule := evidencerules.LocalRule{ID: "local-phone", YAML: `
target: apple-iphone-15
rules: [{signal: http_title, operator: exact, pattern: Lab player}]`}
			switch scenario {
			case "stronger device evidence":
				s.saved(s.hosts.UpdateMDNSInfo(ctx, id, db.IPAddr{IP: net.ParseIP(ip)},
					db.MDNSInfo{Model: "iPhone15,4", Snapshot: s.began(seen).Snapshot, ObservedAt: seen}))
			case "conflict":
				s.withRules(storedRules[0])
			case "operator choice":
				_, err := service.Decide(ctx, id, hardwareChoice("apple-iphone-15"))
				require.NoError(t, err)
			}
			at := time.Now()
			s.now = func() time.Time { return at }
			current := func() identity.HostIdentity {
				hosts, err := service.Identities(ctx, []uuid.UUID{id}, at)
				require.NoError(t, err)
				lookup, err := s.Lookup(ctx, id)
				require.NoError(t, err)
				require.Equal(t, hosts[id], lookup.Identity)
				return hosts[id]
			}
			proposal, err := s.Preview(ctx, "user", LocalRuleRequest{
				Action: LocalRuleUpsert, Revision: s.List().Revision, Rule: &rule, TargetHost: id,
			})
			require.NoError(t, err)
			assert.Equal(t, current(), proposal.Target.Before.Identity)
			after := proposal.Target.After
			require.NotEmpty(t, after.Matches)
			got := after.Identity.Hardware
			switch scenario {
			case "wins":
				assert.Equal(t, identity.AnswerUnidentified, got.State)
				assert.Equal(t, "apple-iphone-15", *got.Suggestions[0].ProductID)
			case "conflict":
				assert.Len(t, after.Matches, 2)
				assert.Equal(t, identity.SuggestionsConflicting, got.SuggestionState)
			default:
				assert.Equal(t, identity.AnswerAccepted, got.State)
				assert.Equal(t, "apple-iphone-15", *got.ProductID)
				assert.Empty(t, got.Suggestions)
				assert.Zero(t, proposal.Impact.Affected)
			}
			require.NoError(t, s.Confirm(ctx, "user", proposal.Handle))
			assert.Equal(t, current(), after.Identity)
		})
	}
}

func TestConfirmAfterEvidenceRefresh(t *testing.T) {
	for _, scenario := range []string{"same banner", "same model", "unrelated port"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			s := newStoredInventory(t)
			const ip = "192.0.2.10"
			id := s.host(ip)
			seen := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
			record := func(at time.Time) {
				if scenario == "same model" {
					s.saved(s.hosts.UpdateMDNSInfo(ctx, id, db.IPAddr{IP: net.ParseIP(ip)},
						db.MDNSInfo{Model: "iPhone15,4", Snapshot: s.began(at).Snapshot, ObservedAt: at}))
					return
				}
				s.saved(db.NewBannerRepository(s.db).UpsertPortBanner(ctx, ip, s.banner(id, at, "", "Lab player")))
			}
			record(seen)
			req := LocalRuleRequest{
				Action: LocalRuleUpsert, Revision: s.List().Revision, Rule: &storedRules[0], TargetHost: id,
			}
			first, err := s.Preview(ctx, "user", req)
			require.NoError(t, err)
			if scenario == "unrelated port" {
				s.portState(id, 8080, db.PortStateOpen, seen.Add(time.Minute))
			} else {
				record(seen.Add(time.Minute))
			}
			second, err := s.Preview(ctx, "user", req)
			require.NoError(t, err)
			before, after := first.Target.After, second.Target.After
			switch scenario {
			case "same model":
				assert.Zero(t, first.Impact.Affected)
				assert.Equal(t, seen, before.Identity.Hardware.Evidence.ObservedAt)
				assert.Equal(t, seen.Add(time.Minute), after.Identity.Hardware.Evidence.ObservedAt)
			case "same banner":
				assert.Equal(t, seen, before.Identity.Hardware.Suggestions[0].Evidence.ObservedAt)
				assert.Equal(t, seen.Add(time.Minute), after.Identity.Hardware.Suggestions[0].Evidence.ObservedAt)
			case "unrelated port":
				oldID := before.Matches[0].Evidence[0].ObservationID
				assert.NotEqual(t, oldID, after.Matches[0].Evidence[0].ObservationID)
			}
			require.NoError(t, s.Confirm(ctx, "user", first.Handle))
		})
	}
}

func TestPreviewOfRenewedSelection(t *testing.T) {
	ctx := t.Context()
	s := newStoredInventory(t).withRules(storedRules[0])
	const ip = "192.0.2.10"
	id := s.host(ip)
	service := NewHostIdentityService(db.NewIdentityRepository(s.db), db.NewDecisionRepository(s.db), s.IdentityCatalog)
	choice, err := service.Decide(ctx, id, hardwareChoice("local-player"))
	require.NoError(t, err)
	seen := time.Now().UTC().Truncate(time.Microsecond)
	require.True(t, seen.After(choice.DecidedAt))
	s.saved(db.NewBannerRepository(s.db).UpsertPortBanner(ctx, ip, s.banner(id, seen, "", "Lab player")))
	now := seen.Add(identity.Policy{}.ObservationWindow() - time.Minute)
	s.now = func() time.Time { return now }
	req := LocalRuleRequest{
		Action: LocalRuleDisable, Revision: s.List().Revision, RuleID: storedRules[0].ID, TargetHost: id,
	}
	fresh, err := s.Preview(ctx, "user", req)
	require.NoError(t, err)
	assert.Equal(t, identity.EvidenceFresh, fresh.Target.Before.Identity.Hardware.Evidence.State)
	now = now.Add(2 * time.Minute)
	require.ErrorIs(t, s.Confirm(ctx, "user", fresh.Handle), ErrLocalRuleImpactChanged)

	lookup, err := s.Lookup(ctx, id)
	require.NoError(t, err)
	assert.Empty(t, lookup.Matches)
	got := lookup.Identity.Hardware
	assert.Equal(t, identity.AnswerAccepted, got.State)
	assert.Equal(t, identity.EvidenceStale, got.Evidence.State)
	assert.Equal(t, seen, got.Evidence.ObservedAt)
	stale, err := s.Preview(ctx, "user", req)
	require.NoError(t, err)
	assert.Equal(t, lookup.Identity, stale.Target.Before.Identity)
	assert.Equal(t, choice.DecidedAt, stale.Target.After.Identity.Hardware.Evidence.ObservedAt)
}

// The reports of the local rules fit the rule matcher of the stored identities. A
// match of a catalog product suggests it, and does nothing for one that is chosen.
func TestLocalRulesInStoredIdentities(t *testing.T) {
	s := newStoredInventory(t).withRules(evidencerules.LocalRule{ID: "local-phone", YAML: `
target: apple-iphone-15
rules: [{signal: http_title, operator: exact, pattern: Lab player}]`})
	const ip = "192.0.2.10"
	now := time.Now().Truncate(time.Microsecond)
	id := s.host(ip)
	s.saved(db.NewBannerRepository(s.db).UpsertPortBanner(t.Context(), ip, s.banner(id, now, "", "Lab player")))

	service := NewHostIdentityService(db.NewIdentityRepository(s.db), db.NewDecisionRepository(s.db),
		s.IdentityCatalog)
	// The matcher sees only the evidence of the window being resolved.
	catalog, err := s.IdentityCatalog(t.Context())
	require.NoError(t, err)
	matches, err := catalog.Rules.Match(id, &db.HostEvidence{})
	require.NoError(t, err)
	assert.Empty(t, matches)
	hardware := func() identity.Answer {
		found, err := service.Identities(t.Context(), []uuid.UUID{id}, now)
		require.NoError(t, err)
		return found[id].Hardware
	}

	got := hardware()
	assert.Equal(t, identity.AnswerUnidentified, got.State)
	assert.Equal(t, identity.SupportNotAssessed, got.Support)
	require.Len(t, got.Suggestions, 1)
	assert.Equal(t, "apple-iphone-15", *got.Suggestions[0].ProductID)
	assert.Equal(t, identity.StrengthPrivate, got.Suggestions[0].Source)
	assert.Equal(t, "private", got.Suggestions[0].Evidence.Source, "the rule is not named")

	_, err = service.Decide(t.Context(), id, hardwareChoice("apple-iphone-15"))
	require.NoError(t, err)
	old := now.Add(-40 * storedDay)
	s.exec(`UPDATE identity_decisions SET decided_at = $1`, old)
	got = hardware()
	assert.Equal(t, identity.AnswerAccepted, got.State)
	assert.Equal(t, identity.AnswerEvidence{
		State: identity.EvidenceStale, ObservedAt: old.UTC(), Source: string(identity.SourceOperator),
	}, *got.Evidence)
	assert.Equal(t, identity.SupportNeedsReview, got.Support)
	assert.Empty(t, got.Suggestions)
}

func TestPublicOSIgnoresPrivateHardwareChoice(t *testing.T) {
	s := newStoredInventory(t).withRules(storedRules[0])
	ctx := t.Context()
	const ip = "192.0.2.73"
	id := s.host(ip)
	at := time.Now().Add(-time.Minute)
	s.saved(s.hosts.UpdateDetectedOS(ctx, ip, s.began(at), &db.Host{
		ID: id, OSName: new("Android"), OSFamily: new("Android"), OSConfidence: new(100),
		OSDetectedAt: &at, OSDetails: db.JSONB(`{"open_and_closed_tcp":true}`),
	}))
	snapshot, err := s.hosts.MDNSSnapshot(ctx)
	require.NoError(t, err)
	s.saved(s.hosts.UpdateMDNSInfo(ctx, id, db.IPAddr{IP: net.ParseIP(ip)}, db.MDNSInfo{
		Model: "iPhone15,4", Snapshot: snapshot, ObservedAt: time.Now(),
	}))
	inputs, decisions := db.NewIdentityRepository(s.db), db.NewDecisionRepository(s.db)
	private := NewHostIdentityService(inputs, decisions, s.IdentityCatalog)
	_, err = private.Decide(ctx, id, hardwareChoice("local-player"))
	require.NoError(t, err)
	public := NewHostIdentityService(inputs, decisions, PublicIdentityCatalog)
	for _, service := range []*HostIdentityService{private, public} {
		page, err := service.Identities(ctx, []uuid.UUID{id}, time.Now())
		require.NoError(t, err)
		want := page[id].OS.Family
		if service == public {
			assert.Equal(t, new("iOS"), want)
			assert.Equal(t, new(identity.SourceCatalog), page[id].OS.Source)
			assert.Equal(t, new("apple-ios"), page[id].OS.ProductID)
		} else {
			assert.Equal(t, new("Android"), want)
		}
		reader := s.db.WithIdentityCatalog(service.SupportCatalog)
		read, err := db.NewIdentityRepository(reader).BeginInventory(ctx)
		require.NoError(t, err)
		t.Cleanup(read.Close)
		ctx := read.Context(ctx)
		rows, _, err := db.NewHostRepository(reader).ListHosts(ctx, &db.HostFilters{}, 0, 1)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, want, rows[0].OSFamily)
		views, err := read.Identities(ctx, []uuid.UUID{id})
		require.NoError(t, err)
		exported, ok := views[id]
		require.True(t, ok)
		assert.Equal(t, want, exported.OS.Family)
		assert.Equal(t, page[id].Hardware.Label, exported.Hardware.Label)
		assert.Equal(t, page[id].Hardware.State, exported.Hardware.State)
		family := db.OSFamilyUnknown
		if want != nil {
			family = *want
		}
		counts, err := db.NewStatsRepository(reader).HostsByOSFamily(ctx)
		require.NoError(t, err)
		assert.Equal(t, []db.OSFamilyCount{{Family: family, Count: 1}}, counts)
		matched, err := db.NewHostRepository(reader).ListHostIDs(ctx, &db.HostFilters{OSFamily: family}, 0)
		require.NoError(t, err)
		assert.Equal(t, []uuid.UUID{id}, matched)
		read.Close()
	}
}
