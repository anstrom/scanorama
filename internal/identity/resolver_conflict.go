package identity

import (
	"cmp"
	"slices"
	"strings"

	"github.com/anstrom/scanorama/internal/capability"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

// claims is in compareReports order. Keep the newest evidence per candidate
// and preserve that order on equal counts, including for the alternatives.
func (v *view) markConflict(
	a *answered, claims, all []*Report, strength Strength, chosen, rejected []Target,
) {
	a.SuggestionState = SuggestionsConflicting
	counts := make(map[name]int)
	var ranked []*Report
	for _, r := range claims {
		key := nameOf(r.Target, r.Release)
		if counts[key] != 0 || slices.ContainsFunc(chosen, func(t Target) bool { return t.key() == key.Target }) ||
			r.Strength == StrengthReported && !ValidReportedModel(r.Target.Label) {
			continue
		}
		counts[key] = v.sourceCount(r, all)
		ranked = append(ranked, r)
	}
	count := func(r *Report) int { return counts[nameOf(r.Target, r.Release)] }
	slices.SortStableFunc(ranked, func(x, y *Report) int { return cmp.Compare(count(y), count(x)) })
	if a.State == AnswerUnidentified && len(ranked) > 1 {
		var leaders []*Report
		for _, r := range ranked {
			if len(leaders) > 0 && count(r) < count(leaders[0]) {
				break
			}
			if !slices.ContainsFunc(ranked, func(other *Report) bool { return v.extendsName(other, r) }) {
				leaders = append(leaders, r)
			}
		}
		if family := v.commonFamily(leaders, rejected); family != nil {
			v.suggest(a, family, strength, chosen)
		} else if i := slices.Index(ranked, leaders[0]); i > 0 {
			copy(ranked[1:i+1], ranked[:i])
			ranked[0] = leaders[0]
		}
	}
	for _, r := range ranked {
		v.suggest(a, r, strength, chosen)
	}
}

func (v *view) sourceCount(candidate *Report, all []*Report) int {
	sources := make(map[string]bool)
	for _, r := range all {
		if !candidate.disagrees(r) || v.moreSpecific(candidate, r) || v.extendsName(candidate, r) {
			source := r.Source
			if r.Kind == productcatalog.Hardware && (capability.ReportsDeviceInformation(source) ||
				source == mdnsDeviceSource || source == mdnsServiceSource) {
				// These are the device repeating its own description.
				source = mdnsDeviceSource
			}
			sources[source] = true
		}
	}
	return len(sources)
}

// Use the closest eligible catalog ancestor shared by every leader. Its
// evidence is the newest report that names one of those models.
func (v *view) commonFamily(tied []*Report, rejected []Target) *Report {
	if len(tied) < 2 {
		return nil
	}
	first := tied[0]
	for p := v.Products.product(first.Kind, first.Target); p.Parent != ""; {
		family := Target{ProductID: p.Parent}
		p = v.Products.product(first.Kind, family)
		if p.Name == "" || p.Overridden || slices.ContainsFunc(rejected, func(t Target) bool {
			return t.key() == family
		}) {
			continue
		}
		if !slices.ContainsFunc(tied[1:], func(r *Report) bool {
			return !v.inFamily(r.Kind, r.Target, family)
		}) {
			guess := *first
			guess.Target = family
			return &guess
		}
	}
	return nil
}

// Prefer a longer hardware name for display only. Catalog siblings can be
// distinct products even when one name is a whole-word prefix of the other.
func (v *view) extendsName(model, base *Report) bool {
	if base.Kind != productcatalog.Hardware ||
		base.Strength == StrengthReported && !ValidReportedModel(base.Target.Label) {
		return false
	}
	specific := v.Products.product(model.Kind, model.Target)
	general := v.Products.product(base.Kind, base.Target)
	if model.Target.ProductID != "" && base.Target.ProductID != "" &&
		(specific.Parent == "" || specific.Parent != general.Parent) {
		return false
	}
	// Cast may omit the variant before the shared "Receiver" suffix.
	name := func(label string) string { return strings.TrimSuffix(strings.ToLower(label), " receiver") }
	long, short := name(cmp.Or(specific.Name, model.Target.Label)), name(cmp.Or(general.Name, base.Target.Label))
	return short != "" && strings.HasPrefix(long, short+" ")
}
