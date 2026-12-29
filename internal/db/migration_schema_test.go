//go:build integration

package db

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestSchemaAfterMigrations validates that the schema after migrations
// matches the expectations of the application code.
func TestSchemaAfterMigrations(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping migration test in short mode")
	}

	configs := getTestConfigs()
	if len(configs) == 0 {
		t.Skip("No test database configuration available")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Create a clean database and apply migrations
	db, cleanup, err := setupCleanMigrationDatabase(ctx, &configs[0], t)
	if err != nil {
		t.Skipf("Cannot setup clean migration database: %v", err)
	}
	defer cleanup()
	defer db.Close()

	// Apply migrations to the clean database
	migrator := &Migrator{db: db.DB}
	err = migrator.Up(ctx)
	if err != nil {
		t.Fatalf("Failed to apply migrations: %v", err)
	}
	t.Run("retired inventory objects", func(t *testing.T) {
		var retired bool
		err := db.QueryRowContext(ctx, `SELECT
   EXISTS (SELECT FROM unnest(ARRAY['identity_open_ports','identity_retired_by_address',
    'active_hosts','network_summary','host_summary','network_summary_mv']) AS name
    WHERE to_regclass(name) IS NOT NULL)
   OR to_regprocedure('materialize_identity_closures(uuid)') IS NOT NULL
   OR to_regprocedure('refresh_summary_views()') IS NOT NULL
   OR to_regprocedure('cleanup_old_scan_data(integer)') IS NOT NULL`).Scan(&retired)
		if err != nil || retired {
			t.Fatalf("check for retired inventory objects: present=%v, err=%v", retired, err)
		}
	})

	// Query all user tables that exist after migrations
	// This is dynamic and will adapt as the schema grows
	var existingTables []string
	tableQuery := `SELECT table_name FROM information_schema.tables
	               WHERE table_schema = 'public' AND table_type = 'BASE TABLE'
	               ORDER BY table_name`

	rows, err := db.Query(tableQuery)
	if err != nil {
		t.Fatalf("Failed to query existing tables: %v", err)
	}
	defer rows.Close()

	for rows.Next() {
		var tableName string
		if err := rows.Scan(&tableName); err != nil {
			t.Fatalf("Failed to scan table name: %v", err)
		}
		existingTables = append(existingTables, tableName)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("Rows iteration error: %v", err)
	}

	if len(existingTables) == 0 {
		t.Fatal("No tables found after migrations - migration system may have failed")
	}

	// Validate that essential application functionality exists
	// These are behavior-based checks, not hard-coded table lists
	t.Run("has_migrations_table", func(t *testing.T) {
		found := false
		for _, table := range existingTables {
			if table == "schema_migrations" {
				found = true
				break
			}
		}
		if !found {
			t.Error("Migration system table 'schema_migrations' not found")
		}
	})

	t.Run("code_schema_assumptions", func(t *testing.T) {
		// Test that the actual schema assumptions made by application code are valid
		// This catches mismatches between code and schema migrations

		schemaAssumptions := []struct {
			description string
			query       string
		}{
			{
				"networks table with scan columns",
				`SELECT id, name, cidr, is_active, scan_enabled, scan_interval_seconds,
				 scan_ports, scan_type FROM networks LIMIT 0`,
			},
			{
				"hosts table with ip_address and ignore_scanning columns",
				"SELECT id, ip_address, hostname, status, ignore_scanning, discovery_method FROM hosts LIMIT 0",
			},
			{
				"scan_jobs table with network_id foreign key",
				"SELECT id, network_id, status, started_at, completed_at FROM scan_jobs LIMIT 0",
			},
			{
				"port_scans table with host_id and state columns",
				"SELECT id, host_id, port, protocol, state, service_name FROM port_scans LIMIT 0",
			},
		}

		for _, assumption := range schemaAssumptions {
			t.Run(assumption.description, func(t *testing.T) {
				rows, err := db.Query(assumption.query)
				if err != nil {
					t.Errorf("Schema assumption failed: %s\nQuery: %s\nError: %v",
						assumption.description, assumption.query, err)
					return
				}
				defer rows.Close()
				if err := rows.Err(); err != nil {
					t.Errorf("Rows iteration error: %v", err)
					return
				}
				t.Logf("✓ Schema assumption validated: %s", assumption.description)
			})
		}
	})

	t.Logf("Found %d tables after migrations: %v", len(existingTables), existingTables)

	// Debug: Let's see what queries we're actually extracting
	extractedQueries, err := ExtractSQLQueries()
	if err != nil {
		t.Logf("Warning: Could not extract SQL queries for debugging: %v", err)
	} else {
		t.Logf("DEBUG: Extracted %d queries from source code:", len(extractedQueries))
		for i, q := range extractedQueries {
			if i < 5 { // Only show first 5 to avoid spam
				t.Logf("  %s (%s): %s", q.Name, q.Type, q.SQL)
			}
		}
	}

	// Test actual queries extracted from application code
	applicationQueries, err := ExtractSQLQueries()
	if err != nil {
		t.Fatalf("Failed to extract application queries: %v", err)
	}

	if len(applicationQueries) == 0 {
		t.Skip("No application queries found to validate")
	}

	t.Logf("Validating %d extracted queries against schema", len(applicationQueries))

	for _, appQuery := range applicationQueries {
		t.Run("query_"+appQuery.Name, func(t *testing.T) {
			if err := validateQueryAgainstSchema(db, appQuery); err != nil {
				t.Errorf("Application query schema validation failed:\nQuery: %s\nFile: %s\nError: %v",
					appQuery.SQL, appQuery.File, err)
			} else {
				t.Logf("✓ Application query validated: %s from %s", appQuery.Name, appQuery.File)
			}
		})
	}
}

