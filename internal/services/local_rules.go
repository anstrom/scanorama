package services

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	scanerrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/evidencerules"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

// ErrInvalidLocalRuleAction marks an invalid preview action or arguments.
var ErrInvalidLocalRuleAction = errors.New("invalid local rule action")

// LocalRuleAction identifies one proposed change to the private rules.
type LocalRuleAction string

const (
	LocalRuleUpsert     LocalRuleAction = "upsert"
	LocalRuleDisable    LocalRuleAction = "disable"
	LocalRuleDisableAll LocalRuleAction = "disable-all"
	LocalRuleEnable     LocalRuleAction = "enable"
	LocalRuleRollback   LocalRuleAction = "rollback"
)

// LocalRuleRequest is one action against a listed revision. Upsert takes Rule,
// enable and disable take RuleID, the others neither. TargetHost, if set, is the
// host the change is meant for.
type LocalRuleRequest struct {
	Revision   string                   `json:"revision"`
	Action     LocalRuleAction          `json:"action"`
	Rule       *evidencerules.LocalRule `json:"rule,omitempty"`
	RuleID     string                   `json:"rule_id,omitempty"`
	TargetHost uuid.UUID                `json:"target_host,omitzero"`
}

// LocalRuleDiagnostic is safe to show to authorized callers. Without a recovery
// it is only a notice.
type LocalRuleDiagnostic = productcatalog.RuleDiagnostic

// LocalRuleList is the stored private rules and the products that rules can
// name, for authorized callers only.
type LocalRuleList struct {
	Revision    string                    `json:"revision" validate:"required"`
	Rules       []evidencerules.LocalRule `json:"rules" validate:"required"`
	CanRollback bool                      `json:"can_rollback" validate:"required"`
	// CanSave is set by the API for the current caller. It describes permission only.
	CanSave     bool                         `json:"can_save" validate:"required"`
	Diagnostics []LocalRuleDiagnostic        `json:"diagnostics" validate:"required"`
	Products    []evidencerules.ProductEntry `json:"products" validate:"required"`
}

// LocalRuleChange is one private rule that the action modifies.
type LocalRuleChange struct {
	ID     string                   `json:"id" validate:"required"`
	Before *evidencerules.LocalRule `json:"before,omitempty"`
	After  *evidencerules.LocalRule `json:"after,omitempty"`
}

// LocalRuleTarget is the outcome for the requested host.
type LocalRuleTarget struct {
	HostID      uuid.UUID        `json:"host_id" validate:"required" format:"uuid"`
	Before      LocalRuleOutcome `json:"before" validate:"required"`
	After       LocalRuleOutcome `json:"after" validate:"required"`
	UserDecided bool             `json:"user_decided" validate:"required"`
	address     string
}

// LocalRuleHost is a stored host that the change affects. Before and After are
// the labels shown for each answer that changes. An answer that shows nothing
// has no label.
type LocalRuleHost struct {
	HostID      uuid.UUID `json:"host_id" validate:"required" format:"uuid"`
	IPAddress   string    `json:"ip_address" validate:"required"`
	db.HostName           // the API looks up the name
	Before      []string  `json:"before" validate:"required"`
	After       []string  `json:"after" validate:"required"`
}

// LocalRuleImpact counts the stored hosts that get another answer, platform
// or product of a platform, or one with other models. UserDecidedAffected are
// those whose device type a user decided.
type LocalRuleImpact struct {
	Evaluated           int `json:"evaluated" validate:"required"`
	Affected            int `json:"affected" validate:"required"`
	UnrelatedAffected   int `json:"unrelated_affected" validate:"required"`
	UserDecidedAffected int `json:"user_decided_affected" validate:"required"`
	// NewCandidates counts the hosts where a rule newly matches only shared or
	// supporting evidence. The rule suggests nothing there.
	NewCandidates int `json:"new_candidates" validate:"required"`
}

// LocalRuleProposal is the exact change that the caller can confirm.
type LocalRuleProposal struct {
	Handle    string            `json:"handle" validate:"required"`
	ExpiresAt time.Time         `json:"expires_at" validate:"required" format:"date-time"`
	Revision  string            `json:"revision" validate:"required"`
	Action    LocalRuleAction   `json:"action" validate:"required" enums:"upsert,disable,disable-all,enable,rollback"`
	Changes   []LocalRuleChange `json:"changes" validate:"required"`
	Target    *LocalRuleTarget  `json:"target,omitempty"`
	Impact    LocalRuleImpact   `json:"impact" validate:"required"`
	// Hosts has the affected hosts, at most 100. Impact counts all of them.
	Hosts []LocalRuleHost `json:"hosts" validate:"required"`
	// Diagnostics describes the catalog after saving. An entry with a recovery
	// is a rule that would not take effect.
	Diagnostics []LocalRuleDiagnostic `json:"diagnostics" validate:"required"`
}

