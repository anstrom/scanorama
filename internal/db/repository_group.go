// Package db provides a typed repository for host group database operations.
package db

import (
	"context"
	"database/sql"
	stderrors "errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"

	"github.com/anstrom/scanorama/internal/errors"
)

// isNoRows reports whether err is a sql.ErrNoRows sentinel.
func isNoRows(err error) bool {
	return stderrors.Is(err, sql.ErrNoRows)
}

// GroupRepository handles host group operations.
type GroupRepository struct {
	db *DB
}

// NewGroupRepository creates a new GroupRepository.
func NewGroupRepository(db *DB) *GroupRepository {
	return &GroupRepository{db: db}
}

// CreateGroup creates a new host group.
func (r *GroupRepository) CreateGroup(ctx context.Context, input CreateGroupInput) (*HostGroup, error) {
	id := uuid.New()
	now := time.Now().UTC()

	columns := []string{"id", colName, colDescription, colCreatedAt, colUpdatedAt}
	placeholders := []string{"$1", "$2", "$3", "$4", "$5"}
	args := []interface{}{id, input.Name, input.Description, now, now}
	argIndex := 6

	if input.Color != "" {
		columns = append(columns, "color")
		placeholders = append(placeholders, fmt.Sprintf("$%d", argIndex))
		args = append(args, input.Color)
		argIndex++
	}

	if input.FilterRule != nil {
		columns = append(columns, "filter_rule")
		placeholders = append(placeholders, fmt.Sprintf("$%d", argIndex))
		args = append(args, *input.FilterRule)
		argIndex++
	}
	_ = argIndex

	// Column names are fixed in code; every value is bound as $N.
	query := fmt.Sprintf( // nosemgrep: go.lang.security.audit.database.string-formatted-query.string-formatted-query
		"INSERT INTO host_groups (%s) VALUES (%s)",
		strings.Join(columns, ", "),
		strings.Join(placeholders, ", "),
	)

	_, err := r.db.ExecContext(ctx, query, args...)
	if err != nil {
		if pqErr := pq.As(err, pqerror.UniqueViolation); pqErr != nil {
			return nil, errors.ErrConflictWithReason("group", fmt.Sprintf("group name %q already exists", input.Name))
		}
		return nil, sanitizeDBError("create group", err)
	}
	return r.GetGroup(ctx, id)
}

// Keep groups that have no current members. Only a joined current host
// contributes to the count, even when old memberships still exist.
const groupsWithMemberCounts = `
		SELECT
			hg.id,
			hg.name,
			hg.description,
			COALESCE(hg.filter_rule::text, 'null') AS filter_rule,
			COALESCE(hg.color, '') AS color,
			COUNT(h.id) AS member_count,
			hg.created_at,
			hg.updated_at
		FROM host_groups hg
		LEFT JOIN host_group_members hgm ON hg.id = hgm.group_id
		LEFT JOIN hosts h ON h.id = hgm.host_id AND h.retired_at IS NULL
`

// GetGroup retrieves a host group by ID, including its member count.
func (r *GroupRepository) GetGroup(ctx context.Context, id uuid.UUID) (*HostGroup, error) {
	const query = groupsWithMemberCounts + `
		WHERE hg.id = $1
		GROUP BY hg.id, hg.name, hg.description, hg.filter_rule, hg.color, hg.created_at, hg.updated_at
	`
	g := &HostGroup{}
	var filterRuleJSON string
	err := r.db.QueryRowContext(ctx, query, id).Scan(
		&g.ID, &g.Name, &g.Description, &filterRuleJSON, &g.Color, &g.MemberCount, &g.CreatedAt, &g.UpdatedAt,
	)
	if err != nil {
		if isNoRows(err) {
			return nil, errors.ErrNotFoundWithID("group", id.String())
		}
		return nil, sanitizeDBError("get group", err)
	}
	if filterRuleJSON != colNullJSON && filterRuleJSON != "" {
		g.FilterRule = JSONB(filterRuleJSON)
	}
	return g, nil
}

// ListGroups returns all host groups with member counts.
func (r *GroupRepository) ListGroups(ctx context.Context) ([]*HostGroup, error) {
	const query = groupsWithMemberCounts + `
		GROUP BY hg.id, hg.name, hg.description, hg.filter_rule, hg.color, hg.created_at, hg.updated_at
		ORDER BY hg.name
	`
	rows, err := r.db.QueryContext(ctx, query)
	if err != nil {
		return nil, sanitizeDBError("list groups", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			slog.Warn("failed to close rows", "error", closeErr)
		}
	}()

	var groups []*HostGroup
	for rows.Next() {
		g := &HostGroup{}
		var filterRuleJSON string
		if err := rows.Scan(
			&g.ID, &g.Name, &g.Description, &filterRuleJSON, &g.Color, &g.MemberCount, &g.CreatedAt, &g.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan group row: %w", err)
		}
		if filterRuleJSON != colNullJSON && filterRuleJSON != "" {
			g.FilterRule = JSONB(filterRuleJSON)
		}
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate groups: %w", err)
	}
	return groups, nil
}

