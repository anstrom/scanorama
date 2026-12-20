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

const (
	scopeMigration = "075_observation_network_scope.sql"
	scopeIP        = "192.0.2.75"
	scopeCIDR      = "192.0.2.0/24"
	acceptedScope  = `INSERT INTO host_observations
        (host_id, run_id, observation_kind, observed_ip, observed_network, observed_network_id,
         discovery_method, observer_kind, observer_id, observer_name, observed_at)
        VALUES ($1,$2,$3,$4,$5,$6,$7,` + serverObserverSQL + `,now())`
	heldScope = `INSERT INTO host_address_candidate_observations
        (host_id, run_id, observation_kind, observed_ip, observed_network, observed_network_id,
         discovery_method, observer_kind, observer_id, observer_name, observed_at, candidate_id)
        VALUES ($1,$2,$3,$4,$5,$6,$7,` + serverObserverSQL + `,now(),$8)`
)

func scopeOwner(t *testing.T, database *DB) (host, candidate uuid.UUID) {
	t.Helper()
	host = inventoryExec(t, database, insertCandidateOwner, scopeIP)
	candidate, err := newAddressCandidate(host, "scope").insert(t.Context(), database)
	require.NoError(t, err)
	return host, candidate
}

func TestObservationNetworkScopeUpgrade(t *testing.T) {
	ctx := t.Context()
	database, migrator := newDiscoveryScratchDB(ctx, t, scopeMigration)
	host, candidate := scopeOwner(t, database)
	office := insertDiscoveryTestNetwork(ctx, t, database, "Office", scopeCIDR)
	lab := insertDiscoveryTestNetwork(ctx, t, database, "Lab", "192.0.2.64/26")
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := database.ExecContext(ctx, q, args...)
		require.NoError(t, err)
	}
	legacy := func(run uuid.UUID) {
		t.Helper()
		exec(`INSERT INTO host_observations (host_id,run_id,observation_kind,observed_ip,observed_mac,
            observer_kind,observer_id,observer_name,observed_at)
            VALUES ($1,$2,'discovery',$3,'02:00:00:00:00:01',`+serverObserverSQL+`,now())`, host, run, scopeIP)
		require.NoError(t, newCandidateObservation(host, candidate, uuid.New(), "enrichment").insert(ctx, database))
	}
	// Neither the job nor current memberships establish the scope of legacy rows.
	old := inventoryExec(t, database, `INSERT INTO discovery_jobs (network_id,network,method,status)
        VALUES ($1,$2,'arp','completed') RETURNING id`, office, scopeCIDR)
	legacy(old)
	require.NoError(t, migrator.executeMigration(ctx, database.DB, scopeMigration))
	legacy(uuid.New())
	run := inventoryExec(t, database, `INSERT INTO discovery_jobs (network_id,network,method,status)
        VALUES ($1,$2,'ping','completed') RETURNING id`, office, scopeCIDR)
	exec(acceptedScope, host, run, "discovery", scopeIP, scopeCIDR, office, "ping")
	exec(heldScope, host, uuid.New(), "enrichment", scopeIP, scopeCIDR, office, nil, candidate)
	exec(heldScope, host, uuid.New(), "discovery", scopeIP, "192.0.2.64/26", lab, "arp", candidate)
	exec("DELETE FROM discovery_jobs WHERE id=$1", run)
	exec("DELETE FROM networks WHERE id=$1", office)
	exec("UPDATE networks SET cidr='198.51.100.0/24' WHERE id=$1", lab)

	script, err := migrationFiles.ReadFile(scopeMigration)
	require.NoError(t, err)
	exec(string(script))
	exec("ALTER TABLE host_observations VALIDATE CONSTRAINT observation_network_scope")
	exec("ALTER TABLE host_address_candidate_observations VALIDATE CONSTRAINT observation_network_scope")
	exec("ALTER TABLE host_address_candidate_observations VALIDATE CONSTRAINT candidate_observation_single_address")
	assertScopeSnapshots(t, database, office, lab, run)
}

