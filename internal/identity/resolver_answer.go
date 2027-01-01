package identity

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/anstrom/scanorama/internal/lifecycle"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

// answered is an answer with the release details of its subject.
type answered struct {
	Answer
	portName             *nameHint
	reportedManufacturer string
	reportedCodeFamily   string
	release              Release
	stated               []string
	assessment           lifecycle.Result
	supportInput         *lifecycle.Input
	outdated             bool
	modelCodeMapped      bool
	listenerOS           bool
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
	// Reuse the completed answers when projecting the system and findings.
	if s.kind == productcatalog.OS && v.os != nil {
		return v.os
	}
	if s.kind == productcatalog.Hardware && v.hardware != nil {
		return v.hardware
	}
	return v.resolveAnswer(s)
}

func (v *view) resolveAnswer(s subject) *answered {
	k := v.known(s)
	a := &answered{
		Answer: Answer{
			State: AnswerUnidentified, Scope: s.scope, Support: SupportNotAssessed, SuggestionState: SuggestionsEmpty,
			DecisionIDs: make([]string, 0), Choices: make([]Choice, 0), Suggestions: make([]Suggestion, 0),
			Rejected: make([]Rejection, 0),
		},
		stated: make([]string, 0),
	}
	if v.host.ClusterAddress && s.kind != productcatalog.Software {
		return a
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
		hidden = hidden || d.Action == ActionUnknown
	}
	switch {
	case len(k.answers) == 0:
	case k.disputed():
		a.State = AnswerDisputed
		for _, d := range k.answers {
			a.Choices = append(a.Choices, v.choice(d))
		}
	case hidden:
		a.State, a.Source = AnswerUnknown, nullable(SourceOperator)
	default:
		v.acceptChoice(a, k)
	}
	if hidden {
		a.SuggestionState = SuggestionsHidden
		return a
	}
	v.addObserved(a, k, rejected)
	if k.canSuggestBrand(a) {
		v.addObserved(a, &knowledge{reports: k.brands}, rejected)
	}
	return a
}

func (k *knowledge) canSuggestBrand(a *answered) bool {
	return len(k.brands) > 0 && a.State == AnswerUnidentified && a.SuggestionState == SuggestionsEmpty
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
		State: AnswerUnknown, DecisionID: d.ID, ProductID: nullable(d.Target.ProductID),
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
			evidence = r.evidence()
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
	a.outdated = outdated
}

// renewsNothing is true for a private rule that matches a catalog product.
func (v *view) renewsNothing(r *Report) bool {
	p := v.Products.product(r.Kind, r.Target)
	return r.Strength == StrengthPrivate && p.Name != "" && !p.Private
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

// Only accepted bundled products can supply input to the final support assessment.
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
		a.supportInput = &lifecycle.Input{
			Product: target.ProductID, Version: release.Version, Edition: release.Edition, Build: release.Build,
			PackageSource: release.packageSource, Ambiguous: release.ambiguous,
		}
	}
}

func (v *view) assess(a *answered) {
	if a.supportInput == nil || v.Assess == nil {
		return
	}
	a.assessment = v.Assess(*a.supportInput)
	a.Support = SupportState(a.assessment.Status)
	if a.outdated {
		a.Support = SupportNeedsReview
	}
}

// addObserved considers one strength at a time. Compare all observed device
// claims before excluding a saved choice or hiding unsafe text.
func (v *view) addObserved(a *answered, k *knowledge, rejected []Target) {
	var chosen []Target
	for _, d := range k.answers {
		chosen = append(chosen, d.Target)
	}
	strengths := []Strength{StrengthObserved, strengthPortName, StrengthAdapterName, StrengthHint, StrengthPrivate}
	for _, strength := range strengths {
		if strength == StrengthObserved && len(chosen) > 0 && k.answers[0].Kind == productcatalog.Hardware {
			claims, all := v.unsettled(k.reports, strength, nil, rejected)
			if len(claims) > 1 && slices.ContainsFunc(claims, claims[0].disagrees) {
				v.markConflict(a, claims, all, strength, chosen, rejected)
				return
			}
		}
		if (strength == strengthPortName || strength == StrengthAdapterName) && a.State != AnswerUnidentified {
			continue
		}
		reports := v.modelTableReports(a, strength, k.reports, chosen)
		found, all := v.unsettled(reports, strength, chosen, rejected)
		if len(found) == 0 {
			continue
		}
		newest := found[0]
		if slices.ContainsFunc(found, newest.disagrees) {
			v.markConflict(a, found, all, strength, chosen, rejected)
			return
		}
		if newest.Strength == StrengthReported {
			a.addReported(newest)
			continue
		}
		if a.canAccept(strength) {
			a.portName = newest.portName
			a.modelCodeMapped = slices.ContainsFunc(found, mappedModelCode)
			a.reportedManufacturer = newest.ReportedManufacturer
			v.accept(a, newest.Kind, newest.Target, SourceObserved, newestRelease(found), newest.evidence())
			chosen = append(chosen, newest.Target)
			continue
		}
		newest, strength = v.modelCodeSuggestion(found, strength, k.reports, chosen, rejected)
		a.SuggestionState = SuggestionsAvailable
		v.suggest(a, newest, strength, chosen)
		return
	}
}