// LocalRuleLookup explains what the active rules make of one host. Candidates
// have only shared or supporting evidence.
type LocalRuleLookup struct {
	Revision         string                          `json:"revision" validate:"required"`
	Identity         identity.HostIdentity           `json:"identity" validate:"required"`
	Matches          []evidencerules.Match           `json:"matches" validate:"required"`
	Candidates       []evidencerules.Match           `json:"candidates" validate:"required"`
	Shared           []evidencerules.SharedMatch     `json:"shared" validate:"required"`
	PlatformProducts []evidencerules.PlatformProduct `json:"platform_products" validate:"required"`
	UserDecided      bool                            `json:"user_decided" validate:"required"`
}

// LocalRuleService previews and saves private rules. Callers pass an
// authenticated principal, and check its authorization and the write opt-in
// before Confirm. Only Confirm writes.
//
// Errors of Preview and Confirm can quote rules and paths. Before showing one to
// a client, translate it with evidencerules.RuleConflictMessage or, for logs,
// evidencerules.FailureReason. Match the exported errors with errors.Is.
type LocalRuleService struct {
	store    *evidencerules.Store
	evidence LocalRuleReader
	now      func() time.Time
	previews localRulePreviews
}

// NewLocalRuleService creates a service around an open store.
func NewLocalRuleService(store *evidencerules.Store, evidence LocalRuleReader) *LocalRuleService {
	return &LocalRuleService{store: store, evidence: evidence, now: time.Now}
}

// List reads the rule files again and returns the active state. It is also the
// way to recover from a stale revision, so a failed reload is a diagnostic: the
// last valid catalog stays active.
func (s *LocalRuleService) List() LocalRuleList {
	_ = s.store.Reload()
	snapshot := s.store.Snapshot()
	return LocalRuleList{
		Revision: snapshot.Revision, Rules: snapshot.Private, CanRollback: snapshot.CanRollback,
		Diagnostics: localRuleDiagnostics(snapshot.Diagnostics), Products: snapshot.Catalog.Products(),
	}
}

func localRuleDiagnostics(diagnostics []evidencerules.Diagnostic) []LocalRuleDiagnostic {
	safe := make([]LocalRuleDiagnostic, 0, len(diagnostics))
	for _, d := range diagnostics {
		safe = append(safe, LocalRuleDiagnostic{
			Source: string(d.Source), Message: d.SafeMessage(), Recovery: d.Recovery,
		})
	}
	return safe
}

// Preview validates an action and compares its effect on all stored hosts.
func (s *LocalRuleService) Preview(
	ctx context.Context, caller string, request LocalRuleRequest,
) (LocalRuleProposal, error) {
	if caller == "" {
		return LocalRuleProposal{}, errors.New("a caller identity is required for a rule preview")
	}
	snapshot := s.store.Snapshot()
	if request.Revision != snapshot.Revision {
		return LocalRuleProposal{}, evidencerules.ErrStaleRevision
	}
	preview, err := s.propose(snapshot.Private, &request)
	if err != nil {
		return LocalRuleProposal{}, err
	}
	effect, err := s.effect(ctx, request.TargetHost, snapshot.Catalog, preview.Catalog())
	if err != nil {
		return LocalRuleProposal{}, err
	}
	handle, expires, err := s.previews.remember(s.now(), &pendingLocalRulePreview{
		caller: caller, revision: request.Revision, target: request.TargetHost, preview: preview, effect: effect,
	})
	if err != nil {
		return LocalRuleProposal{}, err
	}
	return LocalRuleProposal{
		Handle: handle, ExpiresAt: expires, Revision: request.Revision, Action: request.Action,
		Changes: localRuleChanges(snapshot.Private, preview.Rules()), Target: effect.target, Impact: effect.impact,
		Hosts: effect.hosts, Diagnostics: localRuleDiagnostics(preview.Diagnostics()),
	}, nil
}

// Confirm saves the change behind a live handle of this caller. The handle works
// once. The preview must be made again if the rules changed, or if the stored
// evidence now gives the change another effect than the caller saw.
func (s *LocalRuleService) Confirm(ctx context.Context, caller, handle string) error {
	_, err := s.ConfirmRevision(ctx, caller, handle)
	return err
}

