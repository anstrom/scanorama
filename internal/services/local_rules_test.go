package services

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	scanerrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/evidencerules"
	"github.com/anstrom/scanorama/internal/identity"
)

const localRuleSamples = "../../test/fixtures/localrules"

var sampleNow = time.Date(2026, time.January, 2, 12, 30, 0, 0, time.UTC)

func sampleHost(n byte) uuid.UUID {
	id := uuid.MustParse("00000000-0000-4000-8000-000000000000")
	id[15] = n
	return id
}

// sampleInventory is the reader for the shared samples. It counts its calls.
type sampleInventory struct {
	ids      []uuid.UUID
	hosts    map[uuid.UUID]HostRuleEvidence
	listErr  error
	readErr  error
	requests [][]uuid.UUID
	times    []time.Time

	afterRead func()
	inputs    map[uuid.UUID]*identity.ResolverInput
}

func (s *sampleInventory) HostIDs(_ context.Context, after uuid.UUID, limit int) ([]uuid.UUID, error) {
	page := make([]uuid.UUID, 0)
	for _, id := range s.ids {
		if bytes.Compare(id[:], after[:]) > 0 && len(page) < limit {
			page = append(page, id)
		}
	}
	return page, s.listErr
}

// add stores a host after the others.
func (s *sampleInventory) add(host HostRuleEvidence) {
	id := uuid.MustParse("00000000-0000-4000-9000-000000000000")
	binary.BigEndian.PutUint32(id[12:], uint32(len(s.ids)))
	host.Observations = slices.Clone(host.Observations)
	for i := range host.Observations {
		host.Observations[i].Subject.HostID = id.String()
	}
	s.ids, s.hosts[id] = append(s.ids, id), host
}

func (s *sampleInventory) RuleEvidence(
	_ context.Context, ids []uuid.UUID, at time.Time,
) (map[uuid.UUID]HostRuleEvidence, error) {
	s.requests, s.times = append(s.requests, ids), append(s.times, at)
	found := make(map[uuid.UUID]HostRuleEvidence)
	for _, id := range ids {
		if host, ok := s.hosts[id]; ok {
			found[id] = host
		}
	}
	if s.afterRead != nil {
		s.afterRead()
	}
	return found, s.readErr
}

func (s *sampleInventory) RuleInputs(ctx context.Context, ids []uuid.UUID, at time.Time) (
	*db.ResolverPage, map[uuid.UUID]HostRuleEvidence, error,
) {
	hosts, err := s.RuleEvidence(ctx, ids, at)
	page := &db.ResolverPage{At: at, Hosts: make(map[uuid.UUID]*identity.ResolverInput)}
	for id, host := range hosts {
		input := &identity.ResolverInput{}
		if len(host.Observations) > 0 {
			input.Host.Address = host.Observations[0].Subject.Address
		}
		if s.inputs[id] != nil {
			input = s.inputs[id]
		}
		page.Hosts[id] = input
	}
	return page, hosts, err
}

func loadSampleInventory(t *testing.T) *sampleInventory {
	t.Helper()
	var file struct {
		Hosts []struct {
			Note         string                      `json:"note"`
			ID           uuid.UUID                   `json:"id"`
			UserDecided  bool                        `json:"user_decided"`
			Names        []string                    `json:"names"`
			Observations []evidencerules.Observation `json:"observations"`
		} `json:"hosts"`
	}
	data, err := os.ReadFile(filepath.Join(localRuleSamples, "inventory.json"))
	require.NoError(t, err)
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	require.NoError(t, decoder.Decode(&file))
	inventory := &sampleInventory{
		hosts: make(map[uuid.UUID]HostRuleEvidence), inputs: make(map[uuid.UUID]*identity.ResolverInput),
	}
	for _, host := range file.Hosts {
		inventory.ids = append(inventory.ids, host.ID)
		inventory.hosts[host.ID] = HostRuleEvidence{
			Observations: host.Observations, Names: host.Names, UserDecided: host.UserDecided,
		}
	}
	return inventory
}

type localRuleSetup struct {
	*LocalRuleService
	inventory *sampleInventory
	state     string
	replacer  *strings.Replacer
}

