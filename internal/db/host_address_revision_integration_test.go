//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

const revisionOtherMAC = "02:00:00:00:00:44"

// Restore the original values in a second commit. Neither the MAC nor
// the device snapshot alone can reveal that the assignment changed.
type revisionCycle struct {
	name            string
	change, restore string
}

func revisionCycles() []revisionCycle {
	return []revisionCycle{
		{"MAC A to B to A", "UPDATE hosts SET mac_address='02:00:00:00:00:44' WHERE id=$1",
			"UPDATE hosts SET mac_address='02:00:00:00:00:11' WHERE id=$1"},
		{"device detach and relink", "UPDATE hosts SET device_id=NULL WHERE id=$1",
			"UPDATE hosts SET device_id=(SELECT id FROM devices WHERE name='Printer') WHERE id=$1"},
		{"device moved and moved back", `WITH spare AS (INSERT INTO devices(name) VALUES ('Spare') RETURNING id)
			UPDATE hosts SET device_id=(SELECT id FROM spare) WHERE id=$1`,
			"UPDATE hosts SET device_id=(SELECT id FROM devices WHERE name='Printer') WHERE id=$1"},
	}
}

func (c revisionCycle) run(t *testing.T, f *macConflictFixture) {
	t.Helper()
	for _, query := range []string{c.change, c.restore} {
		_, err := f.database.ExecContext(f.ctx, query, f.host)
		require.NoError(t, err, query)
	}
	var restored bool
	require.NoError(t, f.database.GetContext(f.ctx, &restored,
		"SELECT mac_address=$2 AND device_id=$3 FROM hosts WHERE id=$1", f.host, macConflictIncumbent, f.device))
	require.True(t, restored)
	f.before = hostHistorySnapshot(f.ctx, t, f.database, f.host)
}

// pendingByID looks rows up by ID: reports from f.report share one timestamp,
// so the page order between them is not part of the contract.
func pendingByID(t *testing.T, rows []HostAddressCandidate, id uuid.UUID) HostAddressCandidate {
	t.Helper()
	for i := range rows {
		if rows[i].ID == id {
			return rows[i]
		}
	}
	require.Failf(t, "candidate not pending", "%s", id)
	return HostAddressCandidate{}
}

func TestHostAddressRevisionPendingCandidate(t *testing.T) {
	for _, cycle := range revisionCycles() {
		t.Run(cycle.name, func(t *testing.T) {
			f := newMACConflictFixture(t)
			original := f.report(macConflictCandidate)
			first, err := f.repo.RecordMACConflict(f.ctx, original)
			require.NoError(t, err)
			stale := f.reviewSeparate(t)
			cycle.run(t, f)

			row := f.pending(t, 0, 5, 1)[0]
			assert.Equal(t, first, row.ID)
			assert.True(t, row.IncumbentChanged, "the reviewed identity is gone")
			assert.Empty(t, row.EvidenceVersion, "a changed comparison cannot be confirmed")
			assert.Equal(t, macConflictIncumbent, row.IncumbentMAC)
			assert.Equal(t, macConflictCandidate, row.CandidateMAC)
			assert.Equal(t, &f.device, row.IncumbentDeviceID)
			actor := DecisionActor{Kind: "config_key"}
			err = f.repo.DecideHostAddressCandidate(f.ctx, f.host, first, stale, actor)
			assert.True(t, apierrors.IsConflict(err), "stale confirmation: got %v", err)
			assert.Equal(t, "[]", f.addressAudit(t))

			// The same MAC pair under the new revision is a separate comparison.
			fresh := f.report("02-00-00-00-00-22")
			fresh.ObserverName = "Lab agent"
			second, err := f.repo.RecordMACConflict(f.ctx, fresh)
			require.NoError(t, err)
			assert.NotEqual(t, first, second)
			stored := f.candidates(t)
			require.Len(t, stored, 2)
			assert.NotEqual(t, stored[0].Key, stored[1].Key)
			for _, c := range stored {
				assert.Equal(t, macConflictIncumbent, c.IncumbentMAC)
				assert.Equal(t, macConflictCandidate, c.CandidateMAC)
				assert.Equal(t, f.device, c.DeviceID)
			}

			page := f.pending(t, 0, 5, 2)
			old, current := pendingByID(t, page, first), pendingByID(t, page, second)
			assert.True(t, old.IncumbentChanged)
			assert.Empty(t, old.EvidenceVersion)
			assert.False(t, current.IncumbentChanged)
			require.Len(t, current.EvidenceVersion, 64)
			assert.NotEqual(t, stale.EvidenceVersion, current.EvidenceVersion)
			assert.Equal(t, int64(1), current.ReportCount)
			assert.Equal(t, fresh.RunID, current.FirstReport.RunID)

			decision := HostAddressDecision{Action: decisionSeparate, EvidenceVersion: current.EvidenceVersion}
			require.NoError(t, f.repo.DecideHostAddressCandidate(f.ctx, f.host, second, decision, actor))
			row = f.pending(t, 0, 5, 1)[0]
			assert.Equal(t, first, row.ID, "the stale comparison is still unresolved")
			assert.True(t, row.IncumbentChanged)
			assert.Equal(t, second, f.addressHistory(t, f.host, 0, 5, 1)[0].CandidateID)

			// Delivery retries keep their original comparison.
			for want, report := range map[uuid.UUID]MACConflictReport{first: original, second: fresh} {
				got, err := f.repo.RecordMACConflict(f.ctx, report)
				require.NoError(t, err)
				assert.Equal(t, want, got)
			}
			assert.Len(t, f.observations(t), 2)
			f.assertUntouched(t)
		})
	}
}

