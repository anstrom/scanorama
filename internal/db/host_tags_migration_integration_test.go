//go:build integration

package db

import (
	"bytes"
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// hostTagsMigration is the version that normalizes stored host tags (#1954).
const hostTagsMigration = "084"

// beforeHostTagsMigration returns a database of its own with every migration
// before hostTagsMigration applied. The column refuses NULL, but the migration
// must not depend on it.
func beforeHostTagsMigration(ctx context.Context, t *testing.T) (*DB, *historyMigrator) {
	t.Helper()
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	database, cleanup, err := setupCleanMigrationDatabase(ctx, testDBConfig(), t)
	if err != nil {
		t.Skipf("cannot set up a clean migration database: %v", err)
	}
	t.Cleanup(cleanup)
	migrator := applyMigrationsBefore(ctx, t, database, hostTagsMigration)
	_, err = database.ExecContext(ctx, `ALTER TABLE hosts ALTER COLUMN tags DROP NOT NULL`)
	require.NoError(t, err)
	return database, migrator
}

// onlyHostTagsMigration records the later migrations as applied, so Up runs
// hostTagsMigration alone and a test sees which hosts that one writes. A later
// migration rewrites every host. The schema then lacks what they add.
func onlyHostTagsMigration(ctx context.Context, t *testing.T, database *DB, migrator *historyMigrator) {
	t.Helper()
	files, err := migrator.getMigrationFiles()
	require.NoError(t, err)
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".sql")
		if name > hostTagsMigration && !strings.HasPrefix(name, hostTagsMigration) {
			_, err = database.ExecContext(ctx,
				`INSERT INTO schema_migrations (name, checksum) VALUES ($1, 'not applied in this test')`, name)
			require.NoError(t, err)
		}
	}
}

// insertTags stores a host with tags, a PostgreSQL array literal or nil, past
// the repository, as an older version may have.
func insertTags(ctx context.Context, t *testing.T, database *DB, ip string, tags any) uuid.UUID {
	t.Helper()
	id := uuid.New()
	_, err := database.ExecContext(ctx,
		`INSERT INTO hosts (id, ip_address, status, tags) VALUES ($1, $2, 'up', $3::text[])`, id, ip, tags)
	require.NoError(t, err)
	return id
}