func setupLocalRules(t *testing.T) *localRuleSetup {
	t.Helper()
	bundled, err := evidencerules.LoadBundled()
	require.NoError(t, err)
	overridden, ok := bundled.Product("synology-dsm")
	require.True(t, ok)
	work, admin := t.TempDir(), t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(work, "products.d"), 0o700))
	state := filepath.Join(work, "products.d", "rules.json")
	for name, target := range map[string]string{
		"administrator-rules.json": filepath.Join(admin, "rules.json"), "private-rules.json": state,
	} {
		data, err := os.ReadFile(filepath.Join(localRuleSamples, name))
		require.NoError(t, err)
		data = bytes.ReplaceAll(data, []byte("sample-version"), []byte(overridden.Version))
		require.NoError(t, os.WriteFile(target, data, 0o600))
	}
	store, err := evidencerules.OpenStore(work, admin)
	require.NoError(t, err)
	inventory := loadSampleInventory(t)
	service := NewLocalRuleService(store, inventory)
	service.now = func() time.Time { return sampleNow }
	return &localRuleSetup{
		LocalRuleService: service, inventory: inventory, state: state,
		replacer: strings.NewReplacer(
			store.Snapshot().Revision, "sample-revision", overridden.Version, "sample-version",
			bundled.RulesHash(), "sample-base-hash"),
	}
}

func (s *localRuleSetup) stored(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(s.state)
	require.NoError(t, err)
	return string(data)
}

func titleRule(id, title string) *evidencerules.LocalRule {
	return &evidencerules.LocalRule{ID: id, YAML: "product: {kind: hardware, id: " + id + ", name: Sample " + id +
		", vendor: Example Labs}\nrules: [{signal: http_title, operator: exact, pattern: " + title + "}]"}
}

func (s *localRuleSetup) upsert(rule *evidencerules.LocalRule, target uuid.UUID) LocalRuleRequest {
	return LocalRuleRequest{
		Revision: s.store.Snapshot().Revision, Action: LocalRuleUpsert, Rule: rule, TargetHost: target,
	}
}

// The recorded responses are the contract for the API, CLI and MCP.
func TestLocalRuleSamples(t *testing.T) {
	setup := setupLocalRules(t)
	list := setup.List()
	local := make([]evidencerules.ProductEntry, 0)
	for _, entry := range list.Products {
		if entry.Source != evidencerules.SourceBundled || entry.OverriddenBy != "" {
			local = append(local, entry)
		}
	}
	assert.Greater(t, len(list.Products), len(local), "the list offers the bundled products too")
	list.Products = local
	for i := range list.Products {
		list.Products[i].Version = "sample-version"
	}
	preview, err := setup.Preview(t.Context(), "user-1", setup.upsert(titleRule("local-r9", "Example Labs Orbit R9"),
		sampleHost(6)))
	require.NoError(t, err)
	preview.Handle = "sample-handle"
	lookups := make([]LocalRuleLookup, 0, len(setup.inventory.ids))
	for _, id := range setup.inventory.ids {
		lookup, err := setup.Lookup(t.Context(), id)
		require.NoError(t, err)
		lookups = append(lookups, lookup)
		for i := range lookup.PlatformProducts {
			lookup.PlatformProducts[i].Version = "sample-version"
		}
	}
	setup.checkSample(t, "list.json", list)
	setup.checkSample(t, "preview.json", preview)
	setup.checkSample(t, "lookup.json", lookups)
}

func (s *localRuleSetup) checkSample(t *testing.T, name string, response any) {
	t.Helper()
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	require.NoError(t, encoder.Encode(response))
	got := s.replacer.Replace(encoded.String())
	file := filepath.Join(localRuleSamples, name)
	if os.Getenv("UPDATE_LOCAL_RULE_SAMPLES") != "" {
		require.NoError(t, os.WriteFile(file, []byte(got), 0o600))
		return
	}
	want, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.Equal(t, string(want), got, "%s changed; see the README there", name)
}

func TestLocalRuleLookupOnStoredEvidence(t *testing.T) {
	setup := setupLocalRules(t)
	for host, want := range map[byte][]string{
		1: {"sma-sunny-webbox"},
		2: {"local-nas-os", "local-wiki", "local-wiki"},
		3: {"local-lab-sensor", "local-hifi"},
		4: {"apple-iphone-6"},
		5: {}, 6: {}, 7: {},
	} {
		lookup, err := setup.Lookup(t.Context(), sampleHost(host))
		require.NoError(t, err)
		got := make([]string, 0)
		add := func(a identity.Answer) {
			for _, suggestion := range a.Suggestions {
				got = append(got, *suggestion.ProductID)
			}
		}
		add(lookup.Identity.Hardware)
		add(lookup.Identity.OS.Answer)
		for _, app := range lookup.Identity.Software {
			add(app.Answer)
		}
		assert.Equal(t, want, got, "host %d", host)
		assert.Equal(t, host == 4, lookup.UserDecided)
		if host == 3 {
			assert.Equal(t, identity.SuggestionsConflicting, lookup.Identity.Hardware.SuggestionState)
			assert.Len(t, lookup.Matches, 2)
		}
	}
	_, err := setup.Lookup(t.Context(), uuid.Nil)
	require.Error(t, err)
	_, err = setup.Lookup(t.Context(), sampleHost(99))
	require.True(t, scanerrors.IsNotFound(err))
}