// Once bundled evidence establishes a product, a private table may refine
// that product. It cannot suggest a different model over the bundled answer.
func (v *view) modelTableReports(a *answered, strength Strength, reports []*Report, chosen []Target) []*Report {
	if strength != StrengthPrivate || a.State != AnswerAccepted || a.Source == nil || *a.Source != SourceObserved {
		return reports
	}
	hide := func(r *Report) bool {
		return r.LocalModelTable && (a.modelCodeMapped || !v.inFamily(r.Kind, r.Target, chosen[0]))
	}
	if slices.ContainsFunc(reports, hide) {
		return slices.DeleteFunc(slices.Clone(reports), hide)
	}
	return reports
}

// A bundled fallback says which family the code belongs to. A private table
// can refine that suggestion if the private rules agree on a model in it.
func (v *view) modelCodeSuggestion(
	hints []*Report, strength Strength, reports []*Report, chosen, rejected []Target,
) (*Report, Strength) {
	family := hints[0]
	if strength != StrengthHint || slices.ContainsFunc(hints, mappedModelCode) ||
		!slices.ContainsFunc(hints, func(r *Report) bool { return r.ModelCodeFallback }) {
		return family, strength
	}
	found, _ := v.unsettled(reports, StrengthPrivate, chosen, rejected)
	if len(found) > 0 && slices.ContainsFunc(found, func(r *Report) bool { return r.LocalModelTable }) &&
		v.inFamily(found[0].Kind, found[0].Target, family.Target) &&
		!slices.ContainsFunc(found, found[0].disagrees) {
		return found[0], StrengthPrivate
	}
	return family, strength
}

func mappedModelCode(r *Report) bool { return r.ModelCodeMapped }

func (a *answered) canAccept(strength Strength) bool {
	return a.State == AnswerUnidentified &&
		(strength == StrengthObserved || strength == strengthPortName || strength == StrengthAdapterName)
}

func (v *view) suggest(a *answered, r *Report, strength Strength, chosen []Target) {
	if strength == strengthPortName || strength == StrengthAdapterName {
		strength = StrengthHint
	}
	evidence := r.evidence()
	evidence.State = EvidenceFresh
	a.Suggestions = append(a.Suggestions, Suggestion{
		ProductID: nullable(r.Target.ProductID), Label: cmp.Or(v.Products.Label(r.Kind, r.Target), r.Release.Family),
		Source: strength, Evidence: evidence, Family: nullable(r.Release.Family),
		Refines: a.State == AnswerAccepted && v.inFamily(r.Kind, r.Target, chosen[0]),
	})
}

// Apply the display rules only after comparing all the device's claims.
func (a *answered) addReported(r *Report) {
	if a.State != AnswerUnidentified || !ValidReportedModel(r.Target.Label) {
		return
	}
	evidence := r.evidence()
	evidence.State = EvidenceFresh
	a.State, a.Label, a.Evidence = AnswerReported, nullable(r.Target.Label), &evidence
	a.reportedManufacturer = r.ReportedManufacturer
	if r.ReportedCodeFamily {
		a.reportedCodeFamily = r.ReportedFamily
	}
}

func (r *Report) evidence() AnswerEvidence {
	evidence := AnswerEvidence{
		ObservedAt: r.ObservedAt, Source: r.shownSource(), Appliance: r.Appliance, OpenPort: r.requiredOpenPort(),
	}
	if !r.AdapterSeen.IsZero() {
		evidence.AdapterObservedAt = &r.AdapterSeen
	}
	return evidence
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

func (v *view) sameModel(report, other *Report) bool {
	return report.AdvertisedCodeProduct == other.Target.ProductID ||
		strings.EqualFold(report.Target.Label, other.ReportedModel) ||
		strings.EqualFold(report.Target.Label, v.Products.product(other.Kind, other.Target).Name)
}

// unsettled returns eligible reports at one strength, both the most specific
// claims and the full set that can corroborate them.
func (v *view) unsettled(
	reports []*Report, strength Strength, chosen, rejected []Target,
) (found, all []*Report) {
	for _, r := range reports {
		is := func(t Target) bool { return t.key() == r.Target.key() }
		// An unmapped model can contradict a catalog match. Compare both
		// before accepting either, regardless of which was seen first.
		matches := r.Strength == strength || strength == StrengthObserved && r.Strength == StrengthReported
		if matches && v.fresh(r.ObservedAt) && !slices.ContainsFunc(rejected, is) &&
			!slices.ContainsFunc(chosen, func(t Target) bool {
				return is(t) || is(Target{}) || v.inFamily(r.Kind, t, r.Target)
			}) {
			found = append(found, r)
		}
	}
	all = slices.Clone(found)
	found = slices.DeleteFunc(found, func(r *Report) bool {
		return slices.ContainsFunc(all, func(other *Report) bool { return v.moreSpecific(other, r) })
	})
	return found, all
}

// A family supports each of its models without competing with them. A service
// may also spell out the catalog name behind a reviewed protocol code.
func (v *view) moreSpecific(model, r *Report) bool {
	if model == r || r.Strength == StrengthReported && !ValidReportedModel(r.Target.Label) {
		return false
	}
	if model.Strength == StrengthReported && model.ReportedFamily != "" && model.ReportedFamily == r.Target.ProductID {
		return ValidReportedModel(model.Target.Label)
	}
	if r.Strength == StrengthReported && model.Target.ProductID != "" {
		return v.sameModel(r, model)
	}
	nameless := r.Kind == productcatalog.OS && r.Target.key() == (Target{}) && model.Target.key() != (Target{})
	return v.inFamily(r.Kind, model.Target, r.Target) ||
		nameless && !r.Release.details().contradicts(details{model.Release.Family})
}