// rowVersion changes whenever the host's row is written.
func rowVersion(ctx context.Context, t *testing.T, database *DB, id uuid.UUID) string {
	t.Helper()
	var version string
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT ctid::text || xmin::text FROM hosts WHERE id = $1`, id).Scan(&version))
	return version
}

// The result must not depend on the database's locale: the server alone
// decides which tags are the same.
func TestHostTagsMigration_FoldsAsTheServerDoes(t *testing.T) {
	for _, collation := range []string{"default", "C", "und-x-icu", "tr-x-icu"} {
		t.Run(collation, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			t.Cleanup(cancel)
			database, migrator := beforeHostTagsMigration(ctx, t)
			onlyHostTagsMigration(ctx, t, database, migrator)
			if _, err := database.ExecContext(ctx, `ALTER TABLE hosts ALTER COLUMN tags TYPE text[] COLLATE `+
				pq.QuoteIdentifier(collation)); err != nil {
				t.Skipf("PostgreSQL has no collation %s: %v", collation, err)
			}

			hosts := []struct {
				name, ip     string
				before, want any
				written      bool
			}{
				{"normalized", "192.0.2.10", `{prod,web}`, []string{"prod", "web"}, false},
				{"empty", "192.0.2.11", `{}`, []string{}, false},
				{"null", "192.0.2.12", nil, nil, false},
				{"keeps its order", "192.0.2.13", `{Web,DB,app}`, []string{"web", "db", "app"}, true},
				{"differs only in case", "192.0.2.14", `{web,Prod,Web,WEB}`, []string{"web", "prod"}, true},
				{"exact repeat", "192.0.2.15", `{web,web}`, []string{"web"}, true},
				{"final sigma", "192.0.2.16", `{ΟΣ,Ος}`, []string{"οσ", "ος"}, true},
				{"dotted I", "192.0.2.17", `{İ,WIFI}`, []string{"i", "wifi"}, true},
				{"not ASCII", "192.0.2.18", `{É,é,ÆØÅ}`, []string{"é", "æøå"}, true},
				{"whitespace", "192.0.2.19", "{\"\u00a0web\u00a0\",web,\" vpn\t\",\"\x0bvpn\"}",
					[]string{"web", "vpn"}, true},
				{"blank and null tags", "192.0.2.20", "{\"  \",NULL,\"\",\"\u00a0\",Web}", []string{"web"}, true},
				{"only blank tags", "192.0.2.21", `{" "}`, []string{}, true},
				{"inner spaces", "192.0.2.22", `{"Living  Room"}`, []string{"living  room"}, true},
			}
			ids, versions := map[string]uuid.UUID{}, map[string]string{}
			for _, h := range hosts {
				ids[h.name] = insertTags(ctx, t, database, h.ip, h.before)
				versions[h.name] = rowVersion(ctx, t, database, ids[h.name])
			}

			require.NoError(t, migrator.Up(ctx))
			for _, h := range hosts {
				got := storedHostTags(t, database, ids[h.name])
				if h.want == nil {
					assert.Nil(t, got, h.name)
				} else {
					assert.Equal(t, h.want, got, h.name)
				}
				after := rowVersion(ctx, t, database, ids[h.name])
				assert.Equal(t, h.written, after != versions[h.name], "%s: row written", h.name)
				versions[h.name] = after
			}

			require.NoError(t, migrator.Up(ctx))
			for _, h := range hosts {
				assert.Equal(t, versions[h.name], rowVersion(ctx, t, database, ids[h.name]), "%s: second start", h.name)
			}
		})
	}
}

// Once stored tags are normalized, every operation finds them by exact
// comparison, whatever the database's locale.
func TestHostTagsMigration_TagsStayReachable(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	database, migrator := beforeHostTagsMigration(ctx, t)
	_, err := database.ExecContext(ctx, `ALTER TABLE hosts ALTER COLUMN tags TYPE text[] COLLATE "C"`)
	require.NoError(t, err)
	sigma := insertTags(ctx, t, database, "192.0.2.10", `{ΟΣ,Ος}`)
	accent := insertTags(ctx, t, database, "192.0.2.11", `{É}`)
	target := insertTags(ctx, t, database, "192.0.2.12", `{web}`)
	source := insertTags(ctx, t, database, "192.0.2.13", "{\"\u00a0web\u00a0\",É}")
	require.NoError(t, migrator.Up(ctx))
	repo := NewHostRepository(database)

	filtered := func(cmp, value string) []uuid.UUID {
		t.Helper()
		hosts, _, err := repo.ListHosts(ctx, &HostFilters{
			Expr: &FilterExpr{Field: "tags", Cmp: cmp, Value: value}}, 0, 10)
		require.NoError(t, err)
		ids := make([]uuid.UUID, 0, len(hosts))
		for _, h := range hosts {
			ids = append(ids, h.ID)
		}
		return ids
	}
	assert.Equal(t, []uuid.UUID{sigma}, filtered("contains", "ΟΣ"))
	assert.NotContains(t, filtered("is_not", "ΟΣ"), sigma)
	assert.ElementsMatch(t, []uuid.UUID{accent, source}, filtered("contains", "é"))

	require.NoError(t, repo.AddHostTags(ctx, accent, []string{"É"}))
	assert.Equal(t, []string{"é"}, storedHostTags(t, database, accent))
	requireRows(t, 1)(repo.BulkUpdateTags(ctx, []uuid.UUID{accent}, []string{"É", "new"}, "add"))
	assert.ElementsMatch(t, []string{"é", "new"}, storedHostTags(t, database, accent))
	require.NoError(t, repo.RemoveHostTags(ctx, accent, []string{"é"}))
	assert.Equal(t, []string{"new"}, storedHostTags(t, database, accent))
	require.NoError(t, repo.RemoveHostTags(ctx, sigma, []string{"ΟΣ"}))
	assert.Equal(t, []string{"ος"}, storedHostTags(t, database, sigma))

	_, err = repo.MergeHosts(ctx, target, source)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"web", "é"}, storedHostTags(t, database, target))
}

// A step that fails changes no host and is not recorded, so the server does not
// start and the next start does all of it.
func TestHostTagsMigration_FailureChangesNothing(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	database, migrator := beforeHostTagsMigration(ctx, t)
	// More hosts than one batch, so some are already rewritten when it fails.
	const hosts = 1201
	_, err := database.ExecContext(ctx, `INSERT INTO hosts (ip_address, status, tags)
		SELECT '198.18.0.0'::inet + i, 'up', ARRAY['Web'] FROM generate_series(1, $1::int) i`, hosts)
	require.NoError(t, err)
	insertTags(ctx, t, database, "192.0.2.10", `{BOOM}`)
	_, err = database.ExecContext(ctx, `ALTER TABLE hosts ADD CONSTRAINT refuse_boom CHECK ('boom' <> ALL(tags))`)
	require.NoError(t, err)
	count := func(query string) (n int) {
		t.Helper()
		require.NoError(t, database.QueryRowContext(ctx, query).Scan(&n))
		return n
	}
	const (
		folded   = `SELECT count(*) FROM hosts WHERE tags = '{web}'`
		unfolded = `SELECT count(*) FROM hosts WHERE tags = '{Web}'`
		recorded = `SELECT count(*) FROM schema_migrations WHERE name LIKE '` + hostTagsMigration + `%'`
	)

	var name string
	require.NoError(t, database.QueryRowContext(ctx, `SELECT current_database()`).Scan(&name))
	cfg := *testDBConfig()
	cfg.Database = name
	started, err := ConnectAndMigrate(ctx, &cfg)
	require.ErrorContains(t, err, "001_initial_schema")
	require.ErrorContains(t, migrator.Up(ctx), "refuse_boom")
	require.Nil(t, started, "there is no database to serve from")
	assert.Zero(t, count(folded))
	assert.Equal(t, hosts, count(unfolded))
	assert.Zero(t, count(recorded))

	_, err = database.ExecContext(ctx, `ALTER TABLE hosts DROP CONSTRAINT refuse_boom`)
	require.NoError(t, err)
	require.NoError(t, migrator.Up(ctx))
	assert.Equal(t, hosts, count(folded))
	assert.Equal(t, 1, count(recorded))
}

func TestHostTagsMigration_TwoProcessesAtOnce(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	database, migrator := beforeHostTagsMigration(ctx, t)
	onlyHostTagsMigration(ctx, t, database, migrator)
	id := insertTags(ctx, t, database, "192.0.2.10", `{Web,WEB}`)
	_, err := database.ExecContext(ctx, `
		CREATE TABLE host_writes (id uuid);
		CREATE FUNCTION count_host_write() RETURNS trigger LANGUAGE plpgsql AS
			$$ BEGIN INSERT INTO host_writes VALUES (NEW.id); RETURN NULL; END $$;
		CREATE TRIGGER count_host_write AFTER UPDATE ON hosts FOR EACH ROW EXECUTE FUNCTION count_host_write()`)
	require.NoError(t, err)

	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() { errs[i] = migrator.Up(ctx) })
	}
	wg.Wait()

	assert.Equal(t, []error{nil, nil}, errs)
	assert.Equal(t, []string{"web"}, storedHostTags(t, database, id))
	var writes int
	require.NoError(t, database.QueryRowContext(ctx, `SELECT count(*) FROM host_writes`).Scan(&writes))
	assert.Equal(t, 1, writes, "only one of them rewrites the host")
}

// startMigrating runs the migration in the background and returns once it waits
// for a lock.
func startMigrating(ctx context.Context, t *testing.T, database *DB, migrator *historyMigrator) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- migrator.Up(ctx) }()
	require.Eventually(t, func() bool {
		var waiting bool
		err := database.QueryRowContext(ctx, `SELECT EXISTS (SELECT FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock')`).Scan(&waiting)
		return err == nil && waiting
	}, 20*time.Second, 20*time.Millisecond, "the migration waits for the writer")
	return done
}