// UpdateGroup applies partial updates to an existing host group.
func (r *GroupRepository) UpdateGroup(ctx context.Context, id uuid.UUID, input UpdateGroupInput) (*HostGroup, error) {
	tx, err := r.db.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin transaction: %w", err)
	}
	defer rollbackTx(tx)

	var exists bool
	const existsQ = "SELECT EXISTS(SELECT 1 FROM host_groups WHERE id = $1)"
	if err := tx.QueryRowContext(ctx, existsQ, id).Scan(&exists); err != nil {
		return nil, sanitizeDBError("check group existence", err)
	}
	if !exists {
		return nil, errors.ErrNotFoundWithID("group", id.String())
	}

	var setParts []string
	var args []interface{}
	argIndex := 1

	addStr := func(col string, val *string) {
		if val != nil {
			setParts = append(setParts, fmt.Sprintf("%s = $%d", col, argIndex))
			args = append(args, *val)
			argIndex++
		}
	}
	addStr("name", input.Name)
	addStr(colDescription, input.Description)
	addStr("color", input.Color)

	if input.ClearFilter {
		setParts = append(setParts, "filter_rule = NULL")
	} else if input.FilterRule != nil {
		setParts = append(setParts, fmt.Sprintf("filter_rule = $%d", argIndex))
		args = append(args, *input.FilterRule)
		argIndex++
	}

	if len(setParts) == 0 {
		return nil, fmt.Errorf("no fields to update")
	}

	setParts = append(setParts, "updated_at = NOW()")

	var qb strings.Builder
	qb.WriteString("UPDATE host_groups SET ")
	qb.WriteString(strings.Join(setParts, ", "))
	fmt.Fprintf(&qb, " WHERE id = $%d", argIndex)
	args = append(args, id)

	_, err = tx.ExecContext(ctx, qb.String(), args...)
	if err != nil {
		if pqErr := pq.As(err, pqerror.UniqueViolation); pqErr != nil {
			return nil, errors.ErrConflictWithReason("group", "group name already exists")
		}
		return nil, sanitizeDBError("update group", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit: %w", err)
	}

	return r.GetGroup(ctx, id)
}

// DeleteGroup deletes a host group. Membership rows are removed by CASCADE.
func (r *GroupRepository) DeleteGroup(ctx context.Context, id uuid.UUID) error {
	result, err := r.db.ExecContext(ctx, "DELETE FROM host_groups WHERE id = $1", id)
	if err != nil {
		return sanitizeDBError("delete group", err)
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		return errors.ErrNotFoundWithID("group", id.String())
	}
	return nil
}

// Both membership writes lock current hosts in UUID order. FOR SHARE
// conflicts with a concurrent retirement and rechecks retired_at after waiting.
const lockGroupHosts = `
	SELECT id FROM hosts WHERE id = ANY($1::uuid[]) AND retired_at IS NULL
	ORDER BY id FOR SHARE`

// AddHostsToGroup adds current hosts to a group. A missing or retired ID
// rejects the whole batch. Count each newly created membership once.
func (r *GroupRepository) AddHostsToGroup(ctx context.Context, groupID uuid.UUID, hostIDs []uuid.UUID) (int64, error) {
	if len(hostIDs) == 0 {
		return 0, nil
	}
	// Report a missing group before checking the supplied host IDs.
	if err := r.requireGroup(ctx, groupID); err != nil {
		return 0, err
	}
	// EXCEPT compares sets, so duplicate IDs are harmless. Gate the
	// insert on the entire set to avoid partial changes on a stale request.
	const query = `
		WITH locked AS (` + lockGroupHosts + `),
		missing AS (
			SELECT unnest($1::uuid[]) EXCEPT SELECT id FROM locked
		), added AS (
			INSERT INTO host_group_members (host_id, group_id)
			SELECT id, $2 FROM locked WHERE NOT EXISTS (SELECT 1 FROM missing)
			ORDER BY id ON CONFLICT DO NOTHING RETURNING 1
		)
		SELECT EXISTS (SELECT 1 FROM missing), COUNT(*) FROM added`
	var missing bool
	var added int64
	err := r.db.QueryRowContext(ctx, query, pq.Array(hostIDs), groupID).Scan(&missing, &added)
	if err != nil {
		if pqErr := pq.As(err, pqerror.ForeignKeyViolation); pqErr != nil {
			return 0, membershipNotFoundError(pqErr, groupID)
		}
		return 0, sanitizeDBError("add hosts to group", err)
	}
	if missing {
		return 0, errors.ErrNotFound("one or more hosts")
	}
	return added, nil
}

// requireGroup returns a not-found error when the group does not exist.
func (r *GroupRepository) requireGroup(ctx context.Context, groupID uuid.UUID) error {
	return requireRow(ctx, r.db, groupExistsQuery, "group", groupID)
}

// groupMembersGroupFK is the foreign key from host_group_members.group_id to
// host_groups (named by PostgreSQL's default <table>_<column>_fkey scheme).
const groupMembersGroupFK = "host_group_members_group_id_fkey"

