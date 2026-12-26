package db

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The observation times are internal to the duplicates list: a host is served
// without them.
func TestHost_ObservationTimesStayOutOfJSON(t *testing.T) {
	at := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	encoded, err := json.Marshal(Host{LastObservedAt: &at, LastUnobservedSeenAt: &at})
	require.NoError(t, err)

	var raw map[string]any
	require.NoError(t, json.Unmarshal(encoded, &raw))
	assert.NotContains(t, raw, "last_observed_at")
	assert.NotContains(t, raw, "last_unobserved_seen_at")
	assert.NotContains(t, string(encoded), "2026-03-01")
}

// A sighting is an observation when the host itself answered.
func TestDiscoveredHost_Observed(t *testing.T) {
	for _, method := range []string{DiscoveryMethodARP, DiscoveryMethodPing, DiscoveryMethodTCP, DiscoveryMethodICMP} {
		assert.True(t, (&DiscoveredHost{Status: HostStatusUp, Method: method}).observed(), method)
		assert.False(t, (&DiscoveredHost{Status: HostStatusDown, Method: method}).observed(), method)
	}
	assert.False(t, (&DiscoveredHost{Status: HostStatusUp, Method: DiscoveryMethodDNS}).observed())
}
