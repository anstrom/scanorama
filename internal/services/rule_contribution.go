package services

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"time"

	"github.com/google/uuid"

	scanerrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/evidencerules"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

// ErrRuleContributionChanged requires a new draft after an edit or an upgrade.
var ErrRuleContributionChanged = errors.New("the contribution is missing or has changed; draft it again")

// RuleContributionRequest accepts a public identity, never observations.
type RuleContributionRequest struct {
	Target                  uuid.UUID           `json:"target" validate:"required" format:"uuid"`
	Kind                    productcatalog.Kind `json:"kind" validate:"required" enums:"hardware,os,software"`
	Vendor                  string              `json:"vendor" validate:"required"`
	Product                 string              `json:"product" validate:"required"`
	ConfirmedPublicIdentity bool                `json:"confirmed_public_identity" validate:"required"`
	// AcknowledgedNames must be exactly the LocalNames of a refused report. The
	// user confirms with them that these names are public.
	AcknowledgedNames []string `json:"acknowledged_names,omitempty"`
}

// RuleContributionImpact has counts only. UserDecidedAffected overlaps the
// other two.
type RuleContributionImpact struct {
	Evaluated           int      `json:"evaluated" validate:"required"`
	TargetChanges       int      `json:"target_changes" validate:"required"`
	UnrelatedChanges    int      `json:"unrelated_changes" validate:"required"`
	UserDecidedAffected int      `json:"user_decided_affected" validate:"required"`
	Warnings            []string `json:"warnings" validate:"required"`
}

// RuleContributionReport describes a draft to the user. It holds no host,
// observation or private rule. Only Export is meant for publication.
type RuleContributionReport struct {
	// Decision is new, amend, already-covered or keep-local.
	Decision        evidencerules.ContributionDecision `json:"decision" validate:"required"`
	Reason          string                             `json:"reason" validate:"required"`
	MissingEvidence string                             `json:"missing_evidence" validate:"required"`
	ProductID       string                             `json:"product_id,omitempty"`
	// LocalNames are the confirmed names that hosts in the inventory also have.
	// Without an export, they still need an acknowledgment. With one, the user
	// gave it.
	LocalNames []string                `json:"local_names,omitempty"`
	Privacy    string                  `json:"privacy" validate:"required"`
	Impact     *RuleContributionImpact `json:"impact,omitempty"`
	Export     *RuleContributionExport `json:"export,omitempty"`
}

// RuleContributionExport contains only public files and publication instructions.
type RuleContributionExport struct {
	Patch         *evidencerules.ContributionPatch `json:"patch" validate:"required"`
	Diff          string                           `json:"diff" validate:"required"`
	CommitMessage string                           `json:"commit_message" validate:"required"`
	Destination   string                           `json:"destination" validate:"required"`
	Instructions  string                           `json:"instructions" validate:"required"`
}

// maxContributionResults limits the hosts that Impact lists. The counts cover all.
const maxContributionResults = 100

var errContributionLocalNames = errors.New("the acknowledged names are not those that hosts have")

// LocalContributionResults is the effect on the target and on the first other
// hosts that change, for local inspection only.
type LocalContributionResults struct {
	Target  LocalContributionResult   `json:"-"`
	Changed []LocalContributionResult `json:"-"`
	// Truncated means that more hosts change than Changed lists.
	Truncated bool `json:"-"`
}

// LocalContributionResult is the effect on one host.
type LocalContributionResult struct {
	HostID      uuid.UUID    `json:"-"`
	Before      RuleDecision `json:"-"`
	After       RuleDecision `json:"-"`
	UserDecided bool         `json:"-"`
}

// RuleContributionService drafts public contributions and compares them with
// the stored inventory. It has no access to private rules, writes nothing and
// submits nothing.
type RuleContributionService struct {
	evidence RuleEvidenceReader
	now      func() time.Time
}

// NewRuleContributionService binds the read-only evidence.
func NewRuleContributionService(evidence RuleEvidenceReader) *RuleContributionService {
	return &RuleContributionService{evidence: evidence, now: time.Now}
}

