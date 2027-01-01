package devicetype

import (
	"encoding/json"

	"github.com/anstrom/scanorama/internal/osfamily"
)

// DisplayEvidence decodes the winning clues and replaces raw fingerprint guesses with their family.
func DisplayEvidence(raw []byte, family string) []Evidence {
	var out []Evidence
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	for i := range out {
		if out[i].Source == EvidenceOSGuess {
			out[i].Detail, _ = osfamily.Known(family)
		}
	}
	return out
}
