package services

import "github.com/anstrom/scanorama/internal/products"

// DetectDevice considers observed names independently of the display name.
// Multiple sources may agree on a device. Conflicting matches require an operator.
func (in *IdentityInputs) DetectDevice(catalog *products.Catalog, deviceType string) (products.ModelMatch, Source) {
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
			if next.ProductID == "" && deviceType != "" {
				next.ProductID = catalog.MatchBrandName(deviceType, candidate.Name)
			}
			if next.ProductID == "" || next == match {
				continue
			}
			if match.ProductID != "" {
				if match.ProductID != next.ProductID || (match.Model != "" && next.Model != "") {
					return products.ModelMatch{}, ""
				}
				if next.Model == "" {
					continue
				}
			}
			match, source = next, from
		}
	}
	return match, source
}