func TestLocalRulePreviewIsReadOnly(t *testing.T) {
	setup := setupLocalRules(t)
	before, stored := setup.List(), setup.stored(t)
	request := setup.upsert(titleRule("local-r9", "Example Labs Orbit R9"), sampleHost(6))
	proposal, err := setup.Preview(t.Context(), "user-1", request)
	require.NoError(t, err)
	assert.Equal(t, LocalRuleImpact{Evaluated: 7, Affected: 1}, proposal.Impact)
	assert.Empty(t, proposal.Target.Before.Identity.Hardware.Suggestions)
	assert.Equal(t, "local-r9", *proposal.Target.After.Identity.Hardware.Suggestions[0].ProductID)
	require.Len(t, proposal.Changes, 1)
	assert.Nil(t, proposal.Changes[0].Before)
	assert.Equal(t, request.Rule, proposal.Changes[0].After)

	entries, err := os.ReadDir(filepath.Dir(setup.state))
	require.NoError(t, err)
	assert.Len(t, entries, 1, "no lock or temporary file")
	assert.Equal(t, stored, setup.stored(t))
	assert.Equal(t, before, setup.List())

	revision, err := setup.ConfirmRevision(t.Context(), "user-1", proposal.Handle)
	require.NoError(t, err)
	assert.NotEqual(t, before.Revision, revision)
	assert.NotEqual(t, stored, setup.stored(t))
	lookup, err := setup.Lookup(t.Context(), sampleHost(6))
	require.NoError(t, err)
	assert.Equal(t, revision, lookup.Revision)
	assert.Equal(t, identity.AnswerUnidentified, lookup.Identity.Hardware.State)
	assert.Equal(t, proposal.Target.After.Identity, lookup.Identity)

	rollback, err := setup.Preview(t.Context(), "user-1",
		LocalRuleRequest{Revision: setup.List().Revision, Action: LocalRuleRollback})
	require.NoError(t, err)
	require.Len(t, rollback.Changes, 1)
	assert.Nil(t, rollback.Changes[0].After)
	assert.Nil(t, rollback.Target)
	require.NoError(t, setup.Confirm(t.Context(), "user-1", rollback.Handle))
	assert.Equal(t, before.Rules, setup.List().Rules)
}

func TestLocalRuleActions(t *testing.T) {
	setup := setupLocalRules(t)
	run := func(action LocalRuleAction, id string) LocalRuleProposal {
		t.Helper()
		proposal, err := setup.Preview(t.Context(), "user-1",
			LocalRuleRequest{Revision: setup.List().Revision, Action: action, RuleID: id})
		require.NoError(t, err)
		require.NoError(t, setup.Confirm(t.Context(), "user-1", proposal.Handle))
		return proposal
	}
	proposal := run(LocalRuleDisable, "local-old-phone")
	assert.Equal(t, LocalRuleImpact{Evaluated: 7, Affected: 1, UnrelatedAffected: 1, UserDecidedAffected: 1},
		proposal.Impact)
	assert.True(t, proposal.Changes[0].After.Disabled)

	// Replacing a disabled rule does not turn it on.
	replaced, err := setup.Preview(t.Context(), "user-1", setup.upsert(titleRule("local-old-phone", "X"), uuid.Nil))
	require.NoError(t, err)
	assert.True(t, replaced.Changes[0].After.Disabled)

	assert.Len(t, run(LocalRuleDisableAll, "").Changes, 3)
	lookup, err := setup.Lookup(t.Context(), sampleHost(2))
	require.NoError(t, err)
	require.Len(t, lookup.Identity.OS.Suggestions, 1, "administrator rules stay active")
	assert.Equal(t, "local-nas-os", *lookup.Identity.OS.Suggestions[0].ProductID)
	run(LocalRuleEnable, "local-hifi")

	rule := titleRule("local-x", "X")
	disabled := titleRule("local-x", "X")
	disabled.Disabled = true
	for name, request := range map[string]LocalRuleRequest{
		"unknown action":         {Action: "delete"},
		"upsert without rule":    {Action: LocalRuleUpsert},
		"upsert with ID":         {Action: LocalRuleUpsert, Rule: rule, RuleID: rule.ID},
		"upsert disabled":        {Action: LocalRuleUpsert, Rule: disabled},
		"disable without ID":     {Action: LocalRuleDisable},
		"disable with rule":      {Action: LocalRuleDisable, Rule: rule, RuleID: rule.ID},
		"disable missing":        {Action: LocalRuleDisable, RuleID: "local-missing"},
		"disable administrator":  {Action: LocalRuleDisable, RuleID: "local-nas-os"},
		"enable enabled":         {Action: LocalRuleEnable, RuleID: "local-hifi"},
		"disable-all with ID":    {Action: LocalRuleDisableAll, RuleID: "local-hifi"},
		"rollback with a change": {Action: LocalRuleRollback, RuleID: "local-hifi"},
	} {
		request.Revision = setup.List().Revision
		_, err := setup.Preview(t.Context(), "user-1", request)
		require.ErrorIs(t, err, ErrInvalidLocalRuleAction, name)
	}
	invalid := setup.upsert(&evidencerules.LocalRule{ID: "local-x", YAML: "secret"}, uuid.Nil)
	_, err = setup.Preview(t.Context(), "user-1", invalid)
	require.ErrorIs(t, err, evidencerules.ErrInvalidRules)
	assert.NotContains(t, evidencerules.RuleConflictMessage(err), "secret")
	collision := setup.upsert(titleRule("local-nas-os", "X"), uuid.Nil)
	_, err = setup.Preview(t.Context(), "user-1", collision)
	require.ErrorIs(t, err, evidencerules.ErrInvalidRules)
}

