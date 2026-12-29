//go:build integration

package db

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
	identityfixture "github.com/anstrom/scanorama/test/fixtures/identity"
)

func TestMigrateUnknownHardware(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := t.Context()
	db := baselineDatabase(t)
	// Seed the last schema that allowed both actions, then apply only 006.
	m := NewMigrator(db.DB)
	files, err := m.getMigrationFiles()
	require.NoError(t, err)
	release := fstest.MapFS{}
	include := func(file string) {
		data, err := releaseFiles.ReadFile("migrations/" + file)
		require.NoError(t, err)
		release[file] = &fstest.MapFile{Data: data}
	}
	const previous = 5
	for _, file := range files[:previous] {
		include(file)
	}
	m.files = release
	require.NoError(t, m.Up(ctx))
	repo := NewDecisionRepository(db)
	history := func() map[uuid.UUID][]StoredDecision {
		rows := make(map[uuid.UUID][]StoredDecision)
		require.NoError(t, readDecisions(ctx, db, func(host uuid.UUID, d *StoredDecision) {
			rows[host] = append(rows[host], *d)
		}, "ORDER BY d.decided_at, d.id"))
		return rows
	}
	ips := []string{"192.0.2.1", "192.0.2.2"}
	hosts := make([]uuid.UUID, 0, len(ips))
	for _, ip := range ips {
		var host uuid.UUID
		require.NoError(t, db.GetContext(ctx, &host, `
			INSERT INTO hosts (ip_address, status, first_seen, last_seen)
			VALUES ($1, 'up', now(), now()) RETURNING id`, ip))
		hosts = append(hosts, host)
		record := func(d identity.OperatorDecision) string {
			checked, err := identity.CheckDecision(d, nil)
			require.NoError(t, err)
			saved, err := repo.Decide(ctx, host, checked)
			require.NoError(t, err)
			return saved.ID
		}
		unknown := identity.OperatorDecision{Action: identity.ActionUnknown, Kind: productcatalog.Hardware,
			Scope: identity.HostScope(), Reason: "No matching model"}
		first := record(unknown)
		record(identity.OperatorDecision{Action: identity.ActionRevoke, Supersedes: []string{first}})
		record(unknown)
	}
	want := history()
	// Recreate both spellings, each with a live and a revoked decision.
	const legacy = "UPDATE identity_decisions SET action = 'none' WHERE host_id = $1 AND action = 'unknown'"
	result, err := db.ExecContext(ctx, legacy, hosts[0])
	require.NoError(t, err)
	n, err := result.RowsAffected()
	require.NoError(t, err)
	require.EqualValues(t, 2, n)

	include("006_unknown_hardware.sql")
	require.NoError(t, m.Up(ctx))
	require.Equal(t, want, history())
	live, err := repo.Live(ctx, hosts)
	require.NoError(t, err)
	for _, host := range hosts {
		require.Len(t, live[host], 1)
		answer := (&identity.Resolver{}).Resolve(&identity.ResolverInput{Decisions: live[host]}, time.Now())
		require.Equal(t, identity.AnswerUnknown, answer.Identity.Hardware.State)
		require.Equal(t, identity.SuggestionsHidden, answer.Identity.Hardware.SuggestionState)
	}
	_, err = db.ExecContext(ctx, legacy, hosts[0])
	require.ErrorContains(t, err, "identity_decisions_action_check")
}

