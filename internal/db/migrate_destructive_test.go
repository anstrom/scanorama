package db

import (
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Guard every incremental migration, starting with 002. Only the baseline
// runs exclusively on empty databases.
func TestNewMigrationsKeepData(t *testing.T) {
	// Pre-v1.0 schema cleanup (#2329) intentionally drops four unused tables
	// (services, api_key_roles, roles, host_history). Pin the exact list so no
	// other destructive statement can slip into 015 or any other migration.
	allowedDestructive := map[string][]string{
		"015_schema_cleanup.sql": {
			"DROP TABLE IF EXISTS SERVICES",
			"DROP TABLE IF EXISTS API_KEY_ROLES",
			"DROP TABLE IF EXISTS ROLES",
			"DROP TABLE IF EXISTS HOST_HISTORY",
		},
	}

	// Columns dropped before v1.0 because nothing used them.
	allowedColumnDrops := map[string][]string{
		"023_drop_knowledge_score.sql": {"ALTER TABLE hosts DROP COLUMN knowledge_score;"},
		"030_drop_unused_group_settings.sql": {
			"ALTER TABLE alert_rules DROP COLUMN group_id;", // #2475
			"ALTER TABLE host_groups DROP COLUMN filter_rule;",
		},
	}

	m := NewMigrator(nil)
	files, err := m.getMigrationFiles()
	require.NoError(t, err)
	for _, file := range files {
		if file == baselineFile {
			continue
		}
		content, err := fs.ReadFile(m.files, file)
		require.NoError(t, err)
		if drops := allowedColumnDrops[file]; drops != nil {
			for _, drop := range drops {
				require.Contains(t, string(content), drop)
			}
			assert.Equal(t, slices.Repeat([]string{"DROP COLUMN"}, len(drops)), destructiveChanges(string(content)))
			continue
		}
		assert.Equalf(t, allowedDestructive[file], destructiveChanges(string(content)),
			"%s discards data (a temporary table can use ON COMMIT DROP)", file)
	}
}

func TestDestructiveChanges(t *testing.T) {
	const (
		dropTable  = "DROP TABLE T"
		dropColumn = "DROP COLUMN"
		truncate   = "TRUNCATE"
	)
	tests := []struct {
		name string
		sql  string
		want []string
	}{
		{"drop table", "DROP TABLE hosts;", []string{"DROP TABLE HOSTS"}},
		{"several tables", "DROP TABLE services, hosts;", []string{"DROP TABLE SERVICES , HOSTS"}},
		{"mixed case, multi-line, IF EXISTS", "drop\n  Table If Exists public.hosts CASCADE;",
			[]string{"DROP TABLE IF EXISTS PUBLIC . HOSTS CASCADE"}},
		{"comment between keywords", "DROP /* old */ TABLE -- gone\n hosts;", []string{"DROP TABLE HOSTS"}},
		{"drop schema", "DROP SCHEMA public CASCADE;", []string{"DROP SCHEMA"}},
		{"drop owned", "DROP OWNED BY app;", []string{"DROP OWNED"}},
		{"cascading type drop", "DROP TYPE IF EXISTS host_status CASCADE;", []string{"DROP TYPE CASCADE"}},
		{
			"cascading domain and extension drops",
			"DROP DOMAIN d\n  cascade; DROP EXTENSION citext CASCADE;",
			[]string{"DROP DOMAIN CASCADE", "DROP EXTENSION CASCADE"},
		},
		{"column named type", "ALTER TABLE t DROP type CASCADE;", []string{dropColumn}},
		{"truncate", "TRUNCATE hosts;", []string{truncate}},
		{"truncate several", "truncate table only hosts, port_scans restart identity;", []string{truncate}},
		{"drop column", "ALTER TABLE hosts DROP COLUMN os;", []string{dropColumn}},
		{"COLUMN omitted", "ALTER TABLE t DROP c;", []string{dropColumn}},
		{
			"IF EXISTS on both, multi-line",
			"Alter Table If Exists Only public.hosts\n    drop column if exists os;",
			[]string{dropColumn},
		},
		{
			"among other actions",
			"ALTER TABLE hosts\n  ADD COLUMN a int,\n  DROP CONSTRAINT hosts_check,\n  DROP b;",
			[]string{dropColumn},
		},
		{"two columns", "ALTER TABLE hosts DROP a, DROP COLUMN b;", []string{dropColumn, dropColumn}},
		{"after a column change", "ALTER TABLE t ALTER COLUMN a DROP NOT NULL, DROP b;", []string{dropColumn}},
		{"column named like a keyword", "ALTER TABLE t DROP identity;", []string{dropColumn}},
		{"quoted column named constraint", `ALTER TABLE t DROP "constraint";`, []string{dropColumn}},
		{"semicolon in a literal", "ALTER TABLE t ADD s text DEFAULT '; ', DROP b;", []string{dropColumn}},
		{"line comment marker in a literal", "UPDATE t SET s = '--'; DROP TABLE t;", []string{dropTable}},
		{
			"block comment marker in a literal",
			"UPDATE t SET s = ' /* '; DROP TABLE t; SELECT ' */ ';",
			[]string{dropTable},
		},
		{"inside a DO block", "DO $$ BEGIN\n  ALTER TABLE t DROP c;\nEND $$;", []string{dropColumn}},
		{"body starting at the dollar quote", "DO $$DROP TABLE t$$;", []string{dropTable}},
		{"dynamic drop", "EXECUTE format('ALTER TABLE %I DROP COLUMN %I', t, c);", []string{dropColumn}},
		{"dynamic truncate", "EXECUTE 'TRUNCATE ' || quote_ident(t);", []string{truncate}},
		{
			"semicolon in a dollar-quoted literal",
			"ALTER TABLE hosts ADD COLUMN note text DEFAULT $$unknown; verify manually$$, DROP COLUMN legacy;",
			[]string{dropColumn},
		},
		{
			"dynamic drop in a dollar quote",
			"EXECUTE format($f$ALTER TABLE %I DROP COLUMN %I$f$, t, c);",
			[]string{dropColumn},
		},
		{"DO with a language", "DO LANGUAGE plpgsql $do$ BEGIN DROP TABLE t; END $do$;", []string{dropTable}},
		{
			"function body",
			"CREATE OR REPLACE FUNCTION f() RETURNS void AS $f$\nBEGIN\n  ALTER TABLE t DROP c;\nEND\n" +
				"$f$ LANGUAGE plpgsql;",
			[]string{dropColumn},
		},
		{"procedure body", "CREATE PROCEDURE p() LANGUAGE sql AS $$ TRUNCATE t $$;", []string{truncate}},

		{"line comment", "-- DROP TABLE hosts;\nSELECT 1; -- truncate hosts", nil},
		{"block comment", "/* ALTER TABLE hosts\n   DROP COLUMN os;\n*/ SELECT 1;", nil},
		{"drop function", "DROP FUNCTION IF EXISTS f();", nil},
		{"drop trigger", "DROP TRIGGER IF EXISTS t ON hosts;", nil},
		{"drop index, view, type", "DROP INDEX i; DROP VIEW v; DROP MATERIALIZED VIEW m; DROP TYPE e;", nil},
		{"drop domain and extension", "DROP DOMAIN d; DROP EXTENSION IF EXISTS citext RESTRICT;", nil},
		{"CASCADE on a later statement", "DROP TYPE e; DROP VIEW v CASCADE;", nil},
		{"object comment", "COMMENT ON COLUMN t.c IS 'We truncate banners; never drop table';", nil},
		{"dollar-quoted comment", "COMMENT ON TABLE hosts IS $$We truncate names to 63 characters.$$;", nil},
		{
			"statements in a DO body stay apart",
			"DO $$ BEGIN\n  ALTER TABLE t ADD c int;\n  DROP INDEX i;\nEND $$;",
			nil,
		},
		{"drop constraint", "ALTER TABLE hosts DROP CONSTRAINT IF EXISTS a,\n    DROP CONSTRAINT b;", nil},
		{"dynamic drop constraint", "EXECUTE format('ALTER TABLE hosts DROP CONSTRAINT %I', c);", nil},
		{"drop not null", "ALTER TABLE scan_jobs ALTER COLUMN network_id DROP NOT NULL;", nil},
		{"drop default without COLUMN", "ALTER TABLE t ALTER c DROP DEFAULT;", nil},
		{"drop default of a quoted column", `ALTER TABLE t ALTER COLUMN "Last Seen" DROP DEFAULT;`, nil},
		{
			"drop expression and identity",
			"ALTER TABLE t ALTER a DROP EXPRESSION,\n  ALTER COLUMN b DROP IDENTITY IF EXISTS;",
			nil,
		},
		{"dynamic drop not null", "EXECUTE format('ALTER TABLE t ALTER COLUMN %I DROP NOT NULL', c);", nil},
		{"statement after ALTER TABLE", "ALTER TABLE t ADD c int; DROP INDEX i;", nil},
		{"truncate trigger", "CREATE TRIGGER x BEFORE TRUNCATE ON t EXECUTE FUNCTION f();", nil},
		{"trigger on several events", "CREATE TRIGGER x AFTER TRUNCATE OR DELETE ON t EXECUTE FUNCTION f();", nil},
		{"truncate privilege", "REVOKE TRUNCATE, DELETE ON t FROM r; GRANT SELECT, TRUNCATE ON t TO r;", nil},
		{"truncate as a value", "IF TG_OP = 'TRUNCATE' THEN RETURN NULL; END IF;", nil},
		{"temporary table dropped on commit", "CREATE TEMP TABLE x (id int) ON COMMIT DROP;", nil},
		{"similar names", "ALTER TABLE t ADD dropped_at timestamptz, ADD truncated boolean;", nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, destructiveChanges(tt.sql))
		})
	}
}

