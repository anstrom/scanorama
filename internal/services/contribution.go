package services

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/products"
)

// ContributionInventory provides only reads of stored inventory.
type ContributionInventory interface {
	ListHostIDs(context.Context, *db.HostFilters, int) ([]uuid.UUID, error)
	productHosts
}

// ContributionService previews public contributions against the embedded catalog.
type ContributionService struct {
	hosts ContributionInventory
}

// NewContributionService binds the read-only inventory used for drafts and previews.
func NewContributionService(hosts ContributionInventory) *ContributionService {
	return &ContributionService{hosts: hosts}
}

// ContributionRequest accepts a public identity, never caller-supplied observations.
type ContributionRequest struct {
	Target                  uuid.UUID
	Manufacturer, Product   string
	ConfirmedPublicIdentity bool
}

// Draft verifies the identity using only the target's stored signals.
func (s *ContributionService) Draft(ctx context.Context, req ContributionRequest) (products.ContributionDraft, error) {
	draft, _, err := s.draft(ctx, req, time.Now())
	return draft, err
}

func (s *ContributionService) draft(ctx context.Context, req ContributionRequest, at time.Time) (
	products.ContributionDraft, *observedHost, error,
) {
	if req.Target == uuid.Nil {
		return products.ContributionDraft{}, nil, errors.New("a contribution target is required")
	}
	target, err := observeHost(ctx, req.Target, at, s.hosts)
	if err != nil {
		return products.ContributionDraft{}, nil, contributionReadError(ctx)
	}
	draft, err := products.DraftContribution(products.ContributionInput{
		Manufacturer: req.Manufacturer, Product: req.Product, ConfirmedPublicIdentity: req.ConfirmedPublicIdentity,
		Observed: target.product,
	})
	return draft, target, err
}

// ContributionSummary contains no host-derived strings. Manual disagreements
// overlap the target and unrelated counts and concern affected hosts only.
type ContributionSummary struct {
	Validated           bool     `json:"validated"`
	Evaluated           int      `json:"evaluated"`
	TargetChanges       int      `json:"target_changes"`
	UnrelatedChanges    int      `json:"unrelated_changes"`
	ManualDisagreements int      `json:"manual_disagreements"`
	Warnings            []string `json:"warnings"`
}

// ContributionPreview keeps both the exact regenerated patch and local evidence
// private. Retrieve the aggregate only for the patch that was evaluated.
type ContributionPreview struct {
	patch   *products.ContributionPatch
	summary ContributionSummary
	local   []LocalContributionImpact
}

// LocalContributionImpact is for local inspection only. Type inference, score
// and evidence are identical on both sides of a product catalog change.
type LocalContributionImpact struct {
	HostID             uuid.UUID           `json:"-"`
	Before, After      products.Evaluation `json:"-"`
	Inference          devicetype.Result   `json:"-"`
	ManualType         devicetype.Type     `json:"-"`
	ManualDisagreement bool                `json:"-"`
}

// LocalResults exposes the local view separately from the public summary.
func (p ContributionPreview) LocalResults() []LocalContributionImpact { return p.local }

// ErrContributionChanged requires a fresh draft and preview after edits or catalog changes.
var ErrContributionChanged = errors.New("contribution is missing or has changed; regenerate and preview it again")

// SummaryFor rejects edits even when the supplied hashes are unchanged.
func (p ContributionPreview) SummaryFor(patch *products.ContributionPatch) (ContributionSummary, error) {
	if p.patch == nil || !reflect.DeepEqual(p.patch, patch) {
		return ContributionSummary{}, ErrContributionChanged
	}
	result := p.summary
	result.Warnings = make([]string, 0)
	if result.UnrelatedChanges > 0 {
		result.Warnings = append(result.Warnings, "Other hosts have changed product matches.")
	}
	if result.ManualDisagreements > 0 {
		result.Warnings = append(result.Warnings, "Manual labels disagree with inferred types on affected hosts.")
	}
	return result, nil
}

// Preview regenerates the trusted candidate, then reuses the very same target
// observations during inventory evaluation. Any failed read discards all results.
func (s *ContributionService) Preview(
	ctx context.Context, req ContributionRequest, patch *products.ContributionPatch,
) (ContributionPreview, error) {
	at := time.Now()
	draft, target, err := s.draft(ctx, req, at)
	if err != nil {
		return ContributionPreview{}, err
	}
	if draft.Patch == nil || !reflect.DeepEqual(draft.Patch, patch) {
		return ContributionPreview{}, ErrContributionChanged
	}
	return s.evaluate(ctx, req.Target, draft, target, at)
}

func (s *ContributionService) evaluate(ctx context.Context, targetID uuid.UUID, draft products.ContributionDraft,
	target *observedHost, at time.Time) (ContributionPreview, error) {
	baseline, err := products.LoadEmbedded()
	if err != nil {
		return ContributionPreview{}, errors.New("cannot load public product catalog")
	}
	ids, err := s.hosts.ListHostIDs(ctx, nil, 0)
	if err != nil {
		return ContributionPreview{}, contributionReadError(ctx)
	}
	if !slices.Contains(ids, targetID) {
		return ContributionPreview{}, errors.New("contribution target absent from inventory")
	}
	preview := ContributionPreview{patch: draft.Patch, local: make([]LocalContributionImpact, 0, len(ids))}
	evaluate := func(id uuid.UUID, host *observedHost) error {
		if host == nil {
			return contributionReadError(ctx)
		}
		impact := LocalContributionImpact{HostID: id, Before: baseline.Evaluate(host.product),
			After: draft.Candidate().Evaluate(host.product), Inference: devicetype.Classify(host.device)}
		if devicetype.UserDecided(host.source) {
			impact.ManualType = host.kind
		}
		preview.record(&impact, id == targetID)
		return nil
	}
	// The target's own observations are the ones the draft was made from.
	if err := evaluate(targetID, target); err != nil {
		return ContributionPreview{}, err
	}
	others := slices.DeleteFunc(slices.Clone(ids), func(id uuid.UUID) bool { return id == targetID })
	if err := eachObservedHost(ctx, others, at, s.hosts, evaluate); err != nil {
		return ContributionPreview{}, contributionReadError(ctx)
	}
	preview.summary.Validated = true
	return preview, nil
}

func (p *ContributionPreview) record(impact *LocalContributionImpact, target bool) {
	p.summary.Evaluated++
	if !reflect.DeepEqual(impact.Before, impact.After) {
		if target {
			p.summary.TargetChanges++
		} else {
			p.summary.UnrelatedChanges++
		}
		if impact.ManualType != "" &&
			impact.Inference.Type != devicetype.Unknown && impact.ManualType != impact.Inference.Type {
			impact.ManualDisagreement = true
			p.summary.ManualDisagreements++
		}
	}
	p.local = append(p.local, *impact)
}

func contributionReadError(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// Repository errors can include private identifiers and observations.
	return errors.New("could not read stored inventory for contribution")
}
