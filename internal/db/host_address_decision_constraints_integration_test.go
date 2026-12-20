//go:build integration

package db

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq/pqerror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const insertAddressDecision = `INSERT INTO host_address_decisions
	(host_id, candidate_id, observed_ip, incumbent_device_id, action, replacement_host_id,
	 replacement_device_id, evidence_key, basis_version, incumbent_evidence, candidate_evidence,
	 observation_kind, run_id, observer_kind, observer_id, observer_name, observed_at,
	 actor_kind, api_key_id, oidc_issuer, oidc_subject)
	VALUES (:host_id, :candidate_id, :observed_ip, :incumbent_device_id, :action, :replacement_host_id,
	 :replacement_device_id, :evidence_key, :basis_version, :incumbent_evidence, :candidate_evidence,
	 :observation_kind, :run_id, :observer_kind, :observer_id, :observer_name, :observed_at,
	 :actor_kind, :api_key_id, :oidc_issuer, :oidc_subject)`

type decisionFields = map[string]any

// Start each case with fresh IDs so unique constraints cannot mask a bad value.
func newAddressDecision() decisionFields {
	return decisionFields{
		"host_id": uuid.New(), "candidate_id": uuid.New(), "observed_ip": "192.0.2.10",
		"incumbent_device_id": uuid.New(), "action": "merge",
		"replacement_host_id": nil, "replacement_device_id": nil,
		"evidence_key": "mac:02:00:00:00:00:01|mac:02:00:00:00:00:02", "basis_version": "v1",
		"incumbent_evidence": `{"mac":"02:00:00:00:00:01"}`, "candidate_evidence": `{"mac":"02:00:00:00:00:02"}`,
		"observation_kind": "discovery", "run_id": uuid.New(),
		"observer_kind": "server", "observer_id": uuid.New(), "observer_name": "scanorama",
		"observed_at": time.Now().UTC(),
		"actor_kind":  "api_key", "api_key_id": uuid.New(), "oidc_issuer": nil, "oidc_subject": nil,
	}
}

func TestHostAddressDecisionRequiredColumns(t *testing.T) {
	ctx := t.Context()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	for column := range newAddressDecision() {
		switch column {
		case "incumbent_device_id", "replacement_host_id", "replacement_device_id", "api_key_id",
			"oidc_issuer", "oidc_subject":
			continue
		}
		row := newAddressDecision()
		row[column] = nil
		_, err := database.NamedExecContext(ctx, insertAddressDecision, row)
		requireCandidateError(t, err, pqerror.NotNullViolation, column)
	}

	row := newAddressDecision()
	_, err := database.NamedExecContext(ctx, insertAddressDecision, row)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, "UPDATE host_address_decisions SET decided_at = 'infinity' WHERE host_id=$1",
		row["host_id"])
	requireCandidateError(t, err, pqerror.CheckViolation, "infinite decision time")

	// Bound the default using the database clock, independent of the observer.
	tx, err := database.BeginTx(ctx)
	require.NoError(t, err)
	defer rollbackTx(tx)
	var start, decided, end time.Time
	require.NoError(t, tx.GetContext(ctx, &start, "SELECT clock_timestamp()"))
	row = newAddressDecision()
	_, err = tx.NamedExecContext(ctx, insertAddressDecision, row)
	require.NoError(t, err)
	require.NoError(t, tx.QueryRowContext(ctx,
		"SELECT decided_at, clock_timestamp() FROM host_address_decisions WHERE host_id=$1", row["host_id"]).
		Scan(&decided, &end))
	assert.False(t, decided.Before(start))
	assert.False(t, decided.After(end))
	_, err = tx.ExecContext(ctx, "UPDATE host_address_decisions SET decided_at = NULL")
	requireCandidateError(t, err, pqerror.NotNullViolation, "null decided_at")
}

type addressDecisionCase struct {
	name   string
	fields decisionFields
	valid  bool
}

