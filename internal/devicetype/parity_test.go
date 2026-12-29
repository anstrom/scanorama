package devicetype

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Frozen before migration at 759acdeb. Each distinct input from classify_test
// and a shared-keyword case retains all raw scores and ordered winning evidence.
// The gateway hostname lines were updated when that weight dropped to 25.
// The three UDP 10001 cases reflect the reduced AP weight for this shared
// discovery port. A vendor and open port alone cannot distinguish the role.
// The ESP hostname no longer repeats the Espressif vendor's component score.
func TestClassificationParity(t *testing.T) {
	data, err := os.ReadFile("testdata/classify.json")
	require.NoError(t, err)
	var cases []struct {
		Signals Signals
		Want    Result
	}
	require.NoError(t, json.Unmarshal(data, &cases))
	require.NotEmpty(t, cases)
	for i, tc := range cases {
		assert.Equal(t, tc.Want, Classify(tc.Signals), "line %d: %+v", i+2, tc.Signals)
	}
}