func (f *mergeFixture) inTx(do func(tx *sqlx.Tx) error) error {
	tx, err := f.db.BeginTx(f.ctx)
	if err != nil {
		return err
	}
	defer rollbackTx(tx)
	if err := do(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// decisionExample replays what the events of a contract example do to decisions
// and addresses. ids has the stored ID of each decision, names the reverse.
type decisionExample struct {
	*mergeFixture
	products   map[string]identityfixture.Product
	repo       *DecisionRepository
	hosts      map[string]uuid.UUID
	ids, names map[string]string
}

func (f *mergeFixture) decisionExample(
	t *testing.T, set *identityfixture.Set, hosts []identityfixture.Host,
) *decisionExample {
	t.Helper()
	x := &decisionExample{
		mergeFixture: f, products: set.Products, repo: NewDecisionRepository(f.db), hosts: make(map[string]uuid.UUID),
		ids: make(map[string]string), names: make(map[string]string),
	}
	for _, h := range hosts {
		x.hosts[h.ID] = f.record(t, h.Address, "")
	}
	t.Cleanup(func() { f.exec(`DELETE FROM hosts`) })
	return x
}

func textOf(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func (x *decisionExample) decide(host, name string, in *identityfixture.Decision) error {
	d := identity.OperatorDecision{
		Action: identity.DecisionAction(in.Action), Kind: productcatalog.Kind(in.Kind), Reason: in.Reason,
		Target:  identity.Target{ProductID: textOf(in.ProductID), Label: textOf(in.Label)},
		Release: identity.Release{Version: in.Version, Edition: in.Edition, Build: in.Build},
	}
	for _, id := range in.Supersedes {
		d.Supersedes = append(d.Supersedes, x.ids[id])
	}
	if in.Scope != nil {
		d.Scope = identity.Scope{Type: identity.ScopeType(in.Scope.Type), Endpoint: identity.Endpoint{
			Address: in.Scope.Address, Transport: in.Scope.Transport, Port: in.Scope.Port,
			VirtualHost: in.Scope.VirtualHost,
		}}
	}
	checked, err := identity.CheckDecision(d, x.product)
	if err != nil {
		return err
	}
	return x.remember(name)(x.repo.Decide(x.ctx, x.hosts[host], checked))
}

func (x *decisionExample) product(id string) (identity.ProductInfo, bool) {
	p, ok := x.products[id]
	return identity.ProductInfo{Kind: productcatalog.Kind(p.Kind), Name: p.Name}, ok
}

func (x *decisionExample) remember(name string) func(*identity.OperatorDecision, error) error {
	return func(stored *identity.OperatorDecision, err error) error {
		if err == nil && stored != nil {
			x.ids[name], x.names[stored.ID] = stored.ID, name
		}
		return err
	}
}

func (x *decisionExample) changeOS(host, name string, body *identityfixture.OS) error {
	return x.inTx(func(tx *sqlx.Tx) error {
		if body.Automatic {
			return x.remember(name)(resetOSPins(x.ctx, tx, x.hosts[host]))
		}
		pin := identity.OperatorDecision{
			Action: identity.ActionSelect, Kind: productcatalog.OS, Scope: identity.HostScope(), Reason: body.Reason,
			Target:    identity.Target{Label: body.Name},
			Release:   identity.Release{Family: body.Family, Version: body.Version},
			Confirmed: body.Confirm,
		}
		for _, p := range x.products {
			if p.Kind == string(productcatalog.OS) && p.Name == strings.TrimSpace(body.Name) {
				pin.Target = identity.Target{ProductID: p.ID}
			}
		}
		checked, err := identity.CheckOSPin(pin, x.product)
		if err != nil {
			return err
		}
		return x.remember(name)(recordOSPin(x.ctx, tx, x.hosts[host], checked))
	})
}

func (x *decisionExample) apply(t *testing.T, e *identityfixture.Event) {
	t.Helper()
	const take = `UPDATE hosts SET ip_address = $2, ip_vacated = FALSE WHERE id = $1`
	host := x.hosts[e.Host]
	switch e.Type {
	case "decide":
		require.NoError(t, x.decide(e.Host, e.ID, e.Decision))
	case "pin_os", "reset_os":
		require.NoError(t, x.changeOS(e.Host, e.ID, e.OS))
	case "retire":
		x.set(host, `ip_vacated = TRUE`)
	case "assign":
		x.exec(take, host, e.Address)
	case "merge":
		if x.address(t, host).IP != e.Address {
			x.set(host, mergeRoleStale)
		}
		x.merge(t, host, x.hosts[e.SourceHost])
		require.Equal(t, e.Address, x.address(t, host).IP)
	}
}

// storedState is the state of an example as far as it is stored.
func storedState(state *string) identity.DecisionState {
	if s := identity.DecisionState(textOf(state)); s != identity.DecisionInactive {
		return s
	}
	return identity.DecisionLive
}

// TestDecisionStoreGivesEveryExample stores the decisions of all examples and
// compares the history and the live set of each host.
func TestDecisionStoreGivesEveryExample(t *testing.T) {
	set, err := identityfixture.Load()
	require.NoError(t, err)
	f := newMergeFixture(t)
	for i := range set.Cases {
		example := &set.Cases[i]
		if example.Name == "same-time-decisions-sort-by-id" {
			continue // see TestDecisionsOfTheSameTimeSortByID
		}
		t.Run(example.Name, func(t *testing.T) {
			x := f.decisionExample(t, set, example.Hosts)
			next := 0
			for j := range example.Checks {
				check := &example.Checks[j]
				for ; next < len(example.Events) && !example.Events[next].At.After(check.At); next++ {
					x.apply(t, &example.Events[next])
				}
				x.compare(t, check)
			}
		})
	}
}

func (x *decisionExample) compare(t *testing.T, check *identityfixture.Check) {
	t.Helper()
	type entry struct {
		id, action, reason string
		state              identity.DecisionState
	}
	want, live := make([]entry, 0, len(check.Decisions)), make([]string, 0)
	for _, d := range check.Decisions {
		state := storedState(d.State)
		want = append(want, entry{d.ID, d.Action, d.Reason, state})
		if state == identity.DecisionLive {
			live = append([]string{d.ID}, live...) // oldest first
		}
	}
	host := x.hosts[check.Host]
	history, total, err := historyOf(t, x.ctx, x.db, host, 0, 100)
	require.NoError(t, err)
	got := make([]entry, 0, len(history))
	for i := range history {
		d := &history[i]
		got = append(got, entry{x.names[d.ID], string(d.Action), d.Reason, d.State})
	}
	assert.Equal(t, want, got)
	assert.Equal(t, len(want), total)

	byHost, err := x.repo.Live(x.ctx, []uuid.UUID{host})
	require.NoError(t, err)
	assert.Equal(t, live, x.namesOf(byHost[host]))
}

func (x *decisionExample) namesOf(decisions []identity.OperatorDecision) []string {
	names := make([]string, 0, len(decisions))
	for i := range decisions {
		names = append(names, x.names[decisions[i].ID])
	}
	return names
}

// TestDecisionStoreAnswersEveryRequest sends the writes and history reads of the
// contract that reach the store.
func TestDecisionStoreAnswersEveryRequest(t *testing.T) {
	set, err := identityfixture.Load()
	require.NoError(t, err)
	f := newMergeFixture(t)
	checked := 0
	for i := range set.Requests {
		r := &set.Requests[i]
		history := r.Method == http.MethodGet && strings.HasSuffix(r.Path, "/decisions")
		if r.Method != http.MethodPost && !history || r.Unavailable != "" {
			continue
		}
		switch {
		case r.Name == "missing-supersedes", r.Name == "unknown-field": // about the JSON body
			continue
		case r.Response.Status == http.StatusUnauthorized, r.Response.Status == http.StatusForbidden,
			history && r.Response.Status == http.StatusBadRequest:
			continue
		}
		checked++
		t.Run(r.Name, func(t *testing.T) {
			x := f.decisionExample(t, set, r.Hosts)
			for j := range r.Events {
				x.apply(t, &r.Events[j])
			}
			if history {
				x.checkHistory(t, r)
				return
			}
			var body identityfixture.Decision
			require.NoError(t, json.Unmarshal(r.Body, &body))
			before := x.count(`SELECT count(*) FROM identity_decisions`)
			err := x.decide(r.Host, r.NewDecisionID, &body)
			stored := x.count(`SELECT count(*) FROM identity_decisions`) - before
			if r.Response.Status == http.StatusOK {
				require.NoError(t, err)
				assert.Equal(t, 1, stored)
				return
			}
			assert.Zero(t, stored)
			x.checkRefusal(t, r, err)
		})
	}
	assert.Greater(t, checked, 30)
}

func (x *decisionExample) checkRefusal(t *testing.T, r *identityfixture.Request, err error) {
	t.Helper()
	require.Error(t, err)
	switch r.Response.Status {
	case http.StatusBadRequest:
		assert.True(t, apierrors.IsCode(err, apierrors.CodeValidation))
	case http.StatusNotFound:
		assert.True(t, apierrors.IsNotFound(err))
	case http.StatusConflict:
		assert.True(t, apierrors.IsConflict(err))
		var body identityfixture.ConflictBody
		require.NoError(t, json.Unmarshal(r.Response.Body, &body))
		var conflict *DecisionConflictError
		require.ErrorAs(t, err, &conflict)
		current := make([]string, 0, len(conflict.Current))
		for _, id := range conflict.Current {
			current = append(current, x.names[id])
		}
		assert.Equal(t, body.CurrentDecisionIDs, current)
	}
}

func historyOf(
	t *testing.T, ctx context.Context, database *DB, host uuid.UUID, offset, limit int,
) ([]StoredDecision, int, error) {
	t.Helper()
	page, total, _, err := NewIdentityRepository(database).DecisionHistory(
		ctx, host, time.Now(), offset, limit, defaultRules(t))
	return page, total, err
}

// checkHistory compares each field with a page of the example.
func (x *decisionExample) checkHistory(t *testing.T, r *identityfixture.Request) {
	t.Helper()
	query, err := url.ParseQuery(r.Query)
	require.NoError(t, err)
	number := func(key string, standard int) int {
		if n, err := strconv.Atoi(query.Get(key)); err == nil {
			return n
		}
		return standard
	}
	size := number("page_size", 50)
	page, total, err := historyOf(t, x.ctx, x.db, x.hosts[r.Host], (number("page", 1)-1)*size, size)
	if r.Response.Status == http.StatusNotFound {
		assert.True(t, apierrors.IsNotFound(err))
		return
	}
	require.NoError(t, err)
	var body identityfixture.HistoryBody
	require.NoError(t, json.Unmarshal(r.Response.Body, &body))
	assert.Equal(t, body.Pagination.TotalItems, total)
	require.Len(t, page, len(body.Data))
	for i := range body.Data {
		want, got := &body.Data[i], &page[i]
		assert.Equal(t, want.ID, x.names[got.ID])
		assert.Equal(t, want.Action, string(got.Action))
		assert.Equal(t, textOf(want.Kind), string(got.Kind))
		if want.Scope != nil {
			assert.Equal(t, identityfixture.Scope{
				Type: string(got.Scope.Type), Address: got.Scope.Address, Transport: got.Scope.Transport,
				Port: got.Scope.Port, VirtualHost: got.Scope.VirtualHost,
			}, *want.Scope)
		}
		assert.Equal(t, textOf(want.ProductID), got.Target.ProductID)
		assert.Equal(t, identity.Release{
			Family: textOf(want.Family), Version: textOf(want.Version), Edition: textOf(want.Edition),
			Build: textOf(want.Build),
		}, got.Release)
		assert.Equal(t, want.Reason, got.Reason)
		assert.Equal(t, storedState(want.State), got.State)
		superseded := make([]string, 0)
		for _, id := range got.Supersedes {
			superseded = append(superseded, x.names[id])
		}
		assert.Equal(t, want.Supersedes, superseded)
	}
}

func hardwareChoice(label string, supersedes ...string) identity.OperatorDecision {
	return identity.OperatorDecision{
		Action: identity.ActionSelect, Kind: productcatalog.Hardware, Scope: identity.HostScope(),
		Target: identity.Target{Label: label}, Supersedes: supersedes,
	}
}

func softwareChoice(address, label string, port int, supersedes ...string) identity.OperatorDecision {
	d := hardwareChoice(label, supersedes...)
	d.Kind = productcatalog.Software
	d.Scope = identity.EndpointScope(identity.Endpoint{Address: address, Transport: ProtocolTCP, Port: port})
	return d
}

func osPin(name string) identity.CheckedOSPin {
	d := hardwareChoice(name)
	d.Kind, d.Release.Family = productcatalog.OS, "Linux"
	pin, err := identity.CheckOSPin(d, nil)
	if err != nil {
		panic(err)
	}
	return pin
}

// checkedLabels checks a decision that names no product.
func checkedLabels(d identity.OperatorDecision) identity.CheckedDecision {
	checked, err := identity.CheckDecision(d, nil)
	if err != nil {
		panic(err)
	}
	return checked
}

func (f *mergeFixture) decided(t *testing.T, host uuid.UUID, d identity.OperatorDecision) string {
	t.Helper()
	stored, err := NewDecisionRepository(f.db).Decide(f.ctx, host, checkedLabels(d))
	require.NoError(t, err)
	return stored.ID
}

func (f *mergeFixture) live(t *testing.T, host uuid.UUID) []string {
	t.Helper()
	return f.texts(t, `SELECT decision_id::text FROM identity_live_decisions JOIN identity_decisions d
		ON d.id = decision_id WHERE d.host_id = $1 ORDER BY decided_at, id`, host)
}

func TestDecisionsOfTheSameTimeSortByID(t *testing.T) {
	f := newMergeFixture(t)
	host := f.record(t, mergeIPA, "")
	at := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	const first, second = "00000000-0000-0000-0000-000000000001", "00000000-0000-0000-0000-000000000002"
	require.NoError(t, f.inTx(func(tx *sqlx.Tx) error {
		locked, err := lockDecisionHost(f.ctx, tx, host)
		if err != nil {
			return err
		}
		for port, id := range map[int]string{80: second, 443: first} {
			d := softwareChoice(mergeIPA, "tool", port)
			d.ID, d.DecidedAt = id, at
			if _, err := locked.store(f.ctx, tx, d); err != nil {
				return err
			}
		}
		return nil
	}))
	assert.Equal(t, []string{first, second}, f.live(t, host))
	undo := identity.OperatorDecision{Action: identity.ActionRevoke, Supersedes: []string{second, first}}
	f.decided(t, host, undo)
	history, _, err := historyOf(t, f.ctx, f.db, host, 0, 10)
	require.NoError(t, err)
	require.Len(t, history, 3)
	assert.Equal(t, []string{first, second}, history[0].Supersedes)
	assert.Equal(t, []string{second, first}, []string{history[1].ID, history[2].ID})
}

func TestLiveDecisionsOfManyHosts(t *testing.T) {
	f := newMergeFixture(t)
	a, b, none := f.record(t, mergeIPA, ""), f.record(t, mergeIPB, ""), f.record(t, "192.0.2.30", "")
	replaced := f.decided(t, a, hardwareChoice("first"))
	second := f.decided(t, a, hardwareChoice("second", replaced))
	tool := softwareChoice(mergeIPB, "tool", 443)
	tool.Release = identity.Release{Version: "1.2", Edition: "Pro", Build: "9"}
	tool.Reason = "read from the page"
	stored, err := NewDecisionRepository(f.db).Decide(f.ctx, b, checkedLabels(tool))
	require.NoError(t, err)

	live, err := NewDecisionRepository(f.db).Live(f.ctx, []uuid.UUID{a, b, none, uuid.New()})
	require.NoError(t, err)
	assert.Len(t, live, 2)
	require.Len(t, live[a], 1)
	assert.Equal(t, second, live[a][0].ID)
	assert.Equal(t, []string{replaced}, live[a][0].Supersedes)
	require.Len(t, live[b], 1)
	assert.Equal(t, *stored, live[b][0], "a decision reads the same as when it was stored")
}

// An undo works after the host has left the address and with the port closed.
func TestUndoOfADecisionAboutAFormerAddress(t *testing.T) {
	f := newMergeFixture(t)
	host := f.record(t, mergeIPA, "")
	id := f.decided(t, host, softwareChoice(mergeIPA, "tool", 443))
	f.set(host, `ip_address = '`+mergeIPB+`'`)
	_, err := NewDecisionRepository(f.db).Decide(f.ctx, host, checkedLabels(softwareChoice(mergeIPA, "tool", 443, id)))
	assert.True(t, apierrors.IsCode(err, apierrors.CodeValidation), "a new one needs a current address")
	f.decided(t, host, identity.OperatorDecision{Action: identity.ActionRevoke, Supersedes: []string{id}})
	assert.Empty(t, f.live(t, host))
}

func TestUndoRefusesOtherDecisions(t *testing.T) {
	f := newMergeFixture(t)
	host, other := f.record(t, mergeIPA, ""), f.record(t, mergeIPB, "")
	mine, foreign := f.decided(t, host, hardwareChoice("a")), f.decided(t, other, hardwareChoice("b"))
	for _, named := range [][]string{{foreign}, {mine, foreign}, {uuid.NewString()}, {"no-uuid"}} {
		_, err := NewDecisionRepository(f.db).Decide(f.ctx, host,
			checkedLabels(identity.OperatorDecision{Action: identity.ActionRevoke, Supersedes: named}))
		var conflict *DecisionConflictError
		require.ErrorAs(t, err, &conflict, named)
	}
	assert.Equal(t, []string{mine}, f.live(t, host))
	assert.Equal(t, []string{foreign}, f.live(t, other))
}

// The transaction of the caller decides whether a decision is stored.
func TestDecisionsFollowTheCallersTransaction(t *testing.T) {
	f := newMergeFixture(t)
	host, source := f.record(t, mergeIPA, ""), f.record(t, mergeIPB, "")
	require.NoError(t, f.inTx(func(tx *sqlx.Tx) error {
		_, err := recordOSPin(f.ctx, tx, host, osPin("Debian"))
		return err
	}))
	kept := f.live(t, host)[0]
	moved := f.decided(t, source, hardwareChoice("a"))
	before := f.everything(t)
	stop := assert.AnError
	for name, change := range map[string]func(tx *sqlx.Tx) error{
		"decision": func(tx *sqlx.Tx) error {
			_, _, err := recordDecision(f.ctx, tx, host, checkedLabels(hardwareChoice("a")))
			return err
		},
		"pin": func(tx *sqlx.Tx) error {
			_, err := recordOSPin(f.ctx, tx, host, osPin("Ubuntu"))
			return err
		},
		"reset": func(tx *sqlx.Tx) error {
			_, err := resetOSPins(f.ctx, tx, host)
			return err
		},
		"move": func(tx *sqlx.Tx) error { return moveDecisions(f.ctx, tx, host, source) },
	} {
		require.ErrorIs(t, f.inTx(func(tx *sqlx.Tx) error {
			require.NoError(t, change(tx), name)
			return stop
		}), stop)
		assert.Equal(t, before, f.everything(t), name)
	}
	f.merge(t, host, source)
	assert.Equal(t, []string{kept, moved}, f.live(t, host))
}

func TestResetWithoutAPinStoresNothing(t *testing.T) {
	f := newMergeFixture(t)
	host := f.record(t, mergeIPA, "")
	f.decided(t, host, hardwareChoice("a"))
	require.NoError(t, f.inTx(func(tx *sqlx.Tx) error {
		stored, err := resetOSPins(f.ctx, tx, host)
		assert.Nil(t, stored)
		return err
	}))
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM identity_decisions`))
}

// Only a value that nobody checked can be stored by mistake, and it is empty.
func TestUncheckedDecisionIsRefused(t *testing.T) {
	f := newMergeFixture(t)
	host := f.record(t, mergeIPA, "")
	_, err := NewDecisionRepository(f.db).Decide(f.ctx, host, identity.CheckedDecision{})
	require.Error(t, err)
	require.Error(t, f.inTx(func(tx *sqlx.Tx) error {
		_, err := recordOSPin(f.ctx, tx, host, identity.CheckedOSPin{})
		return err
	}))
	assert.Zero(t, f.count(`SELECT count(*) FROM identity_decisions`))
}

func TestHistoryBeyondTheLastPage(t *testing.T) {
	f := newMergeFixture(t)
	host, empty := f.record(t, mergeIPA, ""), f.record(t, mergeIPB, "")
	f.decided(t, host, hardwareChoice("b", f.decided(t, host, hardwareChoice("a"))))
	for id, total := range map[uuid.UUID]int{host: 2, empty: 0} {
		page, got, err := historyOf(t, f.ctx, f.db, id, 10, 10)
		require.NoError(t, err)
		assert.Equal(t, total, got)
		assert.Equal(t, []StoredDecision{}, page)
	}
}

// The total, the page, the host and what the states depend on come from one point in
// time.
func TestHistoryDuringWrites(t *testing.T) {
	f, ctx := newMergeRace(t)
	rules := defaultRules(t)
	host := f.record(t, mergeIPA, "")
	repo := NewDecisionRepository(f.db)
	const writes = 150
	done := make(chan error, 1)
	go func() {
		var previous []string
		for range writes {
			stored, err := repo.Decide(ctx, host, checkedLabels(hardwareChoice("a", previous...)))
			if err != nil {
				done <- err
				return
			}
			previous = []string{stored.ID}
		}
		_, err := f.db.ExecContext(ctx, `DELETE FROM hosts WHERE id = $1`, host)
		done <- err
	}()
	different := 0
	for {
		page, total, inputs, err := NewIdentityRepository(f.db).DecisionHistory(ctx, host, time.Now(), 0, writes, rules)
		if apierrors.IsNotFound(err) {
			break
		}
		require.NoError(t, err)
		live := make([]string, 0, 1)
		for i := range page {
			if page[i].State == identity.DecisionLive {
				live = append(live, page[i].ID)
			}
		}
		if len(page) != total || !slices.EqualFunc(live, inputs.Hosts[host].Decisions,
			func(id string, d identity.OperatorDecision) bool { return id == d.ID }) {
			different++
		}
	}
	require.NoError(t, <-done)
	assert.Zero(t, different, "histories with another total or live decision than entries")
}

func TestDeletingAHostDeletesItsDecisions(t *testing.T) {
	f := newMergeFixture(t)
	host := f.record(t, mergeIPA, "")
	f.decided(t, host, hardwareChoice("b", f.decided(t, host, hardwareChoice("a"))))
	f.exec(`DELETE FROM hosts WHERE id = $1`, host)
	for _, table := range []string{"identity_decisions", "identity_live_decisions", "identity_decision_supersedes"} {
		assert.Zero(t, f.count(`SELECT count(*) FROM `+table), table)
	}
}

type decideResult struct {
	stored *identity.OperatorDecision
	err    error
}

// decideInBackground uses a connection of its own.
func (f *mergeFixture) decideInBackground(
	ctx context.Context, host uuid.UUID, d identity.OperatorDecision,
) <-chan decideResult {
	done := make(chan decideResult, 1)
	go func() {
		stored, err := NewDecisionRepository(f.db).Decide(ctx, host, checkedLabels(d))
		done <- decideResult{stored, err}
	}()
	return done
}

// Two writers have both waited for the lock, so neither saw the other's decision
// before it had it.
func TestConcurrentDecisions(t *testing.T) {
	f, ctx := newMergeRace(t)
	for name, tc := range map[string]struct {
		first, second identity.OperatorDecision
		conflict      bool
	}{
		"same target":       {hardwareChoice("a"), hardwareChoice("a"), true},
		"another answer":    {hardwareChoice("a"), hardwareChoice("b"), true},
		"another kind":      {hardwareChoice("a"), softwareChoice(mergeIPA, "a", 443), false},
		"another port":      {softwareChoice(mergeIPA, "a", 80), softwareChoice(mergeIPA, "a", 443), false},
		"another product":   {softwareChoice(mergeIPA, "a", 443), softwareChoice(mergeIPA, "b", 443), false},
		"software and case": {softwareChoice(mergeIPA, "a", 443), softwareChoice(mergeIPA, "A", 443), true},
	} {
		t.Run(name, func(t *testing.T) {
			host := f.record(t, mergeIPA, "")
			t.Cleanup(func() { f.exec(`DELETE FROM hosts`) })
			held := f.lockRows(ctx, t, `SELECT FROM hosts WHERE id = $1`, host)
			a, b := f.decideInBackground(ctx, host, tc.first), f.decideInBackground(ctx, host, tc.second)
			f.waitForLock(ctx, t, 2)
			held.release()
			results := []decideResult{<-a, <-b}

			stored := make([]string, 0)
			for _, r := range results {
				if r.err == nil {
					stored = append(stored, r.stored.ID)
				}
			}
			assert.ElementsMatch(t, stored, f.live(t, host))
			if !tc.conflict {
				assert.Len(t, stored, 2)
				return
			}
			require.Len(t, stored, 1, "exactly one wins")
			for _, r := range results {
				if r.err != nil {
					var conflict *DecisionConflictError
					require.ErrorAs(t, r.err, &conflict)
					assert.Equal(t, stored, conflict.Current)
				}
			}
			assert.Equal(t, 1, f.count(`SELECT count(*) FROM identity_decisions`))
		})
	}
}

// waitForLock returns once n sessions wait for a lock, whoever holds it. The
// second one to wait for a row is queued behind the first.
func (f *mergeFixture) waitForLock(ctx context.Context, t *testing.T, n int) {
	t.Helper()
	require.Eventually(t, func() bool {
		var waiting int
		err := f.db.QueryRowContext(ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting)
		return err == nil && waiting == n
	}, 15*time.Second, 2*time.Millisecond, "expected %d sessions to wait", n)
}

func TestConcurrentOSPinsLastOneWins(t *testing.T) {
	f, ctx := newMergeRace(t)
	host := f.record(t, mergeIPA, "")
	held := f.lockRows(ctx, t, `SELECT FROM hosts WHERE id = $1`, host)
	done := make(chan error, 2)
	for _, name := range []string{"Debian", "Ubuntu"} {
		go func() {
			done <- f.inTx(func(tx *sqlx.Tx) error {
				_, err := recordOSPin(ctx, tx, host, osPin(name))
				return err
			})
		}()
	}
	f.waitForLock(ctx, t, 2)
	held.release()
	require.NoError(t, <-done)
	require.NoError(t, <-done)
	history, total, err := historyOf(t, ctx, f.db, host, 0, 10)
	require.NoError(t, err)
	require.Equal(t, 2, total)
	assert.Equal(t, []string{history[0].ID}, f.live(t, host))
	assert.Equal(t, []string{history[1].ID}, history[0].Supersedes)
}

// A decision about the source of a merge finds no host. One about the target sees
// the decisions of both.
func TestDecisionWaitsForAMerge(t *testing.T) {
	f, ctx := newMergeRace(t)
	for name, aboutTarget := range map[string]bool{"target": true, "source": false} {
		t.Run(name, func(t *testing.T) {
			target, source := f.record(t, mergeIPA, ""), f.record(t, mergeIPB, "")
			t.Cleanup(func() { f.exec(`DELETE FROM hosts`) })
			moved := f.decided(t, source, hardwareChoice("a"))
			tx, err := f.db.BeginTx(ctx)
			require.NoError(t, err)
			defer rollbackTx(tx)
			_, _, err = lockMergePair(ctx, tx, target, source)
			require.NoError(t, err)
			host, next := source, hardwareChoice("b", moved)
			if aboutTarget {
				host, next = target, hardwareChoice("b")
			}
			decision := f.decideInBackground(ctx, host, next)
			f.waitForLock(ctx, t, 1)
			require.NoError(t, moveDecisions(ctx, tx, target, source))
			_, err = tx.ExecContext(ctx, `DELETE FROM hosts WHERE id = $1`, source)
			require.NoError(t, err)
			require.NoError(t, tx.Commit())

			got := <-decision
			if aboutTarget {
				var conflict *DecisionConflictError
				require.ErrorAs(t, got.err, &conflict)
				assert.Equal(t, []string{moved}, conflict.Current)
			} else {
				assert.True(t, apierrors.IsNotFound(got.err))
			}
			assert.Equal(t, []string{moved}, f.live(t, target))
		})
	}
}

// The merge that ships waits for a decision too, and a decision for it.
func TestDecisionAndMergeHosts(t *testing.T) {
	f, ctx := newMergeRace(t)
	eachMergeOrder(t, func(t *testing.T, target, source uuid.UUID) {
		f.raceRecord(t, uuid.MustParse(mergeLowID), mergeIPA, mergeMACA, "")
		f.raceRecord(t, uuid.MustParse(mergeHighID), mergeIPB, mergeMACB, mergeRoleStale)
		t.Cleanup(func() { f.exec(`DELETE FROM hosts`) })
		tx, err := f.db.BeginTx(ctx)
		require.NoError(t, err)
		defer rollbackTx(tx)
		stored, _, err := recordDecision(ctx, tx, target, checkedLabels(hardwareChoice("a")))
		require.NoError(t, err)
		merged := f.startMerge(ctx, target, source)
		f.waitForLock(ctx, t, 1)
		late := f.decideInBackground(ctx, source, hardwareChoice("b"))
		want := []string{stored.ID}
		if target.String() == mergeLowID {
			// The merge has not locked the source yet. Let the decision
			// commit there first and require it to survive.
			got := <-late
			require.NoError(t, got.err)
			want = append(want, got.stored.ID)
		} else {
			// The merge holds the source and will delete it.
			f.waitForLock(ctx, t, 2)
		}
		require.NoError(t, tx.Commit())
		require.NoError(t, <-merged)
		if source.String() == mergeLowID {
			assert.True(t, apierrors.IsNotFound((<-late).err))
		}
		assert.Equal(t, want, f.live(t, target))
		assert.Equal(t, len(want), f.count(`SELECT count(*) FROM identity_decisions`))
	})
}

func TestMergeHosts_DisputedChoices(t *testing.T) {
	f := newMergeFixture(t)
	catalog, err := identity.DefaultCatalog()
	require.NoError(t, err)
	resolver := identity.Resolver{Products: catalog.ProductInfo}
	f.mergeDirections(t, "", "", func(t *testing.T, m mergePair) {
		repo := NewDecisionRepository(f.db)
		choose := func(host uuid.UUID, product, reason string) string {
			d := hardwareChoice("")
			d.Target.ProductID, d.Reason = product, reason
			checked, err := identity.CheckDecision(d, catalog.ProductInfo)
			require.NoError(t, err)
			stored, err := repo.Decide(f.ctx, host, checked)
			require.NoError(t, err)
			return stored.ID
		}
		a := choose(m.a, "apple-iphone-13", "settings")
		b := choose(m.b, "apple-iphone-6", "case")
		// Tie across hosts. The decision ID breaks the tie in either direction.
		f.exec(`UPDATE identity_decisions SET decided_at = now() - interval '40 days'`)
		before := f.texts(t, `SELECT (to_jsonb(d) - 'host_id')::text FROM identity_decisions d ORDER BY id`)
		f.merge(t, m.target, m.source)
		assert.Equal(t, before, f.texts(t, `SELECT (to_jsonb(d) - 'host_id')::text
			FROM identity_decisions d WHERE host_id = $1 ORDER BY id`, m.target))
		live, err := repo.Live(f.ctx, []uuid.UUID{m.target})
		require.NoError(t, err)
		answer := resolver.Resolve(&identity.ResolverInput{Decisions: live[m.target]}, time.Now()).Identity.Hardware
		assert.Equal(t, identity.AnswerDisputed, answer.State)
		assert.Equal(t, sortedKeys(map[string]bool{a: true, b: true}), answer.DecisionIDs)
		assert.Len(t, answer.Choices, 2)
	})
}

func TestDecisionWaitsForADeletion(t *testing.T) {
	f, ctx := newMergeRace(t)
	host := f.record(t, mergeIPA, "")
	tx, err := f.db.BeginTx(ctx)
	require.NoError(t, err)
	defer rollbackTx(tx)
	_, err = tx.ExecContext(ctx, `DELETE FROM hosts WHERE id = $1`, host)
	require.NoError(t, err)
	decision := f.decideInBackground(ctx, host, hardwareChoice("a"))
	f.waitForLock(ctx, t, 1)
	require.NoError(t, tx.Commit())
	assert.True(t, apierrors.IsNotFound((<-decision).err))
	assert.Zero(t, f.count(`SELECT count(*) FROM identity_decisions`))
}
