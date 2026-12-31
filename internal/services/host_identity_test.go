package services

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	scanerrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

type fakeDecisionStore struct {
	preview func(uuid.UUID, db.HostDecision, db.SupportCatalog) (*db.HostDecisionPreview, error)
	inputs  func(ids []uuid.UUID, at time.Time) (*db.ResolverPage, error)
	decide  func(uuid.UUID, identity.CheckedDecision) (*identity.OperatorDecision, error)
	history func(host uuid.UUID, at time.Time, offset, limit int) ([]db.StoredDecision, int, *db.ResolverPage, error)
}

func (f *fakeDecisionStore) PreviewHostDecision(
	_ context.Context, id uuid.UUID, d db.HostDecision, catalog db.SupportCatalog,
) (*db.HostDecisionPreview, error) {
	return f.preview(id, d, catalog)
}

func TestPreviewHostDecisionUsesCatalog(t *testing.T) {
	id := uuid.New()
	s := identityServiceOf(&fakeDecisionStore{preview: func(got uuid.UUID, d db.HostDecision, c db.SupportCatalog) (
		*db.HostDecisionPreview, error,
	) {
		require.Equal(t, id, got)
		require.Equal(t, db.MACConflictActionSameHost, d.Action)
		require.NotNil(t, c.Rules.Devices)
		require.NotNil(t, c.Hidden)
		return nil, assert.AnError
	}})
	_, err := s.PreviewHostDecision(t.Context(), id, db.HostDecision{Action: db.MACConflictActionSameHost})
	require.ErrorIs(t, err, assert.AnError)
	s.catalog = nil
	_, err = s.PreviewHostDecision(t.Context(), id, db.HostDecision{})
	require.ErrorIs(t, err, ErrIdentityCatalogUnavailable)
}

func (f *fakeDecisionStore) ResolverInputs(
	_ context.Context, ids []uuid.UUID, at time.Time, _ db.ResolverRules,
) (*db.ResolverPage, error) {
	return f.inputs(ids, at)
}

func (f *fakeDecisionStore) Decide(
	_ context.Context, id uuid.UUID, d identity.CheckedDecision,
) (*identity.OperatorDecision, error) {
	return f.decide(id, d)
}

func (f *fakeDecisionStore) DecisionHistory(
	_ context.Context, id uuid.UUID, at time.Time, offset, limit int, _ db.ResolverRules,
) ([]db.StoredDecision, int, *db.ResolverPage, error) {
	return f.history(id, at, offset, limit)
}

func identityServiceOf(store *fakeDecisionStore) *HostIdentityService {
	return &HostIdentityService{inputs: store, decisions: store, catalog: BundledIdentityCatalog}
}

func hardwareChoice(product string) identity.OperatorDecision {
	return identity.OperatorDecision{
		Action: identity.ActionSelect, Kind: productcatalog.Hardware, Scope: identity.HostScope(),
		Target: identity.Target{ProductID: product}, Supersedes: []string{},
	}
}

func TestHostIdentities(t *testing.T) {
	at := time.Date(2026, 1, 13, 12, 0, 0, 0, time.UTC)
	known, plain, gone := uuid.New(), uuid.New(), uuid.New()
	choice := hardwareChoice("apple-iphone-15")
	choice.ID = "d1"
	s := identityServiceOf(&fakeDecisionStore{
		inputs: func(ids []uuid.UUID, when time.Time) (*db.ResolverPage, error) {
			assert.Equal(t, []uuid.UUID{known, plain, gone}, ids)
			return &db.ResolverPage{At: when, Hosts: map[uuid.UUID]*identity.ResolverInput{
				known: {Decisions: []identity.OperatorDecision{choice}}, plain: {},
			}}, nil
		},
	})
	got, err := s.Identities(t.Context(), []uuid.UUID{known, plain, gone}, at)
	require.NoError(t, err)
	require.Len(t, got, 2, "a host that does not exist is left out")
	assert.Equal(t, identity.AnswerAccepted, got[known].Hardware.State)
	assert.Equal(t, "iPhone 15", *got[known].Hardware.Label)
	assert.NotNil(t, got[plain].Software)
	assert.Empty(t, got[plain].Software)
}

func TestHostIdentityDecide(t *testing.T) {
	host := uuid.New()
	stored := 0
	s := identityServiceOf(&fakeDecisionStore{
		decide: func(id uuid.UUID, d identity.CheckedDecision) (*identity.OperatorDecision, error) {
			stored++
			assert.Equal(t, host, id)
			out := d.Decision()
			out.ID = "d1"
			return &out, nil
		},
	})
	d, err := s.Decide(t.Context(), host, hardwareChoice("apple-iphone-15"))
	require.NoError(t, err)
	assert.Equal(t, "d1", d.ID)

	unnamed := hardwareChoice("apple-iphone-15")
	unnamed.Supersedes = nil
	for name, invalid := range map[string]identity.OperatorDecision{
		"no supersedes": unnamed, "another kind": hardwareChoice("plex"), "no product": hardwareChoice("example"),
		"OS without a family": {
			Action: identity.ActionSelect, Kind: productcatalog.OS, Scope: identity.HostScope(),
			Target: identity.Target{ProductID: "ubuntu"}, Supersedes: []string{},
		},
	} {
		_, err := s.Decide(t.Context(), host, invalid)
		assert.True(t, scanerrors.IsCode(err, scanerrors.CodeValidation), name)
	}
	assert.Equal(t, 1, stored)
}

