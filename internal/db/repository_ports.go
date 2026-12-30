// Package db provides typed repository for port definition database operations.
package db

import (
	"context"
	"database/sql"
	stderrors "errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/anstrom/scanorama/internal/osfamily"

	"github.com/lib/pq"

	"github.com/anstrom/scanorama/internal/errors"
)

// PortRepository handles port definition queries.
type PortRepository struct {
	db *DB
}

// NewPortRepository creates a new PortRepository.
func NewPortRepository(db *DB) *PortRepository {
	return &PortRepository{db: db}
}

const (
	colPort     = "port"
	colService  = "service"
	colCategory = "category"
	colProtocol = "protocol"
)

// validPortSortColumns maps safe sort keys to SQL column names.
var validPortSortColumns = map[string]string{
	colPort:     colPort,
	colService:  colService,
	colCategory: colCategory,
	colProtocol: colProtocol,
}

// scanPortRow scans a single port_definitions row.
func scanPortRow(rows *sql.Rows) (*PortDefinition, error) {
	p := &PortDefinition{}
	var description sql.NullString
	var category sql.NullString
	var osFamilies pq.StringArray

	err := rows.Scan(
		&p.Port,
		&p.Protocol,
		&p.Service,
		&description,
		&category,
		&osFamilies,
		&p.IsStandard,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to scan port row: %w", err)
	}

	if description.Valid {
		p.Description = description.String
	}
	if category.Valid {
		p.Category = category.String
	}
	p.OSFamilies = []string(osFamilies)

	return p, nil
}

// buildPortFilterClause constructs the WHERE clause and args for port filters.
func buildPortFilterClause(filters PortFilters) (whereClause string, args []interface{}) {
	var where []string
	argIdx := 1

	if filters.Search != "" {
		// Match port number or service/description text.
		where = append(where, fmt.Sprintf(
			"(service ILIKE $%d OR description ILIKE $%d OR port::text = $%d)",
			argIdx, argIdx+1, argIdx+2))
		pattern := containsPattern(filters.Search)
		args = append(args, pattern, pattern, filters.Search)
		argIdx += 3
	}
	if filters.Category != "" {
		where = append(where, fmt.Sprintf("category = $%d", argIdx))
		args = append(args, filters.Category)
		argIdx++
	}
	if filters.Protocol != "" {
		where = append(where, fmt.Sprintf("protocol = $%d", argIdx))
		args = append(args, filters.Protocol)
		argIdx++
	}
	if filters.IsStandard != nil {
		where = append(where, fmt.Sprintf("is_standard = $%d", argIdx))
		args = append(args, *filters.IsStandard)
	}

	if len(where) > 0 {
		whereClause = "WHERE " + strings.Join(where, " AND ")
	}
	return whereClause, args
}

// ListPortDefinitions returns port definitions filtered by the given criteria.
func (r *PortRepository) ListPortDefinitions(
	ctx context.Context, filters PortFilters, offset, limit int,
) ([]*PortDefinition, int64, error) {
	whereClause, args := buildPortFilterClause(filters)

	var total int64
	// whereClause holds fixed column names; filter values are bound as $N.
	countQ := fmt.Sprintf( // nosemgrep: go.lang.security.audit.database.string-formatted-query.string-formatted-query
		"SELECT COUNT(*) FROM port_definitions %s", whereClause)
	if err := r.db.QueryRowContext(ctx, countQ, args...).Scan(&total); err != nil {
		return nil, 0, sanitizeDBError("count port definitions", err)
	}

	orderBy := "ORDER BY port ASC, protocol ASC"
	if filters.SortBy != "" {
		if col, ok := validPortSortColumns[filters.SortBy]; ok {
			dir := sortOrderASC
			if strings.EqualFold(filters.SortOrder, sortOrderDESC) {
				dir = sortOrderDESC
			}
			// port, protocol is the primary key: a total order keeps LIMIT/OFFSET
			// pages stable when many rows share a category or service name.
			orderBy = fmt.Sprintf("ORDER BY %s %s, port ASC, protocol ASC", col, dir)
		}
	}

	limitIdx := len(args) + 1
	listQ := fmt.Sprintf(
		`SELECT port, protocol, service, description, category, os_families, is_standard
		 FROM port_definitions %s %s LIMIT $%d OFFSET $%d`,
		whereClause, orderBy, limitIdx, limitIdx+1)
	args = append(args, limit, offset)

	rows, err := r.db.QueryContext(ctx, listQ, args...)
	if err != nil {
		return nil, 0, sanitizeDBError("list port definitions", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			slog.Warn("error closing rows", "error", err)
		}
	}()

	var ports []*PortDefinition
	for rows.Next() {
		p, err := scanPortRow(rows)
		if err != nil {
			return nil, 0, err
		}
		ports = append(ports, p)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("failed to iterate port rows: %w", err)
	}

	return ports, total, nil
}

