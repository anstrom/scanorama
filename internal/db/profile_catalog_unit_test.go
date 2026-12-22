package db

import (
	"context"
	"database/sql/driver"
	"errors"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The statements the catalog must send, pinned in full.
const wantProfileListSQL = `
	SELECT id, name, COALESCE(description, '') AS description, os_family, os_pattern, ports, scan_type,
	COALESCE(timing, '') AS timing, scripts, options,
	priority, built_in, created_at, updated_at FROM scan_profiles ORDER BY priority DESC, name ASC`

const wantProfileGetSQL = `
	SELECT id, name, COALESCE(description, '') AS description, os_family, os_pattern, ports, scan_type,
	COALESCE(timing, '') AS timing, scripts, options,
	priority, built_in, created_at, updated_at FROM scan_profiles WHERE id = $1`

const wantProfileByOSFamilySQL = `
	SELECT id, name, COALESCE(description, '') AS description, os_family, os_pattern, ports, scan_type,
	COALESCE(timing, '') AS timing, scripts, options,
	priority, built_in, created_at, updated_at FROM scan_profiles
	WHERE EXISTS (SELECT 1 FROM unnest(os_family) AS f WHERE lower(f) = ANY($1)) OR
	array_length(os_family, 1) IS NULL ORDER BY priority DESC, name ASC`

const wantProfileInsertSQL = `
	INSERT INTO scan_profiles (id, name, description, os_family, os_pattern, ports, scan_type, timing,
	scripts, options, priority, built_in, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $6, $7,
	$8, $9, $10, $11, $12, NOW(), NOW())`

const wantProfileUpdateSQL = `
	UPDATE scan_profiles SET name = $2, description = $3, os_family = $4, os_pattern = $5, ports = $6,
	scan_type = $7, timing = $8, scripts = $9, options = $10, priority = $11, updated_at = NOW() WHERE
	id = $1 AND built_in = false`

const wantProfileDeleteSQL = `
	DELETE FROM scan_profiles WHERE id = $1 AND built_in = false`

const wantProfileUsageSQL = `
	SELECT COALESCE(profile_id, 'none') as profile_id, COUNT(*) as usage_count FROM scan_jobs WHERE
	profile_id IS NOT NULL OR profile_id IS NULL GROUP BY profile_id ORDER BY usage_count DESC`

var profileCatalogCols = []string{
	"id", "name", "description", "os_family", "os_pattern", "ports", "scan_type",
	"timing", "scripts", "options", "priority", "built_in", "created_at", "updated_at",
}

var errProfileCatalog = errors.New("connection reset")

func profileCatalogRow(id string, priority int) []driver.Value {
	now := time.Now()
	return []driver.Value{
		id, "Name " + id, "desc", pq.StringArray{"linux"}, pq.StringArray{}, "22,80", "connect",
		"normal", pq.StringArray{}, []byte(`{}`), priority, false, now, now,
	}
}

func TestProfileCatalog_ListByPriority(t *testing.T) {
	database, mock := newMockDB(t)
	mock.ExpectQuery(exactSQL(wantProfileListSQL)).
		WillReturnRows(sqlmock.NewRows(profileCatalogCols).
			AddRow(profileCatalogRow("a", 90)...).
			AddRow(profileCatalogRow("b", 10)...))

	got, err := NewProfileCatalog(database).ListByPriority(context.Background())

	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, "a", got[0].ID)
	assert.Equal(t, 90, got[0].Priority)
	assert.Equal(t, "22,80", got[0].Ports)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestProfileCatalog_ListForOSFamily(t *testing.T) {
	database, mock := newMockDB(t)
	mock.ExpectQuery(exactSQL(wantProfileByOSFamilySQL)).
		WithArgs(pq.Array([]string{"linux"})).
		WillReturnRows(sqlmock.NewRows(profileCatalogCols).AddRow(profileCatalogRow("linux-server", 50)...))

	got, err := NewProfileCatalog(database).ListForOSFamily(context.Background(), "linux")

	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "linux-server", got[0].ID)
	require.NoError(t, mock.ExpectationsWereMet())
}