func TestHostIdentityHistory(t *testing.T) {
	host, at := uuid.New(), time.Date(2026, 1, 13, 12, 0, 0, 0, time.UTC)
	const address = "192.0.2.1"
	decided := func(id, address string, state identity.DecisionState, target identity.Target) db.StoredDecision {
		return db.StoredDecision{State: state, OperatorDecision: identity.OperatorDecision{
			ID: id, Action: identity.ActionSelect, Kind: productcatalog.Software, Target: target,
			Scope: identity.EndpointScope(identity.Endpoint{Address: address, Transport: "tcp", Port: 443}),
		}}
	}
	history := []db.StoredDecision{
		decided("here", address, identity.DecisionLive, identity.Target{ProductID: "nginx"}),
		decided("elsewhere", "192.0.2.2", identity.DecisionLive, identity.Target{Label: "Lab Server"}),
		decided("old", address, identity.DecisionSuperseded, identity.Target{ProductID: "removed-product"}),
		{OperatorDecision: identity.OperatorDecision{ID: "undo", Action: identity.ActionRevoke}},
	}
	live := []identity.OperatorDecision{history[0].OperatorDecision, history[1].OperatorDecision}
	s := identityServiceOf(&fakeDecisionStore{
		history: func(id uuid.UUID, when time.Time, offset, limit int) (
			[]db.StoredDecision, int, *db.ResolverPage, error,
		) {
			assert.Equal(t, []any{host, at, 2, 4}, []any{id, when, offset, limit})
			return history, 9, &db.ResolverPage{At: at, Hosts: map[uuid.UUID]*identity.ResolverInput{host: {
				Host:      identity.HostFacts{Address: address},
				Decisions: live,
			}}}, nil
		},
	})
	records, total, err := s.History(t.Context(), host, at, 2, 4)
	require.NoError(t, err)
	assert.Equal(t, 9, total)
	type entry struct {
		id, label string
		state     identity.DecisionState
	}
	got := make([]entry, 0, len(records))
	for i := range records {
		got = append(got, entry{records[i].ID, records[i].Label, records[i].State})
	}
	assert.Equal(t, []entry{
		{"here", "NGINX", identity.DecisionLive}, {"elsewhere", "Lab Server", identity.DecisionInactive},
		{"old", "removed-product", identity.DecisionSuperseded}, {"undo", "", ""},
	}, got)

	history = []db.StoredDecision{}
	records, _, err = s.History(t.Context(), host, at, 2, 4)
	require.NoError(t, err)
	assert.NotNil(t, records)
	assert.Empty(t, records)
}

func TestHostIdentityErrors(t *testing.T) {
	host, at := uuid.New(), time.Now()
	calls := func(s *HostIdentityService) []error {
		_, identities := s.Identities(t.Context(), []uuid.UUID{host}, at)
		_, decide := s.Decide(t.Context(), host, hardwareChoice("apple-iphone-15"))
		_, _, history := s.History(t.Context(), host, at, 0, 1)
		return []error{identities, decide, history}
	}
	failing := &fakeDecisionStore{
		inputs: func([]uuid.UUID, time.Time) (*db.ResolverPage, error) { return nil, assert.AnError },
		decide: func(uuid.UUID, identity.CheckedDecision) (*identity.OperatorDecision, error) {
			return nil, assert.AnError
		},
		history: func(uuid.UUID, time.Time, int, int) ([]db.StoredDecision, int, *db.ResolverPage, error) {
			return nil, 0, nil, assert.AnError
		},
	}
	for _, err := range calls(identityServiceOf(failing)) {
		require.ErrorIs(t, err, assert.AnError)
	}
	broken := errors.New("broken rules")
	noCatalog := identityServiceOf(&fakeDecisionStore{})
	noCatalog.catalog = func(context.Context) (*IdentityCatalog, error) { return nil, broken }
	for _, err := range calls(noCatalog) {
		require.ErrorIs(t, err, ErrIdentityCatalogUnavailable)
		require.ErrorIs(t, err, broken)
	}
	bundled, err := BundledIdentityCatalog(t.Context())
	require.NoError(t, err)
	gives := func(c *IdentityCatalog) func(context.Context) (*IdentityCatalog, error) {
		return func(context.Context) (*IdentityCatalog, error) { return c, nil }
	}
	for name, catalog := range map[string]func(context.Context) (*IdentityCatalog, error){
		"no function": nil, "no catalog": gives(nil), "empty": gives(&IdentityCatalog{}),
		"no rules":    gives(&IdentityCatalog{Products: bundled.Products}),
		"no products": gives(&IdentityCatalog{Rules: bundled.Rules}),
	} {
		noCatalog.catalog = catalog
		for _, err := range calls(noCatalog) {
			require.ErrorIs(t, err, ErrIdentityCatalogUnavailable, name)
		}
	}
	for _, err := range calls(NewHostIdentityService(nil, nil, BundledIdentityCatalog)) {
		require.ErrorIs(t, err, ErrHostRepositoryUnavailable)
	}
}

