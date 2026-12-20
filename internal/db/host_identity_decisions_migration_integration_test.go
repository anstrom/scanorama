//go:build integration

package db

import (
	"bytes"
	"context"
	"database/sql"
	"testing"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const insertHostIdentityDecision = `INSERT INTO host_identity_decisions
	(host_low, host_high, ip_low, ip_high, device_low_before, device_high_before, action,
	 result_device_id, result_device_name, created_device, basis_version, evidence_keys, evidence,
	 actor_kind, api_key_id, oidc_issuer, oidc_subject)
	VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)`

type decisionExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// hostIdentityDecision is one row of host_identity_decisions. Nullable
// columns are `any` so a case can set them to nil.
type hostIdentityDecision struct {
	hostLow, hostHigh               uuid.UUID
	ipLow, ipHigh                   string
	deviceLow, deviceHigh           any
	action                          string
	result, resultName              any
	created                         bool
	basis                           string
	keys                            []string
	evidence                        string
	actor                           string
	apiKey, oidcIssuer, oidcSubject any
}

// newHostIdentityDecision returns a valid decision for a fresh host pair. A
// merge folds the unlinked high host into the device of the low host.
func newHostIdentityDecision(action string) hostIdentityDecision {
	low, high := uuid.New(), uuid.New()
	if bytes.Compare(low[:], high[:]) > 0 {
		low, high = high, low
	}
	d := hostIdentityDecision{
		hostLow: low, hostHigh: high, ipLow: "192.0.2.64", ipHigh: "192.0.2.65",
		action: action, basis: "v1-abc", keys: []string{"name:x.local"},
		evidence: `{"shared":[{"kind":"name","values":["x.local"]}]}`, actor: "config_key",
	}
	if action == "merge" {
		owner := uuid.New()
		d.deviceLow, d.result, d.resultName = owner, owner, "Office"
	}
	return d
}

func (d hostIdentityDecision) insert(ctx context.Context, db decisionExecer) error {
	_, err := db.ExecContext(ctx, insertHostIdentityDecision,
		d.hostLow, d.hostHigh, d.ipLow, d.ipHigh, d.deviceLow, d.deviceHigh, d.action,
		d.result, d.resultName, d.created, d.basis, pq.Array(d.keys), d.evidence,
		d.actor, d.apiKey, d.oidcIssuer, d.oidcSubject)
	return err
}

func TestHostIdentityDecisionsMigration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}
	ctx := context.Background()
	database, cleanup, err := setupCleanMigrationDatabase(ctx, testDBConfig(), t)
	if err != nil {
		t.Skipf("cannot set up scratch database: %v", err)
	}
	t.Cleanup(cleanup)
	const migration = "064_host_identity_decisions.sql"
	migrator := applyMigrationsBefore(ctx, t, database, migration)
	exec := func(q string, args ...any) {
		t.Helper()
		_, execErr := database.ExecContext(ctx, q, args...)
		require.NoError(t, execErr)
	}
	merge := newHostIdentityDecision("merge")
	exec("INSERT INTO hosts (id, ip_address) VALUES ($1, $2), ($3, $4)",
		merge.hostLow, merge.ipLow, merge.hostHigh, merge.ipHigh)
	exec("INSERT INTO devices (id, name) VALUES ($1, 'Office')", merge.result)
	require.NoError(t, migrator.executeMigration(ctx, database.DB, migration))
	var count int
	require.NoError(t, database.GetContext(ctx, &count, "SELECT count(*) FROM host_identity_decisions"))
	assert.Zero(t, count, "existing hosts and devices must not fabricate decisions")

	script, err := migrationFiles.ReadFile(migration)
	require.NoError(t, err)
	exec(string(script))

	// Omitted columns take their defaults.
	exec(`INSERT INTO host_identity_decisions
		(host_low, host_high, ip_low, ip_high, device_low_before, action, basis_version, evidence_keys,
		 evidence, actor_kind)
		VALUES ($1, $2, $3, $4, $5, 'keep_separate', $6, $7, $8, 'unauthenticated')`,
		merge.hostLow, merge.hostHigh, merge.ipLow, merge.ipHigh, merge.deviceLow,
		merge.basis, pq.Array(merge.keys), merge.evidence)
	require.NoError(t, database.GetContext(ctx, &count, `SELECT count(*) FROM host_identity_decisions
		WHERE id IS NOT NULL AND NOT created_device AND decided_at IS NOT NULL AND superseded_at IS NULL`))
	assert.Equal(t, 1, count)

	pgErr := pq.As(merge.insert(ctx, database))
	require.NotNil(t, pgErr, "a second active decision for the pair")
	assert.Equal(t, pqerror.UniqueViolation, pgErr.Code)
	exec(`UPDATE host_identity_decisions SET superseded_at = clock_timestamp()
		WHERE host_low = $1 AND host_high = $2 AND superseded_at IS NULL`, merge.hostLow, merge.hostHigh)
	require.NoError(t, merge.insert(ctx, database), "a decision may follow a superseded one")

	exec("DELETE FROM hosts WHERE id IN ($1, $2)", merge.hostLow, merge.hostHigh)
	exec("DELETE FROM devices WHERE id = $1", merge.result)
	var history []struct {
		Action     string `db:"action"`
		Superseded bool   `db:"superseded"`
	}
	require.NoError(t, database.SelectContext(ctx, &history, `SELECT action, superseded_at IS NOT NULL AS superseded
		FROM host_identity_decisions WHERE host_low = $1 AND host_high = $2 ORDER BY decided_at`,
		merge.hostLow, merge.hostHigh))
	require.Len(t, history, 2, "history survives supersession and host and device deletion")
	assert.Equal(t, "keep_separate", history[0].Action)
	assert.True(t, history[0].Superseded)
	assert.Equal(t, "merge", history[1].Action)
	assert.False(t, history[1].Superseded)
}

