package services

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	scanerrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/evidencerules"
)

const (
	localRulePreviewTTL        = 5 * time.Minute
	maxLocalRulePreviews       = 64
	maxLocalRulePreviewsCaller = 8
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
	digest string
}

// same ignores how many hosts there are, so that a new device without a match
// does not invalidate every open preview.
func (e *localRuleEffect) same(other *localRuleEffect) bool {
	a, b := e.impact, other.impact
	a.Evaluated, b.Evaluated = 0, 0
	return a == b && e.digest == other.digest
}

func (s *LocalRuleService) effect(
	ctx context.Context, target uuid.UUID, before, after *evidencerules.Catalog,
) (localRuleEffect, error) {
	var effect localRuleEffect
	digest := sha256.New()
	encoder := json.NewEncoder(digest)
	err := eachHostRuleEvidence(ctx, s.evidence, s.now(), func(id uuid.UUID, host *HostRuleEvidence) error {
		was, err := decideRules(ctx, before, host.Observations)
		if err != nil {
			return err
		}
		becomes, err := decideRules(ctx, after, host.Observations)
		if err != nil {
			return err
		}
		decision := LocalRuleTarget{HostID: id, Before: was, After: becomes, UserDecided: host.UserDecided}
		if id == target {
			effect.target = &decision
		}
		changed := !was.sameOutcome(&becomes)
		effect.impact.record(changed, id != target, host.UserDecided)
		if slices.ContainsFunc(becomes.Candidates, func(p RuleProduct) bool {
			return !slices.ContainsFunc(was.Candidates, func(q RuleProduct) bool { return q.ID == p.ID })
		}) {
			effect.impact.NewCandidates++
		}
		if changed || id == target {
			return encoder.Encode(decision)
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
