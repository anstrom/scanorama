//go:build integration

package db

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// addressCandidate is one row of host_address_candidates. incumbentDevice is
// `any` so a case can set it to nil, and the evidence fields hold raw JSON
// (or nil for SQL NULL).
type addressCandidate struct {
	host            uuid.UUID
	key             string
	incumbentDevice any
	incumbent       any
	candidate       any
}

func newAddressCandidate(host uuid.UUID, key string) addressCandidate {
	return addressCandidate{
		host: host, key: key, incumbentDevice: uuid.New(),
		incumbent: `{"mac":"02:00:00:00:00:01"}`, candidate: `{"mac":"02:00:00:00:00:02"}`,
	}
}

func (c addressCandidate) insert(ctx context.Context, database *DB) (uuid.UUID, error) {
	var id uuid.UUID
	err := database.QueryRowContext(ctx, `INSERT INTO host_address_candidates
		(host_id, evidence_key, incumbent_device_id, incumbent_evidence, candidate_evidence)
		VALUES ($1, $2, $3, $4, $5) RETURNING id`,
		c.host, c.key, c.incumbentDevice, c.incumbent, c.candidate).Scan(&id)
	return id, err
}

// candidateObservation is one row of host_address_candidate_observations.
type candidateObservation struct {
	host, candidate uuid.UUID
	kind            string
	run             uuid.UUID
	observerKind    string
	observer        uuid.UUID
	observerName    string
}

func newCandidateObservation(host, candidate, run uuid.UUID, kind string) candidateObservation {
	return candidateObservation{
		host: host, candidate: candidate, kind: kind, run: run,
		observerKind: "server", observer: uuid.New(), observerName: "scanorama",
	}
}

