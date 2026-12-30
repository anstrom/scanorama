package db

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"

	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

// DecisionRepository stores what operators decided about hosts.
type DecisionRepository struct {
	db *DB
}

// NewDecisionRepository creates a DecisionRepository.
func NewDecisionRepository(database *DB) *DecisionRepository {
	return &DecisionRepository{db: database}
}

// DecisionConflictError means that a decision does not name the live decisions
// that it replaces or undoes. It is a conflict for the errors package.
type DecisionConflictError struct {
	Current []string // the IDs of the live decisions, oldest first
}

func (e *DecisionConflictError) Error() string { return e.Unwrap().Error() }

func (*DecisionConflictError) Unwrap() error {
	return apierrors.ErrConflictWithReason("host", "the decisions about this host have changed; check the current ones")
}

// StoredDecision is a decision in the history of a host. State is live,
// superseded or revoked, and empty for a revocation. Whether a live decision is
// inactive depends on the evidence, see identity.Resolution.States.
type StoredDecision struct {
	identity.OperatorDecision
	State identity.DecisionState
}

// Decide stores a decision and returns it with its ID and time. OS decisions
// update the displayed OS under the same lock. The errors are a validation error
// for an address that the host does not have, not found for the host, or a
// DecisionConflictError.
func (r *DecisionRepository) Decide(
	ctx context.Context, hostID uuid.UUID, d identity.CheckedDecision,
) (*identity.OperatorDecision, error) {
	tx, err := r.db.BeginTx(ctx)
	if err != nil {
		return nil, sanitizeDBError("begin decision", err)
	}
	defer rollbackTx(tx)
	stored, restore, err := recordDecision(ctx, tx, hostID, d)
	if err != nil {
		return nil, err
	}
	hosts := NewHostRepository(r.db)
	switch {
	case stored.IsOSPin():
		os := ManualOS{
			Family: stored.Release.Family, Name: d.OSName(), Version: stored.Release.Version, Reason: stored.Reason,
		}
		err = os.apply(ctx, tx, []uuid.UUID{hostID})
	case restore:
		err = hosts.showDetectedOS(ctx, tx, []uuid.UUID{hostID}, false)
	}
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, sanitizeDBError("commit decision", err)
	}
	if stored.IsOSPin() || restore {
		hosts.reclassifyAfterEdit(ctx, hostID)
	} else if stored.Kind == productcatalog.Hardware || stored.Action == identity.ActionRevoke {
		hosts.scoreAfterEdit(ctx, []uuid.UUID{hostID})
	}
	return stored, nil
}

// Live reads the live decisions of many hosts in one query, oldest first. A host
// without any is left out.
func (r *DecisionRepository) Live(
	ctx context.Context, hostIDs []uuid.UUID,
) (map[uuid.UUID][]identity.OperatorDecision, error) {
	return liveDecisions(ctx, r.db, hostIDs)
}

// decisionHistory reads a part of the decisions of a host, newest first, and how many
// there are. q is a snapshot (see IdentityRepository.DecisionHistory).
func decisionHistory(
	ctx context.Context, q *sql.Tx, hostID uuid.UUID, offset, limit int,
) ([]StoredDecision, int, error) {
	var total int
	err := q.QueryRowContext(ctx, `SELECT count(d.id) FROM hosts h
		LEFT JOIN identity_decisions d ON d.host_id = h.id WHERE h.id = $1 GROUP BY h.id`, hostID).Scan(&total)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, apierrors.ErrNotFoundWithID("host", hostID.String())
	}
	if err != nil {
		return nil, 0, sanitizeDBError("count decisions", err)
	}
	page := make([]StoredDecision, 0)
	err = readDecisions(ctx, q, func(_ uuid.UUID, d *StoredDecision) { page = append(page, *d) },
		`WHERE d.host_id = $1 ORDER BY d.decided_at DESC, d.id DESC OFFSET $2 LIMIT $3`, hostID, offset, limit)
	return page, total, err
}

// The functions below take part in the transaction of the caller. Each locks the
// host first, unless the caller has, so a caller that locks several hosts does
// that beforehand in the order of their IDs (see MergeHosts).

// recordDecision stores a decision and reports whether to refresh the detected OS.
func recordDecision(
	ctx context.Context, tx *sqlx.Tx, hostID uuid.UUID, d identity.CheckedDecision,
) (*identity.OperatorDecision, bool, error) {
	host, err := lockDecisionHost(ctx, tx, hostID)
	if err != nil {
		return nil, false, err
	}
	stored, err := host.record(ctx, tx, d.Decision())
	if err != nil {
		return nil, false, err
	}
	return stored, host.refreshDetectionAfter(stored), nil
}

