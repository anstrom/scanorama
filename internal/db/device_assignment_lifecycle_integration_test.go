//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type deviceAssignment struct {
	ID        uuid.UUID  `db:"id"`
	HostID    uuid.UUID  `db:"host_id"`
	DeviceID  uuid.UUID  `db:"device_id"`
	IPAddress string     `db:"ip_address"`
	LinkedAt  *time.Time `db:"linked_at"`
	EndedAt   *time.Time `db:"ended_at"`
	EndReason *string    `db:"end_reason"`
}

// assignmentsOf lists a host's assignments, oldest first.
func assignmentsOf(t *testing.T, f *macConflictFixture, host uuid.UUID) []deviceAssignment {
	t.Helper()
	rows := make([]deviceAssignment, 0)
	require.NoError(t, f.database.SelectContext(f.ctx, &rows, `SELECT id, host_id, device_id,
		host(ip_address) AS ip_address, linked_at, ended_at, end_reason
		FROM device_address_assignments WHERE host_id = $1
		ORDER BY recorded_at, ended_at NULLS LAST, id`, host))
	return rows
}

// assignmentAudit is every assignment row, for unchanged-state checks.
func assignmentAudit(t *testing.T, f *macConflictFixture) string {
	t.Helper()
	var snapshot string
	require.NoError(t, f.database.GetContext(f.ctx, &snapshot,
		"SELECT COALESCE(jsonb_agg(a ORDER BY a.id), '[]')::text FROM device_address_assignments a"))
	return snapshot
}

func assertOpen(t *testing.T, a deviceAssignment, host, device uuid.UUID, ip string) {
	t.Helper()
	assert.Equal(t, host, a.HostID)
	assert.Equal(t, device, a.DeviceID)
	assert.Equal(t, ip, a.IPAddress)
	assert.NotNil(t, a.LinkedAt, "new links record when they began")
	assert.Nil(t, a.EndedAt)
	assert.Nil(t, a.EndReason)
}

func assertClosed(t *testing.T, a deviceAssignment, device uuid.UUID, reason string) {
	t.Helper()
	assert.Equal(t, device, a.DeviceID, "the owner snapshot survives")
	require.NotNil(t, a.EndedAt)
	require.NotNil(t, a.EndReason)
	assert.Equal(t, reason, *a.EndReason)
	require.NotNil(t, a.LinkedAt)
	assert.False(t, a.EndedAt.Before(*a.LinkedAt), "ended %s before linked %s", a.EndedAt, a.LinkedAt)
}

func TestDeviceAssignmentLifecycle(t *testing.T) {
	f := newMACConflictFixture(t)
	devices := NewDeviceRepository(f.database)

	// The fixture's linked host starts with one open assignment.
	seeded := assignmentsOf(t, f, f.host)
	require.Len(t, seeded, 1)
	assertOpen(t, seeded[0], f.host, f.device, macConflictIP)
	require.Empty(t, assignmentsOf(t, f, f.other), "an unlinked host has no assignment")

	require.NoError(t, devices.AttachHost(f.ctx, f.device, f.other))
	first := assignmentsOf(t, f, f.other)
	require.Len(t, first, 1)
	assertOpen(t, first[0], f.other, f.device, macConflictOtherIP)

	audit := assignmentAudit(t, f)
	require.NoError(t, devices.AttachHost(f.ctx, f.device, f.other))
	assert.Equal(t, audit, assignmentAudit(t, f), "a same-owner retry records nothing")

	require.NoError(t, devices.DetachHost(f.ctx, f.device, f.other))
	detached := assignmentsOf(t, f, f.other)
	require.Len(t, detached, 1)
	assertClosed(t, detached[0], f.device, "detached")

	later, err := devices.CreateDevice(f.ctx, CreateDeviceInput{Name: "Laptop"})
	require.NoError(t, err)
	require.NoError(t, devices.AttachHost(f.ctx, later.ID, f.other))
	reattached := assignmentsOf(t, f, f.other)
	require.Len(t, reattached, 2)
	assert.Equal(t, detached[0], reattached[0], "a closed interval never changes")
	assertOpen(t, reattached[1], f.other, later.ID, macConflictOtherIP)

	// Deleting the device unlinks through the FK and closes the interval,
	// keeping the deleted owner's id on the record.
	require.NoError(t, devices.DeleteDevice(f.ctx, later.ID))
	deleted := assignmentsOf(t, f, f.other)
	require.Len(t, deleted, 2)
	assert.Equal(t, detached[0], deleted[0])
	assertClosed(t, deleted[1], later.ID, "detached")
	assert.Equal(t, seeded, assignmentsOf(t, f, f.host), "the other address is untouched")
}

func TestDeviceAssignmentReplaceRetires(t *testing.T) {
	f := newReplaceFixture(t)
	id, latest, older := f.hold(t)
	sibling := assignmentsOf(t, f.macConflictFixture, f.sibling)
	require.Len(t, sibling, 1)
	assertOpen(t, sibling[0], f.sibling, f.device, replaceSiblingIP)
	open := assignmentsOf(t, f.macConflictFixture, f.host)
	require.Len(t, open, 1)

	decision := f.reviewReplace(t)
	require.NoError(t, f.decide(decision, id))
	successor, decided := successorOf(t, f.macConflictFixture, f.host)

	retired := assignmentsOf(t, f.macConflictFixture, f.host)
	require.Len(t, retired, 1)
	assert.Equal(t, open[0].ID, retired[0].ID, "the open interval is closed, not replaced")
	assertClosed(t, retired[0], f.device, "retired")
	assert.True(t, decided.Equal(*retired[0].EndedAt), "ended %s, decided %s", retired[0].EndedAt, decided)
	assert.Equal(t, macConflictIP, retired[0].IPAddress)

	assert.Empty(t, assignmentsOf(t, f.macConflictFixture, successor), "the successor starts unassigned")
	assert.Equal(t, sibling, assignmentsOf(t, f.macConflictFixture, f.sibling), "other address")

	audit := assignmentAudit(t, f.macConflictFixture)
	require.NoError(t, f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, decision,
		DecisionActor{Kind: "api_key", APIKeyID: uuid.NewString()}))
	for _, report := range []MACConflictReport{latest, older} {
		_, err := f.repo.RecordMACConflict(f.ctx, report)
		require.NoError(t, err)
	}
	assert.Equal(t, audit, assignmentAudit(t, f.macConflictFixture), "replays record nothing")
}

func TestDeviceAssignmentReplaceRollback(t *testing.T) {
	f := newReplaceFixture(t)
	id, _, _ := f.hold(t)
	decision := f.reviewReplace(t)
	audit := assignmentAudit(t, f.macConflictFixture)
	// A deferred trigger fails at commit, after the retirement closed the interval.
	for _, ddl := range []string{
		`CREATE FUNCTION fail_assignment_replace() RETURNS trigger LANGUAGE plpgsql AS
			$$ BEGIN RAISE EXCEPTION 'forced replace failure'; END $$`,
		`CREATE CONSTRAINT TRIGGER fail_assignment_replace AFTER INSERT ON host_address_decisions
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION fail_assignment_replace()`,
	} {
		_, err := f.database.ExecContext(f.ctx, ddl)
		require.NoError(t, err)
	}
	require.Error(t, f.decide(decision, id))
	assert.Equal(t, audit, assignmentAudit(t, f.macConflictFixture), "the closed interval rolls back")
	current := assignmentsOf(t, f.macConflictFixture, f.host)
	require.Len(t, current, 1)
	assertOpen(t, current[0], f.host, f.device, macConflictIP)
}