func TestDisableCoversRepeatedIDs(t *testing.T) {
	good, broken := *titleRule("local-twin", "Twin"), evidencerules.LocalRule{ID: "local-twin", YAML: "rules: []"}
	request := LocalRuleRequest{Action: LocalRuleDisable, RuleID: good.ID}
	rules, err := request.apply([]evidencerules.LocalRule{good, broken})
	require.NoError(t, err)
	assert.True(t, rules[0].Disabled && rules[1].Disabled)
	request.Action = LocalRuleEnable
	rules, err = request.apply(rules)
	require.NoError(t, err)
	assert.False(t, rules[0].Disabled)
	assert.True(t, rules[1].Disabled)
}

func TestPreviewReportsCandidates(t *testing.T) {
	setup := setupLocalRules(t)
	host := setup.inventory.hosts[sampleHost(6)]
	host.Observations[0].Signals = evidencerules.Signals{evidencerules.SignalServiceBanner: {"SSH-2.0-SampleOS"}}
	rule := titleRule("local-x", "X")
	rule.YAML = strings.NewReplacer("http_title", "service_banner", "exact, pattern: X", "contains, pattern: SampleOS").
		Replace(rule.YAML)
	proposal, err := setup.Preview(t.Context(), "user-1", setup.upsert(rule, sampleHost(6)))
	require.NoError(t, err)
	assert.Equal(t, LocalRuleImpact{Evaluated: 7, NewCandidates: 1}, proposal.Impact)
	assert.Empty(t, proposal.Target.After.Identity.Hardware.Suggestions)
	require.Len(t, proposal.Target.After.Candidates, 1)
	assert.Equal(t, "local-x", proposal.Target.After.Candidates[0].ID)

	// Supporting evidence counts the same way.
	host.Observations[0].Subject.Port = 9100
	host.Observations[0].Signals = evidencerules.Signals{evidencerules.SignalPort: {"9100/tcp"}}
	rule.YAML = strings.NewReplacer("service_banner", "port", "contains", "exact", "SampleOS", "9100/tcp").
		Replace(rule.YAML)
	proposal, err = setup.Preview(t.Context(), "user-1", setup.upsert(rule, sampleHost(6)))
	require.NoError(t, err)
	assert.Equal(t, LocalRuleImpact{Evaluated: 7, NewCandidates: 1}, proposal.Impact)
	assert.Empty(t, proposal.Target.After.Identity.Hardware.Suggestions)
}