func TestHostAddressRevisionDecidedCandidate(t *testing.T) {
	for _, cycle := range revisionCycles() {
		t.Run(cycle.name, func(t *testing.T) {
			f := newMACConflictFixture(t)
			original := f.report(macConflictCandidate)
			first, err := f.repo.RecordMACConflict(f.ctx, original)
			require.NoError(t, err)
			decision := f.reviewSeparate(t)
			actor := DecisionActor{Kind: "oidc", OIDCIssuer: "https://login.test", OIDCSubject: "reviewer"}
			require.NoError(t, f.repo.DecideHostAddressCandidate(f.ctx, f.host, first, decision, actor))
			audit := f.addressAudit(t)
			history := f.addressHistory(t, f.host, 0, 5, 1)

			// Before the cycle, a new run joins the decided comparison silently.
			before := f.report(macConflictCandidate)
			before.ObservedAt = original.ObservedAt.Add(time.Hour)
			joined, err := f.repo.RecordMACConflict(f.ctx, before)
			require.NoError(t, err)
			assert.Equal(t, first, joined)
			f.pending(t, 0, 5, 0)
			cycle.run(t, f)

			retry := DecisionActor{Kind: "config_key"}
			require.NoError(t, f.repo.DecideHostAddressCandidate(f.ctx, f.host, first, decision, retry))
			assert.Equal(t, audit, f.addressAudit(t), "an exact retry adds nothing")
			assert.Equal(t, history, f.addressHistory(t, f.host, 0, 5, 1))
			for _, report := range []MACConflictReport{original, before} {
				got, err := f.repo.RecordMACConflict(f.ctx, report)
				require.NoError(t, err)
				assert.Equal(t, first, got)
			}
			f.pending(t, 0, 5, 0)

			// The earlier keep separate covered the old revision only.
			after := f.report(macConflictCandidate)
			after.ObservedAt = original.ObservedAt.Add(2 * time.Hour)
			second, err := f.repo.RecordMACConflict(f.ctx, after)
			require.NoError(t, err)
			assert.NotEqual(t, first, second)
			row := f.pending(t, 0, 5, 1)[0]
			assert.Equal(t, second, row.ID)
			assert.False(t, row.IncumbentChanged)
			require.Len(t, row.EvidenceVersion, 64)
			assert.NotEqual(t, decision.EvidenceVersion, row.EvidenceVersion)

			assert.Equal(t, audit, f.addressAudit(t))
			assert.Equal(t, history, f.addressHistory(t, f.host, 0, 5, 1))
			f.assertUntouched(t)
		})
	}
}