// TestSchemaValidationReport provides a categorized report of schema validation issues
func TestSchemaValidationReport(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping schema validation report in short mode")
	}

	configs := getTestConfigs()
	if len(configs) == 0 {
		t.Skip("No test database configuration available")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Create clean database and apply migrations
	db, cleanup, err := setupCleanMigrationDatabase(ctx, &configs[0], t)
	if err != nil {
		t.Skipf("Cannot setup clean migration database: %v", err)
	}
	defer cleanup()
	defer db.Close()

	// Apply migrations to the clean database
	migrator := &Migrator{db: db.DB}
	err = migrator.Up(ctx)
	if err != nil {
		t.Fatalf("Failed to apply migrations: %v", err)
	}

	// Extract queries from application code (non-test files)
	queries, err := ExtractSQLQueries()
	if err != nil {
		t.Fatalf("Failed to extract SQL queries: %v", err)
	}

	if len(queries) == 0 {
		t.Skip("No application queries found to validate")
	}

	var failures []QueryValidationError
	for _, query := range queries {
		if err := validateQueryAgainstSchema(db, query); err != nil {
			failures = append(failures, QueryValidationError{Query: query, Error: err.Error()})
		}
	}

	t.Logf("\n%s", strings.Repeat("=", 60))
	t.Logf("SCHEMA VALIDATION REPORT")
	t.Logf("%s", strings.Repeat("=", 60))
	t.Logf("Total queries analyzed: %d", len(queries))
	t.Logf("✅ Successful validations: %d", len(queries)-len(failures))
	t.Logf("🐛 Failed validations: %d", len(failures))

	for _, f := range failures {
		t.Errorf("  • %s (%s): %s", f.Query.Name, f.Query.File, f.Error)
	}
}

// QueryValidationError represents a query validation failure
type QueryValidationError struct {
	Query SQLQuery
	Error string
}

