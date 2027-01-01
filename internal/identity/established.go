package identity

import (
	"strings"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

// Established contains only the facts available to automatic consumers.
// There is no route from a suggestion or a displayed choice to these fields.
type Established struct {
	Role             *devicetype.Result
	ModelAnswered    bool
	ModelUserDecided bool
	// HardwareManufacturer is a known maker for a physical candidate.
	HardwareManufacturer bool
	OS                   EstablishedOS
	// SoftwareDecisions are live software selections and rejections, sorted by ID.
	SoftwareDecisions []OperatorDecision
}

// KnownHardware returns whether the maker and the model are known. An
// appliance answer can name a maker alone, or with a type such as "Dishwasher".
// Once an operator accepts it only the label is left, where a digit tells a
// model. Every other answer names a product or a model, including one an
// operator entered without a catalog product.
func (r *Resolution) KnownHardware() (maker, model bool) {
	a := r.Identity.Hardware
	maker = r.Established.HardwareManufacturer
	if a.State != AnswerAccepted && a.State != AnswerReported {
		return maker, false
	}
	if a.Evidence != nil && a.Evidence.Appliance != nil {
		device := a.Evidence.Appliance
		return maker || device.Maker != "", device.Model != ""
	}
	if a.ProductID != nil || a.Label == nil {
		return maker, a.ProductID != nil
	}
	name, rest, _ := strings.Cut(strings.ToLower(*a.Label), " ")
	if _, appliance := applianceMakers[name]; appliance {
		return true, strings.ContainsAny(rest, "0123456789")
	}
	return maker, true
}

// EstablishedOS holds the applicable question even when there is no answer.
type EstablishedOS struct {
	Applicability          string
	Family, Label, Version *string
	Accuracy               *int
	Known                  bool
	fingerprint            *ObservedItem
	exact, direct, manual  bool
	hostReported           bool
}

func (a OSAnswer) establishedOS() EstablishedOS {
	out := EstablishedOS{Applicability: a.Applicability}
	if a.State == AnswerAccepted {
		out.Family, out.Label, out.Version = a.Family, a.Label, a.Version
		out.Accuracy, out.Known = a.ScanAccuracy(), true
		out.manual = a.Source != nil && *a.Source == SourceOperator
		if !out.manual && (a.Source == nil || *a.Source != SourceCatalog) {
			out.fingerprint, out.exact = a.NmapGuess, a.FingerprintAccepted
			out.direct = !a.listenerOS && a.Evidence != nil && a.Evidence.Source != NmapSource
			out.hostReported = a.hostReported
		}
	}
	return out
}

// Settled holds when the host itself said which OS it runs, or a user did, so
// a fingerprint could add nothing.
func (a EstablishedOS) Settled() bool { return a.manual || a.hostReported }

func (a *Answer) userDecided() bool {
	return len(a.DecisionIDs) > 0 || a.Source != nil && *a.Source == SourceOperator
}

func (find ProductLookup) modelAnswered(a *Answer) bool {
	// Disputed operator answers retain their IDs even without a single source.
	if a.userDecided() || a.State == AnswerReported {
		return true
	}
	if a.State != AnswerAccepted || a.ProductID == nil {
		return false
	}
	p := find.product(productcatalog.Hardware, Target{ProductID: *a.ProductID})
	return p.Model
}

// ApplyRoleEvidence is the final role input in phase E. Do not feed it
// back into the independent role used for applicability.
func (a EstablishedOS) ApplyRoleEvidence(s *devicetype.Signals) {
	s.OSFamily, s.OSName, s.OSManual = "", "", a.manual
	if a.Family != nil {
		s.OSFamily = *a.Family
	}
	if a.Label != nil {
		s.OSName = *a.Label
	}
	// Weight the fingerprint only by its own class and port evidence.
	// The selected report in the stored evidence can have come from SMB.
	s.OSMatches, s.OSDeviceClass, s.OSAccuracy = nil, "", 0
	s.OSReported, s.OSPortEvidence = false, devicetype.OSPortsNotRecorded
	if a.fingerprint != nil {
		s.OSPortEvidence = a.fingerprint.PortEvidence()
		if a.exact {
			g := a.fingerprint
			s.OSName, s.OSMatches = g.Name, g.MatchNames
			s.OSDeviceClass, s.OSAccuracy = g.DeviceClass, g.Accuracy
		}
	}
	if a.direct {
		s.OSReported = true
		s.OSPortEvidence = devicetype.OSPortsNotRecorded
	}
}
