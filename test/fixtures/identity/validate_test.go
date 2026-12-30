package identityfixture

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/anstrom/scanorama/internal/auth"
)

const (
	maxLabel    = 120
	maxPort     = 65535
	pageSize    = 50
	maxPageSize = 100

	apiPrefix     = "/api/v1"
	hostPath      = apiPrefix + "/hosts/{id}"
	decisionsPath = hostPath + "/identity/decisions"
	osPath        = hostPath + "/os"
)

// validate checks that every rule has its examples and that every example says
// what the rules give.
func (s *Set) validate() error {
	for id, p := range s.Products {
		if p.Parent != nil && s.Products[*p.Parent].Kind != p.Kind {
			return fmt.Errorf("product %s: parent %q is missing or of another kind", id, *p.Parent)
		}
		if !oneOf(p.Kind, hardware, osKind, software) || !oneOf(p.Origin, "bundled", "private") {
			return fmt.Errorf("product %s: bad kind or origin", id)
		}
	}
	if err := s.validateNames(); err != nil {
		return err
	}
	for i := range s.Cases {
		if err := s.validateCase(&s.Cases[i]); err != nil {
			return fmt.Errorf("case %q: %w", s.Cases[i].Name, err)
		}
	}
	for i := range s.Requests {
		if err := s.validateRequest(&s.Requests[i]); err != nil {
			return fmt.Errorf("request %q: %w", s.Requests[i].Name, err)
		}
	}
	return nil
}

// validateNames checks that the examples are the ones that rules.json lists.
func (s *Set) validateNames() error {
	cases, requests := make([]string, 0, len(s.Cases)), make([]string, 0, len(s.Requests))
	var rules, wantCases, wantRequests []string
	for i := range s.Cases {
		cases = append(cases, s.Cases[i].Name)
	}
	for i := range s.Requests {
		requests = append(requests, s.Requests[i].Name)
	}
	for _, r := range s.Rules {
		if r.Name == "" || len(r.Decisions)+len(r.Requests) == 0 {
			return fmt.Errorf("rule %q has no example", r.Name)
		}
		rules = append(rules, r.Name)
		wantCases, wantRequests = append(wantCases, r.Decisions...), append(wantRequests, r.Requests...)
	}
	return errors.Join(sameNames("rule", rules, slices.Compact(sorted(rules))),
		sameNames("case", cases, wantCases), sameNames("request", requests, wantRequests))
}

// sameNames reports an example that is repeated, that no rule asks for or that a
// rule asks for in vain.
func sameNames(what string, got, want []string) error {
	got, want = sorted(got), sorted(want)
	for i := 1; i < len(got); i++ {
		if got[i] == got[i-1] {
			return fmt.Errorf("%s %q is repeated", what, got[i])
		}
	}
	for i := range max(len(got), len(want)) {
		switch {
		case i == len(got) || i < len(want) && got[i] > want[i]:
			return fmt.Errorf("%s %q is required and missing, or listed twice", what, want[i])
		case i == len(want) || got[i] < want[i]:
			return fmt.Errorf("%s %q belongs to no rule", what, got[i])
		}
	}
	return nil
}

func (s *Set) validateCase(c *Case) error {
	if c.Name == "" || c.Rule == "" || len(c.Issues) == 0 || len(c.Events) == 0 || len(c.Checks) == 0 {
		return errors.New("name, rule, issues, events and checks are required")
	}
	next := 0
	l, err := s.newLog(c.Hosts)
	if err != nil {
		return err
	}
	for i := range c.Checks {
		check := &c.Checks[i]
		if i > 0 && check.At.Before(c.Checks[i-1].At) {
			return errors.New("checks are out of order")
		}
		for ; next < len(c.Events) && !c.Events[next].At.After(check.At); next++ {
			if err := l.apply(&c.Events[next]); err != nil {
				return fmt.Errorf("event %d: %w", next, err)
			}
		}
		if err := l.check(check); err != nil {
			return fmt.Errorf("check %d: %w", i, err)
		}
	}
	if next != len(c.Events) {
		return errors.New("an event is later than the last check")
	}
	return nil
}

