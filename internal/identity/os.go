package identity

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/anstrom/scanorama/internal/lifecycle"
	"github.com/anstrom/scanorama/internal/osfamily"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

const (
	signalOS       = "os"
	sourceHostOS   = "host-os"
	sourceOperator = "operator"
)

// OS is what an operator or a report says about an operating system. An empty
// field is not stated.
type OS struct{ Family, Name, Version string }

// CheckManualOSDecision checks a manual pin with an explicit supersedes list.
// As for PUT /os, names resolve in the bundled catalog. Confirmations require
// checking a detection under the host lock and go through PUT only.
func (c *Catalog) CheckManualOSDecision(d OperatorDecision) (CheckedDecision, error) {
	if d.Confirmed {
		return CheckedDecision{}, invalidDecision("confirm a detection through the OS endpoint")
	}
	name := strings.TrimSpace(d.Target.Label)
	if d.Target.ProductID == "" {
		d.Target = c.OSTarget(name)
	} else if p, ok := c.ProductInfo(d.Target.ProductID); ok {
		name = p.Name
	}
	pin, err := CheckOSPin(d, c.ProductInfo)
	if err != nil {
		return CheckedDecision{}, err
	}
	return CheckedDecision{decision: pin.Pin(), osName: name}, nil
}

// OSTarget is the catalog product that the name of an OS stands for, or else the
// name. It is empty for an OS known by its family alone. Pins and detections both use
// it, so that they compare equal.
func (c *Catalog) OSTarget(name string) Target {
	name = strings.TrimSpace(name)
	if name == "" {
		return Target{}
	}
	claims := c.Recognize(Observation{Evidence: []Evidence{{Signal: signalOS, Name: name}}})
	for i := range claims {
		if claims[i].Kind == string(productcatalog.OS) {
			return Target{ProductID: claims[i].Product}
		}
	}
	// Most systems have no rule. Two vendors can use the same name.
	var found []string
	is := func(other string) bool { return strings.EqualFold(name, strings.TrimSpace(other)) }
	for i := range c.products {
		p := &c.products[i]
		if p.Kind == productcatalog.OS && (is(p.Name) || slices.ContainsFunc(p.Aliases, is)) {
			found = append(found, p.ID)
		}
	}
	if len(found) == 1 {
		return Target{ProductID: found[0]}
	}
	return Target{Label: name}
}

// DetectedOS is Resolver.DetectedOS for the bundled products. It does not assess
// the support of the OS.
func (c *Catalog) DetectedOS(in *ResolverInput, at time.Time, window time.Duration) OSAnswer {
	r := Resolver{
		Products: c.ProductInfo, Window: window,
		Assess: func(lifecycle.Input) lifecycle.Result { return lifecycle.Result{} },
	}
	return r.DetectedOS(in, at)
}

// ShowsOS reports whether an answer is the OS that a client displayed. The client can
// show the catalog name of a product that the scan named by an alias.
func (c *Catalog) ShowsOS(answer *OSAnswer, seen OS) bool {
	text := func(s *string) string {
		if s == nil {
			return ""
		}
		return *s
	}
	target := Target{ProductID: text(answer.ProductID), Label: text(answer.Label)}
	return target.key() == c.OSTarget(seen.Name).key() && text(answer.Family) == osfamily.Canonical(seen.Family) &&
		text(answer.Version) == strings.TrimSpace(seen.Version)
}

// PinOS makes the OS that an operator set or confirmed the answer, also if it is
// no catalog product. Other systems that were observed become candidates, unless
// they still contradict each other.
func (c *Catalog) PinOS(current []Current, host Subject, pin OS) []Current {
	out := make([]Current, 0, len(current)+1)
	pinned := c.OSTarget(pin.Name).ProductID
	claims := c.Recognize(Observation{Source: sourceOperator, Subject: host,
		Evidence: []Evidence{{Signal: "manual", Name: pinned, Version: pin.Version}}})
	for i := range claims {
		claims[i].Automatic = accepted
		out = append(out, Current{Claim: claims[i], State: accepted})
	}
	others := make(map[string]bool)
	first := len(out)
	for i := range current {
		c := &current[i]
		if c.Kind == string(productcatalog.OS) {
			if pinned == c.Product {
				continue
			}
			if c.State == accepted || c.State == disputed {
				others[c.Product] = true
			}
		}
		out = append(out, *c)
	}
	for i := first; i < len(out); i++ {
		c := &out[i]
		if !others[c.Product] || c.Kind != string(productcatalog.OS) || len(others) > 1 {
			continue
		}
		if c.State == disputed {
			c.Reason = ""
		}
		c.State = candidate
	}
	return out
}

// reportsOS tells whether an observation says something about the OS of the host,
// if only that it could not be named. Earlier versions stored the OS that an
// operator set with a state, as if a scan had seen it.
func (o *Observation) reportsOS() bool {
	return o.Subject.Port == 0 && (o.Source != sourceHostOS || o.State == "") &&
		slices.ContainsFunc(o.Evidence, func(e Evidence) bool { return e.Signal == signalOS })
}

// newestOSReports leaves out what earlier reports of a source said about the OS.
// The newest one replaces them even if it names no product. A product that an
// operator reviewed stays, so that the decision can be seen and undone.
func newestOSReports(history []Record, active decisionSet, now time.Time) []Record {
	newest := newestOSReporters(history, now)
	out := slices.Clone(history)
	for i := range out {
		r := &out[i]
		last := newest[r.Observation.Source]
		if last == nil || last.ID == r.Observation.ID || !r.Observation.reportsOS() {
			continue
		}
		r.Claims = slices.DeleteFunc(slices.Clone(r.Claims), func(c Claim) bool {
			d, reviewed := active[keyFor(c, fieldIdentity)]
			return c.Kind == string(productcatalog.OS) && (!reviewed || d.Verdict == revoke)
		})
	}
	return out
}

// newestOSReporters returns the newest report of each source about the OS. One from
// an address that the host lost since comes after those from an address it still has.
func newestOSReporters(history []Record, now time.Time) map[string]*Observation {
	retired := make(map[string]time.Time)
	for i := range history {
		o := &history[i].Observation
		if address := addressKey(o.Subject.Address); o.State == retiredState && o.ObservedAt.After(retired[address]) {
			retired[address] = o.ObservedAt
		}
	}
	held := func(o *Observation) int {
		if o.ObservedAt.After(retired[addressKey(o.Subject.Address)]) {
			return 1
		}
		return 0
	}
	newest := make(map[string]*Observation)
	for i := range history {
		o := &history[i].Observation
		if !o.reportsOS() || o.ObservedAt.After(now) {
			continue
		}
		if last := newest[o.Source]; last == nil || cmp.Or(held(o)-held(last),
			o.ObservedAt.Compare(last.ObservedAt), strings.Compare(o.ID, last.ID)) > 0 {
			newest[o.Source] = o
		}
	}
	return newest
}
