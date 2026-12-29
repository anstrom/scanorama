package db

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strings"

	"github.com/lib/pq"
)

const baselineFile = "001_baseline.sql"

const ledgerRelation = "r public.schema_migrations"

const (
	minPostgreSQLVersionNum = 150000
	minPostgreSQLMajor      = 15
)

const serverVersionSQL = `
	SELECT current_setting('server_version_num')::integer AS num,
	       current_setting('server_version') AS version`

// Record only the relations created by migrations so a missing or replaced
// Scanorama object is caught while administrator-added views, tables, or
// extensions remain allowed. Schema changes and the inventory commit together.
const createLedger = `
	CREATE TABLE public.schema_migrations (
		id integer PRIMARY KEY,
		name text NOT NULL UNIQUE,
		applied_at timestamptz NOT NULL DEFAULT now(),
		checksum text NOT NULL,
		relations text[] NOT NULL
	)`

type relationRow struct {
	Kind   string `db:"kind"`
	Schema string `db:"schema"`
	Name   string `db:"name"`
}

type dbRelation struct {
	relationRow
	FromExtension bool `db:"from_extension"`
}

// Return raw catalog columns instead of format('%I') so the inventory is
// independent of the session's quote_all_identifiers setting.
const inspectRelationsSQL = `
	SELECT c.relkind::text AS kind,
	       n.nspname::text AS schema,
	       c.relname::text AS name,
	       EXISTS (
	           SELECT 1 FROM pg_catalog.pg_depend d
	           WHERE d.classid = 'pg_catalog.pg_class'::regclass
	             AND d.objid = c.oid
	             AND d.deptype = 'e'
	       ) AS from_extension
	FROM pg_catalog.pg_class c
	JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
	WHERE n.nspname !~ '^pg_' AND n.nspname <> 'information_schema'
	  AND c.relkind IN ('r', 'p', 'f', 'v', 'm', 'S')
	ORDER BY c.relkind::text COLLATE "C", n.nspname::text COLLATE "C", c.relname::text COLLATE "C"`

const relationObjectsSQL = `
	SELECT c.relkind::text AS kind,
	       n.nspname::text AS schema,
	       c.relname::text AS name
	FROM pg_catalog.pg_class c
	JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
	WHERE n.nspname !~ '^pg_' AND n.nspname <> 'information_schema'
	  AND c.relkind IN ('r', 'p', 'f', 'v', 'm', 'S')
	ORDER BY c.relkind::text COLLATE "C", n.nspname::text COLLATE "C", c.relname::text COLLATE "C"`

const recordMigration = `
	INSERT INTO public.schema_migrations (id, name, checksum, relations)
	VALUES (left($1, 3)::integer, $1, $2, $3)`

const historySQL = "SELECT id, name, applied_at, checksum FROM public.schema_migrations ORDER BY id"

const reinitialize = "the existing database was left unchanged and can be kept; " +
	"create a new empty database owned by the Scanorama role, " +
	"set database.database (or SCANORAMA_DB_NAME) to its name and restart to reinitialize"

const operationalGuidance = "the existing database was left unchanged; check database permissions or retry"

var (
	plainIdentPattern    = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)
	migrationNamePattern = regexp.MustCompile(`^\d{3}_[a-z0-9_]{1,120}$`)
	safeRelPattern       = regexp.MustCompile(`^[rpfvmS] [a-zA-Z_][a-zA-Z0-9_]{0,62}\.[a-zA-Z_][a-zA-Z0-9_]{0,62}$`)
)

func quoteCatalogIdent(ident string) string {
	if plainIdentPattern.MatchString(ident) {
		return ident
	}
	return pq.QuoteIdentifier(ident)
}

func formatRelation(row relationRow) string {
	return row.Kind + " " + quoteCatalogIdent(row.Schema) + "." + quoteCatalogIdent(row.Name)
}

