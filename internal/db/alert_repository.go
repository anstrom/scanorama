package db

import (
	"context"
	"database/sql"
	stderrors "errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"

	"github.com/anstrom/scanorama/internal/errors"
)

// AlertRepository handles all alert-rule-related DB operations.
type AlertRepository struct {
	db *DB
}

// NewAlertRepository creates a new AlertRepository.
func NewAlertRepository(db *DB) *AlertRepository {
	return &AlertRepository{db: db}
}

const alertRuleSelectCols = `id, host_id, group_id, tag, trigger, channel_type, channel_url,
	enabled, created_at, updated_at`

// scanAlertRule scans one row into an AlertRule.
func scanAlertRule(row interface{ Scan(...interface{}) error }) (*AlertRule, error) {
	r := &AlertRule{}
	err := row.Scan(
		&r.ID, &r.HostID, &r.GroupID, &r.Tag, &r.Trigger,
		&r.ChannelType, &r.ChannelURL, &r.Enabled, &r.CreatedAt, &r.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("scan alert rule: %w", err)
	}
	return r, nil
}

// ListAlertRules returns all alert rules ordered by creation time.
func (r *AlertRepository) ListAlertRules(ctx context.Context) ([]*AlertRule, error) {
	return listAlertRules(ctx, r.db)
}

// rowsQueryer is satisfied by *sqlx.Tx and *DB.
type rowsQueryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func listAlertRules(ctx context.Context, queryer rowsQueryer) ([]*AlertRule, error) {
	q := `SELECT ` + alertRuleSelectCols + `
	      FROM alert_rules ORDER BY created_at DESC`

	rows, err := queryer.QueryContext(ctx, q)
	if err != nil {
		return nil, sanitizeDBError("list alert rules", err)
	}
	defer func() { _ = rows.Close() }()

	result := make([]*AlertRule, 0)
	for rows.Next() {
		ar, err := scanAlertRule(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, ar)
	}
	return result, rows.Err()
}