func TestImpactCoversModelsAndPlatformLinks(t *testing.T) {
	setup := setupLocalRules(t)
	save := func(rule *evidencerules.LocalRule) LocalRuleImpact {
		t.Helper()
		proposal, err := setup.Preview(t.Context(), "user-1", setup.upsert(rule, uuid.Nil))
		require.NoError(t, err)
		require.NoError(t, setup.Confirm(t.Context(), "user-1", proposal.Handle))
		return proposal.Impact
	}
	rule := titleRule("local-r9", "Example Labs Orbit R9")
	changed := LocalRuleImpact{Evaluated: 7, Affected: 1, UnrelatedAffected: 1}
	assert.Equal(t, changed, save(rule))
	rule.YAML += "\nmodels: [R9 Mini, R9 Max]"
	assert.Equal(t, changed, save(rule), "the picker offers other models")
	rule.YAML += "\n# only a comment"
	assert.Equal(t, LocalRuleImpact{Evaluated: 7}, save(rule))

	// A new link gives a host with only the platform another possible product.
	platform := setup.inventory.hosts[sampleHost(6)]
	platform.Observations[0].Signals = evidencerules.Signals{evidencerules.SignalTLSProduct: {"linkplay"}}
	rule.YAML += "\nplatforms: [linkplay]"
	proposal, err := setup.Preview(t.Context(), "user-1", setup.upsert(rule, sampleHost(6)))
	require.NoError(t, err)
	assert.Positive(t, proposal.Impact.Affected)
	products := proposal.Target.After.PlatformProducts
	require.Len(t, products, 3)
	added := products[2]
	assert.Equal(t, "local-r9", added.ID)
	assert.Equal(t, "linkplay", added.PlatformID)
	assert.Equal(t, evidencerules.SourcePrivate, added.PlatformSource)
	assert.Equal(t, []string{"R9 Mini", "R9 Max"}, added.Models)
	withoutTarget, err := setup.Preview(t.Context(), "user-1", setup.upsert(rule, uuid.Nil))
	require.NoError(t, err)
	assert.Equal(t, proposal.Impact.Affected, withoutTarget.Impact.Affected)
}

func TestPreviewRenamesProductWithoutCurrentMatches(t *testing.T) {
	setup := setupLocalRules(t)
	id := sampleHost(7)
	choice := hardwareChoice("local-hifi")
	choice.ID, choice.DecidedAt = "choice", sampleNow
	setup.inventory.inputs[id] = &identity.ResolverInput{Decisions: []identity.OperatorDecision{choice}}
	rule := setup.List().Rules[0]
	require.Equal(t, choice.Target.ProductID, rule.ID)
	rule.YAML = strings.Replace(rule.YAML, "name: Sample Hi-Fi", "name: Sample player", 1)
	req := setup.upsert(&rule, id)
	targeted, err := setup.Preview(t.Context(), "user", req)
	require.NoError(t, err)
	assert.Empty(t, targeted.Target.After.Matches)
	assert.Equal(t, "Sample player", *targeted.Target.After.Identity.Hardware.Label)
	assert.Equal(t, targeted.Impact.UnrelatedAffected+1, targeted.Impact.Affected)
	req.TargetHost = uuid.Nil
	all, err := setup.Preview(t.Context(), "user", req)
	require.NoError(t, err)
	assert.Equal(t, targeted.Impact.Affected, all.Impact.Affected)
}

func TestPreviewListsTheHostsThatItCounts(t *testing.T) {
	setup := setupLocalRules(t)
	matching := HostRuleEvidence{Observations: setup.inventory.hosts[sampleHost(6)].Observations}
	for range maxLocalRulePreviewHosts + 5 {
		setup.inventory.add(matching)
	}
	rule := titleRule("local-r9", "Example Labs Orbit R9")
	all, err := setup.Preview(t.Context(), "user", setup.upsert(rule, uuid.Nil))
	require.NoError(t, err)
	assert.Equal(t, maxLocalRulePreviewHosts+6, all.Impact.Affected)
	require.Len(t, all.Hosts, maxLocalRulePreviewHosts)
	assert.Equal(t, LocalRuleHost{
		HostID: sampleHost(6), IPAddress: "192.0.2.6", Before: []string{}, After: []string{"Sample local-r9"},
		HostName: db.HostName{DisplayName: "192.0.2.6", DisplayNameSource: "ip"},
	}, all.Hosts[0])

	none, err := setup.Preview(t.Context(), "user", setup.upsert(titleRule("local-none", "Unseen"), uuid.Nil))
	require.NoError(t, err)
	encoded, err := json.Marshal(none)
	require.NoError(t, err)
	assert.Contains(t, string(encoded), `"hosts":[]`)
}

func TestChangedLabelsLeaveOutEqualAnswers(t *testing.T) {
	answer := func(label string) identity.Answer { return identity.Answer{Shown: &identity.Shown{Label: label}} }
	before := identity.HostIdentity{Hardware: answer("Box"), OS: identity.OSAnswer{Answer: answer("Sample OS")}}
	after := before
	after.Hardware = answer("Box 2")
	after.Software = []identity.SoftwareAnswer{{Answer: answer("Sample app")}, {Answer: answer("Sample app")}}
	old, updated := changedLabels(&before, &after)
	assert.Equal(t, []string{"Box"}, old)
	assert.Equal(t, []string{"Box 2", "Sample app"}, updated)
}

