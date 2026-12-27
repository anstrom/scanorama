package services

import (
	"slices"
	"strings"

	"github.com/anstrom/scanorama/internal/products"
)

// DeviceHints supplements observed names without changing the display name.
type DeviceHints struct {
	DeviceType  string
	MDNSModel   string
	ConfirmedID string
	Vendor      string
}

type deviceEvidence struct {
	brandID     string
	brandSource Source
	models      []products.ModelMatch
	modelSource Source
}

// DetectDevice combines independent hints. Conflicting labels require an operator.
func (in *IdentityInputs) DetectDevice(catalog *products.Catalog, hints DeviceHints) (products.ModelMatch, Source) {
	evidence := deviceEvidence{brandID: hints.ConfirmedID}
	if hints.MDNSModel != "" {
		evidence.addModels(catalog.ModelCandidates(hints.MDNSModel), SourceMDNS)
	}
	for _, from := range []Source{SourceMDNS, SourcePTR, SourceCert} {
		for _, candidate := range candidatesFrom(*in, from) {
			// A bare mDNS label can identify a model even without the display suffix.
			if from == SourceCert && !candidate.Usable {
				continue
			}
			id := catalog.MatchBrandName(hints.DeviceType, candidate.Name)
			if !evidence.addBrand(id, from) || !evidence.addModels(catalog.ModelCandidates(candidate.Name), from) {
				return products.ModelMatch{}, ""
			}
		}
	}
	return evidence.resolve(catalog, hints.Vendor)
}

func (e *deviceEvidence) addBrand(id string, source Source) bool {
	if id == "" {
		return true
	}
	if e.brandID != "" {
		return e.brandID == id
	}
	e.brandID, e.brandSource = id, source
	return true
}

// Keep only models consistent with every name that identifies a model.
func (e *deviceEvidence) addModels(matches []products.ModelMatch, source Source) bool {
	if len(matches) == 0 {
		return true
	}
	if len(e.models) == 0 {
		e.models, e.modelSource = matches, source
		return true
	}
	e.models = slices.DeleteFunc(e.models, func(m products.ModelMatch) bool { return !slices.Contains(matches, m) })
	return len(e.models) > 0
}

func (e *deviceEvidence) resolve(catalog *products.Catalog, vendor string) (products.ModelMatch, Source) {
	if e.brandID != "" && len(e.models) > 0 {
		e.models = slices.DeleteFunc(e.models, func(m products.ModelMatch) bool { return m.ProductID != e.brandID })
		if len(e.models) == 0 {
			return products.ModelMatch{}, ""
		}
	}
	// The network adapter vendor can break a tie, but never identifies a
	// model on its own or overrides stronger evidence.
	if len(e.models) > 1 && strings.TrimSpace(vendor) != "" {
		e.models = slices.DeleteFunc(e.models, func(m products.ModelMatch) bool {
			p, ok := catalog.FindProduct(m.ProductID)
			return !ok || !strings.EqualFold(p.Manufacturer, strings.TrimSpace(vendor))
		})
	}
	if len(e.models) == 1 {
		return e.models[0], e.modelSource
	}
	if e.brandSource != "" {
		return products.ModelMatch{ProductID: e.brandID}, e.brandSource
	}
	return products.ModelMatch{}, ""
}