// Tags that another process is storing when the migration starts are
// normalized too, whatever isolation level the database sets.
func TestHostTagsMigration_WaitsForAWriter(t *testing.T) {
	for _, isolation := range []string{"read committed", "repeatable read", "serializable"} {
		t.Run(isolation, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			t.Cleanup(cancel)
			database, _ := beforeHostTagsMigration(ctx, t)
			id := insertTags(ctx, t, database, "192.0.2.10", `{web}`)
			var name string
			require.NoError(t, database.QueryRowContext(ctx, `SELECT current_database()`).Scan(&name))
			_, err := database.ExecContext(ctx, `ALTER DATABASE `+pq.QuoteIdentifier(name)+
				` SET default_transaction_isolation = `+pq.QuoteLiteral(isolation))
			require.NoError(t, err)
			// The setting applies to new connections.
			cfg := *testDBConfig()
			cfg.Database = name
			later, err := Connect(ctx, &cfg)
			require.NoError(t, err)
			defer func() { _ = later.Close() }()

			writer, err := database.BeginTxx(ctx, nil)
			require.NoError(t, err)
			defer func() { _ = writer.Rollback() }()
			_, err = writer.ExecContext(ctx, `UPDATE hosts SET tags = '{Late}' WHERE id = $1`, id)
			require.NoError(t, err)
			done := startMigrating(ctx, t, database, newHistoryMigrator(later.DB))
			require.NoError(t, writer.Commit())

			require.NoError(t, <-done)
			assert.Equal(t, []string{"late"}, storedHostTags(t, database, id))
		})
	}
}