// TestSQLQueryExtraction tests the SQL query discovery functionality without requiring a database
func TestSQLQueryExtraction(t *testing.T) {
	queries, err := ExtractSQLQueries()
	if err != nil {
		t.Fatalf("Failed to extract SQL queries: %v", err)
	}

	if len(queries) == 0 {
		t.Skip("No SQL queries found in source code - this might be expected in a minimal codebase")
	}

	t.Logf("Found %d SQL queries", len(queries))

	// Validate structure of discovered queries
	for _, query := range queries {
		t.Run("query_"+query.Name, func(t *testing.T) {
			// Validate required fields are populated
			if query.Name == "" {
				t.Error("Query name should not be empty")
			}
			if query.File == "" {
				t.Error("Query file should not be empty")
			}
			if query.SQL == "" {
				t.Error("Query SQL should not be empty")
			}
			if query.Type == "" {
				t.Error("Query type should not be empty")
			}

			// Validate query type is recognized
			validTypes := []string{"SELECT", "INSERT", "UPDATE", "DELETE"}
			validType := false
			for _, vt := range validTypes {
				if query.Type == vt {
					validType = true
					break
				}
			}
			if !validType {
				t.Errorf("Query type '%s' is not recognized. Valid types: %v", query.Type, validTypes)
			}

			// Validate SQL contains expected keywords
			if !containsSQLKeywords(query.SQL) {
				t.Errorf("Query SQL doesn't contain recognizable SQL keywords: %s", query.SQL)
			}

			// Validate file exists
			if _, err := os.Stat(query.File); os.IsNotExist(err) {
				t.Errorf("Query file does not exist: %s", query.File)
			}

			t.Logf("✓ Valid query: %s (%s) from %s", query.Name, query.Type, query.File)
		})
	}

	// Test that we can extract table names from discovered queries
	tablesFound := make(map[string]bool)
	for _, query := range queries {
		tableName := extractTableName(query.SQL)
		if tableName != "" {
			tablesFound[tableName] = true
		}
	}

	if len(tablesFound) > 0 {
		t.Logf("Discovered tables referenced in SQL: %v", getMapKeys(tablesFound))
	}
}

// getMapKeys returns the keys of a map as a slice
func getMapKeys(m map[string]bool) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

// TestAutomatedQueryValidation automatically discovers and validates SQL queries
// from the codebase against the migrated schema.
func TestAutomatedQueryValidation(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping database integration test in short mode")
	}

	configs := getTestConfigs()
	if len(configs) == 0 {
		t.Skip("No test database configuration available")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Create clean database and apply migrations
	db, cleanup, err := setupCleanMigrationDatabase(ctx, &configs[0], t)
	if err != nil {
		t.Skipf("Cannot setup clean migration database: %v", err)
	}
	defer cleanup()
	defer db.Close()

	// Apply migrations to the clean database
	migrator := &Migrator{db: db.DB}
	err = migrator.Up(ctx)
	if err != nil {
		t.Fatalf("Failed to apply migrations: %v", err)
	}

	// Extract SQL queries from Go source files
	queries, err := ExtractSQLQueries()
	if err != nil {
		t.Fatalf("Failed to extract SQL queries from source: %v", err)
	}

	if len(queries) == 0 {
		t.Skip("No SQL queries found in source code")
	}

	t.Logf("Found %d SQL queries to validate", len(queries))

	for _, query := range queries {
		t.Run("auto_"+query.Name, func(t *testing.T) {
			if err := validateQueryAgainstSchema(db, query); err != nil {
				t.Errorf("SQL query validation failed:\nFile: %s\nQuery: %s\nError: %v",
					query.File, query.SQL, err)
			} else {
				t.Logf("✓ Query validated: %s", query.Name)
			}
		})
	}
}

// SQLQuery represents a SQL query found in source code
type SQLQuery struct {
	Name string
	File string
	SQL  string
	Type string // SELECT, INSERT, UPDATE, DELETE
}

