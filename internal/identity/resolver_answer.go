package identity

import (
	"cmp"
	"slices"
	"time"

	"github.com/anstrom/scanorama/internal/lifecycle"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

// answered is an answer with the release details of its subject.
type answered struct {
	Answer
	release    Release
	stated     []string
	assessment lifecycle.Result
}

func (a *answered) os() OSAnswer {
	return OSAnswer{
		Answer: a.Answer, Family: nullable(a.release.Family), Version: nullable(a.release.Version), Stated: a.stated,
	}
}

func (a *answered) software() SoftwareAnswer {
	return SoftwareAnswer{
		Answer: a.Answer, Version: nullable(a.release.Version), Edition: nullable(a.release.Edition),
		Build: nullable(a.release.Build), Stated: a.stated,
	}
}

// answer applies the precedence of the contract: the operator's decision first,
// then observations that agree, and suggestions from what is left.
func (v *view) answer(s subject) *answered {
	k := v.known(s)
	a := &answered{
		Answer: Answer{
			State: AnswerUnidentified, Scope: s.scope, Support: SupportNotAssessed, SuggestionState: SuggestionsEmpty,
			DecisionIDs: make([]string, 0), Choices: make([]Choice, 0), Suggestions: make([]Suggestion, 0),
			Rejected: make([]Rejection, 0),
		},
		stated: make([]string, 0),
	}
	rejected := make([]Target, 0, len(k.rejections))
	for _, d := range k.rejections {
		rejected = append(rejected, d.Target)
		label := v.Products.Label(d.Kind, d.Target)
		a.Rejected = append(a.Rejected, Rejection{nullable(d.Target.ProductID), label, d.ID})
	}
	hidden := false
	for _, d := range k.answers {
		a.DecisionIDs = append(a.DecisionIDs, d.ID)
		hidden = hidden || d.Action != ActionSelect
	}
	switch {
	case len(k.answers) == 0:
	case k.disputed():
		a.State = AnswerDisputed
		for _, d := range k.answers {
			a.Choices = append(a.Choices, v.choice(d))
		}
	case hidden:
		a.State, a.Source = AnswerState(k.answers[0].Action), nullable(SourceOperator)
	default:
		v.acceptChoice(a, k)
	}
	if hidden {
		a.SuggestionState = SuggestionsHidden
		return a
	}
	v.addObserved(a, k, rejected)
	return a
}

// disputed reports whether live answers contradict each other or a rejection.
func (k *knowledge) disputed() bool {
	for i, d := range k.answers {
		rejects := func(r *OperatorDecision) bool { return r.Target.key() == d.Target.key() }
		if slices.ContainsFunc(k.answers[:i], d.contradicts) || slices.ContainsFunc(k.rejections, rejects) {
			return true
		}
	}
	return false
}

func (v *view) choice(d *OperatorDecision) Choice {
	c := Choice{
		State: AnswerState(d.Action), DecisionID: d.ID, ProductID: nullable(d.Target.ProductID),
		Label: nullable(v.Products.Label(d.Kind, d.Target)), Family: nullable(d.Release.Family),
		Version: nullable(d.Release.Version),
		Edition: nullable(d.Release.Edition), Build: nullable(d.Release.Build),
	}
	if d.Action == ActionSelect {
		c.State = AnswerAccepted
	}
	return c
}

// statement is what the operator said about a release, and when.
type statement struct {
	details
	at [len(detailNames)]time.Time
}

func (k *knowledge) stated() *statement {
	var s statement
	for _, d := range k.answers {
		for i, value := range d.Release.details() {
			if value != "" {
				s.details[i], s.at[i] = value, d.DecidedAt
			}
		}
	}
	return &s
}

// outdatedBy reports whether an observation contradicts an earlier statement.
func (s *statement) outdatedBy(r *Report) bool {
	for i, value := range r.Release.details() {
		if value != "" && s.details[i] != "" && value != s.details[i] && r.ObservedAt.After(s.at[i]) {
			return true
		}
	}
	return false
}

// acceptChoice fills in what the operator chose, in decisions that agree. A report
// of the same target can renew the evidence. An observation can add details that
// the operator left out, unless it contradicts a stated one. If it does and is
// newer than the statement, support needs a review.
func (v *view) acceptChoice(a *answered, k *knowledge) {
	target := k.answers[0].Target
	evidence := AnswerEvidence{
		ObservedAt: k.answers[len(k.answers)-1].DecidedAt, Source: string(SourceOperator),
	}
	stated := k.stated()
	chosen := nameOf(target, stated.release())
	var agreeing []*Report
	outdated := false
	for _, r := range k.reports {
		if nameOf(r.Target, r.Release) != chosen || v.renewsNothing(r) {
			continue
		}
		if r.ObservedAt.After(evidence.ObservedAt) {
			evidence.ObservedAt, evidence.Source = r.ObservedAt, r.shownSource()
		}
		if r.Strength != StrengthObserved || !v.fresh(r.ObservedAt) {
			continue
		}
		if !stated.contradicts(r.Release.details()) {
			agreeing = append(agreeing, r)
		}
		outdated = outdated || stated.outdatedBy(r)
	}
	observed := newestRelease(agreeing)
	complete := observed.details()
	for i, value := range stated.details {
		if value != "" {
			complete[i] = value
			a.stated = append(a.stated, detailNames[i])
		}
	}
	observed.Release = complete.release()
	v.accept(a, k.answers[0].Kind, target, SourceOperator, observed, evidence)
	if outdated && a.Support != SupportNotAssessed {
		a.Support = SupportNeedsReview
	}
}

// renewsNothing is true for a private rule that matches a catalog product, and for
// the guess from a company.
func (v *view) renewsNothing(r *Report) bool {
	p := v.Products.product(r.Kind, r.Target)
	return r.Strength == StrengthCompany || r.Strength == StrengthPrivate && p.Name != "" && !p.Private
}

// observedRelease is what the newest reports of a product say about its release.
type observedRelease struct {
	Release
	packageSource string
	// ambiguous means that they differ. What they differ in is empty, but support
	// can't be assessed as if nobody had reported it.
	ambiguous bool
}

// newestRelease takes the details of the newest reports, which come first. A
// detail in which reports of the same time differ stays empty.
func newestRelease(reports []*Report) observedRelease {
	var known details
	var differs [len(known)]bool
	var out observedRelease
	for _, r := range reports {
		if !r.ObservedAt.Equal(reports[0].ObservedAt) {
			break
		}
		for i, value := range r.Release.details() {
			differs[i] = differs[i] || value != "" && known[i] != "" && value != known[i]
			if known[i] == "" {
				known[i] = value
			}
		}
		out.ambiguous = out.ambiguous || r.PackageSource != "" && out.packageSource != "" &&
			r.PackageSource != out.packageSource
		out.packageSource = cmp.Or(out.packageSource, r.PackageSource)
	}
	for i := range known {
		if differs[i] {
			known[i], out.ambiguous = "", true
		}
	}
	out.Release = known.release()
	return out
}

// accept is the only place that assesses support.
func (v *view) accept(
	a *answered, kind productcatalog.Kind, target Target, source AnswerSource,
	release observedRelease, evidence AnswerEvidence,
) {
	evidence.State = EvidenceStale
	if v.fresh(evidence.ObservedAt) {
		evidence.State = EvidenceFresh
	}
	a.State, a.Source, a.Evidence, a.release = AnswerAccepted, nullable(source), &evidence, release.Release
	a.ProductID, a.Label = nullable(target.ProductID), nullable(v.Products.Label(kind, target))
	switch p := v.Products.product(kind, target); {
	case p.Name == "" || p.Private:
	case evidence.State == EvidenceStale:
		a.Support = SupportNeedsReview
	default:
		a.assessment = v.Assess(lifecycle.Input{
			Product: target.ProductID, Version: release.Version, Edition: release.Edition, Build: release.Build,
			PackageSource: release.packageSource, Ambiguous: release.ambiguous,
		})
		a.Support = SupportState(a.assessment.Status)
	}
}

// addObserved accepts what the observations agree on, if the operator has no
// answer, and suggests what the strongest of the other reports agree on. Reports
// that conflict end the search: weaker ones are not used in their place. The company
// behind a certificate is only for a host without any other answer.
func (v *view) addObserved(a *answered, k *knowledge, rejected []Target) {
	var chosen []Target
	for _, d := range k.answers {
		chosen = append(chosen, d.Target)
	}
	for _, strength := range []Strength{StrengthObserved, StrengthHint, StrengthPrivate, StrengthCompany} {
		if strength == StrengthCompany && a.State != AnswerUnidentified {
			return
		}
		found := v.unsettled(k.reports, strength, chosen, rejected)
		if len(found) == 0 {
			continue
		}
		newest := found[0]
		target := newest.Target
		if slices.ContainsFunc(found, newest.disagrees) {
			a.SuggestionState = SuggestionsConflicting
			return
		}
		evidence := AnswerEvidence{ObservedAt: newest.ObservedAt, Source: newest.shownSource()}
		if strength == StrengthObserved && a.State == AnswerUnidentified {
			v.accept(a, newest.Kind, target, SourceObserved, newestRelease(found), evidence)
			chosen = append(chosen, target)
			continue
		}
		evidence.State = EvidenceFresh
		if a.State == AnswerUnidentified {
			a.State = AnswerSuggested
		}
		a.SuggestionState = SuggestionsAvailable
		if strength == StrengthCompany {
			strength = StrengthHint
		}
		a.Suggestions = append(a.Suggestions, Suggestion{
			ProductID: nullable(target.ProductID), Label: v.Products.Label(newest.Kind, target),
			Source: strength, Evidence: evidence,
			Refines: a.State == AnswerAccepted && v.inFamily(newest.Kind, target, chosen[0]),
		})
		return
	}
}

// name is what a decision or a report names: a target or, without one, just the
// family of an OS.
type name struct {
	Target
	family string
}

func nameOf(t Target, r Release) name {
	if key := t.key(); key != (Target{}) {
		return name{Target: key}
	}
	return name{family: r.Family}
}

func (r *Report) disagrees(other *Report) bool {
	return nameOf(r.Target, r.Release) != nameOf(other.Target, other.Release)
}

// unsettled returns the fresh reports of a strength, without the chosen products,
// their families and rejected targets. A family agrees with its own models, so it
// is left out beside one. So is an OS family without a name beside an OS of it.
func (v *view) unsettled(reports []*Report, strength Strength, chosen, rejected []Target) []*Report {
	var found []*Report
	for _, r := range reports {
		is := func(t Target) bool { return t.key() == r.Target.key() }
		if r.Strength == strength && v.fresh(r.ObservedAt) && !slices.ContainsFunc(rejected, is) &&
			!slices.ContainsFunc(chosen, func(t Target) bool {
				return is(t) || is(Target{}) || v.inFamily(r.Kind, t, r.Target)
			}) {
			found = append(found, r)
		}
	}
	all := slices.Clone(found)
	return slices.DeleteFunc(found, func(r *Report) bool {
		return slices.ContainsFunc(all, func(other *Report) bool {
			nameless := r.Target.key() == (Target{}) && other.Target.key() != (Target{})
			return v.inFamily(r.Kind, other.Target, r.Target) ||
				nameless && !r.Release.details().contradicts(details{other.Release.Family})
		})
	})
}
