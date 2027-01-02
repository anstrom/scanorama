package services

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	scanerrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/evidencerules"
	"github.com/anstrom/scanorama/internal/identity"
)

const (
	localRulePreviewTTL        = 5 * time.Minute
	maxLocalRulePreviews       = 64
	maxLocalRulePreviewsCaller = 8
	maxLocalRulePreviewHosts   = 100
)

var (
	// ErrLocalRulePreviewUnavailable covers expired and used handles, and those
	// of another caller.
	ErrLocalRulePreviewUnavailable = errors.New("rule preview unavailable; request a new preview")
	// ErrLocalRulePreviewLimit means the caller or the server has too many live previews.
	ErrLocalRulePreviewLimit = errors.New("too many live rule previews; confirm one or wait until they expire")
	// ErrLocalRuleImpactChanged means that new evidence gives the rules another
	// effect than the caller saw.
	ErrLocalRuleImpactChanged = errors.New("the effect on the inventory changed since the preview; request a new one")
)

type pendingLocalRulePreview struct {
	caller   string
	expires  time.Time
	revision string
	target   uuid.UUID
	preview  *evidencerules.Preview
	effect   localRuleEffect
}

// localRulePreviews keeps unconfirmed previews in memory. The zero value is ready.
type localRulePreviews struct {
	mu      sync.Mutex
	pending map[string]pendingLocalRulePreview
}

func (p *localRulePreviews) remember(
	now time.Time, preview *pendingLocalRulePreview,
) (handle string, expires time.Time, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	live := 0
	for handle := range p.pending {
		switch pending := p.pending[handle]; {
		case !now.Before(pending.expires):
			delete(p.pending, handle)
		case pending.caller == preview.caller:
			live++
		}
	}
	if live >= maxLocalRulePreviewsCaller || len(p.pending) >= maxLocalRulePreviews {
		return "", time.Time{}, ErrLocalRulePreviewLimit
	}
	if p.pending == nil {
		p.pending = make(map[string]pendingLocalRulePreview)
	}
	handle, preview.expires = rand.Text(), now.Add(localRulePreviewTTL)
	p.pending[handle] = *preview
	return handle, preview.expires, nil
}

func (p *localRulePreviews) consume(caller, handle string, now time.Time) (*pendingLocalRulePreview, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	pending, ok := p.pending[handle]
	if !ok || pending.caller != caller {
		return nil, ErrLocalRulePreviewUnavailable
	}
	delete(p.pending, handle)
	if !now.Before(pending.expires) {
		return nil, ErrLocalRulePreviewUnavailable
	}
	return &pending, nil
}

// localRuleEffect is the impact of a change. The digest covers the decisions for
// the target and for every host that gets another one.
type localRuleEffect struct {
	impact LocalRuleImpact
	target *LocalRuleTarget
	hosts  []LocalRuleHost
	digest string
}

// same ignores how many hosts there are, so that a new device without a match
// does not invalidate every open preview.
func (e *localRuleEffect) same(other *localRuleEffect) bool {
	a, b := e.impact, other.impact
	a.Evaluated, b.Evaluated = 0, 0
	return a == b && e.digest == other.digest
}

// LocalRuleOutcome separates the host answer from the rules that matched.
// Models are the choices offered for suggested hardware.
type LocalRuleOutcome struct {
	Identity identity.HostIdentity `json:"identity" validate:"required"`
	Matches  []evidencerules.Match `json:"matches" validate:"required"`
	Models   []string              `json:"models,omitempty"`
	RuleOptions
}

func (p localRulePage) outcome(
	ctx context.Context, id uuid.UUID, rules pageRules, result *evidencerules.Result,
) (LocalRuleOutcome, error) {
	answer, err := p.resolve(ctx, id, rules, result)
	if err != nil {
		return LocalRuleOutcome{}, err
	}
	out := LocalRuleOutcome{Identity: answer, Matches: result.Matches, RuleOptions: ruleOptions(rules.catalog, result)}
	for i := range answer.Hardware.Suggestions {
		suggestion := &answer.Hardware.Suggestions[i]
		if suggestion.ProductID == nil {
			continue
		}
		entry, _ := rules.catalog.Product(*suggestion.ProductID)
		if entry.Product.Model != "" {
			out.Models = append(out.Models, entry.Product.Model)
		}
		out.Models = append(out.Models, entry.Models...)
	}
	return out, nil
}

