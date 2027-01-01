package identity

import (
	"cmp"
	"slices"
	"time"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

// Date only choices that survived visibility, supersession and resolution.
func (v *view) choiceTime(ids []string) time.Time {
	var at time.Time
	if len(ids) == 0 {
		return at
	}
	for _, facts := range v.subjects {
		for _, d := range facts.answers {
			if slices.Contains(ids, d.ID) && d.DecidedAt.After(at) {
				at = d.DecidedAt
			}
		}
	}
	return at
}

// DeviceMember has answers, never raw observations. DeviceView is for
// presentation only. It cannot be used as ResolverInput or Established.
type DeviceMember struct {
	ID           string
	Result       *Resolution
	Type, Source string
	Confidence   int
	TypeAt       time.Time
}

type DeviceView struct {
	Hardware, OS, Role int
	Applicability      string
}

// DisplayOS keeps the chosen guess separate from OS applicability.
func (d DeviceView) DisplayOS(members []DeviceMember) OSAnswer {
	os := members[d.OS].Result.Identity.OS
	os.Applicability = d.Applicability
	return os
}

// Display leaves endpoint answers and the original resolutions untouched.
func (d DeviceView) Display(members []DeviceMember, local HostIdentity) HostIdentity {
	hw := members[d.Hardware].Result.Identity
	local.Hardware, local.Form = hw.Hardware, hw.Form

	// A raw scan fingerprint describes only the selected address.
	guess := local.OS.NmapGuess
	local.OS = d.DisplayOS(members)
	local.OS.NmapGuess = guess
	return local
}

type preference struct {
	rank       int
	at         time.Time
	confidence int
	id         string
}

func (p preference) beats(other preference) bool {
	return cmp.Or(cmp.Compare(p.rank, other.rank), p.at.Compare(other.at),
		cmp.Compare(p.confidence, other.confidence), cmp.Compare(other.id, p.id)) > 0
}

const (
	inferredRank = iota + 1
	reportedRank
	acceptedRank
	operatorRank
)

func (m DeviceMember) role() preference {
	p := preference{id: m.ID}
	switch {
	case devicetype.UserDecided(m.Source):
		p.rank, p.at = operatorRank, m.TypeAt
	case m.Type != "" && m.Type != string(devicetype.Unknown):
		p.rank, p.confidence = inferredRank, m.Confidence
	}
	return p
}

func (m DeviceMember) answer(os bool) preference {
	h := m.Result
	a, at := &h.Identity.Hardware, h.hardwareAt
	if os {
		a, at = &h.Identity.OS.Answer, h.osAt
	}
	p := preference{id: m.ID}
	switch {
	case a.Source != nil && *a.Source == SourceOperator:
		p.rank, p.at = operatorRank, at
	case os && a.Source != nil && *a.Source == SourceCatalog:
		p.rank = reportedRank
	case a.State == AnswerAccepted:
		p.rank = acceptedRank
	case !os && a.State == AnswerReported:
		p.rank = reportedRank
	case a.Shown != nil:
		p.rank = inferredRank
		if len(a.Suggestions) > 0 {
			s := a.Suggestions[0]
			order := []Strength{StrengthPrivate, StrengthHint, StrengthObserved, StrengthReported, StrengthDevice}
			p.confidence = slices.Index(order, s.Source) + 1
			p.at = s.Evidence.ObservedAt
		}
	}
	return p
}

// Use the displayed member's independently resolved type. Its stored
// inference may depend on an OS guess. Only fall back to another member
// when the displayed one has no independent role.
func independentDeviceType(members []DeviceMember, shown int) devicetype.Type {
	if m := members[shown]; devicetype.UserDecided(m.Source) {
		return devicetype.Type(m.Type)
	}
	var best preference
	var role devicetype.Type
	for i, m := range members {
		r := m.Result
		if r == nil || r.independentType == "" || r.independentType == devicetype.Unknown {
			continue
		}
		if i == shown {
			return r.independentType
		}
		p := preference{rank: inferredRank, confidence: r.independentConfidence, id: m.ID}
		if p.beats(best) {
			role, best = r.independentType, p
		}
	}
	return role
}

// refined moves from a product family to the best member that shows a model of
// it at the same rank, however old. Between two user choices only the time counts.
func (r *Resolver) refined(members []DeviceMember, shown int) int {
	family := members[shown].answer(false)
	if family.rank == operatorRank || r.Products == nil {
		return shown
	}
	best := shown
	for i, m := range members {
		if m.Result == nil || !r.refines(m, members[shown]) {
			continue
		}
		if p := m.answer(false); p.rank == family.rank && (best == shown || p.beats(members[best].answer(false))) {
			best = i
		}
	}
	if best == shown {
		return shown
	}
	return r.refined(members, best)
}

func (r *Resolver) refines(model, family DeviceMember) bool {
	return (&view{Resolver: r}).inFamily(productcatalog.Hardware, model.hardware(), family.hardware())
}

func (m DeviceMember) hardware() Target {
	shown := m.Result.Identity.Hardware.Shown
	if shown == nil || shown.Target == nil || shown.Target.ProductID == nil {
		return Target{}
	}
	return Target{ProductID: *shown.Target.ProductID}
}

// Device selects one complete answer per subject. Newest operator choice,
// then accepted, then reported. Prefer the higher confidence for inferred
// roles. The lowest host ID breaks ties. Never vote, combine support,
// reclassify or transfer software between endpoints.
func (r *Resolver) Device(members []DeviceMember) DeviceView {
	var out DeviceView
	for i, m := range members {
		if m.role().beats(members[out.Role].role()) {
			out.Role = i
		}
		if m.Result == nil {
			continue
		}
		if members[out.Hardware].Result == nil || m.answer(false).beats(members[out.Hardware].answer(false)) {
			out.Hardware = i
		}
		if members[out.OS].Result == nil || m.answer(true).beats(members[out.OS].answer(true)) {
			out.OS = i
		}
	}
	if len(members) > 0 && members[out.Hardware].Result != nil {
		out.Hardware = r.refined(members, out.Hardware)
		// A catalog answer belongs to the displayed hardware. A different
		// member may have a stale model or a superseded hardware decision.
		if src := members[out.OS].Result.Identity.OS.Source; src != nil && *src == SourceCatalog {
			out.OS = out.Hardware
		}
		hw := members[out.Hardware].Result.Identity
		facts := HostFacts{DeviceType: independentDeviceType(members, out.Role),
			Virtual: hw.Form.Hardware == devicetype.Virtual}
		v := view{Resolver: r, host: facts, hardware: &answered{Answer: hw.Hardware}}
		out.Applicability = v.osApplicability()
	}
	return out
}