// recordOSPin stores a selected OS in place of the live pins of the host, whatever
// they are: the last one wins. A pin also ends a rejection of the same OS.
func recordOSPin(
	ctx context.Context, tx *sqlx.Tx, hostID uuid.UUID, pin identity.CheckedOSPin,
) (*identity.OperatorDecision, error) {
	host, err := lockDecisionHost(ctx, tx, hostID)
	if err != nil {
		return nil, err
	}
	d := pin.Pin()
	d.Supersedes, _ = d.Current(host.live, nil)
	return host.record(ctx, tx, d)
}

// resetOSPins undoes the live pins of the host. Without any it stores nothing and
// returns nil.
func resetOSPins(ctx context.Context, tx *sqlx.Tx, hostID uuid.UUID) (*identity.OperatorDecision, error) {
	host, err := lockDecisionHost(ctx, tx, hostID)
	if err != nil {
		return nil, err
	}
	reset := identity.OperatorDecision{Action: identity.ActionRevoke}
	for i := range host.live {
		if d := &host.live[i]; d.IsOSPin() {
			reset.Supersedes = append(reset.Supersedes, d.ID)
		}
	}
	if len(reset.Supersedes) == 0 {
		return nil, nil
	}
	return host.record(ctx, tx, reset)
}

// moveDecisions gives all decisions of a host to another one, with their state. It
// has to run before the source is deleted. The caller has locked both.
func moveDecisions(ctx context.Context, tx *sqlx.Tx, targetID, sourceID uuid.UUID) error {
	_, err := tx.ExecContext(ctx, `UPDATE identity_decisions SET host_id = $1 WHERE host_id = $2`, targetID, sourceID)
	return sanitizeDBError("move decisions", err)
}

// decisionHost is a host that this transaction has locked.
type decisionHost struct {
	id      uuid.UUID
	address string                      // "" if it has none now
	live    []identity.OperatorDecision // oldest first
}

func lockDecisionHost(ctx context.Context, tx *sqlx.Tx, id uuid.UUID) (*decisionHost, error) {
	host := &decisionHost{id: id}
	err := tx.QueryRowContext(ctx, `SELECT CASE WHEN ip_vacated THEN '' ELSE host(ip_address) END
		FROM hosts WHERE id = $1 FOR NO KEY UPDATE`, id).Scan(&host.address)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apierrors.ErrNotFoundWithID("host", id.String())
	}
	if err != nil {
		return nil, sanitizeDBError("lock host for decision", err)
	}
	// After the lock, to see what the transaction before this one has stored.
	live, err := liveDecisions(ctx, tx, []uuid.UUID{id})
	host.live = live[id]
	return host, err
}

// A rejection or an undo can change the detection even without a pin.
// Keep the manual fields when another pin survives.
func (h *decisionHost) refreshDetectionAfter(d *identity.OperatorDecision) bool {
	if d.IsOSPin() || (d.Action != identity.ActionRevoke && d.Kind != productcatalog.OS) {
		return false
	}
	changed := d.Kind == productcatalog.OS
	for i := range h.live {
		old := &h.live[i]
		if old.Kind != productcatalog.OS {
			continue
		}
		if slices.Contains(d.Supersedes, old.ID) {
			changed = true
		} else if old.IsOSPin() {
			return false
		}
	}
	return changed
}

// record stores a new decision.
func (h *decisionHost) record(
	ctx context.Context, tx *sqlx.Tx, d identity.OperatorDecision,
) (*identity.OperatorDecision, error) {
	d.ID, d.DecidedAt = uuid.NewString(), time.Now()
	return h.store(ctx, tx, d)
}

// store compares a checked decision, which has an ID and a time, with the host and
// stores it.
func (h *decisionHost) store(
	ctx context.Context, tx *sqlx.Tx, d identity.OperatorDecision,
) (*identity.OperatorDecision, error) {
	if err := d.CheckAddress(h.address); err != nil {
		return nil, err
	}
	var ended []identity.OperatorDecision
	if d.Action == identity.ActionRevoke {
		// Only for the current IDs of a conflict. An ID that is no UUID is unknown.
		err := readDecisions(ctx, tx, func(_ uuid.UUID, named *StoredDecision) {
			ended = append(ended, named.OperatorDecision)
		}, `WHERE d.host_id = $1 AND l.decision_id IS NULL AND d.id::text = ANY($2)`, h.id, pq.Array(d.Supersedes))
		if err != nil {
			return nil, err
		}
	}
	current, ok := d.Current(h.live, ended)
	if !ok {
		return nil, &DecisionConflictError{Current: current}
	}
	// All of them, or for a revocation those it names, oldest first.
	d.Supersedes = slices.DeleteFunc(current, func(id string) bool { return !slices.Contains(d.Supersedes, id) })
	// As PostgreSQL stores it, so that the decision reads the same again.
	d.DecidedAt = d.DecidedAt.UTC().Truncate(time.Microsecond)
	if err := insertDecision(ctx, tx, h.id, &d); err != nil {
		return nil, err
	}
	return &d, nil
}

