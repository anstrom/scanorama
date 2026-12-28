package products

import (
	"fmt"

	"github.com/anstrom/scanorama/internal/capability"
)

// SignalsFromFacts validates the entire snapshot before returning any evidence.
// It performs no collection or parsing.
func SignalsFromFacts(facts []capability.StoredFact) (Signals, error) {
	signals := make(Signals)
	for i, fact := range facts {
		output, ok := capability.Lookup(fact.Source)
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