// draftedContribution keeps the evidence of the target, so that the impact uses
// the same observations as the draft.
type draftedContribution struct {
	evidencerules.ContributionDraft
	target       uuid.UUID
	host         HostRuleEvidence
	at           time.Time
	acknowledged []string
	localNames   []string // filled by compare
}

func (s *RuleContributionService) draft(
	ctx context.Context, request *RuleContributionRequest, at time.Time,
) (draftedContribution, error) {
	if request.Target == uuid.Nil {
		return draftedContribution{}, errors.New("a contribution target is required")
	}
	host, err := hostRuleEvidence(ctx, s.evidence, request.Target, at)
	if err != nil {
		return draftedContribution{}, err
	}
	draft, err := evidencerules.DraftContributionContext(ctx, evidencerules.ContributionInput{
		Kind: request.Kind, Vendor: request.Vendor, Product: request.Product,
		ConfirmedPublicIdentity: request.ConfirmedPublicIdentity, Observations: host.Observations,
	})
	return draftedContribution{ContributionDraft: draft, target: request.Target, host: host, at: at,
		acknowledged: request.AcknowledgedNames}, err
}

// Report drafts a contribution and, if there are files to publish, counts its
// effect on the inventory. Publishing them is up to the user, outside Scanorama.
func (s *RuleContributionService) Report(
	ctx context.Context, request RuleContributionRequest,
) (RuleContributionReport, error) {
	ctx, at, closeRead, err := beginRuleRead(ctx, s.evidence, s.now)
	if err != nil {
		return RuleContributionReport{}, err
	}
	defer closeRead()
	draft, err := s.draft(ctx, &request, at)
	if err != nil {
		return RuleContributionReport{}, err
	}
	report := RuleContributionReport{
		Decision: draft.Decision, Reason: draft.Reason, MissingEvidence: draft.MissingEvidence,
		ProductID: draft.ProductID,
		Privacy:   "No files exported. A hosted assistant may already know inventory from earlier tools.",
	}
	if draft.Patch == nil {
		return report, nil
	}
	impact, _, err := s.compare(ctx, &draft, 0)
	report.LocalNames = draft.localNames
	if errors.Is(err, errContributionLocalNames) {
		report.Decision, report.ProductID = evidencerules.ContributionKeepLocal, ""
		report.Reason, report.MissingEvidence = explainLocalNames(draft.localNames)
		return report, nil
	}
	if err != nil {
		return RuleContributionReport{}, err
	}
	diff, err := draft.Patch.UnifiedDiff()
	if err != nil {
		return RuleContributionReport{}, err
	}
	report.Impact = &impact
	report.Privacy = "Only public catalog data, confirmed labels and synthetic fixtures are used in the patch. The " +
		"names passed automatic checks, which cannot recognize every private name or serial number: a person must " +
		"read the whole diff before it is published. Publishing may associate your GitHub identity " +
		"with this product. A hosted assistant may already know inventory from earlier tools."
	report.Export = &RuleContributionExport{
		Patch: draft.Patch, Diff: diff, CommitMessage: "feat(evidencerules): recognize " + draft.ProductID,
		Destination: "https://github.com/anstrom/scanorama (main)",
		Instructions: "Show the exact diff, commit message, destination, PR title and body, privacy and impact. " +
			"Never submit from Scanorama or give it GitHub credentials. Require explicit approval in your separate " +
			"GitHub client before pushing or publishing. Keep the request, host ID, impact, local names and " +
			"conversation private. " +
			"Publish only the files and commit message with the proposed PR title and body. Add Closes #NNN " +
			"using the actual issue number before approval. In your fork, create a branch from main, open it " +
			"in github.dev, copy every file to its path and stage them all in Source Control. Review each diff " +
			"before committing. File edits or baseline mismatches require a fresh preview.",
	}
	return report, nil
}

func explainLocalNames(names []string) (reason, missing string) {
	if len(names) == 0 {
		return "No host in your inventory has a name that you acknowledged.",
			"Draft the contribution again without acknowledged names."
	}
	return fmt.Sprintf("These confirmed names are also names of hosts in your inventory: %q.", names),
		"Many devices announce their model as their own name. If the vendor uses these names in public, acknowledge " +
			"exactly them. Otherwise keep the product local."
}

