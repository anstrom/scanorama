package evidencerules

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"time"

	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

// outranks orders the owners of definitions: reviewed, administrator, private.
func (s Source) outranks(other Source) bool {
	order := []Source{SourceBundled, SourceAdministrator, SourcePrivate}
	return slices.Index(order, s) < slices.Index(order, other)
}

// Evidence is one observed value that a rule matched. The value is device text
// for local inspection and isn't part of a response.
type Evidence struct {
	ObservationID string           `json:"observation_id" validate:"required"`
	Subject       identity.Subject `json:"subject" validate:"required"` // as observed
	ObservedAt    time.Time        `json:"observed_at" validate:"required"`
	ReportedBy    string           `json:"reported_by" validate:"required"`
	Signal        Signal           `json:"signal" validate:"required"`
	// Shared evidence also belongs to a platform or a generic rule.
	Shared bool `json:"shared,omitempty"`
	// Supporting evidence never identifies a product, such as an open port, or for
	// software anything that describes the whole host.
	Supporting bool   `json:"supporting,omitempty"`
	Value      string `json:"-"`
}

func (e *Evidence) identifies() bool { return !e.Shared && !e.Supporting }

// Match suggests one product, or names a candidate. It is never an accepted
// identity.
type Match struct {
	ProductID string              `json:"product_id" validate:"required"`
	Label     string              `json:"label" validate:"required"`
	Kind      productcatalog.Kind `json:"kind" validate:"required"`
	Source    Source              `json:"source" validate:"required"`
	RuleID    string              `json:"rule_id" validate:"required"` // local entry or bundled product
	// Subject is the host for hardware and an OS, and the observed endpoint for
	// software.
	Subject    identity.Subject `json:"subject" validate:"required"`
	ModelTable bool             `json:"-"`
	Evidence   []Evidence       `json:"evidence" validate:"required"`
}

func (m *Match) identified() bool {
	return slices.ContainsFunc(m.Evidence, func(e Evidence) bool { return e.identifies() })
}

// ObservedAt is when the newest evidence that identifies the product was
// collected.
func (m *Match) ObservedAt() time.Time {
	var newest time.Time
	for i := range m.Evidence {
		if e := &m.Evidence[i]; e.identifies() && e.ObservedAt.After(newest) {
			newest = e.ObservedAt
		}
	}
	return newest
}

// SharedMatch is evidence of a platform or a generic rule.
type SharedMatch struct {
	Shared
	Evidence []Evidence `json:"evidence" validate:"required"`
}

// Result holds what the rules make of one host's observations.
type Result struct {
	Matches []Match `json:"matches"`
	// Candidates have shared or supporting evidence only, however much of it, so
	// their rules suggest nothing. Another rule can still match the product.
	Candidates []Match       `json:"candidates"`
	Shared     []SharedMatch `json:"shared"`

	parents map[string]string
}

// observedValue is one value of an observation.
type observedValue struct {
	Evidence
	subject        identity.Subject // in the form for comparisons
	raw            string           // see Observation.RawBanner
	cut            bool             // see Observation.Cut
	privateAdapter bool
	sharedBy       Source // the highest owner of a platform or generic rule that matches it
}

// Evaluate matches each observation on its own. All of them must belong to one
// host. An observation that puts a signal in the wrong place is an error.
func (c *Catalog) Evaluate(observations []Observation) (Result, error) {
	return c.EvaluateContext(context.Background(), observations)
}

