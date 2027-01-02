package handlers

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

func TestDiscoveryJobToResponse_Stopped(t *testing.T) {
	for reason, want := range map[string]bool{db.DiscoveryStoppedByUser: true, "timed out": false} {
		body, err := json.Marshal(discoveryJobToResponse(&db.DiscoveryJob{
			Status: db.DiscoveryJobStatusFailed, ErrorMessage: &reason,
		}))
		require.NoError(t, err)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(body, &raw))
		assert.Equal(t, want, raw["stopped"], reason)
		assert.Equal(t, "failed", raw["status"])
	}
}
