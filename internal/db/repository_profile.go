// Package db provides typed repository for scan profile database operations.
package db

import (
	"context"
	"database/sql"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"

	"github.com/anstrom/scanorama/internal/errors"
)

// DeviceIdentificationProfileID is the built-in profile (migration 056) that
// probes the device type classifier's ports; smart scan runs it for hosts
// whose type is unknown or low confidence.
const DeviceIdentificationProfileID = "device-identification"

// IdentificationMaxRatePPS keeps the Smart Scan fallback in sync with migration 005.
const IdentificationMaxRatePPS = 10

// FullTCPProfileID is the built-in profile (migration 018) that scans all
// 65535 TCP ports; smart scan uses it for the conditional full_tcp stage.
const FullTCPProfileID = "template-full-tcp"

// ProfileRepository implements ProfileStore against a *DB connection.
type ProfileRepository struct {
	db *DB
}

// NewProfileRepository creates a new ProfileRepository.
func NewProfileRepository(db *DB) *ProfileRepository {
	return &ProfileRepository{db: db}
}

const colPriority = "priority"

// validProfileSortColumns maps API sort keys to safe SQL column expressions.
var validProfileSortColumns = map[string]string{
	colName:      colName,
	colScanType:  colScanType,
	colCreatedAt: colCreatedAt,
	colUpdatedAt: colUpdatedAt,
	colPriority:  colPriority,
}

// scanProfileRow scans a single profile row from *sql.Rows into a *ScanProfile.
func scanProfileRow(rows *sql.Rows) (*ScanProfile, error) {
	profile := &ScanProfile{}
	var description *string
	var timing *string
	var options []byte

	err := rows.Scan(
		&profile.ID,
		&profile.Name,
		&description,
		&profile.OSFamily,
		&profile.OSPattern,
		&profile.Ports,
		&profile.ScanType,
		&timing,
		&profile.Scripts,
		&options,
		&profile.Priority,
		&profile.BuiltIn,
		&profile.CreatedAt,
		&profile.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to scan profile row: %w", err)
	}

	// Handle nullable fields.
	if description != nil {
		profile.Description = *description
	}
	if timing != nil {
		profile.Timing = *timing
	}

	// Handle JSONB options.
	if len(options) > 0 {
		profile.Options = JSONB(string(options))
	}

	return profile, nil
}

// ListProfiles retrieves profiles with filtering and pagination.
func (r *ProfileRepository) ListProfiles(ctx context.Context, filters ProfileFilters,
	offset, limit int) ([]*ScanProfile, int64, error) {
	// Build the base query.
	baseQuery := `
		SELECT id, name, description, os_family, os_pattern, ports, scan_type,
		       timing, scripts, options, priority, built_in,
		       created_at, updated_at
		FROM scan_profiles`

	// Build WHERE clause based on filters.
	var whereClause string
	var args []interface{}
	argIndex := 0

	if filters.ScanType != "" {
		whereClause += fmt.Sprintf(" AND scan_type = $%d", argIndex+1)
		args = append(args, filters.ScanType)
		argIndex++
	}
	if filters.Search != "" {
		whereClause += fmt.Sprintf(" AND name ILIKE $%d", argIndex+1)
		args = append(args, containsPattern(filters.Search))
		argIndex++
	}

	// Remove leading "AND" if we have where clauses.
	if whereClause != "" {
		whereClause = "WHERE" + whereClause[4:]
	}

	// Get total count.
	// whereClause holds fixed column names; filter values are bound as $N.
	// nosemgrep: go.lang.security.audit.database.string-formatted-query.string-formatted-query
	countQuery := fmt.Sprintf("SELECT COUNT(*) FROM scan_profiles %s", whereClause)

	var total int64
	err := r.db.QueryRowContext(ctx, countQuery, args...).Scan(&total)
	if err != nil {
		return nil, 0, sanitizeDBError("get profile count", err)
	}

	// Get paginated results.
	orderByClause := " ORDER BY priority DESC, name ASC NULLS LAST"
	if filters.SortBy != "" {
		if col, ok := validProfileSortColumns[filters.SortBy]; ok {
			dir := sortOrderASC
			if strings.EqualFold(filters.SortOrder, sortOrderDESC) {
				dir = sortOrderDESC
			}
			orderByClause = fmt.Sprintf(" ORDER BY %s %s NULLS LAST", col, dir)
		}
	}
	listQuery := fmt.Sprintf(
		"%s %s%s LIMIT $%d OFFSET $%d",
		baseQuery, whereClause, orderByClause, argIndex+1, argIndex+2)
	args = append(args, limit, offset)

	rows, err := r.db.QueryContext(ctx, listQuery, args...)
	if err != nil {
		return nil, 0, sanitizeDBError("list profiles", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			slog.Warn("error closing rows", "error", err)
		}
	}()

	var profiles []*ScanProfile
	for rows.Next() {
		profile, err := scanProfileRow(rows)
		if err != nil {
			return nil, 0, err
		}
		profiles = append(profiles, profile)
	}

	if err = rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("failed to iterate profile rows: %w", err)
	}

	if err := r.attachUsage(ctx, profiles); err != nil {
		return nil, 0, err
	}

	return profiles, total, nil
}