// GetPortDefinition retrieves a single port definition by port + protocol.
func (r *PortRepository) GetPortDefinition(ctx context.Context, port int, protocol string) (*PortDefinition, error) {
	query := `
		SELECT port, protocol, service, description, category, os_families, is_standard
		FROM port_definitions
		WHERE port = $1 AND protocol = $2`

	rows, err := r.db.QueryContext(ctx, query, port, protocol)
	if err != nil {
		return nil, sanitizeDBError("get port definition", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			slog.Warn("error closing rows", "error", err)
		}
	}()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, sanitizeDBError("get port definition", err)
		}
		return nil, errors.ErrNotFound("port definition")
	}

	return scanPortRow(rows)
}

// LookupPort returns the known service name for a port+protocol, or empty string.
// This is a lightweight helper for enrichment use; it tolerates a missing row.
func (r *PortRepository) LookupPort(ctx context.Context, port int, protocol string) string {
	var service string
	err := r.db.QueryRowContext(ctx,
		"SELECT service FROM port_definitions WHERE port = $1 AND protocol = $2",
		port, protocol).Scan(&service)
	if err != nil {
		if stderrors.Is(err, sql.ErrNoRows) {
			return ""
		}
		slog.Warn("port lookup failed", "port", port, "protocol", protocol, "error", err)
		return ""
	}
	return service
}

// portKey identifies a port_definitions row.
type portKey struct {
	port     int
	protocol string
}

// PortCatalog is a read-only, in-memory port → service-name map built from
// port_definitions. The table is loaded on the first lookup and kept for the
// life of the catalog, so a banner pass costs one query however many ports it
// names. Create one per pass to pick up catalog changes.
type PortCatalog struct {
	db       *DB
	once     sync.Once
	services map[portKey]string
}

// NewPortCatalog creates a PortCatalog backed by database. Nothing is read until
// the first ServiceName call.
func NewPortCatalog(database *DB) *PortCatalog {
	return &PortCatalog{db: database}
}

// ServiceName returns the catalog's service name for port/protocol, or "" when
// the port is not in the catalog. A failed load is logged and leaves the
// catalog empty for its lifetime: callers treat the name as a best-effort hint.
func (c *PortCatalog) ServiceName(ctx context.Context, port int, protocol string) string {
	c.once.Do(func() { c.services = c.load(ctx) })
	return c.services[portKey{port: port, protocol: protocol}]
}

func (c *PortCatalog) load(ctx context.Context) map[portKey]string {
	services := make(map[portKey]string)
	rows, err := c.db.QueryContext(ctx, "SELECT port, protocol, service FROM port_definitions")
	if err != nil {
		slog.Warn("port catalog load failed, service-name fallback disabled", "error", err)
		return services
	}
	defer func() {
		if err := rows.Close(); err != nil {
			slog.Warn("error closing rows", "error", err)
		}
	}()
	for rows.Next() {
		var k portKey
		var service string
		if err := rows.Scan(&k.port, &k.protocol, &service); err != nil {
			slog.Warn("port catalog row scan failed, service-name fallback disabled", "error", err)
			return make(map[portKey]string)
		}
		services[k] = service
	}
	if err := rows.Err(); err != nil {
		slog.Warn("port catalog load failed, service-name fallback disabled", "error", err)
		return make(map[portKey]string)
	}
	return services
}

