package products

import (
	"fmt"

	"github.com/anstrom/scanorama/internal/capability"
)

// Capability describes one reviewed output.
type Capability = capability.Output

// SupportedCapabilityIDs returns a sorted snapshot for catalog listings.
func SupportedCapabilityIDs() []string {
	return capability.IDs()
}

// LookupCapability returns reviewed metadata independently of catalog input.
func LookupCapability(id string) (Capability, bool) {
	return capability.Lookup(id)
}

// StoredFact projects a previously observed value from a trusted provider.
type StoredFact = capability.StoredFact

// SignalsFromFacts validates the entire snapshot before returning any evidence.
// It performs no collection or parsing.
func SignalsFromFacts(facts []StoredFact) (Signals, error) {
	signals := make(Signals)
	for i, fact := range facts {
		output, ok := LookupCapability(fact.Source)
		if !ok {
			return nil, fmt.Errorf("fact %d: unknown capability %q", i, fact.Source)
		}
		if fact.ParserRef != output.ParserRef {
			return nil, fmt.Errorf("fact %d: unrecognized parser for capability %q", i, fact.Source)
		}
		// Structured fields must stay together with their original reply.
		// Only explicit flat signals may enter the legacy matcher.
		if output.Signal != "" {
			signals[output.Signal] = append(signals[output.Signal], fact.Value)
		}
	}
	return signals, nil
}