// sqlToken matches a comment, a string literal, a quoted identifier, the
// delimiter that opens a dollar quote, a word or a punctuation character.
// Matching comments and literals whole keeps a -- or /* inside a literal from
// hiding the SQL after it.
var sqlToken = regexp.MustCompile(`--[^\n]*|/\*(?s:.*?)\*/|'(?:[^']|'')*'|"[^"]*"|` +
	`\$(?:[\p{L}_][\p{L}\p{N}_]*)?\$|[\p{L}\p{N}_%][\p{L}\p{N}_%$]*|\S`)

// sqlTokens returns the upper-cased tokens of sql without its comments. A dollar
// quote is a literal, except as the body of DO or of a function or procedure,
// which is SQL. Message text inside such a body is read as SQL if it holds
// spaces: that can raise a false alarm, never hide a drop.
func sqlTokens(sql string) []string {
	var tokens []string
	for {
		at := sqlToken.FindStringIndex(sql)
		if at == nil {
			return tokens
		}
		token := sql[at[0]:at[1]]
		sql = sql[at[1]:]
		switch {
		case strings.HasPrefix(token, "--"), strings.HasPrefix(token, "/*"):
		case len(token) > 1 && token[0] == '\'':
			tokens = appendLiteral(tokens, token, strings.ReplaceAll(token[1:len(token)-1], "''", "'"))
		case len(token) > 1 && token[0] == '$':
			body, rest, closed := strings.Cut(sql, token)
			switch {
			case !closed:
				tokens = append(tokens, token)
				continue
			case opensBody(tokens):
				tokens = append(tokens, sqlTokens(body)...)
			default:
				tokens = appendLiteral(tokens, token+body+token, body)
			}
			sql = rest
		default:
			tokens = append(tokens, strings.ToUpper(token))
		}
	}
}