func formatRelationRows(rows []relationRow) []string {
	out := make([]string, len(rows))
	for i, row := range rows {
		out[i] = formatRelation(row)
	}
	slices.Sort(out)
	return out
}

func safeMigrationName(name string) string {
	if migrationNamePattern.MatchString(name) {
		return name
	}
	return "<unrecognized>"
}

func safeRelationLabel(rel string) string {
	if safeRelPattern.MatchString(rel) {
		return rel
	}
	return "<non-identifier relation>"
}

// classifyHistoryReadError separates genuine schema incompatibility from
// operational failures (such as lock timeouts or missing privileges) and avoids
// surfacing raw PostgreSQL error details that could contain foreign row values.
func classifyHistoryReadError(stage string, err error) error {
	var pqErr *pq.Error
	if errors.As(err, &pqErr) {
		code := string(pqErr.Code)
		switch code {
		case "42703", "42883", "42804", "42P01", "22P02":
			return fmt.Errorf("incompatible %s (SQLSTATE %s): %s", stage, code, reinitialize)
		case "42501":
			return fmt.Errorf("permission denied reading %s (SQLSTATE %s): %s", stage, code, operationalGuidance)
		default:
			return fmt.Errorf("failed to read %s (SQLSTATE %s): %s", stage, code, operationalGuidance)
		}
	}
	// Go's database/sql scan errors can embed raw column values from a foreign table.
	msg := err.Error()
	if strings.HasPrefix(msg, "sql: Scan error") || strings.Contains(msg, "missing destination name") {
		return fmt.Errorf("incompatible %s column types: %s", stage, reinitialize)
	}
	return fmt.Errorf("failed to read %s: %s", stage, operationalGuidance)
}

func classifyOperationalError(stage string, err error) error {
	var pqErr *pq.Error
	if errors.As(err, &pqErr) {
		return fmt.Errorf("%s (SQLSTATE %s): %s", stage, pqErr.Code, operationalGuidance)
	}
	return fmt.Errorf("%s: %s", stage, operationalGuidance)
}

func (m *Migrator) checkServerVersion(ctx context.Context, conn migrationConn) error {
	var server struct {
		Num     int    `db:"num"`
		Version string `db:"version"`
	}
	if err := conn.GetContext(ctx, &server, serverVersionSQL); err != nil {
		return classifyOperationalError("check PostgreSQL version", err)
	}
	if server.Num < minPostgreSQLVersionNum {
		return fmt.Errorf(
			"PostgreSQL %s is not supported: Scanorama requires PostgreSQL %d or later; "+
				"the existing database was left unchanged",
			server.Version, minPostgreSQLMajor)
	}
	return nil
}

// checkHistory runs under the migration lock, before any DDL. Only an empty
// database (containing no non-extension relations) or an exact prefix of this
// release's history with all migration-owned relations intact may proceed.
func (m *Migrator) checkHistory(
	ctx context.Context, conn migrationConn, files []string,
) ([]Migration, []string, error) {
	if len(files) == 0 || files[0] != baselineFile {
		return nil, nil, fmt.Errorf("missing embedded %s", baselineFile)
	}
	if err := m.checkServerVersion(ctx, conn); err != nil {
		return nil, nil, err
	}
	var found []dbRelation
	if err := conn.SelectContext(ctx, &found, inspectRelationsSQL); err != nil {
		return nil, nil, classifyOperationalError("inspect database relations", err)
	}
	all := make([]string, 0, len(found))
	var userRelations []string
	for _, rel := range found {
		obj := formatRelation(rel.relationRow)
		all = append(all, obj)
		if !rel.FromExtension {
			userRelations = append(userRelations, obj)
		}
	}
	if len(userRelations) == 0 {
		return nil, nil, nil
	}
	if !slices.Contains(userRelations, ledgerRelation) {
		return nil, nil, fmt.Errorf(
			"found %q without a Scanorama migration history: %s",
			safeRelationLabel(userRelations[0]), reinitialize)
	}
	var applied []Migration
	if err := conn.SelectContext(ctx, &applied, historySQL); err != nil {
		return nil, nil, classifyHistoryReadError("schema_migrations", err)
	}
	if len(applied) == 0 {
		return nil, nil, fmt.Errorf("found empty schema_migrations without a baseline: %s", reinitialize)
	}
	if err := m.validateHistory(files, applied); err != nil {
		return nil, nil, err
	}
	var expected []string
	const inventory = "SELECT unnest(relations) FROM public.schema_migrations WHERE id = $1"
	if err := conn.SelectContext(ctx, &expected, inventory, len(applied)); err != nil {
		return nil, nil, classifyHistoryReadError("migration inventory", err)
	}
	if err := checkOwnedRelations(expected, all); err != nil {
		return nil, nil, fmt.Errorf("%w: %s", err, reinitialize)
	}
	return applied, expected, nil
}