func insertDecision(ctx context.Context, tx *sqlx.Tx, hostID uuid.UUID, d *identity.OperatorDecision) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO identity_decisions (id, host_id, action, kind, address, transport, port, virtual_host,
			product_id, label, family, version, edition, build, confirmed, reason, decided_at)
		VALUES ($1, $2, $3, $4, NULLIF($5, '')::inet, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)`,
		d.ID, hostID, string(d.Action), string(d.Kind), d.Scope.Address, d.Scope.Transport, d.Scope.Port,
		d.Scope.VirtualHost, d.Target.ProductID, d.Target.Label, d.Release.Family, d.Release.Version,
		d.Release.Edition, d.Release.Build, d.Confirmed, d.Reason, d.DecidedAt)
	if err != nil {
		return sanitizeDBError("store decision", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO identity_decision_supersedes (decision_id, superseded_id)
		SELECT $1, unnest($2::uuid[])`, d.ID, pq.Array(d.Supersedes)); err != nil {
		return sanitizeDBError("store superseded decisions", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM identity_live_decisions
		WHERE host_id = $1 AND decision_id = ANY($2::uuid[])`, hostID, pq.Array(d.Supersedes)); err != nil {
		return sanitizeDBError("end superseded decisions", err)
	}
	if d.Action == identity.ActionRevoke {
		return nil
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO identity_live_decisions (host_id, decision_id) VALUES ($1, $2)`,
		hostID, d.ID)
	return sanitizeDBError("store live decision", err)
}

func liveDecisions(
	ctx context.Context, q rowsQueryer, hostIDs []uuid.UUID,
) (map[uuid.UUID][]identity.OperatorDecision, error) {
	live := make(map[uuid.UUID][]identity.OperatorDecision)
	err := readDecisions(ctx, q, func(host uuid.UUID, d *StoredDecision) {
		live[host] = append(live[host], d.OperatorDecision)
	}, `WHERE l.host_id = ANY($1::uuid[]) ORDER BY d.decided_at, d.id`, pq.Array(hostIDs))
	return live, err
}

// decisionsSQL selects decisions d. The row l exists for a live one. Any other
// was ended by the decision e.
const decisionsSQL = `
	SELECT d.host_id, d.id, d.action, d.kind, COALESCE(host(d.address), ''), d.transport, d.port, d.virtual_host,
	       d.product_id, d.label, d.family, d.version, d.edition, d.build, d.confirmed, d.reason, d.decided_at,
	       ARRAY(SELECT ended.id::text FROM identity_decision_supersedes o
	             JOIN identity_decisions ended ON ended.id = o.superseded_id
	             WHERE o.decision_id = d.id ORDER BY ended.decided_at, ended.id),
	       CASE WHEN d.action = 'revoke' THEN '' WHEN l.decision_id IS NOT NULL THEN 'live'
	            WHEN e.action = 'revoke' THEN 'revoked' ELSE 'superseded' END
	FROM identity_decisions d
	LEFT JOIN identity_live_decisions l ON l.host_id = d.host_id AND l.decision_id = d.id
	LEFT JOIN identity_decision_supersedes s ON s.superseded_id = d.id
	LEFT JOIN identity_decisions e ON e.id = s.decision_id
	`

// readDecisions calls emit for each decision that the rest of the query selects.
func readDecisions(
	ctx context.Context, q rowsQueryer, emit func(host uuid.UUID, d *StoredDecision), rest string, args ...any,
) error {
	rows, err := q.QueryContext(ctx, decisionsSQL+rest, args...)
	if err != nil {
		return sanitizeDBError("read decisions", err)
	}
	defer closeRows(rows)
	for rows.Next() {
		var host uuid.UUID
		var d StoredDecision
		var at identity.Endpoint
		if err := rows.Scan(&host, &d.ID, &d.Action, &d.Kind, &at.Address, &at.Transport, &at.Port, &at.VirtualHost,
			&d.Target.ProductID, &d.Target.Label, &d.Release.Family, &d.Release.Version, &d.Release.Edition,
			&d.Release.Build, &d.Confirmed, &d.Reason, &d.DecidedAt, pq.Array(&d.Supersedes), &d.State); err != nil {
			return sanitizeDBError("read decision", err)
		}
		d.DecidedAt = d.DecidedAt.UTC()
		switch d.Kind {
		case productcatalog.Software:
			d.Scope = identity.EndpointScope(at)
		case productcatalog.Hardware, productcatalog.OS:
			d.Scope = identity.HostScope()
		}
		emit(host, &d)
	}
	return sanitizeDBError("read decisions", rows.Err())
}
