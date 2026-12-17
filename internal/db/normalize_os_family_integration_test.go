//go:build integration

package db

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestNormalizeOSFamilyMigration pins migration 052 (#1384): nmap product
// lines stored as os_family become a normalized family and the raw value
// moves to os_details. The rows are the ones seen on the live test instance.
// The migration has already run on the test database, so the test re-runs it
// in a transaction it rolls back.
func TestNormalizeOSFamilyMigration(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()

	migration, err := migrationFiles.ReadFile("052_normalize_os_family.sql")
	require.NoError(t, err)

	tx, err := database.BeginTxx(ctx, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })

	cases := []struct {
		ip, family, name string
		details          *string
		wantFamily       *string
		wantRawFamily    string
	}{
		{"198.18.47.1", "2-Series", "Crestron XPanel control system", nil, strPtr("Embedded"), "2-Series"},
		{"198.18.47.2", "Xbox 360", "Microsoft Xbox 360 Dashboard", nil, strPtr("Embedded"), "Xbox 360"},
		{"198.18.47.3", "VM Server", "Oracle VM Server 3.4.2 (Linux 4.1)", nil, strPtr("Linux"), "VM Server"},
		{"198.18.47.4", "embedded", "Garmin Virb Elite action camera", nil, strPtr("Embedded"), "embedded"},
		{"198.18.47.5", "Mac OS X", "Apple macOS 12", nil, strPtr("macOS"), "Mac OS X"},
		{"198.18.47.6", "IOS", "Cisco IOS 15.2", nil, strPtr("Embedded"), "IOS"},
		{"198.18.47.7", "Linux", "Linux 5.3 - 5.4", nil, strPtr("Linux"), ""},
		{"198.18.47.8", "", "", nil, nil, ""},
		{"198.18.47.9", "FreeBSD", "FreeBSD 13", strPtr(`{"vendor":"FreeBSD"}`), strPtr("BSD"), ""},
		// General-purpose systems map to Other, as the scanner does.
		{"198.18.47.10", "Solaris", "Oracle Solaris 11", nil, strPtr("Other"), "Solaris"},
		{"198.18.47.11", "AIX", "IBM AIX 7.1", nil, strPtr("Other"), "AIX"},
		{"198.18.47.12", "HP-UX", "HP-UX 11i", nil, strPtr("Other"), "HP-UX"},
		{"198.18.47.13", "OpenVMS", "HP OpenVMS 8.4", nil, strPtr("Other"), "OpenVMS"},
		{"198.18.47.14", "IRIX", "SGI IRIX 6.5", nil, strPtr("Other"), "IRIX"},
		{"198.18.47.15", "Chrome OS", "Google Chrome OS (Linux 5.4)", nil, strPtr("Other"), "Chrome OS"},
	}
	ids := make([]string, len(cases))
	for i, c := range cases {
		require.NoError(t, tx.QueryRowContext(ctx, `
			INSERT INTO hosts (ip_address, os_family, os_name, os_details)
			VALUES ($1, $2, NULLIF($3, ''), $4::jsonb) RETURNING id`,
			c.ip, c.family, c.name, c.details,
		).Scan(&ids[i]))
	}

	_, err = tx.ExecContext(ctx, string(migration))
	require.NoError(t, err)

	for i, c := range cases {
		var family sql.NullString
		var rawFamily string
		require.NoError(t, tx.QueryRowContext(ctx,
			`SELECT os_family, COALESCE(os_details->>'family', '') FROM hosts WHERE id = $1`, ids[i],
		).Scan(&family, &rawFamily))
		if c.wantFamily == nil {
			assert.False(t, family.Valid, "%s: empty os_family must become NULL", c.ip)
		} else {
			assert.Equal(t, *c.wantFamily, family.String, c.ip)
		}
		assert.Equal(t, c.wantRawFamily, rawFamily, "%s: raw family in os_details", c.ip)
	}
}
