//go:build integration

package db

import (
	"fmt"
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

// Pin the fixture to the first release even when real follow-ups exist.
func baselineOnly(t *testing.T, db *DB) *Migrator {
	t.Helper()
	m := NewMigrator(db.DB)
	content, err := fs.ReadFile(m.files, baselineFile)
	require.NoError(t, err)
	m.files = fstest.MapFS{baselineFile: {Data: content}}
	return m
}

func withFollowups(t *testing.T, db *DB) *Migrator {
	t.Helper()
	m := baselineOnly(t, db)
	files := m.files.(fstest.MapFS)
	files["002_example.sql"] = &fstest.MapFile{Data: []byte("CREATE TABLE example(id int PRIMARY KEY)")}
	files["003_insert.sql"] = &fstest.MapFile{Data: []byte("INSERT INTO example VALUES (1)")}
	return m
}

func TestBaselineStartup(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := t.Context()
	db := baselineDatabase(t)
	m := baselineOnly(t, db)
	require.NoError(t, m.Status(ctx))
	require.NoError(t, m.Up(ctx))
	var names []string
	require.NoError(t, db.SelectContext(ctx, &names, "SELECT name FROM schema_migrations ORDER BY id"))
	require.Equal(t, []string{"001_baseline"}, names)
	_, err := db.ExecContext(ctx, "SELECT mdns_name FROM hosts LIMIT 0")
	require.NoError(t, err)
	var retired []string
	require.NoError(t, db.SelectContext(ctx, &retired, `
		SELECT table_name FROM information_schema.tables WHERE table_schema='public'
		AND table_name IN ('devices','device_known_macs','device_known_names','device_suggestions',
			'identity_runs','identity_reviews','identity_port_closures')
		UNION ALL SELECT column_name FROM information_schema.columns
		WHERE table_schema='public' AND table_name='hosts' AND column_name IN (
			'device_id','product_confirmation_model','product_confirmation_id','product_confirmation_status',
			'product_confirmation_reason','product_confirmed_at')`))
	require.Empty(t, retired)
	var keys int
	require.NoError(t, db.GetContext(ctx, &keys,
		"SELECT (SELECT count(*) FROM api_keys) + (SELECT count(*) FROM api_key_roles)"))
	require.Zero(t, keys, "a fresh install must not seed credentials")
	before := databaseDump(t, db)
	require.NoError(t, m.Up(ctx))
	require.Equal(t, before, databaseDump(t, db))
	require.NoError(t, withFollowups(t, db).Up(ctx))
	var id int
	require.NoError(t, db.GetContext(ctx, &id, "SELECT id FROM example"))
	require.Equal(t, 1, id)
	require.NoError(t, withFollowups(t, db).Up(ctx))
}

func TestBaselineFailureRollsBackLedger(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	db := baselineDatabase(t)
	before := databaseDump(t, db)
	m := NewMigrator(db.DB)
	m.files = fstest.MapFS{baselineFile: {Data: []byte("CREATE TABLE partial(id int); SELECT 1/0")}}
	require.ErrorContains(t, m.Up(t.Context()), "division by zero")
	require.Equal(t, before, databaseDump(t, db))
	require.NoError(t, NewMigrator(db.DB).Up(t.Context()))
}

// installExtensionWithViews installs a trusted extension and attaches two views
// to it via ALTER EXTENSION ... ADD VIEW, creating the exact pg_depend
// deptype='e' entries that extensions like pg_stat_statements register without
// requiring superuser privileges in CI.
func installExtensionWithViews(t *testing.T, db *DB) {
	t.Helper()
	_, err := db.ExecContext(t.Context(), `
		CREATE EXTENSION dict_int;
		CREATE VIEW ext_stats AS SELECT 1 AS calls;
		CREATE VIEW ext_stats_info AS SELECT 1 AS dealloc;
		ALTER EXTENSION dict_int ADD VIEW ext_stats;
		ALTER EXTENSION dict_int ADD VIEW ext_stats_info;
	`)
	require.NoError(t, err)
}

func TestBaselineAllowsExtensionsAndAdminRelations(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := t.Context()

	t.Run("extension with views before first start and removed later", func(t *testing.T) {
		db := baselineDatabase(t)
		installExtensionWithViews(t, db)

		m := baselineOnly(t, db)
		require.NoError(t, m.Status(ctx))
		require.NoError(t, m.Up(ctx))

		var recorded []string
		require.NoError(t, db.SelectContext(ctx, &recorded,
			"SELECT unnest(relations) FROM public.schema_migrations WHERE id = 1"))
		require.NotContains(t, recorded, "v public.ext_stats")
		require.NotContains(t, recorded, "v public.ext_stats_info")

		_, err := db.ExecContext(ctx, "DROP EXTENSION dict_int")
		require.NoError(t, err)
		require.NoError(t, m.Up(ctx))
		require.NoError(t, m.Status(ctx))
	})

	t.Run("extension, foreign view and extra table added after start survive upgrade and removal", func(t *testing.T) {
		db := baselineDatabase(t)
		m := baselineOnly(t, db)
		require.NoError(t, m.Up(ctx))

		installExtensionWithViews(t, db)
		_, err := db.ExecContext(ctx, `
			CREATE VIEW admin_helper AS SELECT 1 AS ok;
			CREATE TABLE unrelated(id int PRIMARY KEY);
		`)
		require.NoError(t, err)

		require.NoError(t, m.Up(ctx))
		require.NoError(t, m.Status(ctx))

		later := withFollowups(t, db)
		require.NoError(t, later.Up(ctx))

		var recorded []string
		require.NoError(t, db.SelectContext(ctx, &recorded,
			"SELECT unnest(relations) FROM public.schema_migrations WHERE id = 3"))
		require.Contains(t, recorded, "r public.example")
		require.NotContains(t, recorded, "v public.ext_stats")
		require.NotContains(t, recorded, "v public.ext_stats_info")
		require.NotContains(t, recorded, "v public.admin_helper")
		require.NotContains(t, recorded, "r public.unrelated")

		_, err = db.ExecContext(ctx, `
			DROP EXTENSION dict_int;
			DROP VIEW admin_helper;
			DROP TABLE unrelated;
		`)
		require.NoError(t, err)
		require.NoError(t, later.Up(ctx))
		require.NoError(t, later.Status(ctx))

		files := later.files.(fstest.MapFS)
		files["004_drop_example.sql"] = &fstest.MapFile{Data: []byte("DROP TABLE example")}
		require.NoError(t, later.Up(ctx))
		recorded = nil
		require.NoError(t, db.SelectContext(ctx, &recorded,
			"SELECT unnest(relations) FROM public.schema_migrations WHERE id = 4"))
		require.NotContains(t, recorded, "r public.example")
		require.NoError(t, later.Up(ctx))
	})
}

func TestRefuseIncompatibleDatabase(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := t.Context()
	const legacy = "001_initial_schema"
	const conflict = "UPDATE schema_migrations SET checksum='different' WHERE id=1"
	const wrongKind = "DROP TABLE webhook_delivery_log; CREATE VIEW webhook_delivery_log AS SELECT 1 AS ok"
	for _, tc := range []struct{ name, initial, change, want string }{
		{"pre-release", "history", "", legacy},
		{"partial history", "history", "DELETE FROM schema_migrations WHERE id=1", "002_host_targets"},
		{"changed id", "baseline", "UPDATE schema_migrations SET id=2 WHERE id=1", `found migration 2 "001_baseline"`},
		{"same number", "baseline", "UPDATE schema_migrations SET name='001_other'", "001_other"},
		{"same name", "baseline", conflict, "checksum mismatch"},
		{"hole before pending", "later", "DELETE FROM schema_migrations WHERE id=2", "003_insert"},
		{"missing marker", "baseline", "DELETE FROM schema_migrations", "empty schema_migrations"},
		{"missing table", "baseline", "DROP TABLE webhook_delivery_log", "incomplete schema"},
		{"wrong relation kind", "baseline", wrongKind, `has kind "v", expected "r"`},
		{"foreign schema", "", "CREATE SCHEMA other; CREATE TABLE other.inventory(id int)", "other.inventory"},
		{"foreign data", "", "CREATE TABLE inventory(id int); INSERT INTO inventory VALUES (42)", "inventory"},
		{"foreign ledger", "", "CREATE TABLE schema_migrations(id int)", "SQLSTATE 42703"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := baselineDatabase(t)
			switch tc.initial {
			case "history":
				// The pre-release ledger had no relation inventory.
				_, err := db.ExecContext(ctx, `
                    CREATE TABLE schema_migrations (
                        id SERIAL PRIMARY KEY, name VARCHAR(255) NOT NULL UNIQUE,
                        applied_at TIMESTAMPTZ DEFAULT NOW(), checksum VARCHAR(64) NOT NULL
                    );
                    INSERT INTO schema_migrations (name, checksum)
                    VALUES ('001_initial_schema','old'), ('002_host_targets','old');
                    CREATE TABLE hosts (id int PRIMARY KEY);
                    INSERT INTO hosts VALUES (42)`)
				require.NoError(t, err)
			case "baseline":
				require.NoError(t, baselineOnly(t, db).Up(ctx))
			case "later":
				require.NoError(t, withFollowups(t, db).Up(ctx))
			}
			if tc.change != "" {
				_, err := db.ExecContext(ctx, tc.change)
				require.NoError(t, err)
			}
			before := databaseDump(t, db)
			require.NotEmpty(t, before)
			// Even a binary with pending migrations must stop before writing.
			m := withFollowups(t, db)
			err := m.Up(ctx)
			require.ErrorContains(t, err, tc.want)
			require.ErrorContains(t, err, "left unchanged")
			require.ErrorContains(t, err, "new empty database")
			require.ErrorContains(t, err, "reinitialize")
			require.NotContains(t, err.Error(), "back up")
			require.Equal(t, before, databaseDump(t, db))
			statusErr := m.Status(ctx)
			require.ErrorContains(t, statusErr, tc.want)
			require.NotContains(t, statusErr.Error(), "back up")
			require.Equal(t, before, databaseDump(t, db))
		})
	}
}