// Broken local rules leave the hosts readable, but nothing that names a local product.
func TestHostIdentityReadFallback(t *testing.T) {
	id := uuid.New()
	d := hardwareChoice("local-player")
	d.ID = "d1"
	service := identityServiceOf(&fakeDecisionStore{
		inputs: func([]uuid.UUID, time.Time) (*db.ResolverPage, error) {
			return &db.ResolverPage{Hosts: map[uuid.UUID]*identity.ResolverInput{
				id: {Decisions: []identity.OperatorDecision{d}},
			}}, nil
		},
	}).WithReadFallback(BundledIdentityCatalog)
	service.catalog = func(context.Context) (*IdentityCatalog, error) { return nil, assert.AnError }

	found, err := service.Identities(t.Context(), []uuid.UUID{id}, time.Now())
	require.NoError(t, err)
	assert.Equal(t, identity.AnswerAccepted, found[id].Hardware.State, "the decision still counts")
	assert.Equal(t, "local-player", *found[id].Hardware.ProductID)
	body, err := json.Marshal(found[id])
	require.NoError(t, err)
	assert.Contains(t, string(body), "Local rules were not applied.")

	_, err = service.Decide(t.Context(), id, hardwareChoice("apple-iphone-15"))
	require.ErrorIs(t, err, ErrIdentityCatalogUnavailable)
	_, _, err = service.History(t.Context(), id, time.Now(), 0, 1)
	require.ErrorIs(t, err, ErrIdentityCatalogUnavailable)

	service.fallback = func(context.Context) (*IdentityCatalog, error) { return nil, assert.AnError }
	_, err = service.Identities(t.Context(), []uuid.UUID{id}, time.Now())
	require.ErrorIs(t, err, ErrIdentityCatalogUnavailable)
}

func TestPublicIdentityHidesStoredLocalProduct(t *testing.T) {
	id := uuid.New()
	d := hardwareChoice("local-player")
	d.ID, d.Reason = "d1", "private reason"
	later := hardwareChoice("apple-iphone-15")
	later.ID, later.Reason = "d2", "Not the Local player"
	page := func() *db.ResolverPage {
		return &db.ResolverPage{Hosts: map[uuid.UUID]*identity.ResolverInput{
			id: {Decisions: []identity.OperatorDecision{d}},
		}}
	}
	service := identityServiceOf(&fakeDecisionStore{
		inputs: func([]uuid.UUID, time.Time) (*db.ResolverPage, error) { return page(), nil },
		history: func(uuid.UUID, time.Time, int, int) ([]db.StoredDecision, int, *db.ResolverPage, error) {
			return []db.StoredDecision{
				{OperatorDecision: later, State: identity.DecisionLive},
				{OperatorDecision: d, State: identity.DecisionLive},
			}, 2, page(), nil
		},
	})
	service.catalog = PublicIdentityCatalog
	found, err := service.Identities(t.Context(), []uuid.UUID{id}, time.Now())
	require.NoError(t, err)
	assert.Equal(t, identity.AnswerUnidentified, found[id].Hardware.State)
	history, total, err := service.History(t.Context(), id, time.Now(), 0, 1)
	require.NoError(t, err)
	require.Equal(t, 2, total)
	require.Len(t, history, 2)
	assert.Equal(t, "apple-iphone-15", history[0].Target.ProductID)
	assert.Empty(t, history[0].Reason, "it names the hidden product")
	assert.Equal(t, "d1", history[1].ID)
	assert.Equal(t, identity.DecisionLive, history[1].State)
	assert.Empty(t, history[1].Kind)
	assert.Empty(t, history[1].Scope)
	assert.Empty(t, history[1].Target)
	assert.Empty(t, history[1].Label)
	assert.Empty(t, history[1].Reason)

	service.catalog = BundledIdentityCatalog
	history, _, err = service.History(t.Context(), id, time.Now(), 0, 1)
	require.NoError(t, err)
	assert.Equal(t, "Not the Local player", history[0].Reason, "with authentication")
	assert.Equal(t, "private reason", history[1].Reason)
}
