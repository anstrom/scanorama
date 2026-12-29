package identity_test

import (
	"cmp"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/lifecycle"
	"github.com/anstrom/scanorama/internal/productcatalog"
	identityfixture "github.com/anstrom/scanorama/test/fixtures/identity"
)

// replay keeps the state that an example's events lead to, as the database
// would, and turns it into the inputs of the resolver. It decides nothing about
// identities: which reports count and what they mean is up to the resolver.
type replay struct {
	products map[string]identityfixture.Product
	hosts    map[string]*replayedHost
	reports  []identity.Report    // of every address
	ports    []identity.PortState // of every address
	periods  map[string]int64     // by name
	starts   []time.Time          // of each period, which are numbered from 1
}

type replayedHost struct {
	facts     identity.HostFacts
	decisions []identity.OperatorDecision // oldest first
}

var errNotFound = errors.New("no such host")

func newReplay(t *testing.T, set *identityfixture.Set, hosts []identityfixture.Host) *replay {
	t.Helper()
	r := &replay{products: set.Products, hosts: make(map[string]*replayedHost), periods: make(map[string]int64)}
	for _, h := range hosts {
		r.hosts[h.ID] = &replayedHost{facts: identity.HostFacts{
			Address: h.Address, Period: r.begin(h.Period, time.Time{}),
			Floating: h.VirtualAddress, Virtual: h.Form == "virtual",
		}}
	}
	return r
}

// begin starts a period of an address. Only named ones can be looked up.
func (r *replay) begin(name string, at time.Time) int64 {
	r.starts = append(r.starts, at)
	period := int64(len(r.starts))
	if name != "" {
		r.periods[name] = period
	}
	return period
}

func (r *replay) resolver() *identity.Resolver {
	schedule := lifecycle.Bundled()
	return &identity.Resolver{
		Products: r.product,
		Assess: func(in lifecycle.Input) lifecycle.Result {
			return lifecycle.Evaluate(schedule, in, schedule.FetchedAt, 0)
		},
	}
}

func (r *replay) product(id string) (identity.ProductInfo, bool) {
	p, ok := r.products[id]
	info := identity.ProductInfo{Kind: productcatalog.Kind(p.Kind), Name: p.Name, Private: p.Origin == "private"}
	if p.Parent != nil {
		info.Parent = *p.Parent
	}
	return info, ok
}

func (r *replay) input(host string) *identity.ResolverInput {
	h := r.hosts[host]
	return &identity.ResolverInput{Host: h.facts, Decisions: h.decisions, Reports: r.reports, Ports: r.ports}
}

func (r *replay) apply(t *testing.T, e *identityfixture.Event) {
	t.Helper()
	h := r.hosts[e.Host]
	require.NotNil(t, h)
	switch e.Type {
	case "observe":
		r.observe(e, h)
	case "open", "close":
		state := identity.PortState{Endpoint: endpoint(e), Period: r.periodOf(e, h)}
		if e.Type == "open" {
			state.OpenedAt = *e.ObservedAt
		} else {
			state.ClosedAt = *e.ObservedAt
		}
		if state.Period != 0 {
			r.ports = append(r.ports, state)
		}
	case "decide":
		require.NoError(t, r.record(e.Host, e.ID, e.At, decisionOf(e.Decision)))
	case "pin_os", "reset_os":
		require.NoError(t, r.changeOS(e.Host, e.ID, e.At, e.OS))
	case "retire":
		h.facts.Address = ""
	case "assign":
		h.facts.Address, h.facts.Floating, h.facts.Period = e.Address, e.Floating, r.begin(e.Period, e.At)
	case "merge":
		r.merge(e)
	case "advertise":
		if e.Kind != "" {
			r.observe(e, h)
		}
	default:
		t.Fatalf("unknown event %q", e.Type)
	}
}

// periodOf is the period a report was collected in, 0 if that is not known. The
// examples name it if the time cannot tell it.
func (r *replay) periodOf(e *identityfixture.Event, h *replayedHost) int64 {
	if e.Period != "" {
		return r.periods[e.Period]
	}
	if h.facts.Address == "" || !e.ObservedAt.After(r.starts[h.facts.Period-1]) {
		return 0
	}
	return h.facts.Period
}

func (r *replay) observe(e *identityfixture.Event, h *replayedHost) {
	report := identity.Report{
		ID: e.ID, Kind: productcatalog.Kind(e.Kind), Endpoint: endpoint(e), Period: r.periodOf(e, h),
		Target:  identity.Target{ProductID: e.ProductID, Label: e.Label},
		Release: identity.Release{Family: e.Family, Version: e.Version, Edition: e.Edition, Build: e.Build},
		Source:  e.Source, Strength: identity.Strength(e.Strength), ObservedAt: *e.ObservedAt,
	}
	if report.Period != 0 {
		r.reports = append(r.reports, report)
	}
}