// check compares all that the example says about a host with the rules.
func (l *log) check(c *Check) error {
	h := l.hosts[c.Host]
	if h == nil {
		return fmt.Errorf("no host %q at this time", c.Host)
	}
	role, err := l.role(h, c.At)
	if err != nil {
		return err
	}
	want := Check{
		At: c.At, Host: c.Host, Identity: l.identity(h, c.At), Decisions: make([]DecisionState, 0), Role: role,
		MDNSServices: h.services(c.At),
	}
	history := l.history(h)
	for i := range history {
		e := &history[i]
		want.Decisions = append(want.Decisions, DecisionState{e.ID, e.Action, e.State, e.Reason})
	}
	return same(c, &want)
}

// same compares two values as JSON.
func same(got, want any) error {
	var text [2]string
	for i, v := range []any{got, want} {
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		var plain any
		if err := json.Unmarshal(data, &plain); err != nil {
			return err
		}
		if data, err = json.MarshalIndent(plain, "", " "); err != nil {
			return err
		}
		text[i] = string(data)
	}
	if text[0] == text[1] {
		return nil
	}
	a, b := strings.Split(text[0], "\n"), strings.Split(text[1], "\n")
	i := 0
	for i < min(len(a), len(b))-1 && a[i] == b[i] {
		i++
	}
	return fmt.Errorf("differs from the rules: %s, want %s", strings.TrimSpace(a[i]), strings.TrimSpace(b[i]))
}

func (s *Set) validateRequest(r *Request) error {
	if r.Name == "" || r.Rule == "" || r.Host == "" || r.Now.IsZero() {
		return errors.New("name, rule, host and now are required")
	}
	if !oneOf(r.Auth.Credential, noCredential, "session", "api_key") ||
		r.Auth.Role != "" && (r.Auth.Credential != "session" || !auth.IsSessionRole(r.Auth.Role)) {
		return errors.New("only a session has a role, which is admin, operator or readonly")
	}
	if !oneOf(r.Unavailable, "", "catalog", "repository") {
		return errors.New("only the catalog or the repository can be unavailable")
	}
	l, err := s.newLog(r.Hosts)
	if err != nil {
		return err
	}
	for i := range r.Events {
		if err := l.apply(&r.Events[i]); err != nil {
			return fmt.Errorf("event %d: %w", i, err)
		}
	}
	if r.Now.Before(l.last) {
		return errors.New("an event is later than the request")
	}
	before := len(l.decisions)
	body, refusal, err := l.respond(r)
	if err != nil {
		return err
	}
	status := http.StatusOK
	if refusal != nil {
		status = refusal.status
	}
	if r.Response.Status != status {
		return fmt.Errorf("status is %d, want %d (%v)", r.Response.Status, status, refusal)
	}
	if (len(l.decisions) > before) != (r.NewDecisionID != "") {
		return errors.New("a stored decision, and nothing else, has a new ID")
	}
	if refusal != nil {
		if body, err = refusal.body(r); err != nil {
			return err
		}
	}
	return same(r.Response.Body, body)
}

// refusal is an answer other than 200. title and reason are the texts of the
// error only if the title is not the usual one of the status.
type refusal struct {
	status        int
	title, reason string
	current       []string // live decisions, for a supersedes list that does not match
}

func refuse(status int, reason string) *refusal { return &refusal{status: status, reason: reason} }

func (f *refusal) Error() string { return f.reason }

// body is what the server sends. The request ID is free, and so is the message of
// a handler. The authentication middleware has its own texts.
func (f *refusal) body(r *Request) (any, error) {
	var got ConflictBody
	if err := json.Unmarshal(r.Response.Body, &got); err != nil {
		return nil, err
	}
	if got.Message == "" || got.RequestID == "" {
		return nil, errors.New("an error has a message and a request ID")
	}
	want := ErrorBody{http.StatusText(f.status), got.Message, r.Now, got.RequestID}
	if f.title != "" {
		want.Error, want.Message = f.title, f.reason
	}
	if f.current != nil {
		return ConflictBody{want, f.current}, nil
	}
	return want, nil
}