// forImpact keeps the resolved answer and which rules matched, independent of
// observation order and repeat sightings. Only the response needs the original
// times and the per-read evidence behind each match.
func (o LocalRuleOutcome) forImpact() LocalRuleOutcome {
	o.Matches = slices.Clone(o.Matches)
	for i := range o.Matches {
		o.Matches[i].Evidence = nil
	}
	ignoreTimes := func(a *identity.Answer) {
		if a.Shown != nil {
			shown := *a.Shown
			shown.ObservedAt = nil
			a.Shown = &shown
		}
		if a.Evidence != nil {
			e := *a.Evidence
			e.ObservedAt, e.AdapterObservedAt = time.Time{}, nil
			a.Evidence = &e
		}
		a.Suggestions = slices.Clone(a.Suggestions)
		for i := range a.Suggestions {
			e := &a.Suggestions[i].Evidence
			e.ObservedAt, e.AdapterObservedAt = time.Time{}, nil
		}
	}
	ignoreTimes(&o.Identity.Hardware)
	ignoreTimes(&o.Identity.OS.Answer)
	o.Identity.Software = slices.Clone(o.Identity.Software)
	for i := range o.Identity.Software {
		ignoreTimes(&o.Identity.Software[i].Answer)
	}
	return o
}

// A match that loses to stronger evidence does not itself change the answer.
func (o *LocalRuleOutcome) sameOutcome(other *LocalRuleOutcome) bool {
	return reflect.DeepEqual(o.Identity, other.Identity) && slices.Equal(o.Models, other.Models) &&
		o.samePlatforms(&other.RuleOptions)
}

// sameProducts checks every product the resolver can consult, including parent
// families and saved choices that no longer have a match. Versions cover models
// and names, but an override changes a bundled product without changing its version.
func sameProducts(in *identity.ResolverInput, result *evidencerules.Result, before, after *evidencerules.Catalog) bool {
	changed := func(id string) bool {
		for id != "" {
			a, ok := before.Product(id)
			b, exists := after.Product(id)
			if ok != exists || a.Version != b.Version || a.Source != b.Source || a.OverriddenBy != b.OverriddenBy {
				return true
			}
			id = a.Product.Relations.Parent
		}
		return false
	}
	matchChanged := func(m evidencerules.Match) bool { return changed(m.ProductID) }
	decisionChanged := func(d identity.OperatorDecision) bool { return changed(d.Target.ProductID) }
	return !slices.ContainsFunc(in.Reports, func(r identity.Report) bool { return changed(r.Target.ProductID) }) &&
		!slices.ContainsFunc(in.Decisions, decisionChanged) &&
		!slices.ContainsFunc(result.Matches, matchChanged) && !slices.ContainsFunc(result.Candidates, matchChanged)
}

func (p localRulePage) compare(
	ctx context.Context, id, target uuid.UUID, before, after pageRules,
) (*LocalRuleTarget, error) {
	host := p.evidence[id]
	a, err := evaluateStoredRules(ctx, before.catalog, host.Observations)
	if err != nil {
		return nil, err
	}
	// Shared platforms can gain links without any change to the matches.
	// Older evidence is evaluated separately for hosts with selections.
	hasPlatform := slices.ContainsFunc(a.Shared, func(m evidencerules.SharedMatch) bool {
		return m.Kind == evidencerules.SharedPlatform || len(m.Products) > 0
	})
	canSkip := id != target && len(host.Earlier) == 0 && !hasPlatform &&
		sameProducts(p.Hosts[id], &a, before.catalog, after.catalog)
	// A metadata edit leaves the matching rules and candidate IDs unchanged.
	if canSkip && before.catalog.RulesHash() == after.catalog.RulesHash() {
		return nil, nil
	}
	b, err := evaluateStoredRules(ctx, after.catalog, host.Observations)
	if err != nil {
		return nil, err
	}
	if canSkip && reflect.DeepEqual(a, b) {
		return nil, nil
	}
	d := &LocalRuleTarget{HostID: id, UserDecided: host.UserDecided, address: p.Hosts[id].Host.Address}
	if d.Before, err = p.outcome(ctx, id, before, &a); err != nil {
		return nil, err
	}
	d.After, err = p.outcome(ctx, id, after, &b)
	return d, err
}