// Impact compares a saved patch with the inventory. It refuses a patch that is
// not exactly what Report drafts now. The results per host are for local
// inspection and must not be published.
func (s *RuleContributionService) Impact(
	ctx context.Context, request RuleContributionRequest, patch *evidencerules.ContributionPatch,
) (RuleContributionImpact, LocalContributionResults, error) {
	ctx, at, closeRead, err := beginRuleRead(ctx, s.evidence, s.now)
	if err != nil {
		return RuleContributionImpact{}, LocalContributionResults{}, err
	}
	defer closeRead()
	draft, err := s.draft(ctx, &request, at)
	if err != nil {
		return RuleContributionImpact{}, LocalContributionResults{}, err
	}
	if draft.Patch == nil || !reflect.DeepEqual(draft.Patch, patch) {
		return RuleContributionImpact{}, LocalContributionResults{}, ErrRuleContributionChanged
	}
	impact, results, err := s.compare(ctx, &draft, maxContributionResults)
	if errors.Is(err, errContributionLocalNames) {
		err = ErrRuleContributionChanged
	}
	return impact, results, err
}

// compare leaves private rules out on both sides: the files change the reviewed
// rules of everyone, and a private rule must not hide or explain the effect. It
// lists at most limit changed hosts next to the target.
func (s *RuleContributionService) compare(
	ctx context.Context, draft *draftedContribution, limit int,
) (impact RuleContributionImpact, results LocalContributionResults, err error) {
	baseline, err := evidencerules.LoadBundled()
	if err != nil {
		return impact, results, errors.New("cannot load the public product catalog")
	}
	impact.Warnings = make([]string, 0)
	found := false
	err = eachHostRuleEvidence(ctx, s.evidence, draft.at, func(id uuid.UUID, host *HostRuleEvidence) error {
		names := draft.LocalNames(host.Names, host.Observations)
		if id == draft.target {
			// The draft is about the first read. A name of either read may be private.
			found, host = true, &draft.host
			names = append(names, draft.LocalNames(host.Names, host.Observations)...)
		}
		draft.localNames = append(draft.localNames, names...)
		slices.Sort(draft.localNames)
		draft.localNames = slices.Compact(draft.localNames)
		result := LocalContributionResult{HostID: id, UserDecided: host.UserDecided}
		var err error
		if result.Before, err = contributionDecision(ctx, baseline, host.Observations); err != nil {
			return err
		}
		if result.After, err = contributionDecision(ctx, draft.Candidate(), host.Observations); err != nil {
			return err
		}
		changed := impact.record(&result, id == draft.target)
		switch {
		case id == draft.target:
			results.Target = result
		case changed && len(results.Changed) < limit:
			results.Changed = append(results.Changed, result)
		case changed:
			results.Truncated = true
		}
		return nil
	})
	if err == nil && !found {
		err = scanerrors.ErrNotFoundWithID("host", draft.target.String())
	}
	if err == nil && !slices.Equal(slices.Sorted(slices.Values(draft.acknowledged)), draft.localNames) {
		err = errContributionLocalNames
	}
	if err != nil {
		return RuleContributionImpact{}, LocalContributionResults{}, err
	}
	impact.warn()
	return impact, results, nil
}

func (i *RuleContributionImpact) warn() {
	if i.UnrelatedChanges > 0 {
		i.Warnings = append(i.Warnings, "Other hosts get another suggestion.")
	}
	if i.UserDecidedAffected > 0 {
		i.Warnings = append(i.Warnings, "Affected hosts include some whose device type a user decided.")
	}
}

func (i *RuleContributionImpact) record(result *LocalContributionResult, target bool) (changed bool) {
	i.Evaluated++
	if result.Before.sameOutcome(&result.After) {
		return false
	}
	if target {
		i.TargetChanges++
	} else {
		i.UnrelatedChanges++
	}
	if result.UserDecided {
		i.UserDecidedAffected++
	}
	return true
}