// merge moves the decisions. The host has the surviving address with its period.
func (r *replay) merge(e *identityfixture.Event) {
	target, source := r.hosts[e.Host], r.hosts[e.SourceHost]
	if source.facts.Address == e.Address {
		virtual := target.facts.Virtual
		target.facts = source.facts
		target.facts.Virtual = virtual
	}
	target.decisions = append(target.decisions, source.decisions...)
	target.sort()
	delete(r.hosts, e.SourceHost)
}

func (h *replayedHost) sort() {
	slices.SortFunc(h.decisions, func(a, b identity.OperatorDecision) int {
		return cmp.Or(a.DecidedAt.Compare(b.DecidedAt), strings.Compare(a.ID, b.ID))
	})
}

type conflictError struct{ current []string }

func (*conflictError) Error() string { return "supersedes does not match the live decisions" }

var (
	errInvalid     = errors.New("invalid")
	errUnconfirmed = errors.New("another OS or none is detected")
)

// record stores a decision as the repository does.
func (r *replay) record(host, id string, at time.Time, d identity.OperatorDecision) error {
	h := r.hosts[host]
	if h == nil {
		return errNotFound
	}
	checked, err := identity.CheckDecision(d, r.product)
	if err != nil {
		return errors.Join(errInvalid, err)
	}
	return h.store(id, at, checked.Decision())
}

func (h *replayedHost) store(id string, at time.Time, d identity.OperatorDecision) error {
	if err := d.CheckAddress(h.facts.Address); err != nil {
		return errors.Join(errInvalid, err)
	}
	live, ended := h.split()
	current, ok := d.Current(live, ended)
	if !ok {
		return &conflictError{current}
	}
	d.ID, d.DecidedAt = id, at
	h.decisions = append(h.decisions, d)
	h.sort()
	return nil
}

func (h *replayedHost) split() (live, ended []identity.OperatorDecision) {
	named := make(map[string]bool)
	for i := range h.decisions {
		for _, id := range h.decisions[i].Supersedes {
			named[id] = true
		}
	}
	for i := range h.decisions {
		if d := h.decisions[i]; named[d.ID] || d.Action == identity.ActionRevoke {
			ended = append(ended, d)
		} else {
			live = append(live, d)
		}
	}
	return live, ended
}

// changeOS does what PUT /hosts/{id}/os will do with the stored decisions. Without
// a family, a detected OS can't be confirmed.
func (r *replay) changeOS(host, id string, at time.Time, body *identityfixture.OS) error {
	h := r.hosts[host]
	live, _ := h.split()
	if body.Automatic {
		reset := identity.OperatorDecision{Action: identity.ActionRevoke}
		for i := range live {
			if live[i].IsOSPin() {
				reset.Supersedes = append(reset.Supersedes, live[i].ID)
			}
		}
		if len(reset.Supersedes) == 0 {
			return nil
		}
		return r.record(host, id, at, reset)
	}
	pin := identity.OperatorDecision{
		Action: identity.ActionSelect, Kind: productcatalog.OS, Scope: identity.HostScope(), Reason: body.Reason,
		Target:    identity.Target{Label: strings.TrimSpace(body.Name)},
		Release:   identity.Release{Family: body.Family, Version: body.Version},
		Confirmed: body.Confirm,
	}
	for _, p := range r.products {
		if p.Kind == "os" && p.Name == pin.Target.Label {
			pin.Target = identity.Target{ProductID: p.ID}
		}
	}
	if body.Confirm {
		seen := r.resolver().DetectedOS(r.input(host), at)
		manual := slices.ContainsFunc(live, func(d identity.OperatorDecision) bool {
			return d.IsOSPin() && !d.Confirmed
		})
		if manual || seen.State != identity.AnswerAccepted || seen.Family == nil ||
			text(seen.Family) != body.Family || text(seen.Label) != body.Name || text(seen.Version) != body.Version {
			return errUnconfirmed
		}
	}
	checked, err := identity.CheckOSPin(pin, r.product)
	if err != nil {
		return errors.Join(errInvalid, err)
	}
	pin = checked.Pin()
	pin.Supersedes, _ = pin.Current(live, nil)
	return h.store(id, at, pin)
}