// ListAlertRulesForHost returns enabled alert rules that target a specific host directly.
func (r *AlertRepository) ListAlertRulesForHost(
	ctx context.Context, hostID uuid.UUID,
) ([]*AlertRule, error) {
	q := `SELECT ` + alertRuleSelectCols + `
	      FROM alert_rules
	      WHERE host_id = $1
	      ORDER BY created_at DESC`

	rows, err := r.db.QueryContext(ctx, q, hostID)
	if err != nil {
		return nil, sanitizeDBError("list alert rules for host", err)
	}
	defer func() { _ = rows.Close() }()

	result := make([]*AlertRule, 0)
	for rows.Next() {
		ar, err := scanAlertRule(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, ar)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(result) == 0 {
		if err := requireRow(ctx, r.db, hostExistsQuery, "host", hostID); err != nil {
			return nil, err
		}
	}
	return result, nil
}

// CreateAlertRule inserts a new alert rule.
func (r *AlertRepository) CreateAlertRule(
	ctx context.Context, input CreateAlertRuleInput,
) (*AlertRule, error) {
	q := `INSERT INTO alert_rules (host_id, group_id, tag, trigger, channel_url)
	      VALUES ($1, $2, $3, $4, $5)
	      RETURNING ` + alertRuleSelectCols

	row := r.db.QueryRowContext(ctx, q,
		input.HostID, input.GroupID, input.Tag, input.Trigger, input.ChannelURL,
	)
	ar, err := scanAlertRule(row)
	if err != nil {
		if fk := pq.As(err, pqerror.ForeignKeyViolation); fk != nil {
			switch fk.Constraint {
			case "alert_rules_host_id_fkey":
				return nil, errors.NewScanError(errors.CodeNotFound, "host not found")
			case "alert_rules_group_id_fkey":
				return nil, errors.NewScanError(errors.CodeNotFound, "group not found")
			}
		}
		return nil, sanitizeDBError("create alert rule", err)
	}
	return ar, nil
}

// GetAlertRule retrieves a single alert rule by ID.
func (r *AlertRepository) GetAlertRule(ctx context.Context, id uuid.UUID) (*AlertRule, error) {
	q := `SELECT ` + alertRuleSelectCols + `
	      FROM alert_rules WHERE id = $1`

	row := r.db.QueryRowContext(ctx, q, id)
	ar, err := scanAlertRule(row)
	if stderrors.Is(err, sql.ErrNoRows) {
		return nil, errors.NewScanError(errors.CodeNotFound, "alert rule not found")
	}
	if err != nil {
		return nil, sanitizeDBError("get alert rule", err)
	}
	return ar, nil
}

// UpdateAlertRule applies partial updates to an alert rule.
func (r *AlertRepository) UpdateAlertRule(
	ctx context.Context, id uuid.UUID, input UpdateAlertRuleInput,
) (*AlertRule, error) {
	q := `UPDATE alert_rules SET
	          trigger     = COALESCE($2, trigger),
	          channel_url = COALESCE($3, channel_url),
	          enabled     = COALESCE($4, enabled),
	          updated_at  = NOW()
	      WHERE id = $1
	      RETURNING ` + alertRuleSelectCols

	row := r.db.QueryRowContext(ctx, q, id, input.Trigger, input.ChannelURL, input.Enabled)
	ar, err := scanAlertRule(row)
	if stderrors.Is(err, sql.ErrNoRows) {
		return nil, errors.NewScanError(errors.CodeNotFound, "alert rule not found")
	}
	if err != nil {
		return nil, sanitizeDBError("update alert rule", err)
	}
	return ar, nil
}

// DeleteAlertRule removes an alert rule by ID.
func (r *AlertRepository) DeleteAlertRule(ctx context.Context, id uuid.UUID) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM alert_rules WHERE id = $1`, id)
	if err != nil {
		return sanitizeDBError("delete alert rule", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return errors.NewScanError(errors.CodeNotFound, "alert rule not found")
	}
	return nil
}

// ClaimStatusTransitions returns the host status transitions not yet checked
// against the alert rules, oldest first, with the rules to check them against.
// It marks the transitions as evaluated in the same transaction, so each one is
// returned once, and none is marked when the call fails.
//
// Rows another transaction has locked are left for the next call. The rules are
// read after the transitions, so a rule that existed before a transition was
// committed is always among them.
func (r *AlertRepository) ClaimStatusTransitions(
	ctx context.Context,
) ([]StatusTransitionRow, []*AlertRule, error) {
	tx, err := r.db.BeginTx(ctx)
	if err != nil {
		return nil, nil, sanitizeDBError("begin claim status transitions", err)
	}
	defer rollbackTx(tx)

	transitions, err := claimStatusTransitions(ctx, tx)
	if err != nil {
		return nil, nil, err
	}
	if len(transitions) == 0 {
		return transitions, make([]*AlertRule, 0), nil
	}
	rules, err := listAlertRules(ctx, tx)
	if err != nil {
		return nil, nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, sanitizeDBError("commit claim status transitions", err)
	}
	return transitions, rules, nil
}

func claimStatusTransitions(ctx context.Context, queryer rowsQueryer) ([]StatusTransitionRow, error) {
	q := `WITH pending AS (
	          SELECT id FROM host_status_events
	          WHERE alert_evaluated_at IS NULL
	          FOR UPDATE SKIP LOCKED
	      ), claimed AS (
	          UPDATE host_status_events se
	          SET alert_evaluated_at = NOW()
	          FROM pending p
	          WHERE se.id = p.id
	          RETURNING se.host_id, se.from_status, se.to_status, se.changed_at
	      )
	      SELECT c.host_id, c.from_status, c.to_status, c.changed_at, h.tags
	      FROM claimed c
	      JOIN hosts h ON h.id = c.host_id
	      ORDER BY c.changed_at`

	rows, err := queryer.QueryContext(ctx, q)
	if err != nil {
		return nil, sanitizeDBError("claim status transitions", err)
	}
	defer func() { _ = rows.Close() }()

	result := make([]StatusTransitionRow, 0)
	for rows.Next() {
		var row StatusTransitionRow
		var tags pq.StringArray
		if err := rows.Scan(
			&row.HostID, &row.FromStatus, &row.ToStatus, &row.ChangedAt, &tags,
		); err != nil {
			return nil, fmt.Errorf("scan status transition row: %w", err)
		}
		row.Tags = []string(tags)
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		return nil, sanitizeDBError("claim status transitions", err)
	}
	return result, nil
}
