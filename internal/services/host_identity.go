package services

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	scanerrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/evidencerules"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

// What the host identities depend on can be unavailable. Nothing is stored then.
var (
	ErrIdentityCatalogUnavailable = errors.New("the product catalog is not available")
	ErrHostRepositoryUnavailable  = errors.New("the host repository is not available")
)

// IdentityCatalog is the catalog in use: which products there are, and what the
// evidence says about them.
type IdentityCatalog struct {
	Products    identity.ProductLookup
	Rules       db.ResolverRules
	Diagnostics []productcatalog.RuleDiagnostic
	// PublicOnly also hides stored targets that are absent from the bundled
	// catalog. Their IDs can name private products even after a rule is gone.
	PublicOnly bool
}

// PublicIdentityCatalog is the view available with authentication disabled.
func PublicIdentityCatalog(ctx context.Context) (*IdentityCatalog, error) {
	catalog, err := BundledIdentityCatalog(ctx)
	if err != nil {
		return nil, err
	}
	catalog.PublicOnly = true
	return catalog, nil
}

func (c *IdentityCatalog) hidden(d identity.OperatorDecision) bool {
	if !c.PublicOnly || d.Target.ProductID == "" {
		return false
	}
	product, found := c.Products(d.Target.ProductID)
	return !found || product.Kind != d.Kind || product.Private
}

// BundledIdentityCatalog is the catalog without any product or rule of this
// installation.
func BundledIdentityCatalog(ctx context.Context) (*IdentityCatalog, error) {
	rules, err := evidencerules.LoadBundled()
	if err != nil {
		return nil, err
	}
	return identityCatalog(ctx, rules)
}

func identityCatalog(ctx context.Context, rules *evidencerules.Catalog) (*IdentityCatalog, error) {
	inputs, err := resolverRules(hostRuleMatcher(ctx, rules))
	if err != nil {
		return nil, err
	}
	return &IdentityCatalog{Products: ruleProductLookup(rules), Rules: inputs}, nil
}

func resolverRules(match db.RuleMatcher) (db.ResolverRules, error) {
	catalog, err := identity.DefaultCatalog()
	if err != nil {
		return db.ResolverRules{}, err
	}
	devices, err := identity.DefaultDeviceRecognition()
	if err != nil {
		return db.ResolverRules{}, err
	}
	return db.ResolverRules{Catalog: catalog, Devices: devices, Match: match}, nil
}

type resolverInputs interface {
	PreviewHostDecision(context.Context, uuid.UUID, db.HostDecision, db.SupportCatalog) (*db.HostDecisionPreview, error)
	ResolverInputs(context.Context, []uuid.UUID, time.Time, db.ResolverRules) (*db.ResolverPage, error)
	DecisionHistory(context.Context, uuid.UUID, time.Time, int, int, db.ResolverRules) (
		[]db.StoredDecision, int, *db.ResolverPage, error)
}

type hostDecisions interface {
	Decide(context.Context, uuid.UUID, identity.CheckedDecision) (*identity.OperatorDecision, error)
}

// HostIdentityService tells what hosts are and stores what operators decide about
// them. Besides the errors above it returns those of the errors package: not found
// for a host, a validation error, and a conflict that is a *db.DecisionConflictError.
type HostIdentityService struct {
	inputs    resolverInputs
	decisions hostDecisions
	catalog   func(context.Context) (*IdentityCatalog, error)
	fallback  func(context.Context) (*IdentityCatalog, error)
}

// NewHostIdentityService creates a HostIdentityService. The policy of inputs limits
// how old evidence and the support schedule can be. Both repositories are nil if there
// is no database. catalog is called for each request, so that a change of the local
// rules applies at once.
func NewHostIdentityService(
	inputs *db.IdentityRepository, decisions *db.DecisionRepository,
	catalog func(context.Context) (*IdentityCatalog, error),
) *HostIdentityService {
	s := &HostIdentityService{catalog: catalog}
	if inputs != nil && decisions != nil {
		s.inputs, s.decisions = inputs, decisions
	}
	return s
}

// WithReadFallback sets the catalog that Identities uses while the active one is not
// available, so that broken local rules hide no host. Decisions and their history still
// fail then: they could name a product that only the active catalog knows.
func (s *HostIdentityService) WithReadFallback(
	catalog func(context.Context) (*IdentityCatalog, error),
) *HostIdentityService {
	s.fallback = catalog
	return s
}

func (s *HostIdentityService) ready(ctx context.Context) (*IdentityCatalog, error) {
	return s.readyWith(ctx, s.catalog)
}

func (s *HostIdentityService) readyWith(
	ctx context.Context, source func(context.Context) (*IdentityCatalog, error),
) (*IdentityCatalog, error) {
	if s.inputs == nil || s.decisions == nil {
		return nil, ErrHostRepositoryUnavailable
	}
	if source == nil {
		return nil, ErrIdentityCatalogUnavailable
	}
	catalog, err := source(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrIdentityCatalogUnavailable, err)
	}
	if catalog == nil || catalog.Products == nil || catalog.Rules.Catalog == nil || catalog.Rules.Devices == nil {
		return nil, ErrIdentityCatalogUnavailable
	}
	return catalog, nil
}

