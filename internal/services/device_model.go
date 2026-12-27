package services

import "github.com/anstrom/scanorama/internal/products"

// DetectDeviceModel considers observed names independently of the display name.
// Multiple sources may agree on a device. Conflicting matches require an operator.
func (in *IdentityInputs) DetectDeviceModel(catalog *products.Catalog) (products.ModelMatch, Source) {
	var match products.ModelMatch
	var source Source
	for _, from := range []Source{SourceMDNS, SourcePTR, SourceCert} {
		for _, candidate := range candidatesFrom(*in, from) {
			// Certificate names must resolve back to this host. A bare mDNS
			// label can identify a model even without the display suffix.
			if from == SourceCert && !candidate.Usable {
				continue
			}
			next := catalog.MatchModelName(candidate.Name)
			if next.ProductID == "" || next == match {
				continue
			}
			if match.ProductID != "" {
				return products.ModelMatch{}, ""
			}
			match, source = next, from
		}
	}
	return match, source
}
