package identity

import (
	"slices"
	"strings"

	"github.com/anstrom/scanorama/internal/osfamily"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

const (
	hardwareSignal = "hardware"
	osSignal       = "os"
)

// ObservedItem is one item of a structured report. Only an OS has a family.
type ObservedItem struct {
	Evidence
	Family           string   `json:"family"`
	Method           string   `json:"method"`
	MatchNames       []string `json:"match_names,omitempty"`
	Vendor           string   `json:"vendor"`
	Accuracy         int      `json:"accuracy"`
	DeviceClass      string   `json:"device_class"`
	AmbiguousClasses bool     `json:"ambiguous_classes"`
	OpenAndClosedTCP *bool    `json:"open_and_closed_tcp"`
}

// ObservedReports reads one structured report. Its period is left to the caller. A
// report about hardware or an OS that maps to no product still replaces what its
// source said before, so it is included: the OS as OSTarget maps it, and hardware
// without a target. Software that is not in the catalog has no answer.
func (c *Catalog) ObservedReports(o *Observation, items []ObservedItem) []Report {
	observation := *o
	observation.Evidence = make([]Evidence, 0, len(items))
	for i := range items {
		observation.Evidence = append(observation.Evidence, items[i].Evidence)
	}
	var reports []Report
	add := func(kind productcatalog.Kind, item *ObservedItem, target Target, release Release) {
		if kind == productcatalog.OS {
			release.Family = osfamily.Refine(osfamily.Canonical(item.Family), item.Name)
			release.Version = strings.TrimSpace(release.Version)
		}
		var guess *ObservedItem
		source := o.Source
		if kind == productcatalog.OS && source == NmapSource {
			if item.Method == smbSource {
				source = item.Method
			} else {
				guess = item
				target = c.versionedTarget(item.Name, target, &release)
			}
		}
		reports = append(reports, Report{
			Guess: guess,
			ID:    o.ID, Kind: kind, Target: target, Release: release, PackageSource: item.PackageSource,
			Endpoint: Endpoint{
				Address: o.Subject.Address, Transport: o.Subject.Transport, Port: o.Subject.Port,
				VirtualHost: o.Subject.VirtualHost,
			},
			Source: source, Strength: StrengthObserved, ObservedAt: o.ObservedAt,
		})
	}
	claims := c.Recognize(observation)
	for i := range claims {
		claim := &claims[i]
		add(productcatalog.Kind(claim.Kind), &items[claim.EvidenceIndex], Target{ProductID: claim.Product},
			Release{Version: claim.Version, Edition: claim.Edition, Build: claim.Build})
	}
	named := func(kind productcatalog.Kind) bool {
		return slices.ContainsFunc(claims, func(claim Claim) bool { return claim.Kind == string(kind) })
	}
	hardware, system := named(productcatalog.Hardware), named(productcatalog.OS)
	for i := range items {
		switch item := &items[i]; {
		case item.Signal == hardwareSignal && !hardware:
			add(productcatalog.Hardware, item, Target{}, Release{})
		case item.Signal == osSignal && !system:
			add(productcatalog.OS, item, c.OSTarget(item.Name), Release{Version: item.Version})
		}
	}
	return reports
}