// ExtractSQLQueries scans Go source files for SQL queries
func ExtractSQLQueries() ([]SQLQuery, error) {
	var queries []SQLQuery

	// SQL query patterns to search for in Go code
	patterns := []struct {
		name    string
		regex   *regexp.Regexp
		capture int // which capture group contains the SQL
	}{
		{
			"query_backtick",
			regexp.MustCompile(`query\s*:?=\s*` + "`([^`]+)`"),
			1,
		},
		{
			"query_string",
			regexp.MustCompile(`query\s*:?=\s*"([^"]+)"`),
			1,
		},
		{
			"db_query_direct",
			regexp.MustCompile(`\.Query[^(]*\([^"]*"([^"]+)"`),
			1,
		},
		{
			"db_exec_direct",
			regexp.MustCompile(`\.Exec[^(]*\([^"]*"([^"]+)"`),
			1,
		},
		{
			"multiline_query",
			regexp.MustCompile(`query\s*:?=\s*` + "`([^`]*(?:SELECT|INSERT|UPDATE|DELETE)[^`]*)`"),
			1,
		},
	}

	// Walk through Go source files
	err := filepath.Walk(".", func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}

		// Only process .go files, skip test files and vendor directories
		if !strings.HasSuffix(path, ".go") ||
			strings.HasSuffix(path, "_test.go") ||
			strings.Contains(path, "vendor/") ||
			strings.Contains(path, ".git/") ||
			strings.Contains(path, "test/") {
			return nil
		}

		content, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("failed to read file %s: %w", path, err)
		}

		fileContent := string(content)

		// Apply each pattern to find SQL queries
		for _, pattern := range patterns {
			matches := pattern.regex.FindAllStringSubmatchIndex(fileContent, -1)
			for _, loc := range matches {
				if len(loc) <= 2*pattern.capture+1 || loc[2*pattern.capture] < 0 {
					continue
				}
				// A literal followed by "+" is a prefix completed at runtime
				// (e.g. a batch INSERT whose VALUES tuples are joined on);
				// on its own it is not valid SQL.
				if isConcatenatedLiteral(fileContent, loc[1]) {
					continue
				}
				sql := strings.TrimSpace(fileContent[loc[2*pattern.capture]:loc[2*pattern.capture+1]])

				// Skip if it doesn't look like a real SQL query
				if len(sql) < 10 || !containsSQLKeywords(sql) {
					continue
				}

				// Skip test-related queries and malformed fragments
				if strings.Contains(strings.ToUpper(sql), "TEST_TX") ||
					strings.Contains(sql, "%w") ||
					strings.Contains(sql, "failed:") ||
					len(sql) > 1000 { // Skip very long queries that might be malformed
					continue
				}

				// Skip strings passed to sanitizeDBError() - these are operation descriptions, not SQL
				if strings.Contains(fileContent, fmt.Sprintf(`sanitizeDBError(%q`, sql)) {
					continue
				}

				// Clean up the SQL
				sql = cleanSQL(sql)

				// Determine query type
				queryType := getQueryType(sql)
				if queryType == "" {
					continue
				}

				// Generate a unique name
				name := generateQueryName(path, sql, queryType)

				queries = append(queries, SQLQuery{
					Name: name,
					File: path,
					SQL:  sql,
					Type: queryType,
				})
			}
		}

		return nil
	})

	if err != nil {
		return nil, fmt.Errorf("failed to walk source files: %w", err)
	}

	// Remove duplicates
	queries = removeDuplicateQueries(queries)

	return queries, nil
}

// validateQueryAgainstSchema validates a SQL query against the current schema
func validateQueryAgainstSchema(db *DB, query SQLQuery) error {
	// Convert named parameters to positional parameters for PostgreSQL
	testSQL, paramCount := convertNamedToPositionalParams(query.SQL)

	switch query.Type {
	case "SELECT":
		// For SELECT queries, add LIMIT 0 to avoid returning data
		if !strings.Contains(strings.ToUpper(testSQL), "LIMIT") {
			testSQL += " LIMIT 0"
		}

		rows, err := db.Query(testSQL, nullParams(paramCount)...)
		if err != nil {
			return fmt.Errorf("SELECT query failed: %w", err)
		}
		defer rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("rows iteration error: %w", err)
		}

	case "INSERT", "UPDATE", "DELETE":
		// Use EXPLAIN to validate structure without executing
		explainQuery := "EXPLAIN " + testSQL

		rows, err := db.Query(explainQuery, nullParams(paramCount)...)
		if err != nil {
			return fmt.Errorf("EXPLAIN query failed: %w", err)
		}
		defer rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("rows iteration error: %w", err)
		}

	default:
		return fmt.Errorf("unsupported query type: %s", query.Type)
	}

	return nil
}

// isConcatenatedLiteral reports whether the string literal ending at end in
// src is immediately followed by a "+" operator.
func isConcatenatedLiteral(src string, end int) bool {
	return strings.HasPrefix(strings.TrimLeft(src[end:], " \t\r\n"), "+")
}

// nullParams returns n NULL arguments. lib/pq sends parameters untyped, so
// Postgres infers each placeholder's type from where it appears (target column,
// comparison operand, cast) and NULL is a valid value of every type. That keeps
// the check about schema shape (tables, columns, operators, casts) without
// guessing a sample value per placeholder from the SQL text.
func nullParams(n int) []any {
	return make([]any, n)
}

// containsSQLKeywords checks if a string contains SQL keywords
func containsSQLKeywords(s string) bool {
	upper := strings.ToUpper(s)
	keywords := []string{"SELECT", "INSERT", "UPDATE", "DELETE", "FROM", "WHERE", "SET"}
	for _, keyword := range keywords {
		if strings.Contains(upper, keyword) {
			return true
		}
	}
	return false
}