// respond works out the answer to a request. The error is a mistake in the
// example, such as a method outside the contract, whatever answer it expects.
func (l *log) respond(r *Request) (any, *refusal, error) {
	h, call := l.hosts[r.Host], r.Method+" "+r.Path
	if !oneOf(call, "GET "+hostPath, "GET "+decisionsPath, "POST "+decisionsPath, "PUT "+osPath) {
		return nil, nil, errors.New(call + " is not part of the contract")
	}
	switch {
	case r.Auth.Enabled && r.Auth.Credential == noCredential:
		return nil, &refusal{status: http.StatusUnauthorized, title: "Authentication required",
			reason: "Provide API key in X-API-Key header or Authorization: Bearer <key>"}, nil
	case r.Auth.Enabled && r.Auth.Role != "" &&
		!auth.RoleAllows(r.Auth.Role, r.Method, strings.TrimPrefix(r.Path, apiPrefix)):
		return nil, &refusal{status: http.StatusForbidden, title: "Your role does not allow this action",
			reason: "Signed in as " + r.Auth.Role}, nil
	case h == nil:
		return nil, refuse(http.StatusNotFound, "no such host"), nil
	case r.Unavailable != "":
		return nil, refuse(http.StatusServiceUnavailable, r.Unavailable+" is not available"), nil
	}
	if call == "GET "+decisionsPath {
		page, err := l.page(h, r.Query)
		if err != nil {
			return nil, refuse(http.StatusBadRequest, err.Error()), nil
		}
		return page, nil, nil
	}
	var refused *refusal
	if err := l.write(h, r); errors.As(err, &refused) {
		return nil, refused, nil
	} else if err != nil {
		return nil, nil, err
	}
	return HostBody{h.ID, l.identity(h, r.Now)}, nil, nil
}

// write applies the body of a request that has one.
func (l *log) write(h *hostState, r *Request) error {
	switch r.Method {
	case http.MethodPost:
		d, err := l.set.parseDecision(r.Body)
		if err != nil {
			return refuse(http.StatusBadRequest, err.Error())
		}
		return l.record(&logged{Decision: *d, id: r.NewDecisionID, host: h.ID, at: r.Now})
	case http.MethodPut:
		var body OS
		if err := decode(r.Body, &body); err != nil {
			return refuse(http.StatusBadRequest, err.Error())
		}
		return l.setOS(h, r.NewDecisionID, &body, r.Now)
	}
	return nil
}

// page returns the part of the history that the query asks for, with the limits
// of the other lists.
func (l *log) page(h *hostState, query string) (*HistoryBody, error) {
	values, err := url.ParseQuery(query)
	if err != nil {
		return nil, err
	}
	number := func(key string, standard int) int {
		n, bad := strconv.Atoi(values.Get(key))
		switch {
		case values.Get(key) == "" || n == 0 && bad == nil:
			return standard
		case bad != nil || n < 0:
			err = fmt.Errorf("bad %s", key)
		}
		return n
	}
	page, size := number("page", 1), min(number("page_size", pageSize), maxPageSize)
	if err != nil {
		return nil, err
	}
	all := l.history(h)
	from := len(all)
	if page-1 <= len(all)/size { // before it can overflow
		from = min((page-1)*size, len(all))
	}
	return &HistoryBody{
		all[from:min(from+size, len(all))], Pagination{page, size, len(all), (len(all) + size - 1) / size},
	}, nil
}

// parseDecision returns an error for a body that the server answers with 400.
func (s *Set) parseDecision(body []byte) (*Decision, error) {
	var d Decision
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&d); err != nil {
		return nil, err
	}
	if !errors.Is(decoder.Decode(new(any)), io.EOF) {
		return nil, errors.New("more than one JSON value")
	}
	return s.normalize(d)
}

var hostName = regexp.MustCompile(
	`^([A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?\.)*[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?\.?$`)