func TestImpactIgnoresObservationTimes(t *testing.T) {
	outcome := func(at time.Time) LocalRuleOutcome {
		e := identity.AnswerEvidence{
			ObservedAt: at, AdapterObservedAt: &at, State: identity.EvidenceFresh, Source: "mdns.name",
		}
		return LocalRuleOutcome{Identity: identity.HostIdentity{
			Hardware: identity.Answer{Evidence: &e},
			OS:       identity.OSAnswer{Answer: identity.Answer{Evidence: &e}},
			Software: []identity.SoftwareAnswer{{Answer: identity.Answer{
				Suggestions: []identity.Suggestion{{Label: "Sample app", Evidence: e}},
			}}},
		}}
	}
	first, second := outcome(sampleNow), outcome(sampleNow.Add(time.Minute))
	effect := localRuleEffect{}
	target := LocalRuleTarget{HostID: sampleHost(6), Before: first, After: second}
	var digest bytes.Buffer
	require.NoError(t, effect.record(json.NewEncoder(&digest), uuid.Nil, &target))
	assert.Zero(t, effect.impact.Affected)
	assert.Empty(t, digest.String())
	second.Identity.Hardware.Evidence.Source = "dns.reverse"
	target.After = second
	require.NoError(t, effect.record(json.NewEncoder(&digest), uuid.Nil, &target))
	assert.Equal(t, 1, effect.impact.Affected)
}

func TestConfirmChecksMatchesEvenWhenTheAnswerStaysTheSame(t *testing.T) {
	setup := setupLocalRules(t)
	id := sampleHost(1)
	req := setup.upsert(titleRule("local-unused", "Unrelated"), id)
	first, err := setup.Preview(t.Context(), "user", req)
	require.NoError(t, err)
	require.Len(t, first.Target.After.Matches, 2)
	setup.inventory.hosts[id].Observations[1].Signals[evidencerules.SignalHTTPTitle] = []string{"Other"}
	second, err := setup.Preview(t.Context(), "user", req)
	require.NoError(t, err)
	require.Len(t, second.Target.After.Matches, 1)
	assert.Equal(t, first.Target.After.Identity, second.Target.After.Identity)
	assert.Equal(t, first.Impact, second.Impact)
	require.ErrorIs(t, setup.Confirm(t.Context(), "user", first.Handle), ErrLocalRuleImpactChanged)
}

func TestConfirmChecksEvidenceState(t *testing.T) {
	setup := setupLocalRules(t)
	id := sampleHost(6)
	choice := hardwareChoice("apple-iphone-15")
	choice.ID = "choice"
	choice.DecidedAt = sampleNow.Add(-identity.Policy{}.ObservationWindow() + time.Minute)
	setup.inventory.inputs[id] = &identity.ResolverInput{Decisions: []identity.OperatorDecision{choice}}
	request := setup.upsert(titleRule("local-unused", "Unrelated"), id)
	first, err := setup.Preview(t.Context(), "user", request)
	require.NoError(t, err)
	assert.Zero(t, first.Impact.Affected)
	assert.Equal(t, identity.EvidenceFresh, first.Target.Before.Identity.Hardware.Evidence.State)
	setup.now = func() time.Time { return sampleNow.Add(2 * time.Minute) }
	second, err := setup.Preview(t.Context(), "user", request)
	require.NoError(t, err)
	assert.Equal(t, first.Impact, second.Impact)
	assert.Equal(t, identity.EvidenceStale, second.Target.Before.Identity.Hardware.Evidence.State)
	require.ErrorIs(t, setup.Confirm(t.Context(), "user", first.Handle), ErrLocalRuleImpactChanged)
}