func text(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func endpoint(e *identityfixture.Event) identity.Endpoint {
	return identity.Endpoint{Address: e.Address, Transport: e.Transport, Port: e.Port, VirtualHost: e.VirtualHost}
}

func decisionOf(in *identityfixture.Decision) identity.OperatorDecision {
	d := identity.OperatorDecision{
		Action: identity.DecisionAction(in.Action), Kind: productcatalog.Kind(in.Kind), Reason: in.Reason,
		Target:     identity.Target{ProductID: text(in.ProductID), Label: text(in.Label)},
		Release:    identity.Release{Version: in.Version, Edition: in.Edition, Build: in.Build},
		Supersedes: in.Supersedes,
	}
	if in.Scope != nil {
		d.Scope = identity.Scope{Type: identity.ScopeType(in.Scope.Type), Endpoint: identity.Endpoint{
			Address: in.Scope.Address, Transport: in.Scope.Transport, Port: in.Scope.Port,
			VirtualHost: in.Scope.VirtualHost,
		}}
	}
	return d
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.MarshalIndent(v, "", "  ")
	require.NoError(t, err)
	return string(data)
}

// TestResolverGivesEveryExample compares the identity and the state of each
// decision with all examples of the contract.
func TestResolverGivesEveryExample(t *testing.T) {
	set, err := identityfixture.Load()
	require.NoError(t, err)
	require.NotEmpty(t, set.Cases)
	for i := range set.Cases {
		example := &set.Cases[i]
		t.Run(example.Name, func(t *testing.T) {
			r := newReplay(t, set, example.Hosts)
			next := 0
			for j := range example.Checks {
				check := &example.Checks[j]
				for ; next < len(example.Events) && !example.Events[next].At.After(check.At); next++ {
					r.apply(t, &example.Events[next])
				}
				got := r.resolver().Resolve(r.input(check.Host), check.At)
				assert.JSONEq(t, asJSON(t, check.Identity), asJSON(t, got.Identity), "check %d", j)
				assert.Equal(t, check.Decisions, history(r.hosts[check.Host], got.States), "check %d", j)

				// Neither the order of the inputs nor the ended decisions matter.
				live, _ := r.hosts[check.Host].split()
				in := r.input(check.Host)
				in.Decisions, in.Reports, in.Ports = backward(live), backward(in.Reports), backward(in.Ports)
				again := r.resolver().Resolve(in, check.At)
				assert.Equal(t, got.Identity, again.Identity, "check %d", j)
				for i := range live {
					assert.Equal(t, got.States[live[i].ID], again.States[live[i].ID], "check %d", j)
				}
			}
			require.Equal(t, len(example.Events), next)
		})
	}
}

func backward[T any](in []T) []T {
	out := slices.Clone(in)
	slices.Reverse(out)
	return out
}

func history(h *replayedHost, states map[string]identity.DecisionState) []identityfixture.DecisionState {
	out := make([]identityfixture.DecisionState, 0)
	for i := range slices.Backward(h.decisions) {
		d := &h.decisions[i]
		entry := identityfixture.DecisionState{ID: d.ID, Action: string(d.Action), Reason: d.Reason}
		if state, ok := states[d.ID]; ok {
			value := string(state)
			entry.State = &value
		}
		out = append(out, entry)
	}
	return out
}

// TestDecisionsGiveEveryRequestExample checks what the domain rules make of every
// write in the contract. Status codes that need HTTP are checked in internal/api.
func TestDecisionsGiveEveryRequestExample(t *testing.T) {
	set, err := identityfixture.Load()
	require.NoError(t, err)
	checked := 0
	for i := range set.Requests {
		request := &set.Requests[i]
		if request.Method == http.MethodGet || request.Unavailable != "" ||
			slices.Contains([]int{http.StatusUnauthorized, http.StatusForbidden}, request.Response.Status) ||
			// These need the JSON body: a field that is unknown or missing.
			slices.Contains([]string{"unknown-field", "missing-supersedes"}, request.Name) {
			continue
		}
		checked++
		t.Run(request.Name, func(t *testing.T) {
			r := newReplay(t, set, request.Hosts)
			for j := range request.Events {
				r.apply(t, &request.Events[j])
			}
			err := r.write(t, request)
			var conflict *conflictError
			switch request.Response.Status {
			case http.StatusOK:
				require.NoError(t, err)
				var body identityfixture.HostBody
				require.NoError(t, json.Unmarshal(request.Response.Body, &body))
				got := r.resolver().Resolve(r.input(request.Host), request.Now)
				assert.JSONEq(t, asJSON(t, body.Identity), asJSON(t, got.Identity))
			case http.StatusBadRequest:
				require.ErrorIs(t, err, errInvalid)
			case http.StatusNotFound:
				require.ErrorIs(t, err, errNotFound)
			case http.StatusConflict:
				var body identityfixture.ConflictBody
				require.NoError(t, json.Unmarshal(request.Response.Body, &body))
				if body.CurrentDecisionIDs == nil {
					require.ErrorIs(t, err, errUnconfirmed)
					return
				}
				require.ErrorAs(t, err, &conflict)
				assert.Equal(t, body.CurrentDecisionIDs, conflict.current)
			default:
				t.Fatalf("unexpected status %d", request.Response.Status)
			}
		})
	}
	assert.Greater(t, checked, 50)
}

func (r *replay) write(t *testing.T, request *identityfixture.Request) error {
	t.Helper()
	if request.Method == http.MethodPut {
		var body identityfixture.OS
		require.NoError(t, json.Unmarshal(request.Body, &body))
		return r.changeOS(request.Host, request.NewDecisionID, request.Now, &body)
	}
	var body identityfixture.Decision
	require.NoError(t, json.Unmarshal(request.Body, &body))
	return r.record(request.Host, request.NewDecisionID, request.Now, decisionOf(&body))
}
