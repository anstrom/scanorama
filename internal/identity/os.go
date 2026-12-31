package identity

import (
	"slices"
	"strings"
	"time"

	"github.com/anstrom/scanorama/internal/osfamily"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

const signalOS = "os"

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

// OSReportRejected checks whether a live host decision rejects a report by name.
func (c *Catalog) OSReportRejected(name string, decisions []OperatorDecision) bool {
	return osTargetRejected(c.OSTarget(name), decisions)
}

// OSFingerprintRejected recognizes the target with the same release parsing
// as the resolver before comparing it with the live decisions.
func (c *Catalog) OSFingerprintRejected(name string, decisions []OperatorDecision) bool {
	var release Release
	return osTargetRejected(c.versionedTarget(name, c.OSTarget(name), &release), decisions)
}

func osTargetRejected(target Target, decisions []OperatorDecision) bool {
	target = target.key()
	return slices.ContainsFunc(decisions, func(d OperatorDecision) bool {
		return d.Kind == productcatalog.OS && d.Scope == HostScope() &&
			d.Action == ActionReject && d.Target.key() == target
	})
}

// FirmwareName recognizes the same names and aliases as a manual OS pin.
func FirmwareName(target Target) string {
	c, err := DefaultCatalog()
	if err != nil {
		return ""
	}
	if target.ProductID == "" {
		target = c.OSTarget(target.Label)
	}
	if p, ok := c.ProductInfo(target.ProductID); ok && p.OSPlatform == productcatalog.Firmware {
		return p.Name
	}
	return ""
}

// DetectedOS is Resolver.DetectedOS for the bundled products. It does not assess
// the support of the OS.
func (c *Catalog) DetectedOS(in *ResolverInput, at time.Time, window time.Duration) OSAnswer {
	return ProductLookup(c.ProductInfo).DetectedDevice(in, at, window).OS
}

// DetectedDevice returns the hardware and unpinned OS from one pass.
// It omits software and support assessments.
func (find ProductLookup) DetectedDevice(in *ResolverInput, at time.Time, window time.Duration) HostIdentity {
	return find.Device(in, at, window, false).Identity
}

// Device resolves just the hardware and OS, including pins for inventory
// and ignoring them when checking the underlying detection.
func (find ProductLookup) Device(in *ResolverInput, at time.Time, window time.Duration, includePins bool) Resolution {
	r := Resolver{Products: find, Window: window}
	return r.newView(in, at, includePins).result(nil)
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