// Every listing must report a failed query, an unreadable row and an error
// part-way through the rows.
func TestProfileCatalog_ListErrors(t *testing.T) {
	ctx := context.Background()
	lists := map[string]func(*ProfileCatalog) error{
		"ListByPriority":  func(c *ProfileCatalog) error { _, err := c.ListByPriority(ctx); return err },
		"ListForOSFamily": func(c *ProfileCatalog) error { _, err := c.ListForOSFamily(ctx, "linux"); return err },
		"UsageCounts":     func(c *ProfileCatalog) error { _, err := c.UsageCounts(ctx); return err },
	}
	for name, list := range lists {
		t.Run(name+"/query error", func(t *testing.T) {
			database, mock := newMockDB(t)
			mock.ExpectQuery("SELECT").WillReturnError(errProfileCatalog)

			require.ErrorIs(t, list(NewProfileCatalog(database)), errProfileCatalog)
			require.NoError(t, mock.ExpectationsWereMet())
		})

		t.Run(name+"/unreadable row", func(t *testing.T) {
			database, mock := newMockDB(t)
			mock.ExpectQuery("SELECT").WillReturnRows(sqlmock.NewRows([]string{"only"}).AddRow("x"))

			require.Error(t, list(NewProfileCatalog(database)))
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}

	t.Run("ListByPriority/iteration error", func(t *testing.T) {
		database, mock := newMockDB(t)
		mock.ExpectQuery("SELECT").
			WillReturnRows(sqlmock.NewRows(profileCatalogCols).
				AddRow(profileCatalogRow("a", 1)...).
				AddRow(profileCatalogRow("b", 1)...).
				RowError(1, errProfileCatalog))

		_, err := NewProfileCatalog(database).ListByPriority(ctx)

		require.ErrorIs(t, err, errProfileCatalog)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("UsageCounts/iteration error", func(t *testing.T) {
		database, mock := newMockDB(t)
		mock.ExpectQuery("SELECT").
			WillReturnRows(sqlmock.NewRows([]string{"profile_id", "usage_count"}).
				AddRow("a", 1).AddRow("b", 2).RowError(1, errProfileCatalog))

		_, err := NewProfileCatalog(database).UsageCounts(ctx)

		require.ErrorIs(t, err, errProfileCatalog)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestProfileCatalog_GetByID(t *testing.T) {
	database, mock := newMockDB(t)
	catalog := NewProfileCatalog(database)

	mock.ExpectQuery(exactSQL(wantProfileGetSQL)).WithArgs("generic-default").
		WillReturnRows(sqlmock.NewRows(profileCatalogCols).AddRow(profileCatalogRow("generic-default", 1)...))
	got, err := catalog.GetByID(context.Background(), "generic-default")
	require.NoError(t, err)
	assert.Equal(t, "generic-default", got.ID)

	mock.ExpectQuery(exactSQL(wantProfileGetSQL)).WillReturnError(errProfileCatalog)
	_, err = catalog.GetByID(context.Background(), "missing")
	require.ErrorIs(t, err, errProfileCatalog)
	assert.Contains(t, err.Error(), "missing")

	require.NoError(t, mock.ExpectationsWereMet())
}

// customProfile has a distinct value in every column, so an argument bound to
// the wrong placeholder fails the test.
func customProfile() *ScanProfile {
	return &ScanProfile{
		ID: "custom", Name: "Custom", Description: "a description",
		OSFamily: pq.StringArray{"linux"}, OSPattern: pq.StringArray{"ubuntu.*"},
		Ports: "443,8443", ScanType: "connect", Timing: "polite",
		Scripts: pq.StringArray{"banner"}, Options: JSONB(`{"k":"v"}`), Priority: 5,
	}
}

func TestProfileCatalog_Insert(t *testing.T) {
	database, mock := newMockDB(t)
	catalog := NewProfileCatalog(database)
	p := customProfile()

	mock.ExpectExec(exactSQL(wantProfileInsertSQL)).
		WithArgs(p.ID, p.Name, p.Description, p.OSFamily, p.OSPattern, p.Ports,
			p.ScanType, p.Timing, p.Scripts, p.Options, p.Priority, p.BuiltIn).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, catalog.Insert(context.Background(), p))

	mock.ExpectExec(exactSQL(wantProfileInsertSQL)).WillReturnError(errProfileCatalog)
	require.ErrorIs(t, catalog.Insert(context.Background(), p), errProfileCatalog)

	require.NoError(t, mock.ExpectationsWereMet())
}

// Built-in profiles are excluded by the WHERE clause, so an update or delete
// that touches no row means "not found or built-in".
func TestProfileCatalog_CustomOnlyWrites(t *testing.T) {
	ctx := context.Background()

	t.Run("update", func(t *testing.T) {
		database, mock := newMockDB(t)
		catalog := NewProfileCatalog(database)
		p := customProfile()

		mock.ExpectExec(exactSQL(wantProfileUpdateSQL)).
			WithArgs(p.ID, p.Name, p.Description, p.OSFamily, p.OSPattern, p.Ports,
				p.ScanType, p.Timing, p.Scripts, p.Options, p.Priority).
			WillReturnResult(sqlmock.NewResult(0, 1))
		require.NoError(t, catalog.UpdateCustom(ctx, p))

		mock.ExpectExec(exactSQL(wantProfileUpdateSQL)).WillReturnResult(sqlmock.NewResult(0, 0))
		err := catalog.UpdateCustom(ctx, p)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found or is built-in")

		mock.ExpectExec(exactSQL(wantProfileUpdateSQL)).WillReturnError(errProfileCatalog)
		require.ErrorIs(t, catalog.UpdateCustom(ctx, p), errProfileCatalog)

		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("delete", func(t *testing.T) {
		database, mock := newMockDB(t)
		catalog := NewProfileCatalog(database)

		mock.ExpectExec(exactSQL(wantProfileDeleteSQL)).
			WithArgs("custom").WillReturnResult(sqlmock.NewResult(0, 1))
		require.NoError(t, catalog.DeleteCustom(ctx, "custom"))

		mock.ExpectExec(exactSQL(wantProfileDeleteSQL)).WillReturnResult(sqlmock.NewResult(0, 0))
		err := catalog.DeleteCustom(ctx, "linux-server")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found or is built-in")

		mock.ExpectExec(exactSQL(wantProfileDeleteSQL)).WillReturnError(errProfileCatalog)
		require.ErrorIs(t, catalog.DeleteCustom(ctx, "custom"), errProfileCatalog)

		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestProfileCatalog_UsageCounts(t *testing.T) {
	database, mock := newMockDB(t)
	mock.ExpectQuery(exactSQL(wantProfileUsageSQL)).
		WillReturnRows(sqlmock.NewRows([]string{"profile_id", "usage_count"}).
			AddRow("linux-server", 12).AddRow("none", 3))

	got, err := NewProfileCatalog(database).UsageCounts(context.Background())

	require.NoError(t, err)
	assert.Equal(t, map[string]int{"linux-server": 12, "none": 3}, got)
	require.NoError(t, mock.ExpectationsWereMet())
}
