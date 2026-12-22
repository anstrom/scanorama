// Package db provides the scan profile queries used by profile selection and
// the profile management commands.
package db

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/lib/pq"

	"github.com/anstrom/scanorama/internal/osfamily"
)

// ProfileCatalog reads and writes scan_profiles rows as whole ScanProfile
// values. ProfileRepository serves the API's filtered, paginated view of the
// same table.
type ProfileCatalog struct {
	db *DB
}

// NewProfileCatalog creates a new ProfileCatalog.
func NewProfileCatalog(db *DB) *ProfileCatalog {
	return &ProfileCatalog{db: db}
}

// ListByPriority returns every scan profile, highest priority first, then by name.
func (c *ProfileCatalog) ListByPriority(ctx context.Context) ([]*ScanProfile, error) {
	query := `
		SELECT id, name, COALESCE(description, '') AS description, os_family, os_pattern, ports, scan_type,
		       COALESCE(timing, '') AS timing, scripts, options, priority, built_in, created_at, updated_at
		FROM scan_profiles
		ORDER BY priority DESC, name ASC
	`

	rows, err := c.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("failed to query profiles: %w", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			slog.Warn("failed to close rows", "error", err)
		}
	}()

	var profiles []*ScanProfile
	for rows.Next() {
		profile := &ScanProfile{}
		err := rows.Scan(
			&profile.ID, &profile.Name, &profile.Description,
			&profile.OSFamily, &profile.OSPattern, &profile.Ports,
			&profile.ScanType, &profile.Timing, &profile.Scripts,
			&profile.Options, &profile.Priority, &profile.BuiltIn,
			&profile.CreatedAt, &profile.UpdatedAt,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan profile: %w", err)
		}
		profiles = append(profiles, profile)
	}

	return profiles, rows.Err()
}

// GetByID returns the scan profile with the given ID.
func (c *ProfileCatalog) GetByID(ctx context.Context, id string) (*ScanProfile, error) {
	query := `
		SELECT id, name, COALESCE(description, '') AS description, os_family, os_pattern, ports, scan_type,
		       COALESCE(timing, '') AS timing, scripts, options, priority, built_in, created_at, updated_at
		FROM scan_profiles
		WHERE id = $1
	`

	profile := &ScanProfile{}
	err := c.db.QueryRowContext(ctx, query, id).Scan(
		&profile.ID, &profile.Name, &profile.Description,
		&profile.OSFamily, &profile.OSPattern, &profile.Ports,
		&profile.ScanType, &profile.Timing, &profile.Scripts,
		&profile.Options, &profile.Priority, &profile.BuiltIn,
		&profile.CreatedAt, &profile.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to get profile %s: %w", id, err)
	}

	return profile, nil
}

// ListForOSFamily returns the profiles that target osFamily or target no OS
// family at all, highest priority first, then by name.
func (c *ProfileCatalog) ListForOSFamily(ctx context.Context, osFamily string) ([]*ScanProfile, error) {
	query := `
		SELECT id, name, COALESCE(description, '') AS description, os_family, os_pattern, ports, scan_type,
		       COALESCE(timing, '') AS timing, scripts, options, priority, built_in, created_at, updated_at
		FROM scan_profiles
		WHERE EXISTS (SELECT 1 FROM unnest(os_family) AS f WHERE lower(f) = ANY($1))
		   OR array_length(os_family, 1) IS NULL
		ORDER BY priority DESC, name ASC
	`

	rows, err := c.db.QueryContext(ctx, query, pq.Array(osfamily.Spellings(osFamily)))
	if err != nil {
		return nil, fmt.Errorf("failed to query profiles by OS family: %w", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			slog.Warn("failed to close rows", "error", err)
		}
	}()

	var profiles []*ScanProfile
	for rows.Next() {
		profile := &ScanProfile{}
		err := rows.Scan(
			&profile.ID, &profile.Name, &profile.Description,
			&profile.OSFamily, &profile.OSPattern, &profile.Ports,
			&profile.ScanType, &profile.Timing, &profile.Scripts,
			&profile.Options, &profile.Priority, &profile.BuiltIn,
			&profile.CreatedAt, &profile.UpdatedAt,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan profile: %w", err)
		}
		profiles = append(profiles, profile)
	}

	return profiles, rows.Err()
}

// Insert stores profile as given, including its ID and built-in flag.
func (c *ProfileCatalog) Insert(ctx context.Context, profile *ScanProfile) error {
	query := `
		INSERT INTO scan_profiles (id, name, description, os_family, os_pattern, ports,
								  scan_type, timing, scripts, options, priority, built_in,
								  created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, NOW(), NOW())
	`

	_, err := c.db.ExecContext(ctx, query,
		profile.ID, profile.Name, profile.Description,
		profile.OSFamily, profile.OSPattern, profile.Ports,
		profile.ScanType, profile.Timing, profile.Scripts,
		profile.Options, profile.Priority, profile.BuiltIn)
	if err != nil {
		return fmt.Errorf("failed to create profile: %w", err)
	}

	return nil
}

// UpdateCustom replaces the fields of a custom profile. It fails when the
// profile does not exist or is built-in.
func (c *ProfileCatalog) UpdateCustom(ctx context.Context, profile *ScanProfile) error {
	query := `
		UPDATE scan_profiles SET
			name = $2, description = $3, os_family = $4, os_pattern = $5,
			ports = $6, scan_type = $7, timing = $8, scripts = $9,
			options = $10, priority = $11, updated_at = NOW()
		WHERE id = $1 AND built_in = false
	`

	result, err := c.db.ExecContext(ctx, query,
		profile.ID, profile.Name, profile.Description,
		profile.OSFamily, profile.OSPattern, profile.Ports,
		profile.ScanType, profile.Timing, profile.Scripts,
		profile.Options, profile.Priority)
	if err != nil {
		return fmt.Errorf("failed to update profile: %w", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get affected rows: %w", err)
	}

	if rowsAffected == 0 {
		return fmt.Errorf("profile not found or is built-in")
	}

	return nil
}

// DeleteCustom removes a custom profile. It fails when the profile does not
// exist or is built-in.
func (c *ProfileCatalog) DeleteCustom(ctx context.Context, id string) error {
	query := `DELETE FROM scan_profiles WHERE id = $1 AND built_in = false`

	result, err := c.db.ExecContext(ctx, query, id)
	if err != nil {
		return fmt.Errorf("failed to delete profile: %w", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get affected rows: %w", err)
	}

	if rowsAffected == 0 {
		return fmt.Errorf("profile not found or is built-in")
	}

	return nil
}

// UsageCounts returns the number of scan jobs per profile ID; jobs with no
// profile are counted under "none".
func (c *ProfileCatalog) UsageCounts(ctx context.Context) (map[string]int, error) {
	query := `
		SELECT COALESCE(profile_id, 'none') as profile_id, COUNT(*) as usage_count
		FROM scan_jobs
		WHERE profile_id IS NOT NULL OR profile_id IS NULL
		GROUP BY profile_id
		ORDER BY usage_count DESC
	`

	rows, err := c.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("failed to get profile stats: %w", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			slog.Warn("failed to close rows", "error", err)
		}
	}()

	stats := make(map[string]int)
	for rows.Next() {
		var profileID string
		var count int

		if err := rows.Scan(&profileID, &count); err != nil {
			return nil, fmt.Errorf("failed to scan stats: %w", err)
		}

		stats[profileID] = count
	}

	return stats, rows.Err()
}