func assertScopeSnapshots(t *testing.T, database *DB, office, lab, run uuid.UUID) {
	t.Helper()
	var unknown, original int
	require.NoError(t, database.QueryRowContext(t.Context(), `SELECT
        count(*) FILTER (WHERE observed_network IS NULL AND observed_network_id IS NULL
            AND discovery_method IS NULL AND observed_mac='02:00:00:00:00:01'),
        count(*) FILTER (WHERE observed_network_id=$1 AND observed_network=$2 AND discovery_method='ping'
            AND run_id=$3 AND observed_ip=$4)
        FROM host_observations`, office, scopeCIDR, run, scopeIP).Scan(&unknown, &original))
	assert.Equal(t, 2, unknown)
	assert.Equal(t, 1, original)
	var narrow int
	require.NoError(t, database.QueryRowContext(t.Context(), `SELECT
        count(*) FILTER (WHERE observed_ip IS NULL AND observed_network IS NULL
            AND observed_network_id IS NULL AND discovery_method IS NULL),
        count(*) FILTER (WHERE observed_network_id=$1 AND observed_network=$2 AND observed_ip=$4
            AND discovery_method IS NULL),
        count(*) FILTER (WHERE observed_network_id=$3 AND observed_network='192.0.2.64/26'
            AND discovery_method='arp' AND observed_ip=$4)
        FROM host_address_candidate_observations`, office, scopeCIDR, lab, scopeIP).Scan(&unknown, &original, &narrow))
	assert.Equal(t, 2, unknown)
	assert.Equal(t, 1, original)
	assert.Equal(t, 1, narrow)
}

func TestObservationNetworkScopeConstraints(t *testing.T) {
	ctx := t.Context()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	host, candidate := scopeOwner(t, database)
	id := uuid.New()
	for _, tc := range []struct {
		name, kind                     string
		ip, network, networkID, method any
		valid                          bool
	}{
		{"ad hoc", "discovery", scopeIP, scopeCIDR, nil, "icmp", true},
		{"IPv6", "discovery", "2001:db8::1", "2001:db8::/64", id, "tcp", true},
		{"no scope", "enrichment", scopeIP, nil, nil, nil, true},
		{"scan", "scan", scopeIP, scopeCIDR, id, nil, true},
		{"unscoped discovery", "discovery", scopeIP, nil, nil, nil, true},
		{"out of range", "discovery", scopeIP, "192.0.2.0/26", id, "arp", false},
		{"wrong family", "enrichment", scopeIP, "2001:db8::/64", id, nil, false},
		{"missing network", "scan", scopeIP, nil, id, nil, false},
		{"method without scope", "discovery", scopeIP, nil, nil, "ping", false},
		{"unknown method", "discovery", scopeIP, scopeCIDR, id, "unknown", false},
		{"not a positive response", "discovery", scopeIP, scopeCIDR, id, "dns", false},
		{"missing method", "discovery", scopeIP, scopeCIDR, id, nil, false},
		{"method on enrichment", "enrichment", scopeIP, scopeCIDR, id, "arp", false},
		{"method on scan", "scan", scopeIP, scopeCIDR, id, "ping", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []any{host, uuid.New(), tc.kind, tc.ip, tc.network, tc.networkID, tc.method}
			_, accepted := database.ExecContext(ctx, acceptedScope, args...)
			_, held := database.ExecContext(ctx, heldScope, append(args, candidate)...)
			for _, err := range []error{accepted, held} {
				if tc.valid {
					require.NoError(t, err)
					continue
				}
				pgErr := pq.As(err, pqerror.CheckViolation)
				require.NotNil(t, pgErr, "expected check violation, got %v", err)
				assert.Equal(t, "observation_network_scope", pgErr.Constraint)
			}
		})
	}
	for _, ip := range []any{nil, "192.0.2.75/24", "192.0.2.0/24"} {
		_, err := database.ExecContext(ctx, heldScope, host, uuid.New(), "enrichment",
			ip, scopeCIDR, id, nil, candidate)
		requireCandidateError(t, err, pqerror.CheckViolation, "scope requires an individual address")
	}
}