// ConfirmRevision returns the revision of this confirmation, even if a
// concurrent save replaces it before the response reaches the caller.
func (s *LocalRuleService) ConfirmRevision(ctx context.Context, caller, handle string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	pending, err := s.previews.consume(caller, handle, s.now())
	if err != nil {
		return "", err
	}
	snapshot := s.store.Snapshot()
	if snapshot.Revision != pending.revision {
		return "", evidencerules.ErrStaleRevision
	}
	effect, err := s.effect(ctx, pending.target, snapshot.Catalog, pending.preview.Catalog())
	if err != nil {
		return "", err
	}
	if !effect.same(&pending.effect) {
		return "", ErrLocalRuleImpactChanged
	}
	return s.store.SaveRevision(pending.preview)
}

// Lookup explains the active rules for one host using stored evidence.
func (s *LocalRuleService) Lookup(ctx context.Context, hostID uuid.UUID) (LocalRuleLookup, error) {
	if hostID == uuid.Nil {
		return LocalRuleLookup{}, errors.New("a host ID is required")
	}
	page, err := s.readPage(ctx, []uuid.UUID{hostID}, s.now())
	if err != nil {
		return LocalRuleLookup{}, err
	}
	if page.Hosts[hostID] == nil {
		return LocalRuleLookup{}, scanerrors.ErrNotFoundWithID("host", hostID.String())
	}
	snapshot := s.store.Snapshot()
	result, err := evaluateStoredRules(ctx, snapshot.Catalog, page.evidence[hostID].Observations)
	if err != nil {
		return LocalRuleLookup{}, err
	}
	answer, err := page.resolve(ctx, hostID, page.rules(snapshot.Catalog), &result)
	if err != nil {
		return LocalRuleLookup{}, err
	}
	answer.Diagnostics = omittedRuleDiagnostics(snapshot.OmittedLayer)
	return LocalRuleLookup{
		Revision: snapshot.Revision, Identity: answer, Matches: result.Matches,
		Candidates: result.Candidates, Shared: result.Shared,
		PlatformProducts: snapshot.Catalog.PlatformProducts(&result), UserDecided: page.evidence[hostID].UserDecided,
	}, nil
}

func (s *LocalRuleService) propose(
	current []evidencerules.LocalRule, request *LocalRuleRequest,
) (*evidencerules.Preview, error) {
	if err := request.validate(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidLocalRuleAction, err)
	}
	if request.Action == LocalRuleRollback {
		return s.store.PreviewRollback(request.Revision)
	}
	rules, err := request.apply(slices.Clone(current))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidLocalRuleAction, err)
	}
	return s.store.Preview(request.Revision, rules)
}

func (r *LocalRuleRequest) validate() error {
	switch r.Action {
	case LocalRuleUpsert:
		if r.Rule == nil || r.RuleID != "" || r.Rule.Disabled {
			return errors.New("upsert takes one rule; use disable to suspend it")
		}
	case LocalRuleDisable, LocalRuleEnable:
		if r.Rule != nil || r.RuleID == "" {
			return errors.New("enable and disable take the ID of one private rule")
		}
	case LocalRuleDisableAll, LocalRuleRollback:
		if r.Rule != nil || r.RuleID != "" {
			return errors.New("disable-all and rollback take neither a rule nor an ID")
		}
	default:
		return errors.New("use upsert, disable, disable-all, enable or rollback")
	}
	return nil
}

func (r *LocalRuleRequest) apply(rules []evidencerules.LocalRule) ([]evidencerules.LocalRule, error) {
	if r.Action == LocalRuleUpsert {
		rule := *r.Rule
		index := localRuleIndex(rules, rule.ID)
		if index < 0 {
			return append(rules, rule), nil
		}
		rule.Disabled = rules[index].Disabled
		rules[index] = rule
		return rules, nil
	}
	if r.Action != LocalRuleDisableAll && localRuleIndex(rules, r.RuleID) < 0 {
		return nil, errors.New("there is no private rule with this ID")
	}
	changed, disabled := false, r.Action != LocalRuleEnable
	for i := range rules {
		if r.Action != LocalRuleDisableAll && rules[i].ID != r.RuleID {
			continue
		}
		changed = changed || rules[i].Disabled != disabled
		rules[i].Disabled = disabled
		// A hand-edited file can repeat an ID. Disable all copies, enable the first.
		if !disabled {
			break
		}
	}
	if !changed {
		return nil, errors.New("no private rule would change")
	}
	return rules, nil
}

func localRuleIndex(rules []evidencerules.LocalRule, id string) int {
	return slices.IndexFunc(rules, func(rule evidencerules.LocalRule) bool { return rule.ID == id })
}