func checkAddressDecisions(t *testing.T, cases []addressDecisionCase) {
	t.Helper()
	database, _ := newDiscoveryScratchDB(t.Context(), t, "")
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			row := newAddressDecision()
			for key, value := range tc.fields {
				require.Contains(t, row, key)
				row[key] = value
			}
			_, err := database.NamedExecContext(t.Context(), insertAddressDecision, row)
			if tc.valid {
				require.NoError(t, err)
			} else {
				requireCandidateError(t, err, pqerror.CheckViolation, tc.name)
			}
		})
	}
}

func TestHostAddressDecisionValues(t *testing.T) {
	checkAddressDecisions(t, []addressDecisionCase{
		{"valid", nil, true},
		{"ipv6 address", decisionFields{"observed_ip": "2001:db8::10"}, true},
		{"explicit ipv4 host mask", decisionFields{"observed_ip": "192.0.2.10/32"}, true},
		{"ipv4 network", decisionFields{"observed_ip": "192.0.2.0/24"}, false},
		{"ipv4 host with a network mask", decisionFields{"observed_ip": "192.0.2.10/24"}, false},
		{"ipv6 network", decisionFields{"observed_ip": "2001:db8::/64"}, false},

		{"empty key", decisionFields{"evidence_key": ""}, false},
		{"blank key", decisionFields{"evidence_key": " \t\n"}, false},
		{"key at the byte limit", decisionFields{"evidence_key": strings.Repeat("a", 256)}, true},
		{"key over the byte limit", decisionFields{"evidence_key": strings.Repeat("a", 257)}, false},
		{"multibyte key at the byte limit", decisionFields{"evidence_key": strings.Repeat("é", 128)}, true},
		{"multibyte key under the char limit but over the byte limit",
			decisionFields{"evidence_key": strings.Repeat("é", 129)}, false},
		{"empty basis", decisionFields{"basis_version": ""}, false},
		{"blank basis", decisionFields{"basis_version": " \t"}, false},

		{"empty incumbent evidence", decisionFields{"incumbent_evidence": "{}"}, false},
		{"empty candidate evidence", decisionFields{"candidate_evidence": "{}"}, false},
		{"incumbent evidence of only nulls", decisionFields{"incumbent_evidence": `{"mac":null}`}, false},
		{"candidate evidence of only nulls", decisionFields{"candidate_evidence": `{"name":null}`}, false},
		{"array evidence", decisionFields{"candidate_evidence": `["02:00:00:00:00:02"]`}, false},
		{"scalar evidence", decisionFields{"incumbent_evidence": `"mac"`}, false},
		{"json null evidence", decisionFields{"candidate_evidence": `null`}, false},
		{"same evidence", decisionFields{"candidate_evidence": `{ "mac" : "02:00:00:00:00:01" }`}, false},
		{"same evidence with a missing field",
			decisionFields{"candidate_evidence": `{"mac":"02:00:00:00:00:01","name":null}`}, false},
		{"evidence with a null beside a value",
			decisionFields{"candidate_evidence": `{"mac":"02:00:00:00:00:02","name":null}`}, true},

		{"scan observation", decisionFields{"observation_kind": "scan"}, true},
		{"enrichment observation", decisionFields{"observation_kind": "enrichment"}, true},
		{"unknown observation kind", decisionFields{"observation_kind": "import"}, false},
		{"agent observer", decisionFields{"observer_kind": "agent"}, true},
		{"unknown observer kind", decisionFields{"observer_kind": "user"}, false},
		{"empty observer name", decisionFields{"observer_name": ""}, false},
		{"blank observer name", decisionFields{"observer_name": " \t"}, false},
		{"infinite observation time", decisionFields{"observed_at": "infinity"}, false},
		{"observer ahead of server", decisionFields{"observed_at": "2099-01-01"}, true},
	})
}

