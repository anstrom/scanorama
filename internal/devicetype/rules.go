package devicetype

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"github.com/anstrom/scanorama/internal/productrules"
)

type weights = productrules.Weights

var rules = productrules.Builtin()

// Bump when changing scoring algorithms or heuristics outside the tables.
const engineRevision = 11

var version = rulesVersion(rules, engineRevision)

// RulesVersion identifies the inputs to inferred device type decisions.
// Product suggestions and service fingerprints have independent lifecycles.
func RulesVersion() string { return version }

func rulesVersion(c productrules.Catalog, revision int) string {
	// JSON sorts map keys and preserves the order of the scoring slices.
	data, err := json.Marshal(struct {
		Catalog                                           productrules.Catalog
		Order                                             []Type
		Revision, Threshold, MaxConfidence, BannerPercent int
	}{c, all, revision, Threshold, maxConfidence, bannerWeightPercent})
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(data))
}