// Writes that leave the MAC and device link as they were, or never commit,
// keep the comparison and the version the reviewer saw.
func TestHostAddressRevisionPreserved(t *testing.T) {
	f := newMACConflictFixture(t)
	original := f.report(macConflictCandidate)
	first, err := f.repo.RecordMACConflict(f.ctx, original)
	require.NoError(t, err)
	decision := f.reviewSeparate(t)
	committed := []struct {
		name  string
		query string
		args  []any
	}{
		{"same MAC and device", "UPDATE hosts SET mac_address=$2, device_id=$3 WHERE id=$1",
			[]any{macConflictIncumbent, f.device}},
		{"equivalent MAC spelling", "UPDATE hosts SET mac_address=$2 WHERE id=$1", []any{"02-00-00-00-00-11"}},
		{"status", "UPDATE hosts SET status='down' WHERE id=$1", nil},
		{"label", "UPDATE hosts SET custom_name='Front desk printer' WHERE id=$1", nil},
		{"tags", "UPDATE hosts SET tags=ARRAY['office','printer'] WHERE id=$1", nil},
		{"notes", "UPDATE hosts SET notes='Toner low' WHERE id=$1", nil},
	}
	rolledBack := map[string][]string{
		"MAC change":    {"UPDATE hosts SET mac_address='" + revisionOtherMAC + "' WHERE id=$1"},
		"device detach": {"UPDATE hosts SET device_id=NULL WHERE id=$1"},
		"MAC cycle": {
			"UPDATE hosts SET mac_address='" + revisionOtherMAC + "' WHERE id=$1",
			"UPDATE hosts SET mac_address='" + macConflictIncumbent + "' WHERE id=$1",
		},
	}
	check := func(name string) {
		t.Helper()
		row := f.pending(t, 0, 5, 1)[0]
		assert.Equal(t, first, row.ID, name)
		assert.False(t, row.IncumbentChanged, name)
		assert.Equal(t, decision.EvidenceVersion, row.EvidenceVersion, name)
		got, err := f.repo.RecordMACConflict(f.ctx, original)
		require.NoError(t, err, name)
		assert.Equal(t, first, got, "%s: a retry returns the same comparison", name)
	}
	for _, change := range committed {
		_, err := f.database.ExecContext(f.ctx, change.query, append([]any{f.host}, change.args...)...)
		require.NoError(t, err, change.name)
		check(change.name)
	}
	for name, steps := range rolledBack {
		tx, err := f.database.BeginTx(f.ctx)
		require.NoError(t, err)
		for _, step := range steps {
			_, err = tx.ExecContext(f.ctx, step, f.host)
			require.NoError(t, err, name)
		}
		require.NoError(t, tx.Rollback())
		check("rolled back " + name)
	}
	assert.Len(t, f.candidates(t), 1)
	// The version shown before all of these writes still confirms the review.
	require.NoError(t, f.repo.DecideHostAddressCandidate(f.ctx, f.host, first, decision,
		DecisionActor{Kind: "config_key"}))
	f.pending(t, 0, 5, 0)
}

// The report writer must read the revision after it acquires the host lock.
// A lookup in the lock statement itself can see the pre-wait revision.
func TestHostAddressRevisionConcurrentReport(t *testing.T) {
	f := newMACConflictFixture(t)
	first, err := f.repo.RecordMACConflict(f.ctx, f.report(macConflictCandidate))
	require.NoError(t, err)
	tx, err := f.database.BeginTx(f.ctx)
	require.NoError(t, err)
	defer rollbackTx(tx)
	var blocker int
	require.NoError(t, tx.GetContext(f.ctx, &blocker, "SELECT pg_backend_pid()"))
	for _, mac := range []string{revisionOtherMAC, macConflictIncumbent} {
		_, err = tx.ExecContext(f.ctx, "UPDATE hosts SET mac_address=$2 WHERE id=$1", f.host, mac)
		require.NoError(t, err)
	}
	type result struct {
		id  uuid.UUID
		err error
	}
	done := make(chan result, 1)
	report := f.report(macConflictCandidate)
	go func() {
		id, err := f.repo.RecordMACConflict(f.ctx, report)
		done <- result{id, err}
	}()
	require.Eventually(t, func() bool {
		var waiting bool
		err := f.database.GetContext(f.ctx, &waiting, recountRaceWaitingQuery, blocker)
		return err == nil && waiting
	}, recountRaceWait, recountRacePoll, "report did not wait for the host update")
	require.NoError(t, tx.Commit())
	select {
	case saved := <-done:
		require.NoError(t, saved.err)
		assert.NotEqual(t, first, saved.id)
		page := f.pending(t, 0, 5, 2)
		assert.True(t, pendingByID(t, page, first).IncumbentChanged)
		assert.False(t, pendingByID(t, page, saved.id).IncumbentChanged)
	case <-time.After(recountRaceWait):
		t.Fatal("report did not finish after the update")
	}
}