func TestRefuseNewerDatabase(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := t.Context()
	db := baselineDatabase(t)
	require.NoError(t, withFollowups(t, db).Up(ctx))

	before := databaseDump(t, db)
	require.NotEmpty(t, before)

	older := baselineOnly(t, db)
	err := older.Up(ctx)
	require.ErrorContains(t, err, "newer than this Scanorama binary")
	require.ErrorContains(t, err, "002_example")
	require.ErrorContains(t, err, "upgrade Scanorama")
	require.ErrorContains(t, err, "left unchanged")
	require.NotContains(t, err.Error(), "reinitialize")
	require.NotContains(t, err.Error(), "back up")
	require.Equal(t, before, databaseDump(t, db))

	statusErr := older.Status(ctx)
	require.ErrorContains(t, statusErr, "newer than this Scanorama binary")
	require.NotContains(t, statusErr.Error(), "reinitialize")
	require.Equal(t, before, databaseDump(t, db))
}

func TestBaselinePinsSearchPathToPublic(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := t.Context()
	db := baselineDatabase(t)
	var dbName string
	require.NoError(t, db.GetContext(ctx, &dbName, "SELECT current_database()"))
	_, err := db.ExecContext(ctx, "CREATE SCHEMA custom_app")
	require.NoError(t, err)
	_, err = db.ExecContext(ctx,
		fmt.Sprintf("ALTER DATABASE %s SET search_path = custom_app", pq.QuoteIdentifier(dbName)))
	require.NoError(t, err)

	cfg := *testDBConfig()
	cfg.Database = dbName

	// A raw connection without search_path=public inherits custom_app, yet
	// migrations must still place follow-up objects in public.
	rawDSN := fmt.Sprintf("host=%s port=%d dbname=%s user=%s password=%s sslmode=%s",
		quoteDSNValue(cfg.Host), cfg.Port, quoteDSNValue(cfg.Database),
		quoteDSNValue(cfg.Username), quoteDSNValue(cfg.Password), quoteDSNValue(cfg.SSLMode))
	rawDB, err := sqlx.ConnectContext(ctx, "postgres", rawDSN)
	require.NoError(t, err)
	t.Cleanup(func() { _ = rawDB.Close() })

	require.NoError(t, withFollowups(t, &DB{DB: rawDB}).Up(ctx))

	var schema string
	require.NoError(t, rawDB.GetContext(ctx, &schema,
		"SELECT table_schema FROM information_schema.tables WHERE table_name = 'example'"))
	require.Equal(t, "public", schema)

	// Application connections opened via db.Connect must also see public tables.
	appDB, err := Connect(ctx, &cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = appDB.Close() })
	var id int
	require.NoError(t, appDB.GetContext(ctx, &id, "SELECT id FROM example"))
	require.Equal(t, 1, id)
	_, err = appDB.ExecContext(ctx, "SELECT mdns_name FROM hosts LIMIT 0")
	require.NoError(t, err)
}