// A host edit locks its row before it writes, as UpdateHost and discovery do.
// The migration must not take its lock between the two: each would wait for the
// other.
func TestHostTagsMigration_NoDeadlockWithAHostEdit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	database, migrator := beforeHostTagsMigration(ctx, t)
	database.SetMaxOpenConns(3) // the writer, the migrator and the query for its lock
	id := insertTags(ctx, t, database, "192.0.2.10", `{Web}`)

	writer, err := database.BeginTxx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = writer.Rollback() }()
	_, err = writer.ExecContext(ctx, `SELECT is_vip FROM hosts WHERE id = $1 FOR UPDATE`, id)
	require.NoError(t, err)
	done := startMigrating(ctx, t, database, migrator)
	_, err = writer.ExecContext(ctx, `UPDATE hosts SET tags = '{Web,Late}' WHERE id = $1`, id)
	assert.NoError(t, err, "the edit goes on")
	assert.NoError(t, writer.Commit())

	assert.NoError(t, <-done, "the migration goes on after it")
	assert.Equal(t, []string{"web", "late"}, storedHostTags(t, database, id))
}

// captureLog collects what is logged until the test ends.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logged bytes.Buffer
	previous := slog.Default()
	t.Cleanup(func() { slog.SetDefault(previous) })
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	return &logged
}

func TestHostTagsMigration_LogsWhatItChanged(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	database, migrator := beforeHostTagsMigration(ctx, t)
	insertTags(ctx, t, database, "192.0.2.10", `{web}`)
	insertTags(ctx, t, database, "192.0.2.11", `{Web,DB}`)           // two rewritten
	insertTags(ctx, t, database, "192.0.2.12", `{web,Web," ",NULL}`) // three removed
	insertTags(ctx, t, database, "192.0.2.13", `{Web,db,web}`)       // one rewritten, one removed
	logged := captureLog(t)

	require.NoError(t, migrator.Up(ctx))
	assert.Contains(t, logged.String(), "hosts_changed=3 tags_rewritten=3 tags_removed=4")
}

// The log must not report changes that the commit then refuses.
func TestHostTagsMigration_LogsNothingWhenTheCommitFails(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	database, migrator := beforeHostTagsMigration(ctx, t)
	id := insertTags(ctx, t, database, "192.0.2.10", `{Web}`)
	_, err := database.ExecContext(ctx, `
		CREATE FUNCTION refuse_commit() RETURNS trigger LANGUAGE plpgsql AS
			$$ BEGIN RAISE EXCEPTION 'commit refused'; END $$;
		CREATE CONSTRAINT TRIGGER refuse_commit AFTER INSERT ON schema_migrations
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION refuse_commit()`)
	require.NoError(t, err)
	logged := captureLog(t)

	require.ErrorContains(t, migrator.Up(ctx), "commit refused")
	assert.NotContains(t, logged.String(), "Normalized stored host tags")
	assert.Equal(t, []string{"Web"}, storedHostTags(t, database, id))
}

// An older version ignores the record and can store mixed case again. Deleting
// the record makes the next start normalize the tags once more.
func TestHostTagsMigration_AfterADowngrade(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	database, migrator := beforeHostTagsMigration(ctx, t)
	require.NoError(t, migrator.Up(ctx))
	id := insertTags(ctx, t, database, "192.0.2.10", `{Web}`)

	require.NoError(t, migrator.Up(ctx))
	assert.Equal(t, []string{"Web"}, storedHostTags(t, database, id), "a recorded step does not read the hosts")

	_, err := database.ExecContext(ctx, `DELETE FROM schema_migrations WHERE name = '084_normalize_host_tags'`)
	require.NoError(t, err)
	require.NoError(t, migrator.Up(ctx))
	assert.Equal(t, []string{"web"}, storedHostTags(t, database, id))
}