// attachUsage sets UsageCount and LastUsed on each profile from scan_jobs using a
// single grouped query, so a list page costs one usage query regardless of its size.
// Profiles that were never used keep the zero values.
func (r *ProfileRepository) attachUsage(ctx context.Context, profiles []*ScanProfile) error {
	if len(profiles) == 0 {
		return nil
	}

	ids := make([]string, 0, len(profiles))
	for _, p := range profiles {
		ids = append(ids, p.ID)
	}

	rows, err := r.db.QueryContext(ctx, `
		SELECT profile_id, COUNT(*), MAX(created_at)
		FROM scan_jobs
		WHERE profile_id = ANY($1)
		GROUP BY profile_id`, pq.Array(ids))
	if err != nil {
		return sanitizeDBError("get profile usage", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			slog.Warn("error closing rows", "error", err)
		}
	}()

	type usage struct {
		count    int
		lastUsed sql.NullTime
	}
	byProfile := make(map[string]usage, len(profiles))
	for rows.Next() {
		var profileID string
		var u usage
		if err := rows.Scan(&profileID, &u.count, &u.lastUsed); err != nil {
			return fmt.Errorf("failed to scan profile usage: %w", err)
		}
		byProfile[profileID] = u
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("failed to iterate profile usage rows: %w", err)
	}

	for _, p := range profiles {
		u, ok := byProfile[p.ID]
		if !ok {
			continue
		}
		p.UsageCount = u.count
		if u.lastUsed.Valid {
			t := u.lastUsed.Time
			p.LastUsed = &t
		}
	}
	return nil
}

// profileNameReserved are the characters that have a meaning of their own in a
// URL, where a profile's ID is one path segment.
const profileNameReserved = `/\?#%`

// CheckNewProfileName rejects a name whose generated ID could not be used in a
// URL path. It applies only where an ID is made from a name, so stored profiles
// are left alone, as is the name given when one is updated.
func CheckNewProfileName(name string) error {
	if name == "." || name == ".." {
		return fmt.Errorf(`profile name cannot be "." or ".."`)
	}
	if strings.ContainsAny(name, profileNameReserved) || strings.ContainsFunc(name, unicode.IsControl) {
		return fmt.Errorf(`profile name cannot contain /, \, ?, #, %% or control characters`)
	}
	return nil
}

