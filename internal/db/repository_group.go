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

func (r *GroupRepository) groupCounts(
	ctx context.Context, query string, args ...any,
) (statement string, values []any, err error) {
	params := &sqlArgs{values: args}
	d, err := r.db.memberIDs(ctx, params)
	if d != "" {
		query = strings.Replace(query, "COUNT(hgm.host_id)", "COUNT(DISTINCT "+d.id("hgm.host_id")+")", 1)
	}
	return query, params.values, err
}

// GetGroup retrieves a host group by ID, including its member count.
func (r *GroupRepository) GetGroup(ctx context.Context, id uuid.UUID) (*HostGroup, error) {
	const query = `
		SELECT
			hg.id,
			hg.name,
			hg.description,
			COALESCE(hg.filter_rule::text, 'null') AS filter_rule,
			COALESCE(hg.color, '') AS color,
			COUNT(hgm.host_id) AS member_count,
			hg.created_at,
			hg.updated_at
		FROM host_groups hg
		LEFT JOIN host_group_members hgm ON hg.id = hgm.group_id
		WHERE hg.id = $1
		GROUP BY hg.id, hg.name, hg.description, hg.filter_rule, hg.color, hg.created_at, hg.updated_at
	`
	g := &HostGroup{}
	var filterRuleJSON string
	sqlText, args, err := r.groupCounts(ctx, query, id)
	if err != nil {
		return nil, err
	}
	err = r.db.QueryRowContext(ctx, sqlText, args...).Scan(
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
	const query = `
		SELECT
			hg.id,
			hg.name,
			hg.description,
			COALESCE(hg.filter_rule::text, 'null') AS filter_rule,
			COALESCE(hg.color, '') AS color,
			COUNT(hgm.host_id) AS member_count,
			hg.created_at,
			hg.updated_at
		FROM host_groups hg
		LEFT JOIN host_group_members hgm ON hg.id = hgm.group_id
		GROUP BY hg.id, hg.name, hg.description, hg.filter_rule, hg.color, hg.created_at, hg.updated_at
		ORDER BY hg.name
	`
	sqlText, args, err := r.groupCounts(ctx, query)
	if err != nil {
		return nil, err
	}
	rows, err := r.db.QueryContext(ctx, sqlText, args...)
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
		return nil, errors.NewScanError(errors.CodeValidation,
			"no fields to update: send name, description or color")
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

// Member changes are one statement each. requested_hosts is the hosts that
// exist, locked so that none can be deleted before the change is made, and
// missing_hosts the requested IDs that belong to no host. Nothing is changed
// when any is missing. The hosts are locked in ID order, as a host merge locks
// them, so that the two cannot deadlock.
const (
	memberHostsCTE = `
		WITH requested_hosts AS (
			SELECT id FROM hosts WHERE id = ANY($2::uuid[]) ORDER BY id FOR KEY SHARE
		), missing_hosts AS (
			SELECT unnest($2::uuid[]) AS id EXCEPT SELECT id FROM requested_hosts
		), changed AS (`
	memberCountsSelect = `
			RETURNING host_id
		)
		SELECT (SELECT count(*) FROM changed), ARRAY(SELECT id FROM missing_hosts ORDER BY id)`

	addMembersQuery = memberHostsCTE + `
			INSERT INTO host_group_members (host_id, group_id)
			SELECT id, $1::uuid FROM requested_hosts WHERE NOT EXISTS (SELECT 1 FROM missing_hosts)
			ON CONFLICT DO NOTHING` + memberCountsSelect
	removeMembersQuery = memberHostsCTE + `
			DELETE FROM host_group_members
			WHERE group_id = $1 AND host_id IN (SELECT id FROM requested_hosts)
				AND NOT EXISTS (SELECT 1 FROM missing_hosts)` + memberCountsSelect
)

// AddHostsToGroup adds hosts to a group and returns the number of memberships
// it created. Existing memberships and repeated IDs are ignored, so they do not
// count. An ID that belongs to no host is a not-found error naming it, and then
// no host is added.
func (r *GroupRepository) AddHostsToGroup(ctx context.Context, groupID uuid.UUID, hostIDs []uuid.UUID) (int64, error) {
	return r.changeMembers(ctx, "add hosts to group", addMembersQuery, groupID, hostIDs)
}

// RemoveHostsFromGroup removes hosts from a group and returns the number of
// memberships it deleted. A host that is not a member does not count. An ID
// that belongs to no host is a not-found error naming it, and then no host is
// removed.
func (r *GroupRepository) RemoveHostsFromGroup(
	ctx context.Context, groupID uuid.UUID, hostIDs []uuid.UUID,
) (int64, error) {
	return r.changeMembers(ctx, "remove hosts from group", removeMembersQuery, groupID, hostIDs)
}

// changeMembers runs addMembersQuery or removeMembersQuery.
func (r *GroupRepository) changeMembers(
	ctx context.Context, operation, query string, groupID uuid.UUID, hostIDs []uuid.UUID,
) (int64, error) {
	if len(hostIDs) == 0 {
		return 0, nil
	}
	// Check the group first: when both the group and a host are missing, the
	// group is what the caller should hear about.
	if err := r.requireGroup(ctx, groupID); err != nil {
		return 0, err
	}
	var changed int64
	var missing pq.StringArray
	err := r.db.QueryRowContext(ctx, query, groupID, pq.Array(hostIDs)).Scan(&changed, &missing)
	if err != nil {
		// The group may have been deleted since it was checked. The hosts
		// are locked, so no other foreign key can fire.
		if pq.As(err, pqerror.ForeignKeyViolation) != nil {
			return 0, errors.ErrNotFoundWithID("group", groupID.String())
		}
		return 0, sanitizeDBError(operation, err)
	}
	if len(missing) > 0 {
		return 0, hostsNotFoundError(missing)
	}
	return changed, nil
}

// hostsNotFoundError names the requested host IDs that belong to no host.
func hostsNotFoundError(ids []string) error {
	if len(ids) == 1 {
		return errors.ErrNotFoundWithID("host", ids[0])
	}
	return errors.NewScanError(errors.CodeNotFound,
		fmt.Sprintf("hosts with IDs %s not found", strings.Join(ids, ", ")))
}

// requireGroup returns a not-found error when the group does not exist.
func (r *GroupRepository) requireGroup(ctx context.Context, groupID uuid.UUID) error {
	return requireRow(ctx, r.db, groupExistsQuery, "group", groupID)
}

func (r *GroupRepository) searchGroupMembers(
	ctx context.Context, groupID uuid.UUID, offset, limit int, search string,
) ([]*Host, int64, error) {
	if err := r.requireGroup(ctx, groupID); err != nil {
		return nil, 0, err
	}
	filters := &HostFilters{Search: search, SortBy: "ip_address", SortOrder: "asc",
		Expr: &FilterExpr{Field: filterFieldGroup, Cmp: filterCmpIs, Value: groupID.String()}}
	return NewHostRepository(r.db).ListHosts(ctx, filters, offset, limit)
}

// GetGroupMembers filters a group's hosts as the host search does before
// paginating them.
func (r *GroupRepository) GetGroupMembers(
	ctx context.Context, groupID uuid.UUID, offset, limit int, search string,
) ([]*Host, int64, error) {
	if search != "" {
		read, release, err := r.db.knowledgeInventory(ctx)
		if err != nil {
			return nil, 0, err
		}
		defer release()
		return r.searchGroupMembers(read, groupID, offset, limit, search)
	}
	if v := r.db.inventory(ctx); v != nil {
		groups, err := v.membership(ctx)
		if err != nil {
			return nil, 0, err
		}
		if len(groups) > 0 {
			return r.searchGroupMembers(ctx, groupID, offset, limit, "")
		}
	}

	matchingMembers := `
		FROM hosts h
		JOIN host_group_members hgm ON h.id = hgm.host_id
		WHERE hgm.group_id = $1
	`
	var total int64
	err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) `+matchingMembers, groupID,
	).Scan(&total)
	if err != nil {
		return nil, 0, sanitizeDBError("count group members", err)
	}
	if total == 0 {
		if err := r.requireGroup(ctx, groupID); err != nil {
			return nil, 0, err
		}
		return make([]*Host, 0), 0, nil
	}

	query := `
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
			h.tags
		` + matchingMembers + `
		ORDER BY h.ip_address, h.id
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

	hosts := make([]*Host, 0)
	for rows.Next() {
		host, err := scanGroupMemberRow(rows)
		if err != nil {
			return nil, 0, err
		}
		hosts = append(hosts, host)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("iterate group members: %w", err)
	}
	return hosts, total, nil
}

// scanGroupMemberRow scans a single row from the GetGroupMembers SELECT into a
// *Host. It mirrors the nullable-variable pattern used by scanHostRows in
// repository_host.go but without the aggregate port-count columns.
func scanGroupMemberRow(rows *sql.Rows) (*Host, error) {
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
		&host.Tags,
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