func TestBaselineWithQuoteAllIdentifiers(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := t.Context()
	db := baselineDatabase(t)
	var dbName string
	require.NoError(t, db.GetContext(ctx, &dbName, "SELECT current_database()"))
	_, err := db.ExecContext(ctx,
		fmt.Sprintf("ALTER DATABASE %s SET quote_all_identifiers = on", pq.QuoteIdentifier(dbName)))
	require.NoError(t, err)

	cfg := *testDBConfig()
	cfg.Database = dbName
	quoted, err := Connect(ctx, &cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = quoted.Close() })

	m := baselineOnly(t, quoted)
	require.NoError(t, m.Up(ctx))
	require.NoError(t, m.Up(ctx))
	require.NoError(t, m.Status(ctx))

	// Flipping quote_all_identifiers back off must still validate the same ledger.
	_, err = db.ExecContext(ctx,
		fmt.Sprintf("ALTER DATABASE %s SET quote_all_identifiers = off", pq.QuoteIdentifier(dbName)))
	require.NoError(t, err)
	plain, err := Connect(ctx, &cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = plain.Close() })
	require.NoError(t, baselineOnly(t, plain).Up(ctx))
	require.NoError(t, baselineOnly(t, plain).Status(ctx))
}

func TestRefuseForeignLedgerRedactsRowContents(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := t.Context()

	t.Run("incompatible id column type redacts row value", func(t *testing.T) {
		db := baselineDatabase(t)
		_, err := db.ExecContext(ctx, `
			CREATE TABLE public.schema_migrations (
				id text PRIMARY KEY, name text, applied_at timestamptz, checksum text
			);
			INSERT INTO public.schema_migrations VALUES ('SECRET_ID_LEAK', 'SECRET_NAME_LEAK', now(), 'x');
		`)
		require.NoError(t, err)
		err = baselineOnly(t, db).Up(ctx)
		require.Error(t, err)
		require.NotContains(t, err.Error(), "SECRET_ID_LEAK")
		require.NotContains(t, err.Error(), "SECRET_NAME_LEAK")
		require.ErrorContains(t, err, "reinitialize")
	})

	t.Run("non-migration name in ledger is redacted", func(t *testing.T) {
		db := baselineDatabase(t)
		_, err := db.ExecContext(ctx, `
			CREATE TABLE public.schema_migrations (
				id int PRIMARY KEY, name text, applied_at timestamptz, checksum text
			);
			INSERT INTO public.schema_migrations VALUES (1, 'SECRET_CUSTOMER_PAYLOAD', now(), 'x');
		`)
		require.NoError(t, err)
		err = baselineOnly(t, db).Up(ctx)
		require.Error(t, err)
		require.NotContains(t, err.Error(), "SECRET_CUSTOMER_PAYLOAD")
		require.ErrorContains(t, err, "reinitialize")
	})

	t.Run("non-array relations column reports SQLSTATE without leaking data", func(t *testing.T) {
		db := baselineDatabase(t)
		m := baselineOnly(t, db)
		content, err := fs.ReadFile(m.files, baselineFile)
		require.NoError(t, err)
		sum := m.calculateChecksum(string(content))
		_, err = db.ExecContext(ctx, `
			CREATE TABLE public.schema_migrations (
				id int PRIMARY KEY, name text, applied_at timestamptz, checksum text, relations text
			)`)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx,
			"INSERT INTO public.schema_migrations VALUES (1, '001_baseline', now(), $1, 'SECRET_INVENTORY_LEAK')",
			sum)
		require.NoError(t, err)
		err = m.Up(ctx)
		require.Error(t, err)
		require.ErrorContains(t, err, "42883")
		require.NotContains(t, err.Error(), "SECRET_INVENTORY_LEAK")
		require.ErrorContains(t, err, "reinitialize")
	})

	t.Run("newer database redacts non-migration name", func(t *testing.T) {
		db := baselineDatabase(t)
		m := baselineOnly(t, db)
		require.NoError(t, m.Up(ctx))
		_, err := db.ExecContext(ctx, `
			INSERT INTO public.schema_migrations (id, name, checksum, relations)
			VALUES (2, 'SECRET_FUTURE_PAYLOAD', 'abc', ARRAY['r public.schema_migrations']);
		`)
		require.NoError(t, err)
		err = m.Up(ctx)
		require.Error(t, err)
		require.ErrorContains(t, err, "newer than this Scanorama binary")
		require.NotContains(t, err.Error(), "SECRET_FUTURE_PAYLOAD")
		require.NotContains(t, err.Error(), "reinitialize")
	})
}