func (s *LocalRuleService) effect(
	ctx context.Context, target uuid.UUID, before, after *evidencerules.Catalog,
) (localRuleEffect, error) {
	effect := localRuleEffect{hosts: make([]LocalRuleHost, 0)}
	digest := sha256.New()
	encoder := json.NewEncoder(digest)
	ctx, at, closeRead, err := beginRuleRead(ctx, s.evidence, s.now)
	if err != nil {
		return localRuleEffect{}, err
	}
	defer closeRead()
	err = eachRulePage(ctx, s.evidence, func(ids []uuid.UUID) error {
		page, err := s.readPage(ctx, ids, at)
		if err != nil {
			return err
		}
		active, proposed := page.rules(before), page.rules(after)
		for _, id := range ids {
			if page.Hosts[id] == nil {
				continue
			}
			decision, err := page.compare(ctx, id, target, active, proposed)
			if err != nil {
				return err
			}
			if decision == nil {
				effect.impact.Evaluated++
				continue
			}
			if err := effect.record(encoder, target, decision); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return localRuleEffect{}, err
	}
	if target != uuid.Nil && effect.target == nil {
		return localRuleEffect{}, scanerrors.ErrNotFoundWithID("host", target.String())
	}
	effect.digest = hex.EncodeToString(digest.Sum(nil))
	return effect, nil
}

func (e *localRuleEffect) record(encoder *json.Encoder, target uuid.UUID, decision *LocalRuleTarget) error {
	if decision.HostID == target {
		e.target = decision
	}
	d := *decision
	d.Before, d.After = d.Before.forImpact(), d.After.forImpact()
	changed := !d.Before.sameOutcome(&d.After)
	e.impact.record(changed, d.HostID != target, d.UserDecided)
	if changed && len(e.hosts) < maxLocalRulePreviewHosts {
		before, after := changedLabels(&d.Before.Identity, &d.After.Identity)
		e.hosts = append(e.hosts, LocalRuleHost{
			HostID: d.HostID, IPAddress: d.address, Before: before, After: after,
			HostName: db.HostName{DisplayName: d.address, DisplayNameSource: string(SourceIP)},
		})
	}
	if slices.ContainsFunc(d.After.Candidates, func(p RuleProduct) bool {
		return !slices.ContainsFunc(d.Before.Candidates, func(q RuleProduct) bool { return q.ID == p.ID })
	}) {
		e.impact.NewCandidates++
	}
	if changed || d.HostID == target {
		return encoder.Encode(&d)
	}
	return nil
}

// changedLabels returns what the answers that differ show on each side.
func changedLabels(before, after *identity.HostIdentity) (old, updated []string) {
	answers := func(host *identity.HostIdentity) []identity.Answer {
		const hostAnswers = 2 // the hardware and the OS
		all := make([]identity.Answer, 0, hostAnswers+len(host.Software))
		all = append(all, host.Hardware, host.OS.Answer)
		for i := range host.Software {
			all = append(all, host.Software[i].Answer)
		}
		return all
	}
	a, b := answers(before), answers(after)
	labels := func(from, other []identity.Answer) []string {
		shown := make([]string, 0)
		for i := range from {
			same := func(o identity.Answer) bool { return reflect.DeepEqual(from[i], o) }
			if from[i].Shown != nil && !slices.ContainsFunc(other, same) &&
				!slices.Contains(shown, from[i].Shown.Label) {
				shown = append(shown, from[i].Shown.Label)
			}
		}
		return shown
	}
	return labels(a, b), labels(b, a)
}

func (i *LocalRuleImpact) record(changed, unrelated, userDecided bool) {
	i.Evaluated++
	if !changed {
		return
	}
	i.Affected++
	if unrelated {
		i.UnrelatedAffected++
	}
	if userDecided {
		i.UserDecidedAffected++
	}
}

// localRuleChanges pairs the rules by ID. A hand-edited file can hold an ID more
// than once; those entries are paired in order.
func localRuleChanges(before, after []evidencerules.LocalRule) []LocalRuleChange {
	changes := make([]LocalRuleChange, 0)
	remaining := slices.Clone(after)
	for i := range before {
		change := LocalRuleChange{ID: before[i].ID, Before: &before[i]}
		if index := localRuleIndex(remaining, before[i].ID); index >= 0 {
			match := remaining[index]
			remaining = slices.Delete(remaining, index, index+1)
			if match.Equal(&before[i]) {
				continue
			}
			change.After = &match
		}
		changes = append(changes, change)
	}
	for i := range remaining {
		changes = append(changes, LocalRuleChange{ID: remaining[i].ID, After: &remaining[i]})
	}
	slices.SortStableFunc(changes, func(a, b LocalRuleChange) int { return strings.Compare(a.ID, b.ID) })
	return changes
}