func TestHostIdentityDecisionConstraints(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	tx, err := database.BeginTx(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { rollbackTx(tx) })
	deviceA, deviceB, key := uuid.New(), uuid.New(), uuid.New()
	for _, tc := range []struct {
		name   string
		action string
		edit   func(*hostIdentityDecision)
		valid  bool
	}{
		{"merge into low owner", "merge", func(*hostIdentityDecision) {}, true},
		{"merge into high owner", "merge", func(d *hostIdentityDecision) {
			d.deviceLow, d.deviceHigh = nil, d.result
		}, true},
		{"merge creates device", "merge", func(d *hostIdentityDecision) {
			d.deviceLow, d.result, d.created = nil, uuid.New(), true
		}, true},
		{"keep separate unlinked", "keep_separate", func(*hostIdentityDecision) {}, true},
		{"keep separate different devices", "keep_separate", func(d *hostIdentityDecision) {
			d.deviceLow, d.deviceHigh = deviceA, deviceB
		}, true},
		{"api key", "keep_separate", func(d *hostIdentityDecision) { d.actor, d.apiKey = "api_key", key }, true},
		{"oidc", "merge", func(d *hostIdentityDecision) {
			d.actor, d.oidcIssuer, d.oidcSubject = "oidc", "https://issuer.example", "user"
		}, true},
		{"no auth", "merge", func(d *hostIdentityDecision) { d.actor = "unauthenticated" }, true},

		{"reversed hosts", "keep_separate", func(d *hostIdentityDecision) {
			d.hostLow, d.hostHigh = d.hostHigh, d.hostLow
		}, false},
		{"same host", "keep_separate", func(d *hostIdentityDecision) { d.hostHigh = d.hostLow }, false},
		{"same address", "keep_separate", func(d *hostIdentityDecision) { d.ipHigh = d.ipLow }, false},
		{"network", "keep_separate", func(d *hostIdentityDecision) { d.ipHigh = "2001:db8::/64" }, false},
		{"unknown action", "replace", func(*hostIdentityDecision) {}, false},
		{"merge without result", "merge", func(d *hostIdentityDecision) { d.result = nil }, false},
		{"merge without name", "merge", func(d *hostIdentityDecision) { d.resultName = nil }, false},
		{"merge blank name", "merge", func(d *hostIdentityDecision) { d.resultName = " \t" }, false},
		{"merge into other device", "merge", func(d *hostIdentityDecision) { d.result = deviceB }, false},
		{"merge creates beside owner", "merge", func(d *hostIdentityDecision) {
			d.result, d.created = uuid.New(), true
		}, false},
		{"merge unlinked without creation", "merge", func(d *hostIdentityDecision) { d.deviceLow = nil }, false},
		{"merge different devices", "merge", func(d *hostIdentityDecision) { d.deviceHigh = deviceB }, false},
		{"merge same device", "merge", func(d *hostIdentityDecision) { d.deviceHigh = d.deviceLow }, false},
		{"keep separate same device", "keep_separate", func(d *hostIdentityDecision) {
			d.deviceLow, d.deviceHigh = deviceA, deviceA
		}, false},
		{"keep separate with result", "keep_separate", func(d *hostIdentityDecision) {
			d.deviceLow, d.result, d.resultName = deviceA, deviceA, "Office"
		}, false},
		{"keep separate with creation", "keep_separate", func(d *hostIdentityDecision) { d.created = true }, false},
		{"blank basis", "keep_separate", func(d *hostIdentityDecision) { d.basis = " " }, false},
		{"no evidence keys", "keep_separate", func(d *hostIdentityDecision) { d.keys = []string{} }, false},
		{"empty evidence", "keep_separate", func(d *hostIdentityDecision) { d.evidence = "{}" }, false},
		{"evidence array", "keep_separate", func(d *hostIdentityDecision) { d.evidence = `["x.local"]` }, false},
		{"missing key", "merge", func(d *hostIdentityDecision) { d.actor = "api_key" }, false},
		{"mixed actor", "merge", func(d *hostIdentityDecision) {
			d.actor, d.apiKey, d.oidcIssuer, d.oidcSubject = "api_key", key, "issuer", "user"
		}, false},
		{"unscoped subject", "merge", func(d *hostIdentityDecision) { d.actor, d.oidcSubject = "oidc", "user" }, false},
		{"blank subject", "merge", func(d *hostIdentityDecision) {
			d.actor, d.oidcIssuer, d.oidcSubject = "oidc", "issuer", " \t"
		}, false},
		{"invented key", "merge", func(d *hostIdentityDecision) { d.apiKey = key }, false},
		{"unknown actor", "merge", func(d *hostIdentityDecision) { d.actor = "unknown" }, false},
	} {
		d := newHostIdentityDecision(tc.action)
		tc.edit(&d)
		_, err = tx.ExecContext(ctx, "SAVEPOINT decision")
		require.NoError(t, err)
		err = d.insert(ctx, tx)
		if tc.valid {
			require.NoError(t, err, tc.name)
			continue
		}
		pgErr := pq.As(err)
		require.NotNil(t, pgErr, tc.name)
		assert.Equal(t, pqerror.CheckViolation, pgErr.Code, tc.name)
		_, err = tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT decision")
		require.NoError(t, err)
	}
}