func (o candidateObservation) insert(ctx context.Context, database *DB) error {
	_, err := database.ExecContext(ctx, `INSERT INTO host_address_candidate_observations
		(host_id, candidate_id, observation_kind, run_id, observer_kind, observer_id, observer_name, observed_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		o.host, o.candidate, o.kind, o.run, o.observerKind, o.observer, o.observerName,
		time.Now().UTC())
	return err
}

func requireCandidateError(t *testing.T, err error, code pqerror.Code, msg string) {
	t.Helper()
	pgErr := pq.As(err)
	require.NotNil(t, pgErr, "%s: want %s, got %v", msg, code, err)
	assert.Equal(t, code, pgErr.Code, msg)
}

const insertCandidateOwner = "INSERT INTO hosts (ip_address) VALUES ($1) RETURNING id"

func TestHostAddressCandidateConstraints(t *testing.T) {
	ctx := context.Background()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	host := inventoryExec(t, database, insertCandidateOwner, "192.0.2.10")
	other := inventoryExec(t, database, insertCandidateOwner, "192.0.2.11")

	for _, tc := range []struct {
		name string
		edit func(*addressCandidate)
		code pqerror.Code // "" means valid
	}{
		{"valid", func(*addressCandidate) {}, ""},
		{"no incumbent device", func(c *addressCandidate) { c.incumbentDevice = nil }, ""},
		{"empty key", func(c *addressCandidate) { c.key = "" }, pqerror.CheckViolation},
		{"blank key", func(c *addressCandidate) { c.key = " \t" }, pqerror.CheckViolation},
		{"oversize key", func(c *addressCandidate) { c.key = strings.Repeat("a", 257) }, pqerror.CheckViolation},
		{"only null fields", func(c *addressCandidate) { c.candidate = `{"name":null}` }, pqerror.CheckViolation},
		{"null incumbent evidence", func(c *addressCandidate) { c.incumbent = nil }, pqerror.NotNullViolation},
		{"null candidate evidence", func(c *addressCandidate) { c.candidate = nil }, pqerror.NotNullViolation},
		{"empty incumbent evidence", func(c *addressCandidate) { c.incumbent = "{}" }, pqerror.CheckViolation},
		{"empty candidate evidence", func(c *addressCandidate) { c.candidate = "{}" }, pqerror.CheckViolation},
		{"array evidence", func(c *addressCandidate) { c.candidate = `["02:00:00:00:00:02"]` }, pqerror.CheckViolation},
		{"scalar evidence", func(c *addressCandidate) { c.incumbent = `"mac"` }, pqerror.CheckViolation},
		{"same evidence", func(c *addressCandidate) {
			c.candidate = `{ "mac" : "02:00:00:00:00:01" }` // jsonb equality ignores formatting
		}, pqerror.CheckViolation},
		{"same evidence with a missing field", func(c *addressCandidate) {
			c.candidate = `{"mac":"02:00:00:00:00:01","name":null}`
		}, pqerror.CheckViolation},
		{"unknown host", func(c *addressCandidate) { c.host = uuid.New() }, pqerror.ForeignKeyViolation},
	} {
		c := newAddressCandidate(host, "key:"+tc.name)
		tc.edit(&c)
		_, err := c.insert(ctx, database)
		if tc.code == "" {
			require.NoError(t, err, tc.name)
			continue
		}
		requireCandidateError(t, err, tc.code, tc.name)
	}

	var defaulted int
	require.NoError(t, database.GetContext(ctx, &defaulted, `SELECT count(*) FROM host_address_candidates
		WHERE host_id = $1 AND id IS NOT NULL AND recorded_at IS NOT NULL`, host))
	assert.Equal(t, 2, defaulted, "id and recorded_at take their defaults")

	_, err := newAddressCandidate(host, "key:valid").insert(ctx, database)
	requireCandidateError(t, err, pqerror.UniqueViolation, "evidence key repeats on its host")
	_, err = newAddressCandidate(other, "key:valid").insert(ctx, database)
	require.NoError(t, err, "evidence keys are scoped to their host")

	candidate, err := newAddressCandidate(host, "key:observed").insert(ctx, database)
	require.NoError(t, err)
	for _, tc := range []struct {
		name string
		edit func(*candidateObservation)
		code pqerror.Code
	}{
		{"unknown kind", func(o *candidateObservation) { o.kind = "import" }, pqerror.CheckViolation},
		{"unknown observer kind", func(o *candidateObservation) { o.observerKind = "user" }, pqerror.CheckViolation},
		{"empty observer name", func(o *candidateObservation) { o.observerName = "" }, pqerror.CheckViolation},
		{"blank observer name", func(o *candidateObservation) { o.observerName = " \t" }, pqerror.CheckViolation},
		{"unknown candidate", func(o *candidateObservation) { o.candidate = uuid.New() }, pqerror.ForeignKeyViolation},
	} {
		o := newCandidateObservation(host, candidate, uuid.New(), "discovery")
		tc.edit(&o)
		requireCandidateError(t, o.insert(ctx, database), tc.code, tc.name)
	}
	for _, kind := range []string{"discovery", "scan", "enrichment"} {
		for _, observerKind := range []string{"server", "agent"} {
			o := newCandidateObservation(host, candidate, uuid.New(), kind)
			o.observerKind = observerKind
			require.NoError(t, o.insert(ctx, database), "%s by %s", kind, observerKind)
		}
	}
}

// TestHostAddressCandidateObservationReplay checks that one run records at
// most one observation per host and run kind, whichever candidate it names,
// and that the key is scoped to the host and the run kind.
func TestHostAddressCandidateObservationReplay(t *testing.T) {
	ctx := context.Background()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	host := inventoryExec(t, database, insertCandidateOwner, "192.0.2.20")
	other := inventoryExec(t, database, insertCandidateOwner, "192.0.2.21")
	first, err := newAddressCandidate(host, "key:first").insert(ctx, database)
	require.NoError(t, err)
	second, err := newAddressCandidate(host, "key:second").insert(ctx, database)
	require.NoError(t, err)
	otherCandidate, err := newAddressCandidate(other, "key:first").insert(ctx, database)
	require.NoError(t, err)

	run := uuid.New()
	require.NoError(t, newCandidateObservation(host, first, run, "scan").insert(ctx, database))
	requireCandidateError(t, newCandidateObservation(host, first, run, "scan").insert(ctx, database),
		pqerror.UniqueViolation, "replay into the same candidate")
	requireCandidateError(t, newCandidateObservation(host, second, run, "scan").insert(ctx, database),
		pqerror.UniqueViolation, "replay into a different candidate")

	var observed []uuid.UUID
	require.NoError(t, database.SelectContext(ctx, &observed, `SELECT candidate_id
		FROM host_address_candidate_observations WHERE host_id = $1 AND run_id = $2`, host, run))
	assert.Equal(t, []uuid.UUID{first}, observed, "a replay leaves the first observation in place")

	require.NoError(t, newCandidateObservation(host, second, run, "enrichment").insert(ctx, database),
		"the same run id under another kind is independent")
	require.NoError(t, newCandidateObservation(other, otherCandidate, run, "scan").insert(ctx, database),
		"the same run on another host is independent")
	requireCandidateError(t, newCandidateObservation(other, first, uuid.New(), "scan").insert(ctx, database),
		pqerror.ForeignKeyViolation, "an observation cannot name another host's candidate")

	_, err = database.ExecContext(ctx, "DELETE FROM hosts WHERE id = $1", host)
	require.NoError(t, err)
	assertCandidateRows(t, database, 1, 1)
	var remaining uuid.UUID
	require.NoError(t, database.GetContext(ctx, &remaining,
		"SELECT candidate_id FROM host_address_candidate_observations"))
	assert.Equal(t, otherCandidate, remaining, "deleting one host preserves the other host's report")
}