func TestConfirmRefusesAnotherEffect(t *testing.T) {
	for name, tc := range map[string]struct {
		change   func(*sampleInventory)
		conflict bool
	}{
		"another host matches": {func(i *sampleInventory) { i.add(i.hosts[sampleHost(6)]) }, true},
		"the target stops matching": {func(i *sampleInventory) {
			i.hosts[sampleHost(6)] = HostRuleEvidence{}
		}, true},
		"another host matches instead": {func(i *sampleInventory) {
			i.add(i.hosts[sampleHost(6)])
			i.hosts[sampleHost(6)] = HostRuleEvidence{}
		}, true},
		"a user decided": {func(i *sampleInventory) {
			host := i.hosts[sampleHost(6)]
			host.UserDecided = true
			i.hosts[sampleHost(6)] = host
		}, true},
		"same matches and counts but a different host answer": {func(i *sampleInventory) {
			choice := hardwareChoice("apple-iphone-15")
			choice.ID = "choice"
			i.inputs[sampleHost(6)] = &identity.ResolverInput{
				Host: identity.HostFacts{Address: "192.0.2.6"}, Decisions: []identity.OperatorDecision{choice},
			}
		}, true},
		"an unaffected host is new": {func(i *sampleInventory) { i.add(HostRuleEvidence{}) }, false},
	} {
		t.Run(name, func(t *testing.T) {
			setup := setupLocalRules(t)
			before := setup.stored(t)
			rule := titleRule("local-r9", "Example Labs Orbit R9")
			proposal, err := setup.Preview(t.Context(), "user-1", setup.upsert(rule, uuid.Nil))
			require.NoError(t, err)
			tc.change(setup.inventory)
			err = setup.Confirm(t.Context(), "user-1", proposal.Handle)
			if !tc.conflict {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, ErrLocalRuleImpactChanged)
			assert.Equal(t, before, setup.stored(t))
			require.ErrorIs(t, setup.Confirm(t.Context(), "user-1", proposal.Handle), ErrLocalRulePreviewUnavailable)
		})
	}
}

func TestLocalRuleHandles(t *testing.T) {
	setup := setupLocalRules(t)
	now := sampleNow
	setup.now = func() time.Time { return now }
	request := setup.upsert(titleRule("local-x", "X"), uuid.Nil)
	preview := func(caller string) (string, error) {
		proposal, err := setup.Preview(t.Context(), caller, request)
		return proposal.Handle, err
	}
	handle, err := preview("user-1")
	require.NoError(t, err)
	require.ErrorIs(t, setup.Confirm(t.Context(), "user-2", handle), ErrLocalRulePreviewUnavailable)
	require.ErrorIs(t, setup.Confirm(t.Context(), "user-1", "unknown"), ErrLocalRulePreviewUnavailable)
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, setup.Confirm(canceled, "user-1", handle), context.Canceled)

	now = now.Add(localRulePreviewTTL)
	require.ErrorIs(t, setup.Confirm(t.Context(), "user-1", handle), ErrLocalRulePreviewUnavailable)
	for range maxLocalRulePreviewsCaller {
		handle, err = preview("user-1")
		require.NoError(t, err)
	}
	_, err = preview("user-1")
	require.ErrorIs(t, err, ErrLocalRulePreviewLimit)
	other, err := preview("user-2")
	require.NoError(t, err, "the limit is per caller")
	for i := len(setup.previews.pending); i < maxLocalRulePreviews; i++ {
		_, err = preview("filler-" + uuid.NewString())
		require.NoError(t, err)
	}
	_, err = preview("user-3")
	require.ErrorIs(t, err, ErrLocalRulePreviewLimit)

	require.NoError(t, setup.Confirm(t.Context(), "user-1", handle))
	require.ErrorIs(t, setup.Confirm(t.Context(), "user-1", handle), ErrLocalRulePreviewUnavailable)
	require.ErrorIs(t, setup.Confirm(t.Context(), "user-2", other), evidencerules.ErrStaleRevision)
	_, err = preview("user-1")
	require.ErrorIs(t, err, evidencerules.ErrStaleRevision)
	_, err = preview("")
	require.Error(t, err)
}

func TestLocalRulePreviewReadsInBatches(t *testing.T) {
	setup := setupLocalRules(t)
	inventory := &sampleInventory{hosts: make(map[uuid.UUID]HostRuleEvidence)}
	for range ruleEvidenceBatch + 1 {
		inventory.add(HostRuleEvidence{})
	}
	delete(inventory.hosts, inventory.ids[0]) // deleted after the list was read
	setup.evidence = inventory
	setup.now = func() time.Time { return sampleNow.Add(time.Duration(len(inventory.times)) * time.Hour) }
	proposal, err := setup.Preview(t.Context(), "user-1", setup.upsert(titleRule("local-x", "X"), uuid.Nil))
	require.NoError(t, err)
	assert.Equal(t, ruleEvidenceBatch, proposal.Impact.Evaluated)
	require.Len(t, inventory.requests, 2)
	assert.Equal(t, inventory.times[0], inventory.times[1], "all hosts are judged at one time")
	assert.Len(t, inventory.requests[0], ruleEvidenceBatch)
	assert.Len(t, inventory.requests[1], 1)

	// A reader that ignores the position would never end.
	setup.evidence = repeatingInventory{inventory}
	_, err = setup.Preview(t.Context(), "user-1", setup.upsert(titleRule("local-x", "X"), uuid.Nil))
	require.ErrorContains(t, err, "out of order")
}

type repeatingInventory struct{ *sampleInventory }