func TestHostAddressDecisionOutcomes(t *testing.T) {
	same := uuid.New()
	checkAddressDecisions(t, []addressDecisionCase{
		{"merge without a device", decisionFields{"incumbent_device_id": nil}, true},
		{"merge cannot replace host", decisionFields{"replacement_host_id": uuid.New()}, false},
		{"merge cannot replace device", decisionFields{"replacement_device_id": uuid.New()}, false},
		{"keep separate", decisionFields{"action": "keep_separate"}, true},
		{"keep separate unlinked", decisionFields{"action": "keep_separate", "incumbent_device_id": nil}, true},
		{"keep separate cannot replace host", decisionFields{
			"action": "keep_separate", "replacement_host_id": uuid.New()}, false},
		{"keep separate cannot replace device", decisionFields{
			"action": "keep_separate", "replacement_device_id": uuid.New()}, false},
		{"unlinked successor", decisionFields{"action": "replace", "replacement_host_id": uuid.New()}, true},
		{"both unlinked", decisionFields{"action": "replace", "replacement_host_id": uuid.New(),
			"incumbent_device_id": nil}, true},
		{"new device", decisionFields{"action": "replace", "replacement_host_id": uuid.New(),
			"replacement_device_id": uuid.New()}, true},
		{"unlinked incumbent", decisionFields{"action": "replace", "replacement_host_id": uuid.New(),
			"incumbent_device_id": nil, "replacement_device_id": uuid.New()}, true},
		{"no successor", decisionFields{"action": "replace"}, false},
		{"same host", decisionFields{"action": "replace", "host_id": same, "replacement_host_id": same}, false},
		{"same device", decisionFields{"action": "replace", "replacement_host_id": uuid.New(),
			"incumbent_device_id": same, "replacement_device_id": same}, false},
		{"unknown action", decisionFields{"action": "dismiss"}, false},
	})
}

func TestHostAddressDecisionActor(t *testing.T) {
	checkAddressDecisions(t, []addressDecisionCase{
		{"config key", decisionFields{"actor_kind": "config_key", "api_key_id": nil}, true},
		{"unauthenticated", decisionFields{"actor_kind": "unauthenticated", "api_key_id": nil}, true},
		{"api key needs ID", decisionFields{"api_key_id": nil}, false},
		{"api key with issuer", decisionFields{"oidc_issuer": "issuer"}, false},
		{"api key with subject", decisionFields{"oidc_subject": "user"}, false},
		{"config key with key ID", decisionFields{"actor_kind": "config_key"}, false},
		{"unauthenticated with identity", decisionFields{"actor_kind": "unauthenticated",
			"api_key_id": nil, "oidc_issuer": "issuer", "oidc_subject": "user"}, false},
		{"OIDC without issuer", decisionFields{
			"actor_kind": "oidc", "api_key_id": nil, "oidc_subject": "user"}, false},
		{"OIDC without subject", decisionFields{
			"actor_kind": "oidc", "api_key_id": nil, "oidc_issuer": "issuer"}, false},
		{"OIDC blank issuer", decisionFields{
			"actor_kind": "oidc", "api_key_id": nil, "oidc_issuer": " ", "oidc_subject": "user"}, false},
		{"OIDC blank subject", decisionFields{
			"actor_kind": "oidc", "api_key_id": nil, "oidc_issuer": "issuer", "oidc_subject": ""}, false},
		{"OIDC with key ID", decisionFields{
			"actor_kind": "oidc", "oidc_issuer": "issuer", "oidc_subject": "user"}, false},
		{"observer is not a reviewer", decisionFields{"actor_kind": "agent", "api_key_id": nil}, false},
		{"reviewer is not an observer", decisionFields{"observer_kind": "api_key"}, false},
		{"agent report reviewed via OIDC", decisionFields{"actor_kind": "oidc", "api_key_id": nil,
			"oidc_issuer": "issuer", "oidc_subject": "user", "observer_kind": "agent"}, true},
	})
}
