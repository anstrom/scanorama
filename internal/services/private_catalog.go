package services

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/products"
)

const (
	privatePreviewTTL    = 5 * time.Minute
	maxPrivatePreviews   = 64
	maxPreviewsPerCaller = 8
)

// ErrPrivatePreviewUnavailable covers expired, consumed, and caller-mismatched
// handles. Request a fresh preview before trying again.
var ErrPrivatePreviewUnavailable = errors.New("private catalog preview unavailable; request a new preview")

// ErrInvalidPrivateCatalogAction marks an invalid preview action or arguments.
var ErrInvalidPrivateCatalogAction = errors.New("invalid private catalog action")

// ErrPrivatePreviewLimit means the caller or server has reached its preview limit.
var ErrPrivatePreviewLimit = errors.New("too many live catalog previews; confirm one or retry after expiry")

type privateCatalogHosts interface {
	ListHostIDs(context.Context, *db.HostFilters, int) ([]uuid.UUID, error)
	LoadDeviceTypeSignals(context.Context, uuid.UUID) (devicetype.Signals, string, error)
}

// PrivateCatalogAction identifies one proposed change.
type PrivateCatalogAction string

const (
	PrivateCatalogUpsert     PrivateCatalogAction = "upsert"
	PrivateCatalogDisableAll PrivateCatalogAction = "disable-all"
	PrivateCatalogDisable    PrivateCatalogAction = "disable"
	PrivateCatalogEnable     PrivateCatalogAction = "enable"
	PrivateCatalogRollback   PrivateCatalogAction = "rollback"
)

// PrivateCatalogRequest specifies one action against a listed revision.
// Upsert takes Rule, enable/disable take RuleID, and disable-all and rollback take neither.
// TargetHost identifies the intended host for impact reporting, if supplied.
type PrivateCatalogRequest struct {
	Revision   string
	Action     PrivateCatalogAction
	Rule       *products.LocalRule
	RuleID     string
	TargetHost uuid.UUID
}

// PrivateCatalogList exposes local rules and diagnostics to authorized callers.
type PrivateCatalogList struct {
	Revision    string
	Rules       []products.LocalRule
	CanRollback bool
	Diagnostics []products.Diagnostic
	Entries     map[string]products.CatalogEntry
}

// PrivateCatalogRuleChange includes only rules modified by the requested action.
type PrivateCatalogRuleChange struct {
	ID     string
	Before *products.LocalRule
	After  *products.LocalRule
}

// PrivateProductMatch summarizes the product and platform decision for one stored host.
type PrivateProductMatch struct {
	ProductID string
	Source    products.Source
	Ambiguous bool
	Platforms []string
}

// PrivateCatalogTarget shows the decision for the requested host only.
type PrivateCatalogTarget struct {
	HostID uuid.UUID
	Before PrivateProductMatch
	After  PrivateProductMatch
	Manual bool
}

// PrivateCatalogImpact describes changes to product decisions across stored
// hosts. ManualAffected counts affected hosts whose
// device type a user set or confirmed.
type PrivateCatalogImpact struct {
	Evaluated         int
	Affected          int
	UnrelatedAffected int
	ManualAffected    int
}

// PrivateCatalogProposal is the exact change the caller can confirm.
type PrivateCatalogProposal struct {
	Handle    string
	ExpiresAt time.Time
	Revision  string
	Action    PrivateCatalogAction
	Changes   []PrivateCatalogRuleChange
	Target    *PrivateCatalogTarget
	Impact    PrivateCatalogImpact
	// Diagnostics describes the catalog after saving. An entry with a recovery
	// is a rule that would not take effect; the others are notices.
	Diagnostics []products.Diagnostic
}

// PrivateCatalogLookup is the current effective product decision for one host.
type PrivateCatalogLookup struct {
	Revision           string
	Match              PrivateProductMatch
	PlatformCandidates []products.ProductRef
	Manual             bool
}

type pendingPrivatePreview struct {
	caller  string
	expires time.Time
	preview *products.Preview
}

// PrivateCatalogService previews and saves local-only product rules. Callers
// supply an authenticated principal/session key and enforce authorization and
// explicit write opt-in before invoking Confirm.
type PrivateCatalogService struct {
	store   *products.Store
	hosts   privateCatalogHosts
	banners productBanners
	now     func() time.Time

	mu      sync.Mutex
	pending map[string]pendingPrivatePreview
}

// NewPrivateCatalogService creates a service around an initialized catalog store.
func NewPrivateCatalogService(
	store *products.Store, hosts privateCatalogHosts, banners productBanners,
) *PrivateCatalogService {
	return &PrivateCatalogService{
		store: store, hosts: hosts, banners: banners,
		now: time.Now, pending: make(map[string]pendingPrivatePreview),
	}
}

// List returns private rules, their revision, diagnostics, and rollback availability.
func (s *PrivateCatalogService) List() PrivateCatalogList {
	// Listing is the recovery path after a stale preview. Reload records
	// failures in the snapshot diagnostics and keeps the last valid catalog.
	_ = s.store.Reload()
	snapshot := s.store.Snapshot()
	return PrivateCatalogList{
		Revision: snapshot.Revision, Rules: snapshot.Private,
		CanRollback: snapshot.CanRollback, Diagnostics: snapshot.Diagnostics,
		Entries: snapshot.Entries,
	}
}