// opensBody reports whether a dollar quote after tokens is a body: it follows
// DO, DO LANGUAGE name, or the AS of CREATE FUNCTION or PROCEDURE.
func opensBody(tokens []string) bool {
	n := len(tokens)
	return n > 0 && (tokens[n-1] == "DO" || tokens[n-1] == "AS") ||
		n > 2 && tokens[n-3] == "DO" && tokens[n-2] == "LANGUAGE"
}

// appendLiteral adds a literal to tokens. One containing whitespace may be SQL
// that EXECUTE runs, so the tokens of its text are added, without semicolons:
// they must not end the surrounding statement. A literal after IS is the text of
// a COMMENT ON and is never run.
func appendLiteral(tokens []string, literal, text string) []string {
	comment := len(tokens) > 0 && tokens[len(tokens)-1] == "IS"
	if comment || !strings.ContainsAny(text, " \t\r\n") {
		return append(tokens, strings.ToUpper(literal))
	}
	inner := slices.DeleteFunc(sqlTokens(text), func(t string) bool { return t == ";" })
	return append(tokens, inner...)
}

// destructiveChanges lists what in sql discards stored data: dropping or
// truncating a table, dropping a schema or a role's objects, dropping a column,
// or a CASCADE drop that takes columns with it. It reads SQL text, so it misses
// data removed with DELETE and a statement
// whose keywords are assembled at run time.
func destructiveChanges(sql string) []string {
	tokens := sqlTokens(sql)
	at := func(i int) string {
		if i < 0 || i >= len(tokens) {
			return ""
		}
		return tokens[i]
	}

	var found []string
	inAlterTable := false
	droppedKind := "" // TYPE, DOMAIN or EXTENSION dropped by this statement
	for i, token := range tokens {
		next := at(i + 1)
		switch token {
		case ";":
			inAlterTable, droppedKind = false, ""
		case "CASCADE":
			// It drops the columns that use the type along with it.
			if droppedKind != "" {
				found = append(found, "DROP "+droppedKind+" CASCADE")
			}
		case "TABLE":
			inAlterTable = inAlterTable || at(i-1) == "ALTER"
		case "TRUNCATE":
			// Before ON, OR or a comma it names a trigger event or a privilege.
			if next != "ON" && next != "OR" && next != "," {
				found = append(found, "TRUNCATE")
			}
		case "DROP":
			// ALTER [COLUMN] name DROP ... changes a column and keeps it.
			keepsColumn := at(i-2) == "ALTER" || (at(i-2) == "COLUMN" && at(i-3) == "ALTER")
			switch {
			case next == "TABLE":
				end := i + 2
				for end < len(tokens) && tokens[end] != ";" {
					end++
				}
				found = append(found, strings.Join(tokens[i:end], " "))
			case next == "SCHEMA" || next == "OWNED":
				found = append(found, "DROP "+next)
			case inAlterTable && next != "CONSTRAINT" && !keepsColumn:
				found = append(found, "DROP COLUMN")
			// After the column case: type and domain are valid column names.
			case next == "TYPE" || next == "DOMAIN" || next == "EXTENSION":
				droppedKind = next
			}
		}
	}
	return found
}
