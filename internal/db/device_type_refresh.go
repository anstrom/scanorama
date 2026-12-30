package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/anstrom/scanorama/internal/devicetype"
)

// inferredDeviceType is a classification as saveDeviceTypesSQL stores it.
type inferredDeviceType struct {
	ID         uuid.UUID             `json:"id"`
	Type       devicetype.Type       `json:"type"`
	Confidence int                   `json:"confidence"`
	Evidence   []devicetype.Evidence `json:"evidence"`
}

const saveDeviceTypesSQL = `
	UPDATE hosts
	SET device_type = v.type,
	    device_type_source = 'inferred',
	    device_type_confidence = v.confidence,
	    device_type_evidence = v.evidence
	FROM jsonb_to_recordset($1::jsonb) AS v(id uuid, type text, confidence integer, evidence jsonb)
	WHERE hosts.id = v.id`

// outdatedDeviceTypes classifies hosts and returns the results that differ from what
// is stored. It leaves out the hosts whose type a user decided on.
func outdatedDeviceTypes(hosts map[uuid.UUID]*HostSignals) []inferredDeviceType {
	var out []inferredDeviceType
	for id, host := range hosts {
		if !devicetype.ShouldApply(host.Source) {
			continue
		}
		res := host.role
		if res == nil {
			independent := devicetype.Classify(host.Signals)
			res = &independent
		}
		var stored []devicetype.Evidence
		if host.Source == string(devicetype.SourceInferred) && host.Type == res.Type &&
			host.confidence.Valid && int(host.confidence.Int64) == res.Confidence &&
			json.Unmarshal(host.evidence, &stored) == nil && slices.Equal(stored, res.Evidence) {
			continue
		}
		out = append(out, inferredDeviceType{
			ID: id, Type: res.Type, Confidence: res.Confidence, Evidence: res.Evidence,
		})
	}
	return out
}

// ListInferableHostIDs returns every host whose device type no user decided on, by ID.
func (r *HostRepository) ListInferableHostIDs(ctx context.Context) ([]uuid.UUID, error) {
	ids := make([]uuid.UUID, 0)
	if err := r.db.SelectContext(ctx, &ids, `
		SELECT id FROM hosts
		WHERE (device_type_source IN ('manual', 'confirmed')) IS NOT TRUE
		ORDER BY id`); err != nil {
		return nil, sanitizeDBError("list hosts with inferable device types", err)
	}
	return ids, nil
}

// RefreshDeviceTypes is RefreshDeviceType for a batch of hosts, at the time now
// returns. It first compares what the classifier says with what is stored, without
// holding any host, so a batch for which nothing changed locks and writes nothing.
//
// It never waits for another transaction. It returns the hosts that it could not
// refresh because one is writing to them, and how many it changed. One host that
// cannot be read fails the whole batch.
func (r *HostRepository) RefreshDeviceTypes(
	ctx context.Context, ids []uuid.UUID, now func() time.Time,
) (changed int, busy []uuid.UUID, err error) {
	signals, err := r.DeviceTypeSignals(ctx, ids, now())
	if err != nil {
		return 0, nil, err
	}
	outdated := outdatedDeviceTypes(signals)
	if len(outdated) == 0 {
		return 0, nil, nil
	}
	ids = make([]uuid.UUID, len(outdated))
	for i := range outdated {
		ids[i] = outdated[i].ID
	}
	done, err := r.refreshDeviceTypes(ctx, ids, now, lockFreeForDeviceTypeSQL)
	if err != nil {
		return 0, nil, err
	}
	busy = slices.DeleteFunc(ids, func(id uuid.UUID) bool { return slices.Contains(done.found, id) })
	return done.changed, busy, nil
}

// deviceTypeRefresh is what refreshDeviceTypes did: the hosts it found, how many of
// those have no type that a user decided on, and how many it changed.
type deviceTypeRefresh struct {
	found             []uuid.UUID
	inferred, changed int
}

