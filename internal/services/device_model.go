package services

import (
	"slices"
	"strings"

	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/structured"
)

// DeviceHints supplements observed names without changing the display name.
type DeviceHints struct {
	CertIssuers []string
	DeviceType  string
	MDNSModel   string
	ConfirmedID string
	Vendor      string
	Structured  []structured.Reply
}

type deviceEvidence struct {
	brandID     string
	brandSource Source
	models      []identity.ModelMatch
	modelSource Source
}

// DetectDevice combines independent hints. Conflicting labels require an operator.
func (in *IdentityInputs) DetectDevice(
	catalog *identity.DeviceRecognition, hints DeviceHints,
) (identity.ModelMatch, Source) {
	evidence := deviceEvidence{brandID: hints.ConfirmedID}
	brand, ok := catalog.IssuerBrand(hints.DeviceType, hints.CertIssuers)
	if !ok || !evidence.addBrand(catalog, brand, "cert_issuer") {
		return identity.ModelMatch{}, ""
	}
	match, source, consistent := catalog.StructuredModel(hints.Structured)
	if !consistent || !catalog.AcceptsVendor(match.DeviceID, hints.Vendor) {
		return identity.ModelMatch{}, ""
	}
	if match.DeviceID != "" {
		evidence.addModels([]identity.ModelMatch{match}, Source(source))
	}
	if hints.MDNSModel != "" && !evidence.addModels(catalog.ModelCandidates(hints.MDNSModel), SourceMDNS) {
		return identity.ModelMatch{}, ""
	}
	for _, from := range []Source{SourceMDNS, SourcePTR, SourceCert} {
		for _, candidate := range candidatesFrom(*in, from) {
			// A bare mDNS label can identify a model even without the display suffix.
			if from == SourceCert && !candidate.Usable {
				continue
			}
			id := catalog.MatchBrandName(hints.DeviceType, candidate.Name)
			if !evidence.addBrand(catalog, id, from) ||
				!evidence.addModels(catalog.ModelCandidates(candidate.Name), from) {
				return identity.ModelMatch{}, ""
			}
		}
	}
	return evidence.resolve(catalog, hints)
}

func (e *deviceEvidence) addBrand(catalog *identity.DeviceRecognition, id string, source Source) bool {
	if id == "" {
		return true
	}
	if e.brandID != "" {
		if catalog.Covers(id, e.brandID) {
			return true
		}
		if !catalog.Covers(e.brandID, id) {
			return false
		}
		if e.brandSource == "" {
			return true
		}
	}
	e.brandID, e.brandSource = id, source
	return true
}

// Keep only models consistent with every name that identifies a model.
func (e *deviceEvidence) addModels(matches []identity.ModelMatch, source Source) bool {
	if len(matches) == 0 {
		return true
	}
	if len(e.models) == 0 {
		e.models, e.modelSource = matches, source
		return true
	}
	e.models = slices.DeleteFunc(e.models, func(m identity.ModelMatch) bool { return !slices.Contains(matches, m) })
	return len(e.models) > 0
}

func (e *deviceEvidence) resolve(catalog *identity.DeviceRecognition, hints DeviceHints) (identity.ModelMatch, Source) {
	vendor := hints.Vendor
	if e.brandID == "" && len(e.models) == 0 {
		company := catalog.CorporationFor(hints.DeviceType, hints.CertIssuers)
		if company.Suggest != "" {
			return identity.ModelMatch{DeviceID: company.Suggest}, "cert_corporation"
		}
	}

	if e.brandID != "" && len(e.models) > 0 {
		e.models = slices.DeleteFunc(e.models, func(m identity.ModelMatch) bool {
			return !catalog.Covers(e.brandID, m.DeviceID)
		})
		if len(e.models) == 0 {
			return identity.ModelMatch{}, ""
		}
	}
	// The network adapter vendor can break a tie, but never identifies a
	// model on its own or overrides stronger evidence.
	if len(e.models) > 1 && strings.TrimSpace(vendor) != "" {
		e.models = slices.DeleteFunc(e.models, func(m identity.ModelMatch) bool {
			return !strings.EqualFold(catalog.Vendor(m.DeviceID), strings.TrimSpace(vendor))
		})
	}
	if len(e.models) == 1 {
		return e.models[0], e.modelSource
	}
	if e.brandSource != "" {
		return identity.ModelMatch{DeviceID: e.brandID}, e.brandSource
	}
	return identity.ModelMatch{}, ""
}
