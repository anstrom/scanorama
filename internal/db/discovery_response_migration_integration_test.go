//go:build integration

package db

import (
	"testing"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const responseMigration = "078_discovery_response.sql"

func TestDiscoveryResponseUpgrade(t *testing.T) {
	ctx := t.Context()
	database, migrator := newDiscoveryScratchDB(ctx, t, responseMigration)
	f := seedAssignmentEvidence(t, database)
	f.exec(t, saveAssignmentEvidence, f.prior, f.current, f.priorRun, f.run)
	host, candidate := scopeOwner(t, database)
	legacy := func() {
		t.Helper()
		f.exec(t, acceptedScope, host, uuid.New(), "discovery", scopeIP, scopeCIDR, nil, "arp")
		f.exec(t, heldScope, host, uuid.New(), "discovery", scopeIP, scopeCIDR, nil, "arp", candidate)
	}
	legacy()
	require.NoError(t, migrator.executeMigration(ctx, database.DB, responseMigration))
	legacy() // An older writer can still omit the response.
	script, err := migrationFiles.ReadFile(responseMigration)
	require.NoError(t, err)
	f.exec(t, string(script))
	for table, want := range map[string]int{
		"host_observations": 4, "host_address_candidate_observations": 2, "device_assignment_evidence": 1,
	} {
		var total, known int
		require.NoError(t, database.QueryRowContext(ctx,
			"SELECT count(*),count(discovery_response) FROM "+table).Scan(&total, &known))
		assert.Equal(t, want, total, table)
		assert.Zero(t, known, table)
	}
	f.exec(t, "ALTER TABLE host_observations VALIDATE CONSTRAINT local_discovery_response")
	f.exec(t, "ALTER TABLE host_address_candidate_observations VALIDATE CONSTRAINT local_discovery_response")
}

func TestDiscoveryResponseConstraints(t *testing.T) {
	ctx := t.Context()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	host, candidate := scopeOwner(t, database)
	const accepted = `INSERT INTO host_observations
        (host_id,run_id,observation_kind,observed_ip,observer_kind,observer_id,observer_name,
        observed_at,discovery_response)
        VALUES ($1,$2,$3,$4,$5,$6,'Office',clock_timestamp(),$7)`
	const held = `INSERT INTO host_address_candidate_observations
        (host_id,run_id,observation_kind,observed_ip,observer_kind,observer_id,observer_name,
        observed_at,discovery_response,candidate_id)
        VALUES ($1,$2,$3,$4,$5,$6,'Office',clock_timestamp(),$7,$8)`
	for _, tc := range []struct {
		name, kind, observer string
		ip, response         any
		valid                bool
	}{
		{"local discovery", "discovery", "server", scopeIP, "arp-response", true},
		{"unknown", "discovery", "server", scopeIP, nil, true},
		{"agent without response", "discovery", "agent", scopeIP, nil, true},
		{"method only", "discovery", "server", scopeIP, "arp", false},
		{"blank", "discovery", "server", scopeIP, "", false},
		{"agent", "discovery", "agent", scopeIP, "arp-response", false},
		{"scan", "scan", "server", scopeIP, "arp-response", false},
		{"enrichment", "enrichment", "server", scopeIP, "arp-response", false},
		{"IPv6", "discovery", "server", "2001:db8::1", "arp-response", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []any{host, uuid.New(), tc.kind, tc.ip, tc.observer, serverObserverID, tc.response}
			_, first := database.ExecContext(ctx, accepted, args...)
			_, second := database.ExecContext(ctx, held, append(args, candidate)...)
			for _, err := range []error{first, second} {
				if tc.valid {
					require.NoError(t, err)
					continue
				}
				check := pq.As(err, pqerror.CheckViolation)
				require.NotNil(t, check, "%v", err)
				assert.Equal(t, "local_discovery_response", check.Constraint)
			}
		})
	}
	_, err := database.ExecContext(ctx, held, host, uuid.New(), "discovery", nil,
		"server", serverObserverID, "arp-response", candidate)
	requireCandidateError(t, err, pqerror.CheckViolation, "no address on held report")
	for _, query := range []string{accepted, held} {
		args := []any{host, uuid.New(), "discovery", scopeIP, "server", uuid.New(), "arp-response"}
		if query == held {
			args = append(args, candidate)
		}
		_, err = database.ExecContext(ctx, query, args...)
		requireCandidateError(t, err, pqerror.CheckViolation, "wrong server ID")
	}
}

func TestDiscoveryResponseLinkEvidence(t *testing.T) {
	ctx := t.Context()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	f := seedAssignmentEvidence(t, database)
	refuse := func(name string) {
		t.Helper()
		_, err := database.ExecContext(ctx, saveAssignmentEvidence, f.prior, f.current, f.priorRun, f.run)
		requireCandidateError(t, err, pqerror.CheckViolation, name)
	}
	refuse("neither response known")
	f.exec(t, "UPDATE host_observations SET discovery_response='arp-response' WHERE created_host")
	refuse("missing earlier response")
	f.exec(t, `UPDATE host_observations SET discovery_response=CASE WHEN NOT created_host THEN 'arp-response' END`)
	refuse("requested ARP method does not establish the response")
	f.exec(t, `UPDATE host_observations SET discovery_response='arp-response',observed_mac='02:11:22:33:44:55'`)
	refuse("locally administered MACs remain valid sightings only")
	f.exec(t, "UPDATE host_observations SET observed_mac='00:11:22:33:44:55'")
	// The earlier job requested ping, but received an ARP response.
	f.exec(t, saveAssignmentEvidence, f.prior, f.current, f.priorRun, f.run)
	f.exec(t, "DELETE FROM hosts")
	var response string
	require.NoError(t, database.GetContext(ctx, &response, "SELECT discovery_response FROM device_assignment_evidence"))
	assert.Equal(t, "arp-response", response)
}