// cleanSQL removes extra whitespace and normalizes SQL
func cleanSQL(sql string) string {
	// Remove extra whitespace
	sql = regexp.MustCompile(`\s+`).ReplaceAllString(sql, " ")
	// Remove leading/trailing whitespace
	sql = strings.TrimSpace(sql)
	// Remove newline escapes
	sql = strings.ReplaceAll(sql, "\\n", " ")
	sql = strings.ReplaceAll(sql, "\\t", " ")
	return sql
}

// getQueryType determines the type of SQL query
func getQueryType(sql string) string {
	upper := strings.ToUpper(strings.TrimSpace(sql))
	switch {
	case strings.HasPrefix(upper, "SELECT"):
		return "SELECT"
	case strings.HasPrefix(upper, "INSERT"):
		return "INSERT"
	case strings.HasPrefix(upper, "UPDATE"):
		return "UPDATE"
	case strings.HasPrefix(upper, "DELETE"):
		return "DELETE"
	default:
		return ""
	}
}

// generateQueryName creates a unique name for a query
func generateQueryName(file, sql, queryType string) string {
	// Extract table name from SQL
	tableName := extractTableName(sql)

	// Create base name from file and query type
	baseName := strings.ToLower(queryType)
	if tableName != "" {
		baseName += "_" + tableName
	}

	// Add file context
	fileBase := filepath.Base(file)
	fileBase = strings.TrimSuffix(fileBase, ".go")

	return fmt.Sprintf("%s_%s", fileBase, baseName)
}

// extractTableName attempts to extract the main table name from SQL
func extractTableName(sql string) string {
	upper := strings.ToUpper(sql)

	// Pattern for FROM clause
	fromPattern := regexp.MustCompile(`FROM\s+(\w+)`)
	if matches := fromPattern.FindStringSubmatch(upper); len(matches) > 1 {
		return strings.ToLower(matches[1])
	}

	// Pattern for INSERT INTO
	insertPattern := regexp.MustCompile(`INSERT\s+INTO\s+(\w+)`)
	if matches := insertPattern.FindStringSubmatch(upper); len(matches) > 1 {
		return strings.ToLower(matches[1])
	}

	// Pattern for UPDATE
	updatePattern := regexp.MustCompile(`UPDATE\s+(\w+)`)
	if matches := updatePattern.FindStringSubmatch(upper); len(matches) > 1 {
		return strings.ToLower(matches[1])
	}

	// Pattern for DELETE FROM
	deletePattern := regexp.MustCompile(`DELETE\s+FROM\s+(\w+)`)
	if matches := deletePattern.FindStringSubmatch(upper); len(matches) > 1 {
		return strings.ToLower(matches[1])
	}

	return ""
}

// removeDuplicateQueries removes duplicate queries based on SQL content
func removeDuplicateQueries(queries []SQLQuery) []SQLQuery {
	seen := make(map[string]bool)
	var unique []SQLQuery

	for _, query := range queries {
		key := query.SQL
		if !seen[key] {
			seen[key] = true
			unique = append(unique, query)
		}
	}

	return unique
}

// convertNamedToPositionalParams converts named parameters (:name) to positional ($1, $2, etc.)
func convertNamedToPositionalParams(sql string) (convertedSQL string, paramCount int) {
	// Check if already using positional parameters ($1, $2, etc.)
	positionalParamRegex := regexp.MustCompile(`\$(\d+)`)
	positionalMatches := positionalParamRegex.FindAllStringSubmatch(sql, -1)

	if len(positionalMatches) > 0 {
		// Already using positional parameters, find the highest parameter number
		maxParam := 0
		for _, match := range positionalMatches {
			if len(match) > 1 {
				if paramNum, err := strconv.Atoi(match[1]); err == nil && paramNum > maxParam {
					maxParam = paramNum
				}
			}
		}
		return sql, maxParam
	}

	// Find all named parameters, but exclude PostgreSQL type casts (::type)
	// First, temporarily replace :: with a placeholder to avoid confusion
	tempSQL := strings.ReplaceAll(sql, "::", "§§")

	// Find named parameters in the modified string
	namedParamRegex := regexp.MustCompile(`:(\w+)`)
	matches := namedParamRegex.FindAllStringSubmatch(tempSQL, -1)

	if len(matches) == 0 {
		return sql, 0
	}

	// Create a map to track unique parameter names
	paramMap := make(map[string]int)
	paramCounter := 1

	// Replace named parameters with positional ones
	result := sql
	for _, match := range matches {
		paramName := match[1]
		namedParam := ":" + paramName

		// Assign a positional parameter number
		if _, exists := paramMap[paramName]; !exists {
			paramMap[paramName] = paramCounter
			paramCounter++
		}

		positionalParam := fmt.Sprintf("$%d", paramMap[paramName])
		result = strings.ReplaceAll(result, namedParam, positionalParam)
	}

	// Restore the :: placeholders
	result = strings.ReplaceAll(result, "§§", "::")

	return result, len(paramMap)
}