// CreateProfile creates a new profile.
func (r *ProfileRepository) CreateProfile(ctx context.Context, input CreateProfileInput) (*ScanProfile, error) {
	if input.Name == "" {
		return nil, fmt.Errorf("profile name is required")
	}
	if err := CheckNewProfileName(input.Name); err != nil {
		return nil, errors.NewScanError(errors.CodeValidation, err.Error())
	}
	if input.ScanType == "" {
		return nil, fmt.Errorf("scan_type is required")
	}

	// Marshal options to JSON.
	var optionsJSON []byte
	if len(input.Options) > 0 {
		var err error
		if optionsJSON, err = json.Marshal(input.Options); err != nil {
			return nil, fmt.Errorf("failed to marshal options: %w", err)
		}
	}
	if optionsJSON == nil {
		optionsJSON = []byte("{}")
	}

	// Generate profile ID from name (sanitized).
	profileID := strings.ToLower(strings.ReplaceAll(input.Name, " ", "-"))
	now := time.Now().UTC()

	query := `
		INSERT INTO scan_profiles
		       (id, name, description, ports, scan_type, options, timing, priority, built_in, created_at, updated_at,
		        os_family)
		VALUES ($1, $2, $3, $4, $5, $6, $7, 0, false, $8, $9, $10)`

	// A nil slice would store NULL; the column's empty value is '{}'.
	osFamily := append([]string{}, input.OSFamily...)

	_, err := r.db.ExecContext(ctx, query, profileID, input.Name, input.Description,
		input.Ports, input.ScanType, optionsJSON, input.Timing, now, now, pq.Array(osFamily))
	if err != nil {
		if pq.As(err, pqerror.UniqueViolation) != nil {
			return nil, errors.ErrConflictWithReason("profile",
				fmt.Sprintf("a profile named %q already exists", input.Name))
		}
		return nil, sanitizeDBError("create profile", err)
	}

	profile := &ScanProfile{
		ID:          profileID,
		Name:        input.Name,
		Description: input.Description,
		Ports:       input.Ports,
		ScanType:    input.ScanType,
		Options:     JSONB(optionsJSON),
		Timing:      input.Timing,
		OSFamily:    pq.StringArray(osFamily),
		Priority:    0,
		BuiltIn:     false,
		CreatedAt:   now,
		UpdatedAt:   now,
	}

	return profile, nil
}

// GetProfile retrieves a profile by ID.
func (r *ProfileRepository) GetProfile(ctx context.Context, id string) (*ScanProfile, error) {
	query := `
		SELECT id, name, description, os_family, os_pattern, ports, scan_type,
		       timing, scripts, options, priority, built_in,
		       created_at, updated_at
		FROM scan_profiles
		WHERE id = $1`

	profile := &ScanProfile{}
	var description sql.NullString
	var timing sql.NullString
	var options []byte

	err := r.db.QueryRowContext(ctx, query, id).Scan(
		&profile.ID,
		&profile.Name,
		&description,
		&profile.OSFamily,
		&profile.OSPattern,
		&profile.Ports,
		&profile.ScanType,
		&timing,
		&profile.Scripts,
		&options,
		&profile.Priority,
		&profile.BuiltIn,
		&profile.CreatedAt,
		&profile.UpdatedAt,
	)
	if err != nil {
		if stderrors.Is(err, sql.ErrNoRows) {
			return nil, errors.ErrNotFoundWithID("profile", id)
		}
		return nil, sanitizeDBError("get profile", err)
	}

	// Handle nullable fields.
	if description.Valid {
		profile.Description = description.String
	}
	if timing.Valid {
		profile.Timing = timing.String
	}

	// Handle JSONB options.
	if len(options) > 0 {
		profile.Options = JSONB(string(options))
	}

	return profile, nil
}

// UpdateProfile updates an existing profile.
func (r *ProfileRepository) UpdateProfile(
	ctx context.Context, id string, input UpdateProfileInput,
) (*ScanProfile, error) {
	// Start a transaction.
	tx, err := r.db.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer rollbackTx(tx)

	// Check if the profile exists and is not built-in.
	// This query always returns exactly one row, avoiding sql.ErrNoRows when
	// the profile does not exist.
	var exists bool
	var builtIn bool
	err = tx.QueryRowContext(ctx,
		`
		    SELECT
		        COUNT(*) > 0,
		        COALESCE(MAX(CASE WHEN built_in THEN 1 ELSE 0 END), 0) = 1
		    FROM scan_profiles
		    WHERE id = $1`,
		id).Scan(&exists, &builtIn)
	if err != nil {
		return nil, sanitizeDBError("check profile existence", err)
	}
	if !exists {
		return nil, errors.ErrNotFoundWithID("profile", id)
	}
	if builtIn {
		return nil, errors.ErrForbidden("cannot update built-in profile")
	}

	setParts, args, err := buildProfileUpdateSetParts(input)
	if err != nil {
		return nil, err
	}
	if len(setParts) == 0 {
		return nil, fmt.Errorf("no fields to update")
	}

	// Append the WHERE clause argument and build the query.
	whereArgNum := len(args) + 1
	args = append(args, id)

	var queryBuilder strings.Builder
	queryBuilder.WriteString("UPDATE scan_profiles SET ")
	queryBuilder.WriteString(strings.Join(setParts, ", "))
	queryBuilder.WriteString(" WHERE id = $")
	queryBuilder.WriteString(strconv.Itoa(whereArgNum))

	_, err = tx.ExecContext(ctx, queryBuilder.String(), args...)
	if err != nil {
		return nil, sanitizeDBError("update profile", err)
	}

	// Commit the transaction.
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("failed to commit transaction: %w", err)
	}

	// Retrieve the updated profile.
	return r.GetProfile(ctx, id)
}