func TestOperationalErrorDoesNotAdviseReinitialize(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := t.Context()
	db := baselineDatabase(t)
	require.NoError(t, baselineOnly(t, db).Up(ctx))

	var dbName string
	require.NoError(t, db.GetContext(ctx, &dbName, "SELECT current_database()"))
	_, err := db.ExecContext(ctx,
		fmt.Sprintf("ALTER DATABASE %s SET lock_timeout = '50ms'", pq.QuoteIdentifier(dbName)))
	require.NoError(t, err)

	// Hold an exclusive lock on schema_migrations in a separate session so
	// reading the ledger hits SQLSTATE 55P03 (lock_not_available).
	tx, err := db.BeginTxx(ctx, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })
	_, err = tx.ExecContext(ctx, "LOCK TABLE public.schema_migrations IN ACCESS EXCLUSIVE MODE")
	require.NoError(t, err)

	cfg := *testDBConfig()
	cfg.Database = dbName
	other, err := Connect(ctx, &cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = other.Close() })

	m := baselineOnly(t, other)
	for _, call := range []struct {
		name string
		fn   func() error
	}{
		{"Up", func() error { return m.Up(ctx) }},
		{"Status", func() error { return m.Status(ctx) }},
	} {
		t.Run(call.name, func(t *testing.T) {
			err := call.fn()
			require.Error(t, err)
			require.ErrorContains(t, err, "55P03")
			require.ErrorContains(t, err, "left unchanged")
			require.ErrorContains(t, err, "retry")
			require.NotContains(t, err.Error(), "reinitialize")
			require.NotContains(t, err.Error(), "new empty database")
		})
	}
}

func TestRefuseNumberingGap(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := t.Context()
	for _, preapplied := range []bool{false, true} {
		name := "empty"
		if preapplied {
			name = "after_baseline"
		}
		t.Run(name, func(t *testing.T) {
			db := baselineDatabase(t)
			if preapplied {
				require.NoError(t, baselineOnly(t, db).Up(ctx))
			}
			before := databaseDump(t, db)
			m := baselineOnly(t, db)
			files := m.files.(fstest.MapFS)
			files["003_gap.sql"] = &fstest.MapFile{Data: []byte("CREATE TABLE gap(id int PRIMARY KEY)")}

			require.ErrorContains(t, m.Up(ctx), `expected migration 002, found "003_gap.sql"`)
			require.Equal(t, before, databaseDump(t, db))
			require.ErrorContains(t, m.Status(ctx), `expected migration 002, found "003_gap.sql"`)
			require.Equal(t, before, databaseDump(t, db))
		})
	}
}