// EvaluateContext also stops within a host, including when a single rule
// has to compare thousands of values.
func (c *Catalog) EvaluateContext(ctx context.Context, observations []Observation) (Result, error) {
	result := Result{Matches: []Match{}, Candidates: []Match{}, Shared: []SharedMatch{}}
	size, err := validateObservations(ctx, observations)
	if err != nil {
		return result, err
	}
	values := make([]observedValue, 0, size)
	for i := range observations {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		values = observations[i].appendValues(values)
	}
	for i := range c.definitions {
		if def := &c.definitions[i]; def.shared != nil {
			if err := result.addShared(ctx, def, values); err != nil {
				return Result{}, err
			}
		}
	}
	for i := range c.definitions {
		def := &c.definitions[i]
		var err error
		switch {
		case def.table != nil:
			err = c.addTableMatches(ctx, &result, def, values)
		case def.productID != "":
			product := c.products[def.productID].Product
			err = result.addProduct(ctx, def, &product, values)
		}
		if err != nil {
			return Result{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	slices.SortFunc(result.Matches, compareMatches)
	slices.SortFunc(result.Candidates, compareMatches)
	result.parents = c.parentsOf(result.Matches)
	return result, nil
}

// appendValues writes directly into the host's buffer. Only deduplicate
// within this observation, even when another one has identical text.
func (o *Observation) appendValues(values []observedValue) []observedValue {
	start := len(values)
	subject := o.Subject.Key()
	add := func(signal Signal, value string) {
		if value == "" || slices.ContainsFunc(values[start:], func(v observedValue) bool {
			return v.Signal == signal && v.Value == value
		}) {
			return
		}
		observed := observedValue{subject: subject, cut: slices.Contains(o.Cut, signal), Evidence: Evidence{
			ObservationID: o.ID, Subject: o.Subject, ObservedAt: o.ObservedAt, ReportedBy: o.Source,
			Signal: signal, Supporting: signalPolicies[signal].supporting, Value: value,
		}}
		observed.privateAdapter = o.PrivateAdapter
		if signal == SignalServiceBanner {
			observed.raw = normalizedValue(signal, o.RawBanner)
		}
		values = append(values, observed)
	}
	for _, signal := range slices.Sorted(maps.Keys(o.Signals)) {
		for _, raw := range o.Signals[signal] {
			add(signal, normalizedValue(signal, raw))
		}
	}
	return values
}

const cancelInterval = 64

func (r *Result) addShared(ctx context.Context, def *definition, values []observedValue) error {
	var evidence []Evidence
	for i := range values {
		if i%cancelInterval == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		v := &values[i]
		if !def.matches(v, v.Value) && !def.matches(v, v.raw) {
			continue
		}
		if v.sharedBy == "" || def.source.outranks(v.sharedBy) {
			v.sharedBy = def.source
		}
		evidence = append(evidence, v.Evidence)
	}
	if len(evidence) > 0 {
		match := SharedMatch{Shared: *def.shared, Evidence: evidence}
		match.Products = append([]string{}, match.Products...)
		r.Shared = append(r.Shared, match)
	}
	return nil
}

// addProduct groups the evidence of one definition: by host for hardware and an
// OS, and by endpoint for software.
func (r *Result) addProduct(
	ctx context.Context, def *definition, product *productcatalog.Product, values []observedValue,
) error {
	var groups []Match
	for i := range values {
		if i%cancelInterval == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		v := &values[i]
		if !def.matches(v, v.Value) {
			continue
		}
		evidence, subject := v.Evidence, identity.Subject{Scope: v.subject.Scope, HostID: v.subject.HostID}
		// A platform cannot take a suggestion away from a higher layer.
		evidence.Shared = v.sharedBy != "" && !def.source.outranks(v.sharedBy)
		if product.Kind == productcatalog.Software {
			subject = v.subject
			// The host as a whole does not say where the software runs.
			evidence.Supporting = evidence.Supporting || subject.Port == 0
		}
		index := slices.IndexFunc(groups, func(m Match) bool { return m.Subject == subject })
		if index < 0 {
			index = len(groups)
			groups = append(groups, Match{
				ProductID: product.ID, Label: product.Name, Kind: product.Kind,
				Source: def.source, RuleID: def.id, Subject: subject,
			})
		}
		groups[index].Evidence = append(groups[index].Evidence, evidence)
	}
	groups = shareHostEvidence(groups)
	identified := slices.DeleteFunc(slices.Clone(groups), func(m Match) bool { return !m.identified() })
	if len(identified) > 0 {
		r.Matches = append(r.Matches, identified...)
		return nil
	}
	r.Candidates = append(r.Candidates, groups...)
	return nil
}

// shareHostEvidence lists what the host says about software with every endpoint
// of that software.
func shareHostEvidence(groups []Match) []Match {
	host := slices.IndexFunc(groups, func(m Match) bool { return m.Subject.Port == 0 })
	if host < 0 || len(groups) == 1 {
		return groups
	}
	evidence := groups[host].Evidence
	groups = slices.Delete(groups, host, host+1)
	for i := range groups {
		groups[i].Evidence = append(groups[i].Evidence, evidence...)
	}
	return groups
}

func (c *Catalog) parentsOf(matches []Match) map[string]string {
	parents := make(map[string]string)
	for i := range matches {
		id := matches[i].ProductID
		for parent := c.products[id].Product.Relations.Parent; parent != "" && parents[id] == ""; {
			parents[id] = parent
			id, parent = parent, c.products[parent].Product.Relations.Parent
		}
	}
	return parents
}

func compareMatches(a, b Match) int {
	s, t := &a.Subject, &b.Subject
	return cmp.Or(cmp.Compare(a.Kind, b.Kind),
		cmp.Compare(s.Address, t.Address), cmp.Compare(s.Transport, t.Transport), cmp.Compare(s.Port, t.Port),
		cmp.Compare(s.VirtualHost, t.VirtualHost),
		cmp.Compare(a.ProductID, b.ProductID), cmp.Compare(a.Source, b.Source), cmp.Compare(a.RuleID, b.RuleID))
}

// AnswerState is what a set of matches says about one subject. There is no
// accepted state.
type AnswerState string

const (
	AnswerSuggested   AnswerState = "suggested"
	AnswerConflicting AnswerState = "conflicting"
)

// Answer is what the evidence rules alone suggest for one subject. Structured
// observations and operator decisions take precedence over it.
type Answer struct {
	Kind    productcatalog.Kind `json:"kind" validate:"required"`
	Subject identity.Subject    `json:"subject" validate:"required"`
	State   AnswerState         `json:"state" validate:"required"`
	// Matches has the strongest matches only. They name one product unless the
	// answer is conflicting.
	Matches []Match `json:"matches" validate:"required"`
}

// ProductID is the suggested product, or "" for a conflicting answer.
func (a *Answer) ProductID() string {
	if a.State != AnswerSuggested || len(a.Matches) == 0 {
		return ""
	}
	return a.Matches[0].ProductID
}

// Answers applies the precedence of the operator decision contract (#2171) to the
// matches: hints before local rules, a model before its family, and no
// suggestion when equally strong matches differ. Hardware and OS have one answer
// for the host. Software has one per product and endpoint, so it never conflicts.
func (r *Result) Answers() []Answer {
	answers := make([]Answer, 0)
	for i := range r.Matches {
		match := &r.Matches[i]
		// The matches are sorted, so those of one answer follow each other.
		last := len(answers) - 1
		if last < 0 || answers[last].Kind != match.Kind || answers[last].Subject != match.Subject ||
			match.Kind == productcatalog.Software && r.Matches[i-1].ProductID != match.ProductID {
			answers = append(answers, Answer{Kind: match.Kind, Subject: match.Subject})
			last++
		}
		answers[last].Matches = append(answers[last].Matches, *match)
	}
	for i := range answers {
		answers[i].resolve(r.parents)
	}
	return answers
}

func (a *Answer) resolve(parents map[string]string) {
	// Local rules are never reviewed, so an administrator rule suggests as weakly
	// as a private one.
	if slices.ContainsFunc(a.Matches, func(m Match) bool { return m.Source == SourceBundled }) {
		a.Matches = slices.DeleteFunc(a.Matches, func(m Match) bool { return m.Source != SourceBundled })
	}
	families := make(map[string]bool)
	for i := range a.Matches {
		for parent := parents[a.Matches[i].ProductID]; parent != ""; parent = parents[parent] {
			families[parent] = true
		}
	}
	a.Matches = slices.DeleteFunc(a.Matches, func(m Match) bool { return families[m.ProductID] })
	a.State = AnswerSuggested
	for i := range a.Matches {
		if a.Matches[i].ProductID != a.Matches[0].ProductID {
			a.State = AnswerConflicting
		}
	}
}

// PlatformProduct is a product and the platform that it is known to use.
// PlatformSource owns that link: a private platform can name a bundled product,
// which does not make the link reviewed.
type PlatformProduct struct {
	ProductEntry
	PlatformID     string `json:"platform_id" validate:"required"`
	PlatformSource Source `json:"platform_source" validate:"required"`
}

// PlatformProducts lists the products known to use a matched platform while no
// hardware is suggested. They carry no evidence of their own. Either side can
// name the other. If several links name a product, the one of the highest layer
// counts.
func (c *Catalog) PlatformProducts(result *Result) []PlatformProduct {
	products := make([]PlatformProduct, 0)
	if slices.ContainsFunc(result.Matches, func(m Match) bool { return m.Kind == productcatalog.Hardware }) {
		return products
	}
	add := func(id, platform string, source Source) {
		entry, ok := c.Product(id)
		if !ok || entry.OverriddenBy != "" {
			return
		}
		link := PlatformProduct{ProductEntry: entry, PlatformID: platform, PlatformSource: source}
		index := slices.IndexFunc(products, func(p PlatformProduct) bool { return p.Product.ID == id })
		switch {
		case index < 0:
			products = append(products, link)
		case source.outranks(products[index].PlatformSource):
			products[index] = link
		}
	}
	for i := range result.Shared {
		platform := &result.Shared[i]
		for _, id := range platform.Products {
			add(id, platform.ID, platform.Source)
		}
		for j := range c.definitions {
			if def := &c.definitions[j]; slices.Contains(def.platforms, platform.ID) {
				add(def.productID, platform.ID, def.source)
			}
		}
	}
	return products
}