// buildProfileUpdateSetParts constructs the SET clause parts and argument slice
// for an UPDATE scan_profiles statement from the non-nil fields in input.
func buildProfileUpdateSetParts(input UpdateProfileInput) (setParts []string, args []interface{}, err error) {
	argCount := 1

	addStr := func(col string, val *string) {
		if val != nil {
			setParts = append(setParts, fmt.Sprintf("%s = $%d", col, argCount))
			args = append(args, *val)
			argCount++
		}
	}

	addStr("name", input.Name)
	addStr(colDescription, input.Description)
	addStr("scan_type", input.ScanType)
	addStr("ports", input.Ports)
	addStr("timing", input.Timing)

	if input.Scripts != nil {
		setParts = append(setParts, fmt.Sprintf("scripts = $%d", argCount))
		args = append(args, pq.Array(input.Scripts))
		argCount++
	}

	if input.OSFamily != nil {
		setParts = append(setParts, fmt.Sprintf("os_family = $%d", argCount))
		args = append(args, pq.Array(input.OSFamily))
		argCount++
	}

	if input.Options != nil {
		var optionsJSON []byte
		if optionsJSON, err = json.Marshal(input.Options); err != nil {
			return nil, nil, fmt.Errorf("failed to marshal options: %w", err)
		}
		// Merge into the stored options: keys the update leaves out keep their values.
		setParts = append(setParts, fmt.Sprintf("options = COALESCE(options, '{}'::jsonb) || $%d::jsonb", argCount))
		args = append(args, optionsJSON)
		argCount++
	}

	if input.Priority != nil {
		setParts = append(setParts, fmt.Sprintf("priority = $%d", argCount))
		args = append(args, *input.Priority)
		argCount++
	}

	// Always update the updated_at timestamp.
	setParts = append(setParts, fmt.Sprintf("updated_at = $%d", argCount))
	args = append(args, time.Now().UTC())

	return setParts, args, nil
}

// DeleteProfile deletes a profile by ID.
func (r *ProfileRepository) DeleteProfile(ctx context.Context, id string) error {
	// Start a transaction.
	tx, err := r.db.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer rollbackTx(tx)

	// Check if the profile exists and is not built-in.
	// This query always returns exactly one row, avoiding sql.ErrNoRows when
	// the profile does not exist.
	var exists bool
	var builtIn bool
	err = tx.QueryRowContext(ctx,
		`
		    SELECT
		        COUNT(*) > 0,
		        COALESCE(MAX(CASE WHEN built_in THEN 1 ELSE 0 END), 0) = 1
		    FROM scan_profiles
		    WHERE id = $1`,
		id).Scan(&exists, &builtIn)
	if err != nil {
		return sanitizeDBError("check profile existence", err)
	}
	if !exists {
		return errors.ErrNotFoundWithID("profile", id)
	}
	if builtIn {
		return errors.ErrForbidden("cannot delete built-in profile")
	}

	// Check if profile is in use by any scan jobs.
	var inUse bool
	err = tx.QueryRowContext(ctx,
		"SELECT EXISTS(SELECT 1 FROM scan_jobs WHERE profile_id = $1)",
		id).Scan(&inUse)
	if err != nil {
		return sanitizeDBError("check profile usage", err)
	}
	if inUse {
		return fmt.Errorf("cannot delete profile that is in use by scan jobs")
	}

	// Delete the profile.
	result, err := tx.ExecContext(ctx, "DELETE FROM scan_profiles WHERE id = $1", id)
	if err != nil {
		return sanitizeDBError("delete profile", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}
	if rowsAffected == 0 {
		return errors.ErrNotFoundWithID("profile", id)
	}

	// Commit the transaction.
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}

	return nil
}