// refreshDeviceTypes classifies hosts and stores what changed.
//
// It holds the hosts while it reads and writes. Whatever stores evidence or a user's
// choice locks the host too, so each comes entirely before or after: of two refreshes
// the later one sees everything the earlier one did, and never the reverse. The clock
// is read after the lock, because evidence that was stored during the wait would
// otherwise lie in the future and not count.
func (r *HostRepository) refreshDeviceTypes(
	ctx context.Context, ids []uuid.UUID, now func() time.Time, lockSQL string,
) (done deviceTypeRefresh, err error) {
	tx, err := r.db.DB.BeginTx(ctx, nil)
	if err != nil {
		return done, sanitizeDBError("begin device type refresh", err)
	}
	defer func() { _ = tx.Rollback() }()

	done, err = r.refreshDeviceTypesTx(ctx, tx, ids, now, lockSQL)
	if err != nil || done.changed == 0 {
		return done, err
	}
	if err := tx.Commit(); err != nil {
		return done, sanitizeDBError("commit device type refresh", err)
	}
	return done, nil
}

func (r *HostRepository) refreshDeviceTypesTx(
	ctx context.Context, tx *sql.Tx, ids []uuid.UUID, now func() time.Time, lockSQL string,
) (done deviceTypeRefresh, err error) {
	inferable, err := done.lock(ctx, tx, ids, lockSQL)
	if err != nil || len(inferable) == 0 {
		return done, err
	}
	signals, err := r.db.classifierSignals(ctx, tx, inferable, r.db.evidenceWindow(now()))
	if err != nil {
		return done, err
	}
	done.inferred = len(inferable)
	outdated := outdatedDeviceTypes(signals)
	if len(outdated) == 0 {
		return done, nil
	}
	batch, err := json.Marshal(outdated)
	if err != nil {
		return done, fmt.Errorf("marshal inferred device types: %w", err)
	}
	if _, err := tx.ExecContext(ctx, saveDeviceTypesSQL, string(batch)); err != nil {
		return done, sanitizeDBError("update inferred device type", err)
	}
	done.changed = len(outdated)
	return done, nil
}

// lockForDeviceTypeSQL waits for a host that another transaction holds.
// lockFreeForDeviceTypeSQL leaves it out.
const (
	lockForDeviceTypeSQL = `SELECT id, COALESCE(device_type_source, '') FROM hosts
		WHERE id = ANY($1::uuid[]) ORDER BY id FOR NO KEY UPDATE`
	lockFreeForDeviceTypeSQL = lockForDeviceTypeSQL + ` SKIP LOCKED`
)

// lock locks the hosts with one of the statements above and returns those whose type
// may be inferred.
func (d *deviceTypeRefresh) lock(
	ctx context.Context, tx *sql.Tx, ids []uuid.UUID, lockSQL string,
) (inferable []uuid.UUID, err error) {
	rows, err := tx.QueryContext(ctx, lockSQL, pq.Array(ids))
	if err != nil {
		return nil, sanitizeDBError("lock hosts for device type", err)
	}
	defer closeRows(rows)
	for rows.Next() {
		var id uuid.UUID
		var source string
		if err := rows.Scan(&id, &source); err != nil {
			return nil, fmt.Errorf("scan locked host: %w", err)
		}
		d.found = append(d.found, id)
		if devicetype.ShouldApply(source) {
			inferable = append(inferable, id)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate locked hosts: %w", err)
	}
	return inferable, nil
}

// DeviceTypeRefreshBroken distinguishes server, schema and connection failures
// from a problem with a particular host's data.
func (r *HostRepository) DeviceTypeRefreshBroken(ctx context.Context, failure error) bool {
	if pqErr := pq.As(failure); pqErr != nil {
		switch pqErr.Code.Class() {
		case "08", "25", "28", "42", "53", "57", "58":
			return true
		}
	}
	return r.db.PingContext(ctx) != nil
}
