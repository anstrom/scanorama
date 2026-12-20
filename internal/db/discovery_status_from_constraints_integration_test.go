//go:build integration

package db

import (
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"
	"github.com/stretchr/testify/require"
)

const discoveryStatusFromCheck = "host_observations_discovery_status_from"

// TestDiscoveryStatusFromConstraint covers the migration 073 CHECK: a previous
// status is recorded only by a discovery that found an existing host, and only
// for the statuses a discovery can move a host out of.
func TestDiscoveryStatusFromConstraint(t *testing.T) {
	ctx := t.Context()
	database, _ := newDiscoveryScratchDB(ctx, t, "")

	for i, tc := range []struct {
		name    string
		kind    string
		created bool
		from    any // nil means SQL NULL
		valid   bool
	}{
		{"discovery from down", "discovery", false, "down", true},
		{"discovery from gone", "discovery", false, "gone", true},
		{"discovery from unknown", "discovery", false, "unknown", true},
		{"null discovery existing", "discovery", false, nil, true},
		{"null discovery created", "discovery", true, nil, true},
		{"null scan existing", "scan", false, nil, true},
		{"null scan created", "scan", true, nil, true},
		{"null enrichment", "enrichment", false, nil, true},
		{"scan from down", "scan", false, "down", false},
		{"scan created from down", "scan", true, "down", false},
		{"enrichment from gone", "enrichment", false, "gone", false},
		{"created discovery from down", "discovery", true, "down", false},
		{"created discovery from unknown", "discovery", true, "unknown", false},
		{"from up", "discovery", false, "up", false},
		{"from empty", "discovery", false, "", false},
		{"uppercase", "discovery", false, "DOWN", false},
		{"padded", "discovery", false, "down ", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// A host per case: the creation index allows one created_host row per host.
			ip := fmt.Sprintf("192.0.2.%d", i+1)
			host := inventoryExec(t, database, "INSERT INTO hosts (ip_address) VALUES ($1) RETURNING id", ip)
			_, err := database.ExecContext(ctx, `INSERT INTO host_observations
				(host_id, observed_ip, observation_kind, run_id, observer_kind, observer_id, observer_name,
				 observed_at, created_host, discovery_status_from)
				VALUES ($1, $2, $3, $4, 'server', $5, 'Office', NOW(), $6, $7)`,
				host, ip, tc.kind, uuid.New(), uuid.New(), tc.created, tc.from)
			if tc.valid {
				require.NoError(t, err)
				return
			}
			pgErr := pq.As(err, pqerror.CheckViolation)
			require.NotNil(t, pgErr, "want check violation, got %v", err)
			require.Equal(t, discoveryStatusFromCheck, pgErr.Constraint)
		})
	}
}