// normalize checks a decision and brings its scope into the one form that all
// comparisons and responses use.
func (s *Set) normalize(d Decision) (*Decision, error) {
	if d.Supersedes == nil {
		return nil, errors.New("supersedes is required")
	}
	if ids := sorted(d.Supersedes); len(slices.Compact(ids)) != len(d.Supersedes) {
		return nil, errors.New("supersedes names a decision twice")
	}
	details := d.Version != "" || d.Edition != "" || d.Build != ""
	targets := 0
	if d.ProductID != nil {
		targets++
	}
	if d.Label != nil {
		targets++
	}
	switch d.Action {
	case revokeAction:
		if len(d.Supersedes) == 0 || d.Kind != "" || d.Scope != nil || targets != 0 || details {
			return nil, errors.New("revoke takes only the decisions it undoes")
		}
		return &d, nil
	case selectAction, rejectAction:
		if targets != 1 {
			return nil, errors.New("one of product_id and label is required")
		}
	case unknown:
		if targets != 0 || d.Kind != hardware {
			return nil, errors.New("unknown answers the hardware question, without a target")
		}
	default:
		return nil, fmt.Errorf("unknown action %q", d.Action)
	}
	if d.Scope == nil {
		return nil, errors.New("scope is required")
	}
	if name := d.Scope.VirtualHost; name != "" && !hostName.MatchString(name) {
		return nil, fmt.Errorf("virtual host %q is no DNS name", name)
	}
	scope := d.Scope.canonical()
	d.Scope = &scope
	if err := validateScope(d.Kind, scope); err != nil {
		return nil, err
	}
	if d.Kind == osKind && d.Action == selectAction {
		return nil, errors.New("an OS is pinned with PUT /hosts/{id}/os")
	}
	if details && (d.Kind != software || d.Action != selectAction) {
		return nil, errors.New("only a software choice has a version, edition or build")
	}
	return &d, s.validateTarget(&d)
}

func (s *Set) validateTarget(d *Decision) error {
	if d.ProductID != nil {
		if p, ok := s.Products[*d.ProductID]; !ok || p.Kind != d.Kind {
			return fmt.Errorf("no %s product %q", d.Kind, *d.ProductID)
		}
	}
	if d.Label != nil {
		if strings.TrimSpace(*d.Label) == "" || utf8.RuneCountInString(*d.Label) > maxLabel ||
			strings.ContainsFunc(*d.Label, unicode.IsControl) {
			return errors.New("a label has 1 to 120 characters and no control characters")
		}
	}
	return nil
}

func validateScope(kind string, scope Scope) error {
	switch {
	case !oneOf(kind, hardware, osKind, software):
		return fmt.Errorf("unknown kind %q", kind)
	case kind != software && scope != Scope{Type: hostScope}:
		return fmt.Errorf("%s belongs to the host", kind)
	case kind == software && (scope.Type != endpointScope || !documentation(scope.Address) || !scope.listener()):
		return errors.New("software belongs to an endpoint")
	}
	return nil
}

// listener reports whether the scope names a port that can exist.
func (s *Scope) listener() bool {
	return oneOf(s.Transport, "tcp", "udp") && s.Port > 0 && s.Port <= maxPort
}

func (l *log) validateReport(e *Event) error {
	if e.ObservedAt == nil || e.ObservedAt.After(e.At) || e.Source == "" || e.Source == operator {
		return errors.New("observe needs a source and a time that is not later than the event")
	}
	if e.Label == "" && (e.Kind != osKind || e.Strength != "observed" || e.Family == "") {
		return errors.New("observe needs a label, or the family of an observed OS")
	}
	if !oneOf(e.Strength, "observed", "reported", "hint", private) ||
		!oneOf(e.Kind, hardware, osKind, software) {
		return errors.New("observe has a bad strength or kind")
	}
	if p, ok := l.set.Products[e.ProductID]; e.ProductID != "" && (!ok || p.Kind != e.Kind || p.Name != e.Label) {
		return fmt.Errorf("%q is not the %s product %q", e.ProductID, e.Kind, e.Label)
	}
	if scope := e.endpoint(); (e.Kind == software || e.Port != 0 || e.Transport != "") && !scope.listener() {
		return errors.New("bad endpoint, which software always needs")
	}
	if e.Strength == "reported" && (e.Kind != hardware || e.ProductID != "") {
		return errors.New("only unmapped hardware models can be reported as text")
	}
	if e.Source == "mac-vendor" && (e.Kind != hardware || e.Strength != "hint") {
		return errors.New("an adapter vendor can only point to hardware")
	}
	return nil
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func oneOf(value string, allowed ...string) bool { return slices.Contains(allowed, value) }

func sorted(values []string) []string { return slices.Sorted(slices.Values(values)) }

// documentation reports whether address is in a range reserved for examples.
func documentation(address string) bool {
	ip, err := netip.ParseAddr(address)
	return err == nil && slices.ContainsFunc([]netip.Prefix{
		netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("2001:db8::/32"),
	}, func(p netip.Prefix) bool { return p.Contains(ip) })
}