// membershipNotFoundError turns a foreign key violation on host_group_members
// into a not-found error naming the missing side: the group, or a host.
func membershipNotFoundError(pqErr *pq.Error, groupID uuid.UUID) error {
	if pqErr.Constraint == groupMembersGroupFK {
		return errors.ErrNotFoundWithID("group", groupID.String())
	}
	return errors.WrapScanError(errors.CodeNotFound, "one or more hosts not found", pqErr)
}

// RemoveHostsFromGroup removes hosts from a group and returns the number of
// memberships it deleted.
func (r *GroupRepository) RemoveHostsFromGroup(
	ctx context.Context, groupID uuid.UUID, hostIDs []uuid.UUID,
) (int64, error) {
	if len(hostIDs) == 0 {
		return 0, nil
	}
	if err := r.requireGroup(ctx, groupID); err != nil {
		return 0, err
	}
	// Ignore missing IDs and preserve membership history for retired hosts.
	const query = `DELETE FROM host_group_members
		WHERE group_id = $2 AND host_id IN (` + lockGroupHosts + `)`
	result, err := r.db.ExecContext(ctx, query, pq.Array(hostIDs), groupID)
	if err != nil {
		return 0, sanitizeDBError("remove hosts from group", err)
	}
	return rowsAffected(result, "remove hosts from group")
}

// GetGroupMembers returns a paginated list of hosts in the group.
func (r *GroupRepository) GetGroupMembers(
	ctx context.Context, groupID uuid.UUID, offset, limit int,
) ([]*Host, int64, error) {
	// Count before pagination in the same snapshot as the returned hosts.
	// Retirement cannot change the total between counting and reading a page.
	const query = `
		SELECT
			h.id,
			h.ip_address,
			h.hostname,
			h.mac_address,
			h.vendor,
			h.os_family,
			h.os_name,
			h.os_version,
			h.os_confidence,
			h.os_detected_at,
			h.os_method,
			h.os_details,
			h.discovery_method,
			h.response_time_ms,
			h.response_time_min_ms,
			h.response_time_max_ms,
			h.response_time_avg_ms,
			h.ignore_scanning,
			h.first_seen,
			h.last_seen,
			h.status,
			h.status_changed_at,
			h.previous_status,
			h.timeout_count,
			h.tags, COUNT(*) OVER () AS total
		FROM hosts h
		JOIN host_group_members hgm ON h.id = hgm.host_id
		WHERE hgm.group_id = $1 AND h.retired_at IS NULL
		ORDER BY h.ip_address
		LIMIT $2 OFFSET $3
	`
	rows, err := r.db.QueryContext(ctx, query, groupID, limit, offset)
	if err != nil {
		return nil, 0, sanitizeDBError("list group members", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			slog.Warn("failed to close rows", "error", closeErr)
		}
	}()

	var total int64
	hosts := make([]*Host, 0)
	for rows.Next() {
		host, err := scanGroupMemberRow(rows, &total)
		if err != nil {
			return nil, 0, err
		}
		hosts = append(hosts, host)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("iterate group members: %w", err)
	}
	if len(hosts) == 0 {
		// An empty page carries no window count. A later page may still
		// have members before its offset.
		if offset > 0 || limit == 0 {
			group, err := r.GetGroup(ctx, groupID)
			if err != nil {
				return nil, 0, err
			}
			return hosts, int64(group.MemberCount), nil
		}
		if err := r.requireGroup(ctx, groupID); err != nil {
			return nil, 0, err
		}
	}
	return hosts, total, nil
}

// scanGroupMemberRow scans a single row from the GetGroupMembers SELECT into a
// *Host. It mirrors the nullable-variable pattern used by scanHostRows in
// repository_host.go but without the aggregate port-count columns.
func scanGroupMemberRow(rows *sql.Rows, total *int64) (*Host, error) {
	host := &Host{}
	var vars hostScanVars

	err := rows.Scan(
		&host.ID,
		&vars.ipAddress,
		&vars.hostname,
		&vars.macAddressStr,
		&vars.vendor,
		&vars.osFamily,
		&vars.osName,
		&vars.osVersion,
		&vars.osConfidence,
		&vars.osDetectedAt,
		&vars.osMethod,
		&vars.osDetails,
		&vars.discoveryMethod,
		&vars.responseTimeMS,
		&vars.responseTimeMinMS,
		&vars.responseTimeMaxMS,
		&vars.responseTimeAvgMS,
		&vars.ignoreScanning,
		&host.FirstSeen,
		&host.LastSeen,
		&host.Status,
		&vars.statusChangedAt,
		&vars.previousStatus,
		&vars.timeoutCount,
		&host.Tags, total,
	)
	if err != nil {
		return nil, fmt.Errorf("scan group member row: %w", err)
	}

	host.IPAddress = IPAddr{IP: net.ParseIP(vars.ipAddress)}
	applyHostScanVars(host, vars)

	return host, nil
}

// rowsAffected returns the number of rows result changed, wrapping any error
// with op.
func rowsAffected(result sql.Result, op string) (int64, error) {
	n, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("%s: rows affected: %w", op, err)
	}
	return n, nil
}