func checkOwnedRelations(expected, actual []string) error {
	if !slices.Contains(expected, ledgerRelation) {
		return fmt.Errorf("invalid migration inventory")
	}
	actualSet := make(map[string]struct{}, len(actual))
	actualKinds := make(map[string]string, len(actual))
	for _, rel := range actual {
		actualSet[rel] = struct{}{}
		if kind, name, ok := strings.Cut(rel, " "); ok {
			actualKinds[name] = kind
		}
	}
	for _, rel := range expected {
		if _, ok := actualSet[rel]; ok {
			continue
		}
		if wantKind, name, ok := strings.Cut(rel, " "); ok {
			if gotKind, exists := actualKinds[name]; exists {
				return fmt.Errorf("relation %q has kind %q, expected %q", name, gotKind, wantKind)
			}
		}
		return fmt.Errorf("incomplete schema, missing relation %q", rel)
	}
	return nil
}

func updateOwnedRelations(prevOwned, before, after []string) []string {
	beforeSet := make(map[string]struct{}, len(before))
	for _, rel := range before {
		beforeSet[rel] = struct{}{}
	}
	afterSet := make(map[string]struct{}, len(after))
	for _, rel := range after {
		afterSet[rel] = struct{}{}
	}
	ownedSet := make(map[string]struct{}, len(prevOwned)+len(after))
	for _, rel := range prevOwned {
		if _, exists := afterSet[rel]; exists {
			ownedSet[rel] = struct{}{}
		}
	}
	for _, rel := range after {
		if _, existed := beforeSet[rel]; !existed {
			ownedSet[rel] = struct{}{}
		}
	}
	next := make([]string, 0, len(ownedSet))
	for rel := range ownedSet {
		next = append(next, rel)
	}
	slices.Sort(next)
	return next
}

func (m *Migrator) validateHistory(files []string, applied []Migration) error {
	for i, entry := range applied {
		if i >= len(files) {
			latest := strings.TrimSuffix(files[len(files)-1], ".sql")
			return fmt.Errorf(
				"database schema is newer than this Scanorama binary (found applied migration %q, "+
					"latest known is %q): upgrade Scanorama to a version that supports this schema; "+
					"the existing database was left unchanged",
				safeMigrationName(entry.Name), latest)
		}
		name := strings.TrimSuffix(files[i], ".sql")
		if entry.ID != i+1 || entry.Name != name {
			return fmt.Errorf("incompatible migration history (found migration %d %q, expected %d %q): %s",
				entry.ID, safeMigrationName(entry.Name), i+1, name, reinitialize)
		}
		content, err := fs.ReadFile(m.files, files[i])
		if err != nil {
			return fmt.Errorf("read %s: %w", files[i], err)
		}
		if entry.Checksum != m.calculateChecksum(string(content)) {
			return fmt.Errorf("incompatible migration history (checksum mismatch for %q): %s", name, reinitialize)
		}
	}
	return nil
}