// TestCriticalQueriesAfterMigration validates that critical application queries
// work correctly after all migrations are applied.
func TestCriticalQueriesAfterMigration(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping query validation test in short mode")
	}

	configs := getTestConfigs()
	if len(configs) == 0 {
		t.Skip("No test database configuration available")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Create clean database and apply migrations
	db, cleanup, err := setupCleanMigrationDatabase(ctx, &configs[0], t)
	if err != nil {
		t.Skipf("Cannot setup clean migration database: %v", err)
	}
	defer cleanup()
	defer db.Close()

	// Apply migrations to the clean database
	migrator := &Migrator{db: db.DB}
	err = migrator.Up(ctx)
	if err != nil {
		t.Fatalf("Failed to apply migrations: %v", err)
	}

	// Test the exact queries used by the application
	applicationQueries := []struct {
		name        string
		query       string
		description string
	}{
		{
			name: "hosts_list_query",
			query: `SELECT h.ip_address, h.status, h.os_family, h.last_seen,
					h.ignore_scanning, h.discovery_method
					FROM hosts h WHERE 1=1 LIMIT 1`,
			description: "Main hosts listing query from CLI",
		},
		{
			name: "hosts_with_scan_jobs",
			query: `SELECT h.id,
					(SELECT COUNT(DISTINCT job_id) FROM port_scans WHERE host_id = h.id) as job_count
					FROM hosts h LIMIT 1`,
			description: "Hosts with scan job count via port_scans",
		},
		{
			name: "hosts_with_port_scans",
			query: `SELECT h.id, COUNT(ps.id) as port_count
					FROM hosts h
					LEFT JOIN port_scans ps ON h.id = ps.host_id AND ps.state = 'open'
					GROUP BY h.id LIMIT 1`,
			description: "Hosts with open port counts",
		},
		{
			name: "full_hosts_query",
			query: `SELECT h.ip_address, h.status,
					COALESCE(h.os_family, 'unknown') as os_family,
					COALESCE(h.os_name, 'Unknown') as os_name,
					h.last_seen, h.first_seen,
					COALESCE(h.ignore_scanning, false) as ignore_scanning,
					h.discovery_method,
					COUNT(DISTINCT ps.id) as open_ports,
					(SELECT COUNT(DISTINCT job_id) FROM port_scans WHERE host_id = h.id) as total_scans
					FROM hosts h
					LEFT JOIN port_scans ps ON h.id = ps.host_id AND ps.state = 'open'
					WHERE (h.ignore_scanning IS NULL OR h.ignore_scanning = false)
					GROUP BY h.id, h.ip_address, h.status, h.os_family, h.os_name,
						h.last_seen, h.first_seen, h.ignore_scanning, h.discovery_method
					ORDER BY h.last_seen DESC, h.ip_address LIMIT 1`,
			description: "Complete hosts query with all joins (from hosts CLI command)",
		},
	}

	for _, query := range applicationQueries {
		t.Run(query.name, func(t *testing.T) {
			rows, err := db.Query(query.query)
			if err != nil {
				t.Errorf("Critical application query '%s' failed after migrations: %v\nQuery: %s\nDescription: %s",
					query.name, err, query.query, query.description)
				return
			}
			defer rows.Close()
			if err := rows.Err(); err != nil {
				t.Errorf("Rows iteration error: %v", err)
				return
			}
			t.Logf("✓ Query '%s' executed successfully", query.description)
		})
	}
}