func (s *HostIdentityService) readCatalog(ctx context.Context) (*IdentityCatalog, error) {
	catalog, err := s.ready(ctx)
	if errors.Is(err, ErrIdentityCatalogUnavailable) && s.fallback != nil {
		catalog, err = s.readyWith(ctx, s.fallback)
		if err == nil {
			view := *catalog
			view.Diagnostics = unavailableRuleDiagnostics()
			catalog = &view
		}
	}
	return catalog, err
}

// SupportCatalog gives background checks and evidence history the same
// visibility and rule revision as a host read.
func (s *HostIdentityService) SupportCatalog(ctx context.Context) (db.SupportCatalog, error) {
	catalog, err := s.readCatalog(ctx)
	if err != nil {
		return db.SupportCatalog{}, err
	}
	return db.SupportCatalog{
		Rules: catalog.Rules, Products: catalog.Products, Hidden: catalog.hidden, Diagnostics: catalog.Diagnostics,
	}, nil
}

// PreviewHostDecision uses the same rules and visibility as an inventory read.
func (s *HostIdentityService) PreviewHostDecision(
	ctx context.Context, id uuid.UUID, req db.HostDecision,
) (*db.HostDecisionPreview, error) {
	catalog, err := s.SupportCatalog(ctx)
	if err != nil {
		return nil, err
	}
	return s.inputs.PreviewHostDecision(ctx, id, req, catalog)
}

// Identities gives the identity of each host at a time. The number of queries does
// not depend on the hosts. A host that does not exist is left out.
func (s *HostIdentityService) Identities(
	ctx context.Context, ids []uuid.UUID, at time.Time,
) (map[uuid.UUID]identity.HostIdentity, error) {
	if read := db.InventoryFrom(ctx); read != nil {
		return read.Identities(ctx, ids)
	}
	catalog, err := s.SupportCatalog(ctx)
	if err != nil {
		return nil, err
	}
	page, err := s.inputs.ResolverInputs(ctx, ids, at, catalog.Rules)
	if err != nil {
		return nil, fmt.Errorf("identify hosts: %w", err)
	}
	return page.Identities(catalog), nil
}

// Decide stores a decision and returns it with its ID and
// time. Supersedes has to be set, also if it is empty: nil means that the client did
// not say which decisions it knows.
func (s *HostIdentityService) Decide(
	ctx context.Context, host uuid.UUID, d identity.OperatorDecision,
) (*identity.OperatorDecision, error) {
	catalog, err := s.ready(ctx)
	if err != nil {
		return nil, err
	}
	if d.Supersedes == nil {
		return nil, scanerrors.NewScanError(scanerrors.CodeValidation, "supersedes is required")
	}
	var checked identity.CheckedDecision
	if d.IsOSPin() {
		checked, err = catalog.Rules.Catalog.CheckManualOSDecision(d)
	} else {
		checked, err = identity.CheckDecision(d, catalog.Products)
	}
	if err != nil {
		return nil, err
	}
	return s.decisions.Decide(ctx, host, checked)
}

// DecisionRecord is a decision in the history of a host. Unlike in the repository, its
// state tells an inactive decision from another live one.
type DecisionRecord struct {
	db.StoredDecision
	Label string // the name of the target, or "" without one
}

// History gives a part of the decisions of a host, newest first, and how many there
// are. The caller has checked that offset and limit are not negative.
func (s *HostIdentityService) History(
	ctx context.Context, host uuid.UUID, at time.Time, offset, limit int,
) ([]DecisionRecord, int, error) {
	catalog, err := s.ready(ctx)
	if err != nil {
		return nil, 0, err
	}
	stored, total, page, err := s.inputs.DecisionHistory(ctx, host, at, offset, limit, catalog.Rules)
	if err != nil {
		return nil, 0, fmt.Errorf("read decisions: %w", err)
	}
	states := page.Resolver(catalog.Products).Resolve(page.Hosts[host], page.At).States
	records := make([]DecisionRecord, 0, len(stored))
	for i := range stored {
		record := DecisionRecord{StoredDecision: stored[i]}
		record.Label = catalog.Products.Label(record.Kind, record.Target)
		if record.State == identity.DecisionLive {
			record.State = states[record.ID] // live or inactive
		}
		if catalog.hidden(record.OperatorDecision) {
			// Preserve pagination, state and the IDs needed to undo the choice.
			record.Kind, record.Scope = "", identity.Scope{}
			record.Target, record.Release = identity.Target{}, identity.Release{}
			record.Label = ""
		}
		if catalog.PublicOnly {
			// It can name a private product that no decision does: "not the Lab sensor".
			record.Reason = ""
		}
		records = append(records, record)
	}
	return records, total, nil
}