func (r repeatingInventory) HostIDs(context.Context, uuid.UUID, int) ([]uuid.UUID, error) {
	return r.ids[:2], nil
}

func TestRuleEvidenceFailures(t *testing.T) {
	secret := errors.New("secret-host 192.0.2.99")
	foreign := loadSampleInventory(t).hosts[sampleHost(1)]
	invalid := loadSampleInventory(t).hosts[sampleHost(6)]
	invalid.Observations[0].ObservedAt = time.Time{}
	for name, fail := range map[string]func(*sampleInventory){
		"list":             func(i *sampleInventory) { i.listErr = secret },
		"read":             func(i *sampleInventory) { i.readErr = secret },
		"evidence of host": func(i *sampleInventory) { i.hosts[sampleHost(6)] = foreign },
		"invalid evidence": func(i *sampleInventory) { i.hosts[sampleHost(6)] = invalid },
	} {
		t.Run(name, func(t *testing.T) {
			setup := setupLocalRules(t)
			fail(setup.inventory)
			_, err := setup.Preview(t.Context(), "user-1", setup.upsert(titleRule("local-x", "X"), uuid.Nil))
			require.Error(t, err)
			assert.NotContains(t, err.Error(), "secret")
			assert.Empty(t, setup.previews.pending, "a failed preview cannot be confirmed")
			if name != "list" {
				_, err = setup.Lookup(t.Context(), sampleHost(6))
				require.Error(t, err)
				assert.NotContains(t, err.Error(), "secret")
			}
		})
	}
	setup := setupLocalRules(t)
	_, err := setup.Preview(t.Context(), "user-1", setup.upsert(titleRule("local-x", "X"), sampleHost(99)))
	require.True(t, scanerrors.IsNotFound(err))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = setup.Preview(ctx, "user-1", setup.upsert(titleRule("local-x", "X"), uuid.Nil))
	require.ErrorIs(t, err, context.Canceled)

	// Also in the middle of a page.
	ctx, cancel = context.WithCancel(t.Context())
	setup.inventory.afterRead = cancel
	visited := 0
	err = eachHostRuleEvidence(ctx, setup.inventory, sampleNow, func(uuid.UUID, *HostRuleEvidence) error {
		visited++
		return nil
	})
	require.ErrorIs(t, err, context.Canceled)
	assert.Zero(t, visited)

	// Single-host operations must also propagate cancellation after the read.
	_, err = setup.Lookup(ctx, sampleHost(1))
	require.ErrorIs(t, err, context.Canceled)
	_, err = NewRuleContributionService(setup.inventory).Report(ctx, orbitContribution())
	require.ErrorIs(t, err, context.Canceled)
}

func TestLocalRuleListReportsAFailedReload(t *testing.T) {
	setup := setupLocalRules(t)
	require.Empty(t, recoveries(setup.List()))
	require.NoError(t, os.WriteFile(setup.state, []byte("{secret"), 0o600))
	before := setup.store.Snapshot()
	list := setup.List()
	require.Len(t, recoveries(list), 1)
	assert.Equal(t, before.Revision, list.Revision)
	assert.Equal(t, before.Private, list.Rules)
	assert.Equal(t, before.CanRollback, list.CanRollback)
	assert.NotContains(t, list.Diagnostics[len(list.Diagnostics)-1].Message, "secret")
	lookup, err := setup.Lookup(t.Context(), sampleHost(4))
	require.NoError(t, err)
	require.Len(t, lookup.Identity.Hardware.Suggestions, 1, "the last valid rules stay active")
	_, err = setup.Preview(t.Context(), "user-1", setup.upsert(titleRule("local-x", "X"), uuid.Nil))
	require.Error(t, err)
	assert.Equal(t, "{secret", setup.stored(t))
}

func recoveries(list LocalRuleList) []string {
	found := make([]string, 0)
	for _, diagnostic := range list.Diagnostics {
		if diagnostic.Recovery != "" {
			found = append(found, diagnostic.Recovery)
		}
	}
	return found
}

func TestLocalRuleChangesPairDuplicates(t *testing.T) {
	a, b, c := *titleRule("local-b", "A"), *titleRule("local-b", "B"), *titleRule("local-a", "C")
	assert.Empty(t, localRuleChanges([]evidencerules.LocalRule{a, b}, []evidencerules.LocalRule{a, b}))
	changes := localRuleChanges([]evidencerules.LocalRule{a, b}, []evidencerules.LocalRule{a, c})
	require.Len(t, changes, 2)
	assert.Equal(t, LocalRuleChange{ID: "local-a", After: &c}, changes[0])
	assert.Equal(t, LocalRuleChange{ID: "local-b", Before: &b}, changes[1])
}