// Preview validates and evaluates a rule action using stored host signals.
func (s *PrivateCatalogService) Preview(
	ctx context.Context, caller string, request PrivateCatalogRequest,
) (PrivateCatalogProposal, error) {
	if caller == "" {
		return PrivateCatalogProposal{}, errors.New("a caller identity is required for catalog preview")
	}
	snapshot := s.store.Snapshot()
	if request.Revision != snapshot.Revision {
		return PrivateCatalogProposal{}, products.ErrStaleRevision
	}
	preview, err := s.buildPreview(snapshot.Private, request)
	if err != nil {
		return PrivateCatalogProposal{}, err
	}
	candidate := preview.Catalog()
	impact, target, err := s.previewImpact(ctx, request.TargetHost, snapshot.Catalog, candidate)
	if err != nil {
		return PrivateCatalogProposal{}, err
	}
	if err := ctx.Err(); err != nil {
		return PrivateCatalogProposal{}, err
	}
	handle, expires, err := s.remember(caller, request.handlePrefix(), preview)
	if err != nil {
		return PrivateCatalogProposal{}, err
	}
	return PrivateCatalogProposal{
		Handle: handle, ExpiresAt: expires, Revision: request.Revision, Action: request.Action,
		Changes: privateRuleChanges(snapshot.Private, preview.Rules()), Target: target, Impact: impact,
		Diagnostics: preview.Diagnostics(),
	}, nil
}

func (r *PrivateCatalogRequest) handlePrefix() string {
	id := r.RuleID
	switch r.Action {
	case PrivateCatalogUpsert:
		id = r.Rule.ID
	case PrivateCatalogRollback, PrivateCatalogDisableAll:
		id = "catalog"
	}
	return string(r.Action) + ":" + id + ":"
}

func (s *PrivateCatalogService) buildPreview(
	current []products.LocalRule, request PrivateCatalogRequest,
) (*products.Preview, error) {
	if request.Action == PrivateCatalogRollback {
		if request.Rule != nil || request.RuleID != "" {
			return nil, fmt.Errorf("%w: rollback does not take a rule or rule ID", ErrInvalidPrivateCatalogAction)
		}
		return s.store.PreviewRollback(request.Revision)
	}
	rules, err := revisedPrivateRules(current, request)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidPrivateCatalogAction, err)
	}
	return s.store.Preview(request.Revision, rules)
}

func revisedPrivateRules(current []products.LocalRule, request PrivateCatalogRequest) ([]products.LocalRule, error) {
	rules := slices.Clone(current)
	switch request.Action {
	case PrivateCatalogUpsert:
		if request.Rule == nil || request.RuleID != "" || request.Rule.Disabled {
			return nil, errors.New("upsert requires one rule; use disable to suspend it")
		}
		rule := *request.Rule
		index := privateRuleIndex(rules, rule.ID)
		if index < 0 {
			return append(rules, rule), nil
		}
		rule.Disabled = rules[index].Disabled
		rules[index] = rule
		return rules, nil
	case PrivateCatalogDisableAll:
		return disableAllPrivateRules(rules, request)
	case PrivateCatalogDisable, PrivateCatalogEnable:
		if request.Rule != nil || request.RuleID == "" {
			return nil, errors.New("enable and disable require one private rule ID")
		}
		index := privateRuleIndex(rules, request.RuleID)
		if index < 0 {
			return nil, fmt.Errorf("private rule %q does not exist", request.RuleID)
		}
		disabled := request.Action == PrivateCatalogDisable
		if disabled == rules[index].Disabled {
			return nil, fmt.Errorf("private rule %q already has the requested state", request.RuleID)
		}
		rules[index].Disabled = disabled
		return rules, nil
	default:
		return nil, errors.New("use upsert, disable, disable-all, enable, or rollback")
	}
}

func disableAllPrivateRules(rules []products.LocalRule, request PrivateCatalogRequest) ([]products.LocalRule, error) {
	if request.Rule != nil || request.RuleID != "" {
		return nil, errors.New("disable-all does not take a rule or rule ID")
	}
	changed := false
	for i := range rules {
		changed = changed || !rules[i].Disabled
		rules[i].Disabled = true
	}
	if !changed {
		return nil, errors.New("no private rules to disable")
	}
	return rules, nil
}

func privateRuleIndex(rules []products.LocalRule, id string) int {
	return slices.IndexFunc(rules, func(rule products.LocalRule) bool { return rule.ID == id })
}

// Confirm consumes one live handle belonging to caller and saves its preview.
// An expired or stale preview must be recreated.
func (s *PrivateCatalogService) Confirm(ctx context.Context, caller, handle string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	preview, err := s.consume(caller, handle)
	if err != nil {
		return err
	}
	return s.store.Save(preview)
}

func (s *PrivateCatalogService) remember(
	caller, prefix string, preview *products.Preview,
) (handle string, expires time.Time, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	live := 0
	for handle, pending := range s.pending {
		if !now.Before(pending.expires) {
			delete(s.pending, handle)
		} else if pending.caller == caller {
			live++
		}
	}
	if live >= maxPreviewsPerCaller || len(s.pending) >= maxPrivatePreviews {
		return "", time.Time{}, ErrPrivatePreviewLimit
	}
	handle, expires = prefix+rand.Text(), now.Add(privatePreviewTTL)
	s.pending[handle] = pendingPrivatePreview{caller: caller, expires: expires, preview: preview}
	return handle, expires, nil
}

func (s *PrivateCatalogService) consume(caller, handle string) (*products.Preview, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pending, ok := s.pending[handle]
	if !ok || pending.caller != caller {
		return nil, ErrPrivatePreviewUnavailable
	}
	delete(s.pending, handle)
	if !s.now().Before(pending.expires) {
		return nil, ErrPrivatePreviewUnavailable
	}
	return pending.preview, nil
}
