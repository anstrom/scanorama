package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

// ── ScanRepository.GetProfile ─────────────────────────────────────────────
//
// GetProfile is a thin delegation to ProfileRepository.GetProfile. These tests
// verify the delegation passes through results and errors correctly; the
// underlying query logic is covered by TestGetProfile_Unit in profiles_unit_test.go.

// scanRepoProfileColumns and scanRepoProfileRow are local to this file to avoid
// redeclaring the package-level profileColumns/profileRow from profiles_unit_test.go.
var scanRepoProfileColumns = []string{
	"id", "name", "description", "os_family", "os_pattern", "ports", "scan_type",
	"timing", "scripts", "options", "priority", "built_in",
	"created_at", "updated_at",
}

func scanRepoProfileRow(id, name string) []driver.Value {
	now := time.Now().UTC()
	return []driver.Value{
		id, name, nil, nil, nil, "80,443", "connect",
		nil, nil, nil, 0, false,
		now, now,
	}
}

func TestScanRepository_GetProfile_Success(t *testing.T) {
	db, mock := newMockDB(t)

	mock.ExpectQuery(`SELECT.*FROM scan_profiles`).
		WillReturnRows(sqlmock.NewRows(scanRepoProfileColumns).
			AddRow(scanRepoProfileRow("quick", "Quick Scan")...))

	profile, err := NewScanRepository(db).GetProfile(context.Background(), "quick")

	require.NoError(t, err)
	assert.Equal(t, "quick", profile.ID)
	assert.Equal(t, "Quick Scan", profile.Name)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestScanRepository_GetProfile_NotFound(t *testing.T) {
	db, mock := newMockDB(t)

	mock.ExpectQuery(`SELECT.*FROM scan_profiles`).WillReturnError(sql.ErrNoRows)

	_, err := NewScanRepository(db).GetProfile(context.Background(), "missing")

	require.Error(t, err)
	assert.True(t, errors.IsNotFound(err), "expected not-found error, got: %v", err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestScanRepository_GetProfile_DBError(t *testing.T) {
	db, mock := newMockDB(t)

	mock.ExpectQuery(`SELECT.*FROM scan_profiles`).
		WillReturnError(fmt.Errorf("connection reset"))

	_, err := NewScanRepository(db).GetProfile(context.Background(), "any")

	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}
