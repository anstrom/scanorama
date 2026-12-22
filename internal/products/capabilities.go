package products

import (
	"fmt"
	"maps"
	"slices"
)

// Capability describes one reviewed output. ParserRef is an opaque reference
// for checking provenance, never a callable name.
type Capability struct {
	ParserRef string
	Signal    string
}

// Only engineering changes can register a source or change its output.
var reviewedCapabilities = map[string]Capability{
	"http.title": {ParserRef: "enrichment.extractHTTPTitle", Signal: "http_title"},
}

// SupportedCapabilityIDs returns a sorted snapshot for catalog listings.
func SupportedCapabilityIDs() []string {
	return slices.Sorted(maps.Keys(reviewedCapabilities))
}

// LookupCapability returns reviewed metadata independently of catalog input.
func LookupCapability(id string) (Capability, bool) {
	capability, ok := reviewedCapabilities[id]
	return capability, ok
}

// StoredFact projects a previously observed value from a trusted provider.
// Source is the capability ID. Only the registry selects the destination signal.
type StoredFact struct {
	Source    string
	ParserRef string
	Value     string
}

// SignalsFromFacts validates the entire snapshot before returning any evidence.
// It performs no collection or parsing.
func SignalsFromFacts(facts []StoredFact) (Signals, error) {
	signals := make(Signals)
	for i, fact := range facts {
		capability, ok := LookupCapability(fact.Source)
		if !ok {
			return nil, fmt.Errorf("fact %d: unknown capability %q", i, fact.Source)
		}
		if fact.ParserRef != capability.ParserRef {
			return nil, fmt.Errorf("fact %d: unrecognized parser for capability %q", i, fact.Source)
		}
		signals[capability.Signal] = append(signals[capability.Signal], fact.Value)
	}
	return signals, nil
}
