package db

import (
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProductIdentityPreviewMigration(t *testing.T) {
	const current = "096_product_identity"
	const preview = "095_product_identity"
	content, err := migrationFiles.ReadFile(current + ".sql")
	require.NoError(t, err)
	checksum := sha256hex(string(content))
	for _, tc := range []struct {
		name           string
		legacyChecksum string
		recorded       bool
		wantID         int
	}{
		{"service timing alone leaves identity pending", "", false, 0},
		{"identical preview skips backfill", checksum, false, 2},
		{"different preview remains pending", "other", false, 0},
		{"canonical record takes precedence", checksum, true, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, mock := newMockMigrator(t)
			rows := sqlmock.NewRows([]string{"id", "name", "applied_at", "checksum"}).
				AddRow(1, "095_service_scan_timing", time.Now(), "timing")
			if tc.legacyChecksum != "" {
				rows.AddRow(2, preview, time.Now(), tc.legacyChecksum)
			}
			if tc.recorded {
				rows.AddRow(3, current, time.Now(), checksum)
			}
			mock.ExpectQuery("SELECT id, name, applied_at, checksum FROM schema_migrations").WillReturnRows(rows)
			applied, err := newHistoryMigrator(m.db).getAppliedMigrations(t.Context(), m.db)
			require.NoError(t, err)
			assert.NoError(t, mock.ExpectationsWereMet())
			assert.Contains(t, applied, "095_service_scan_timing")
			if tc.wantID == 0 {
				assert.NotContains(t, applied, current)
				return
			}
			assert.Equal(t, tc.wantID, applied[current].ID)
			assert.Equal(t, current, applied[current].Name)
		})
	}
}