// PortHostCount holds the number of distinct hosts observed with an open port.
type PortHostCount struct {
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`
	Count    int    `json:"count"`
}

// ListPortHostCounts returns host counts for all port+protocol pairs whose
// latest state is open on at least one host.
func (r *PortRepository) ListPortHostCounts(ctx context.Context) ([]PortHostCount, error) {
	// currentPortScans is fixed text; the query takes no input.
	// nosemgrep: go.lang.security.audit.database.string-formatted-query.string-formatted-query
	query := `
		SELECT port, protocol, COUNT(DISTINCT host_id) AS count
		FROM ` + currentPortScans + ` cps
		WHERE state = 'open'
		GROUP BY port, protocol
		ORDER BY count DESC, port ASC`

	params := &sqlArgs{}
	query, err := r.db.distinctDevices(ctx, query, params)
	if err != nil {
		return nil, err
	}
	rows, err := r.db.QueryContext(ctx, query, params.values...)
	if err != nil {
		return nil, sanitizeDBError("list port host counts", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			slog.Warn("error closing rows", "error", err)
		}
	}()

	var counts []PortHostCount
	for rows.Next() {
		var c PortHostCount
		if err := rows.Scan(&c.Port, &c.Protocol, &c.Count); err != nil {
			return nil, fmt.Errorf("failed to scan port host count row: %w", err)
		}
		counts = append(counts, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to iterate port host count rows: %w", err)
	}

	return counts, nil
}

// ListCategories returns the distinct category values present in the table.
func (r *PortRepository) ListCategories(ctx context.Context) ([]string, error) {
	rows, err := r.db.QueryContext(ctx,
		"SELECT DISTINCT category FROM port_definitions WHERE category IS NOT NULL ORDER BY category")
	if err != nil {
		return nil, sanitizeDBError("list categories", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			slog.Warn("error closing rows", "error", err)
		}
	}()

	var cats []string
	for rows.Next() {
		var cat string
		if err := rows.Scan(&cat); err != nil {
			return nil, fmt.Errorf("failed to scan category: %w", err)
		}
		cats = append(cats, cat)
	}
	return cats, rows.Err()
}

// OSFamilyPorts returns up to limit TCP ports from port_definitions that are
// associated with the given OS family, standard ports first, then by number.
func (r *PortRepository) OSFamilyPorts(ctx context.Context, osFamily string, limit int) ([]int, error) {
	return r.queryPorts(ctx, "query OS family ports", `
		SELECT port
		FROM port_definitions
		WHERE EXISTS (SELECT 1 FROM unnest(os_families) AS f WHERE lower(f) = ANY($1))
		  AND protocol = 'tcp'
		ORDER BY is_standard DESC, port ASC
		LIMIT $2`, pq.Array(osfamily.Spellings(osFamily)), limit)
}

// FleetTopOpenPorts returns the limit TCP ports open now on the most hosts,
// most common first.
func (r *PortRepository) FleetTopOpenPorts(ctx context.Context, limit int) ([]int, error) {
	return r.queryPorts(ctx, "query fleet top ports", `
		SELECT port
		FROM `+currentPortScans+` cps
		WHERE state = 'open'
		  AND protocol = 'tcp'
		GROUP BY port
		ORDER BY COUNT(DISTINCT host_id) DESC, port
		LIMIT $1`, limit)
}

// queryPorts runs a query that selects one integer port column. A failure
// part-way through returns an error and no ports: callers treat a partial
// list as worse than none.
func (r *PortRepository) queryPorts(ctx context.Context, op, query string, args ...any) ([]int, error) {
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = rows.Close() }()

	var ports []int
	for rows.Next() {
		var p int
		if err := rows.Scan(&p); err != nil {
			return nil, fmt.Errorf("%s: scan row: %w", op, err)
		}
		ports = append(ports, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return ports, nil
}
