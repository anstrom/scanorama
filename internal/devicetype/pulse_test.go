package devicetype

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPulseSuffix(t *testing.T) {
	for _, name := range []string{"Pulse0a1b2c3d4e", "Pulse020000000123.local"} {
		assert.Equal(t, 45, Classify(Signals{Hostnames: names(name)}).Scores[Energy], name)
	}
	for _, name := range []string{"pulse", "Pulseabcdef", "Pulse0123456789a", "Pulse0123456789abc", "Pulse012345678x"} {
		assert.Zero(t, Classify(Signals{Hostnames: names(name)}).Scores[Energy], name)
	}
}
