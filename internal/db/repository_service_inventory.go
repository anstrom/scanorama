// Package db provides the service inventory: which services, products and
// versions are currently open across all hosts.
package db

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/anstrom/scanorama/internal/identity"
)

// Attention filters select service groups that carry one signal.
const (
	// ServiceSignalCleartext marks remote access or file transfer without
	// encryption (telnet, ftp, rsh, VNC, ...).
	ServiceSignalCleartext = "cleartext"
	// ServiceSignalDatabase marks a service the port catalog files under the
	// database category.
	ServiceSignalDatabase = "database"
	// ServiceSignalSingleHost marks a service name that runs on one host only.
	ServiceSignalSingleHost = "single_host"
	// ServiceSignalNew marks a service that first appeared on an already
	// scanned host within the look-back window.
	ServiceSignalNew = "new"
	// ServiceSignalVersionSpread marks a product that runs in
	// ServiceVersionSpreadThreshold or more versions.
	ServiceSignalVersionSpread = "version_spread"
)

const (
	// ServiceVersionSpreadThreshold is how many distinct versions of one
	// product raise the version_spread signal.
	ServiceVersionSpreadThreshold = 2
	// DefaultServiceNewDays is the default look-back window of the new signal.
	DefaultServiceNewDays = 7
)

// ServiceSignals lists the valid attention filter values.
var ServiceSignals = []string{
	ServiceSignalCleartext,
	ServiceSignalDatabase,
	ServiceSignalSingleHost,
	ServiceSignalNew,
	ServiceSignalVersionSpread,
}

// cleartextServices are the nmap service names of remote access and file
// transfer protocols that send credentials unencrypted.
var cleartextServices = []string{
	"telnet", "ftp", "tftp", "login", "rlogin", "shell", "rsh", "exec", "rexec", "vnc", "vnc-http",
}

// ServiceScope narrows the open ports an inventory query looks at. Counts and
// signals are computed inside the scope.
type ServiceScope struct {
	NetworkID *uuid.UUID // only hosts inside this network's CIDR
	Port      int        // 0 = any port
	Protocol  string     // "" = any protocol
	NewDays   int        // look-back window of the new signal; 0 = default
}

// ServiceListFilters selects and orders service groups.
type ServiceListFilters struct {
	ServiceScope
	Service   string // exact service name, case-insensitive
	Product   string // substring, case-insensitive
	Version   string // substring, case-insensitive
	Search    string // substring of service, product or version, or an exact port
	Attention string // one of ServiceSignals
	SortBy    string
	SortOrder string
	// SkipTotal leaves out the COUNT query and returns a total of 0, for
	// callers that page through every group, like the export.
	SkipTotal bool
}

// ServiceHostFilters selects the hosts behind one service group. Product and
// Version match exactly when set; a non-nil pointer to "" selects the rows
// without a product or version.
type ServiceHostFilters struct {
	ServiceScope
	Service string
	Product *string
	Version *string
}

// ServiceGroup is one service, product and version with the hosts running it.
type ServiceGroup struct {
	Service string `json:"service"`
	Product string `json:"product"`
	Version string `json:"version"`
	// Category is the port catalog category of the service, whatever port it
	// runs on.
	Category string `json:"category"`
	// Ports lists the distinct "port/protocol" pairs, lowest port first.
	Ports     []string `json:"ports"`
	HostCount int      `json:"host_count"`
	PortCount int      `json:"port_count"`
	// ServiceHostCount is the number of hosts running the service name in any
	// product or version.
	ServiceHostCount int `json:"service_host_count"`
	// VersionCount is the number of distinct versions of the product.
	VersionCount int        `json:"version_count"`
	FirstSeen    *time.Time `json:"first_seen"`
	LastSeen     *time.Time `json:"last_seen"`
	// Signals lists the attention signals the group carries.
	Signals []string `json:"signals"`
}

// ServiceHost is one open port of a host that runs a service.
type ServiceHost struct {
	HostID    uuid.UUID `json:"host_id"`
	IPAddress string    `json:"ip_address"`
	HostName
	// Hostname is the stored hostname, which may not be the display name.
	Hostname  string     `json:"hostname"`
	Status    string     `json:"status"`
	Port      int        `json:"port"`
	Protocol  string     `json:"protocol"`
	Service   string     `json:"service"`
	Product   string     `json:"product"`
	Version   string     `json:"version"`
	Banner    string     `json:"banner"`
	FirstSeen *time.Time `json:"first_seen"`
	LastSeen  *time.Time `json:"last_seen"`
}

// ServiceAttentionCounts holds the number of service groups per signal.
type ServiceAttentionCounts struct {
	All           int `json:"all"`
	Cleartext     int `json:"cleartext"`
	Database      int `json:"database"`
	SingleHost    int `json:"single_host"`
	New           int `json:"new"`
	VersionSpread int `json:"version_spread"`
}

// ServiceVersionCount is one version of a product and the hosts running it.
type ServiceVersionCount struct {
	Version   string `json:"version"`
	HostCount int    `json:"host_count"`
}

// ServiceVersionSpread lists the versions one product runs in, oldest first.
type ServiceVersionSpread struct {
	Service   string                `json:"service"`
	Product   string                `json:"product"`
	HostCount int                   `json:"host_count"`
	Versions  []ServiceVersionCount `json:"versions"`
	Ports     []string              `json:"ports"`
	LastSeen  *time.Time            `json:"last_seen,omitempty"`
}

// ServiceSummary holds the inventory totals and the products that run in
// more than one version.
type ServiceSummary struct {
	OpenPorts          int                    `json:"open_ports"`
	Hosts              int                    `json:"hosts"`
	Services           int                    `json:"services"`
	Products           int                    `json:"products"`
	Attention          ServiceAttentionCounts `json:"attention"`
	VersionSpread      []ServiceVersionSpread `json:"version_spread"`
	VersionSpreadTotal int                    `json:"version_spread_total"`
}

// ServiceInventoryRepository reads the service inventory.
type ServiceInventoryRepository struct {
	db *DB
}

// NewServiceInventoryRepository creates a new ServiceInventoryRepository.
func NewServiceInventoryRepository(db *DB) *ServiceInventoryRepository {
	return &ServiceInventoryRepository{db: db}
}

// splitServiceProductSQL supplies the same parser to the service inventory and host
// identity. Only the inventory falls back to the service for a bare number.
// OFFSET 0 keeps PostgreSQL from repeating the regex for each use of parts.
func splitServiceProductSQL(input, result string) string {
	return strings.NewReplacer("INPUT", input, "RESULT", result).Replace(`
		LEFT JOIN LATERAL (
			SELECT REGEXP_REPLACE(BTRIM(INPUT), '^[0-9]{3}[- ]+\(?', '') AS text,
				COALESCE(BTRIM(INPUT) ~ '^[0-9]{3}[- ]', false) AS coded
		) RESULT_token ON true
		LEFT JOIN LATERAL (
			SELECT REGEXP_MATCH(
				RESULT_token.text,
				'^((?:[^/_ ]|[/_ ](?!v?[0-9]))+)[/_ ]v?([0-9][^ ,;()]*)'
			) AS parts
			OFFSET 0
		) RESULT_match ON true
		LEFT JOIN LATERAL (
			SELECT CASE
				WHEN RESULT_match.parts IS NOT NULL THEN RESULT_match.parts[1]
				WHEN RESULT_token.text ~ '^[0-9]' OR RESULT_token.coded THEN ''
				ELSE COALESCE(RESULT_token.text, '')
			END AS product,
			CASE
				WHEN RESULT_match.parts IS NOT NULL THEN RESULT_match.parts[2]
				WHEN RESULT_token.text ~ '^[0-9]' AND NOT RESULT_token.coded
					THEN SUBSTRING(RESULT_token.text FROM '^[^ ,;()]+')
				ELSE ''
			END AS version
		) RESULT ON true`)
}

// Scan products may contain a product/version token. A banner is freer text
// and uses its own parser. Keep protocol names and compound product names intact.
func splitScanProductSQL(product, version string) string {
	return ` LEFT JOIN LATERAL (
		SELECT REGEXP_MATCH(
			CASE WHEN NULLIF(BTRIM(` + version + `), '') IS NULL
				AND LOWER(SPLIT_PART(BTRIM(` + product + `), '/', 1)) NOT IN
					('http', 'https', 'ssh', 'tls', 'ssl', 'smb', 'ftp', 'smtp', 'imap', 'pop3')
				THEN BTRIM(` + product + `) END,
			'^([[:alnum:]_.+-]+)/v?([0-9]+(?:\.[0-9]+)*(?:[a-zA-Z_+~-][a-zA-Z0-9._+~-]*)?)$'
		) AS parts
		OFFSET 0
	) scan_name ON true`
}

// catalogServiceName gives a recognized service the name the port catalog has
// for it, where nmap uses another one.
const catalogServiceName = `CASE LOWER(confirmed.service)
				WHEN 'cassandra-native' THEN 'cassandra'
				WHEN 'domain' THEN 'dns'
				WHEN 'ms-sql-s' THEN 'mssql'
				WHEN 'ms-wbt-server' THEN 'rdp'
				WHEN 'oracle-tns' THEN 'oracle'
				ELSE LOWER(confirmed.service) END`

var inventoryListener = kubernetesService("hosts", "r.protocol", "r.port", "confirmed.service")

// serviceObsCTE yields one row per currently open port, by the latest state that
// hostPortsSQL has, like the host inventory. A port that closed later is not counted.
//
// Name, product and version come from the same recognized reply. Product
// and version can be split out of a scan product or a banner's version text.
//
// A port is new when it was first seen open inside the look-back window and
// was not open in the first scan job that reported the host: on a host that
// was only just scanned, nothing is new. The rule cannot tell a port that
// opened from one the earlier jobs did not cover, so a wider scan profile also
// marks the ports it adds. Both facts survive the deletion of old scans: the
// retention task keeps them in retained_port_states and retained_host_history.
//
// The category belongs to the recognized service, not to the port number: HTTPS
// on a port registered to a database is no database. The catalog entry of the
// port counts only if the reply names its service, as service or as product
// (Elasticsearch answers as http). It then picks among the categories of a
// service that has several.
//
// Service replies can label a listener while it belongs to the address
// and the port has stayed open. Banners and SNMP use the evidence window.
var serviceObsCTE = `
	WITH service_categories AS (
		SELECT LOWER(service) AS service, MODE() WITHIN GROUP (ORDER BY category) AS category
		FROM port_definitions WHERE service <> '' AND category <> '' GROUP BY LOWER(service)
	),
	scans AS (
		SELECT ps.host_id, ps.port, COALESCE(ps.protocol, 'tcp') AS protocol,
			ps.first_open_at, ps.first_open_job_id,
			CASE WHEN rh.first_scanned_at <= MIN(ps.scanned_at) OVER (PARTITION BY ps.host_id)
				THEN rh.first_job_id
				ELSE FIRST_VALUE(ps.job_id) OVER (
					PARTITION BY ps.host_id ORDER BY ps.scanned_at ASC NULLS LAST, ps.id ASC
				)
			END AS host_first_job
		FROM port_observations ps
		LEFT JOIN retained_host_history rh ON rh.host_id = ps.host_id
	),
	opened AS (
		SELECT host_id, port, protocol, MIN(first_open_at) AS first_seen,
			BOOL_OR(first_open_job_id = host_first_job) AS in_first_job
		FROM scans
		GROUP BY host_id, port, protocol
	),
	raw_obs AS (
		SELECT r.host_id, r.port, r.protocol, COALESCE(o.first_seen, r.last_seen) AS first_seen,
			COALESCE(confirmed.service_seen, r.last_seen) AS last_seen, confirmed.agreeing_banner_seen,
			CASE WHEN confirmed.scan_id IS NOT NULL THEN '` + SourcePortScan + `'
				WHEN confirmed.banner_service IS NOT NULL THEN '` + SourceBannerGrab + `'
				ELSE '' END AS service_source,
			hosts.ip_address, hosts.status,
			COALESCE(hosts.hostname, '') AS hostname,
			COALESCE(` + inventoryListener + `, confirmed.service) AS service,
			CASE
				WHEN scan_name.parts IS NOT NULL THEN scan_name.parts[1]
				WHEN confirmed.scan_id IS NOT NULL THEN COALESCE(BTRIM(confirmed.service_product), '')
				WHEN named.product = '' AND named.version <> '' THEN COALESCE(confirmed.banner_service, '')
				ELSE named.product
			END AS product,
			CASE WHEN confirmed.scan_id IS NOT NULL
				THEN COALESCE(NULLIF(BTRIM(confirmed.service_version), ''), scan_name.parts[2], '')
				ELSE named.version
			END AS version,
			COALESCE(NULLIF(confirmed.banner, ''), NULLIF(sb.script_banner, ''), '') AS banner,
			CASE WHEN ` + inventoryListener + ` IS NOT NULL
				THEN 'container' ELSE COALESCE(NULLIF(pd.category, ''), sc.category, '') END AS category,
			COALESCE(
				NOT o.in_first_job AND o.first_seen >= NOW() - MAKE_INTERVAL(days => $1::int),
				false
			) AS is_new
		FROM %s r
		JOIN hosts ON hosts.id = r.host_id
		LEFT JOIN address_periods held ON held.ip_address = hosts.ip_address
		LEFT JOIN opened o ON o.host_id = r.host_id AND o.port = r.port AND o.protocol = r.protocol
		%s
		%s
		LEFT JOIN port_definitions pd ON pd.port = r.port AND pd.protocol = r.protocol AND pd.service <> ''
			AND (LOWER(pd.service) = ` + catalogServiceName + `
				OR STARTS_WITH(LOWER(confirmed.service_product), LOWER(pd.service)))
		LEFT JOIN service_categories sc ON sc.service = ` + catalogServiceName + `
		` + splitServiceProductSQL("confirmed.banner_version", "named") +
	splitScanProductSQL("confirmed.service_product", "confirmed.service_version") + `
		WHERE (` + inventoryListener + ` IS NOT NULL OR confirmed.service IS NOT NULL) %s
	)`

// serviceGroupCTEs groups the open ports by service, product and version and
// attaches the signals. It follows serviceObsCTE; the %d verbs take the
// placeholder index of the cleartext service names and the version spread
// threshold. A group's category is the most common one among its observations
// (one per host and port), a tie going to the first alphabetically.
const serviceGroupCTEs = `,
	svc AS (
		SELECT service, COUNT(DISTINCT host_id) AS service_host_count FROM obs GROUP BY service
	),
	prod AS (
		SELECT service, product, COUNT(DISTINCT version) FILTER (WHERE version <> '') AS version_count
		FROM obs WHERE product <> '' GROUP BY service, product
	),
	grp AS (
		SELECT service, product, version,
			COUNT(DISTINCT host_id) AS host_count,
			COUNT(*) AS port_count,
			ARRAY_AGG(DISTINCT port || '/' || protocol) AS ports,
			MIN(first_seen) AS first_seen,
			MAX(last_seen) AS last_seen,
			COALESCE(MODE() WITHIN GROUP (ORDER BY category) FILTER (WHERE category <> ''), '') AS category,
			BOOL_OR(category = 'database') AS is_database,
			BOOL_OR(is_new) AS is_new
		FROM obs GROUP BY service, product, version
	),
	flagged AS (
		SELECT g.*, s.service_host_count, COALESCE(p.version_count, 0) AS version_count,
			g.service = ANY($%d) AS is_cleartext,
			s.service_host_count = 1 AS is_single_host,
			COALESCE(p.version_count, 0) >= %d AS is_version_spread
		FROM grp g
		JOIN svc s ON s.service = g.service
		LEFT JOIN prod p ON p.service = g.service AND p.product = g.product
	)`

// serviceSignalColumns maps an attention filter to its flag column.
var serviceSignalColumns = map[string]string{
	ServiceSignalCleartext:     "is_cleartext",
	ServiceSignalDatabase:      "is_database",
	ServiceSignalSingleHost:    "is_single_host",
	ServiceSignalNew:           "is_new",
	ServiceSignalVersionSpread: "is_version_spread",
}

// ServiceSortColumns lists the valid sort_by values of the service list.
var ServiceSortColumns = map[string]string{
	colHostCount: colHostCount,
	"service":    "service",
	"product":    "product",
	"version":    "version",
	"first_seen": "first_seen",
	"last_seen":  "last_seen",
}

// sqlArgs collects query arguments and hands out their placeholders. The
// inventory queries put caller-supplied values into SQL through add only, so
// the query text never contains them.
type sqlArgs struct {
	values []any
}

func (a *sqlArgs) add(v any) string {
	a.values = append(a.values, v)
	return "$" + strconv.Itoa(len(a.values))
}

// serviceObsQuery renders serviceObsCTE for scope and returns the arguments
// it consumed.
func serviceObsQuery(scope ServiceScope, window evidenceWindow) (string, *sqlArgs) {
	args := &sqlArgs{}
	days := scope.NewDays
	if days <= 0 {
		days = DefaultServiceNewDays
	}
	args.add(days)
	since, until := args.add(window.since), args.add(window.until)

	var conds []string
	if scope.NetworkID != nil {
		conds = append(conds,
			"AND hosts.ip_address <<= (SELECT n.cidr FROM networks n WHERE n.id = "+args.add(*scope.NetworkID)+")")
	}
	if scope.Port > 0 {
		conds = append(conds, "AND r.port = "+args.add(scope.Port))
	}
	if scope.Protocol != "" {
		conds = append(conds, "AND r.protocol = "+args.add(scope.Protocol))
	}
	return fmt.Sprintf(serviceObsCTE,
		openPortStates,
		confirmedServiceJoin("r", "", since, until, true, args.add(ignoredNmapProductArg)),
		portBannersSQL("sb", "script_origin", "r", since, until),
		strings.Join(conds, " ")), args
}

// serviceGroupQuery renders the CTE chain up to the flagged service groups.
func (r *ServiceInventoryRepository) serviceGroupQuery(
	ctx context.Context, scope ServiceScope, service string,
) (string, *sqlArgs, error) {
	obs, args, err := r.observations(ctx, scope, service)
	args.add(pq.Array(cleartextServices))
	return obs + fmt.Sprintf(serviceGroupCTEs, len(args.values), ServiceVersionSpreadThreshold), args, err
}

// A projection is tied to the request's transaction and catalog, and shared
// by all pages using the same scope and service.
type serviceProjectionKey struct {
	network           uuid.UUID
	hasNetwork        bool
	port              int
	protocol, service string
}

type serviceProducts struct {
	hosts                         []uuid.UUID
	ports                         []int
	protocols, products, versions []string
}

func (r *ServiceInventoryRepository) observations(
	ctx context.Context, scope ServiceScope, service string,
) (string, *sqlArgs, error) {
	cte, args := serviceObsQuery(scope, r.db.evidenceWindow(InventoryTime(ctx)))
	where := ""
	v := r.db.inventory(ctx)
	if service != "" && v != nil {
		where = " WHERE service = " + args.add(strings.ToLower(service))
	}
	fallback := cte + ", obs AS (SELECT * FROM raw_obs" + where + ")"
	if v == nil {
		return fallback, args, nil
	}
	p, err := v.serviceProducts(ctx, scope, service, cte, where, args)
	if err != nil || len(p.hosts) == 0 {
		return fallback, args, err
	}
	join := "unnest(" + args.add(pq.Array(p.hosts)) + "::uuid[], " +
		args.add(pq.Array(p.ports)) + "::int[], " + args.add(pq.Array(p.protocols)) + "::text[], " +
		args.add(pq.Array(p.products)) + "::text[], " + args.add(pq.Array(p.versions)) + "::text[])"
	// A selective service can be badly underestimated. Materialize the full
	// equijoin so PostgreSQL uses a hash or merge join even in that case.
	return cte + `,
	matching_obs AS (SELECT * FROM raw_obs` + where + `),
	projected AS MATERIALIZED (
		SELECT o.host_id, o.port, o.protocol, o.first_seen, o.last_seen, o.ip_address,
			o.status, o.hostname, o.service, COALESCE(p.product, o.product) AS product,
			COALESCE(p.version, o.version) AS version, o.banner, o.category, o.is_new
		FROM matching_obs o
		FULL JOIN ` + join + ` AS p(host_id, port, protocol, product, version)
		ON (p.host_id, p.port, p.protocol) = (o.host_id, o.port, o.protocol)
	),
	obs AS (SELECT * FROM projected WHERE host_id IS NOT NULL)`, args, nil
}

func (v *InventoryRead) serviceProducts(
	ctx context.Context, scope ServiceScope, service, cte, where string, args *sqlArgs,
) (*serviceProducts, error) {
	key := serviceProjectionKey{port: scope.Port, protocol: scope.Protocol, service: strings.ToLower(service)}
	if scope.NetworkID != nil {
		key.hasNetwork, key.network = true, *scope.NetworkID
	}
	if p := v.serviceProjections[key]; p != nil {
		return p, nil
	}
	p, err := v.projectServiceProducts(ctx, cte, where, args)
	if err == nil {
		if v.serviceProjections == nil {
			v.serviceProjections = make(map[serviceProjectionKey]*serviceProducts)
		}
		v.serviceProjections[key] = p
	}
	return p, err
}

func matchesServiceObservation(shown *identity.Shown, source string, at time.Time) bool {
	return shown.Source == source && shown.ObservedAt != nil && shown.ObservedAt.Equal(at)
}

func (v *InventoryRead) projectServiceProducts(
	ctx context.Context, cte, where string, args *sqlArgs,
) (*serviceProducts, error) {
	var endpoints []struct {
		HostID             uuid.UUID `db:"host_id"`
		Address            string
		Port               int
		Protocol           string
		Product            string
		Version            string
		LastSeen           time.Time    `db:"last_seen"`
		Source             string       `db:"service_source"`
		AgreeingBannerSeen sql.NullTime `db:"agreeing_banner_seen"`
	}
	const selectEndpoints = " SELECT host_id, HOST(ip_address) AS address, port, protocol, product, version, " +
		"last_seen, service_source, agreeing_banner_seen" +
		" FROM raw_obs"
	if err := v.tx.SelectContext(ctx, &endpoints, cte+selectEndpoints+where, args.values...); err != nil {
		return nil, sanitizeDBError("read service endpoints", err)
	}
	seen := make(map[uuid.UUID]bool)
	var ids []uuid.UUID
	for i := range endpoints {
		ep := &endpoints[i]
		if !seen[ep.HostID] {
			seen[ep.HostID] = true
			ids = append(ids, ep.HostID)
		}
	}
	if err := v.resolve(ctx, ids); err != nil {
		return nil, err
	}
	p := &serviceProducts{}
	for i := range endpoints {
		ep := &endpoints[i]
		if host := v.hosts[ep.HostID]; host != nil {
			// Apply the catalog label of the reply that named this listener.
			// A user's selection is still the display answer for the endpoint.
			endpoint := identity.Endpoint{Address: ep.Address, Port: ep.Port, Transport: ep.Protocol}
			matchesReply := func(answer *identity.Shown) bool {
				return answer.Source == string(identity.SourceOperator) ||
					matchesServiceObservation(answer, ep.Source, ep.LastSeen)
			}
			_, product, version := shownServiceProduct(endpoint, host.Identity.Software, matchesReply)
			if product == "" && ep.AgreeingBannerSeen.Valid {
				// The resolver may display the catalog label from the newer, agreeing banner.
				// Use that label with the selected scan's version.
				matchesBanner := func(answer *identity.Shown) bool {
					return matchesServiceObservation(answer, SourceBannerGrab, ep.AgreeingBannerSeen.Time)
				}
				_, product, _ = shownServiceProduct(endpoint, host.Identity.Software, matchesBanner)
				version = ep.Version
			}
			if product != "" && (product != ep.Product || version != ep.Version) {
				p.hosts = append(p.hosts, ep.HostID)
				p.ports = append(p.ports, ep.Port)
				p.protocols = append(p.protocols, ep.Protocol)
				p.products = append(p.products, product)
				p.versions = append(p.versions, version)
			}
		}
	}
	return p, nil
}

// serviceListWhere builds the WHERE clause over the flagged groups.
func serviceListWhere(f *ServiceListFilters, args *sqlArgs) string {
	var where []string
	if f.Service != "" {
		where = append(where, "service = "+args.add(strings.ToLower(f.Service)))
	}
	if f.Product != "" {
		where = append(where, "product ILIKE "+args.add(containsPattern(f.Product)))
	}
	if f.Version != "" {
		where = append(where, "version ILIKE "+args.add(containsPattern(f.Version)))
	}
	if f.Search != "" {
		p := args.add(containsPattern(f.Search))
		match := fmt.Sprintf("service ILIKE %s OR product ILIKE %s OR version ILIKE %s", p, p, p)
		if port, err := strconv.ParseUint(f.Search, 10, 16); err == nil && port > 0 {
			match += " OR EXISTS (SELECT FROM unnest(ports) AS endpoint WHERE split_part(endpoint, '/', 1) = " +
				args.add(strconv.FormatUint(port, 10)) + ")"
		}
		where = append(where, "("+match+")")
	}
	if col, ok := serviceSignalColumns[f.Attention]; ok {
		where = append(where, col)
	}
	if len(where) == 0 {
		return ""
	}
	return "WHERE " + strings.Join(where, " AND ")
}

// serviceListOrder returns the ORDER BY clause. Service, product and version
// identify a group, so they close every order and keep pages stable.
func serviceListOrder(f *ServiceListFilters) string {
	col, ok := ServiceSortColumns[f.SortBy]
	if !ok {
		return "ORDER BY host_count DESC, service ASC, product ASC, version ASC"
	}
	dir := sortOrderASC
	if strings.EqualFold(f.SortOrder, sortOrderDESC) {
		dir = sortOrderDESC
	}
	return fmt.Sprintf("ORDER BY %s %s NULLS LAST, service ASC, product ASC, version ASC", col, dir)
}

const serviceGroupSelectCols = `service, product, version, category, ports, host_count, port_count,
			service_host_count, version_count, first_seen, last_seen,
			is_cleartext, is_database, is_single_host, is_new, is_version_spread`

// ListServices returns one page of service groups and the total number of
// groups that match the filters.
func (r *ServiceInventoryRepository) ListServices(
	ctx context.Context, filters *ServiceListFilters, offset, limit int,
) ([]ServiceGroup, int64, error) {
	cte, args, err := r.serviceGroupQuery(ctx, filters.ServiceScope, filters.Service)
	if err != nil {
		return nil, 0, err
	}
	cte, err = r.db.distinctDevices(ctx, cte, args)
	if err != nil {
		return nil, 0, err
	}
	where := serviceListWhere(filters, args)
	order := serviceListOrder(filters)
	limitArg, offsetArg := args.add(limit), args.add(offset)

	// The query text is assembled from fixed fragments, $N placeholders and
	// whitelisted column names only; every filter value travels in args.
	var listQ string
	if filters.SkipTotal {
		listQ = cte + `
		SELECT ` + serviceGroupSelectCols + `
		FROM flagged ` + where + " " + order +
			" LIMIT " + limitArg + " OFFSET " + offsetArg
	} else {
		// Materialize filtered groups once so both the total count and the page
		// read the same set in a single query. LEFT JOIN onto the 1-row count
		// preserves the exact total even for empty results or pages past the end.
		listQ = cte + `,
	filtered AS MATERIALIZED (
		SELECT ` + serviceGroupSelectCols + `
		FROM flagged ` + where + `
	)
	SELECT c.total, f.service, f.product, f.version, f.category, f.ports, f.host_count, f.port_count,
		f.service_host_count, f.version_count, f.first_seen, f.last_seen,
		f.is_cleartext, f.is_database, f.is_single_host, f.is_new, f.is_version_spread
	FROM (SELECT COUNT(*) AS total FROM filtered) c
	LEFT JOIN (
		SELECT * FROM filtered ` + order +
			" LIMIT " + limitArg + " OFFSET " + offsetArg + `
	) f ON true ` + order
	}

	rows, err := r.db.QueryContext(ctx, listQ, args.values...)
	if err != nil {
		return nil, 0, sanitizeDBError("list services", err)
	}
	defer closeRows(rows)

	var total int64
	groups := make([]ServiceGroup, 0)
	for rows.Next() {
		if filters.SkipTotal {
			g, err := scanServiceGroup(rows)
			if err != nil {
				return nil, 0, err
			}
			groups = append(groups, g)
			continue
		}
		g, rowTotal, ok, err := scanServiceGroupWithTotal(rows)
		if err != nil {
			return nil, 0, err
		}
		total = rowTotal
		if ok {
			groups = append(groups, g)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("failed to iterate service rows: %w", err)
	}
	return groups, total, nil
}

// rowScanner is the part of *sql.Rows that the row scanners use.
type rowScanner interface {
	Scan(dest ...any) error
}

func scanServiceGroup(rows rowScanner) (ServiceGroup, error) {
	var (
		g         ServiceGroup
		ports     pq.StringArray
		firstSeen sql.NullTime
		lastSeen  sql.NullTime
		flags     [5]bool
	)
	err := rows.Scan(
		&g.Service, &g.Product, &g.Version, &g.Category, &ports, &g.HostCount, &g.PortCount,
		&g.ServiceHostCount, &g.VersionCount, &firstSeen, &lastSeen,
		&flags[0], &flags[1], &flags[2], &flags[3], &flags[4],
	)
	if err != nil {
		return g, fmt.Errorf("failed to scan service row: %w", err)
	}
	g.Ports = sortPortLabels(ports)
	g.FirstSeen = nullTimePtr(firstSeen)
	g.LastSeen = nullTimePtr(lastSeen)
	g.Signals = serviceSignalsFromFlags(flags)
	return g, nil
}

func scanServiceGroupWithTotal(rows rowScanner) (group ServiceGroup, total int64, ok bool, err error) {
	var (
		service, product sql.NullString
		version, cat     sql.NullString
		ports            pq.StringArray
		hostCnt, portCnt sql.NullInt64
		svcHost, verCnt  sql.NullInt64
		firstSeen        sql.NullTime
		lastSeen         sql.NullTime
		rawFlags         [5]sql.NullBool
	)
	err = rows.Scan(
		&total, &service, &product, &version, &cat, &ports, &hostCnt, &portCnt,
		&svcHost, &verCnt, &firstSeen, &lastSeen,
		&rawFlags[0], &rawFlags[1], &rawFlags[2], &rawFlags[3], &rawFlags[4],
	)
	if err != nil {
		return ServiceGroup{}, 0, false, fmt.Errorf("failed to scan service row: %w", err)
	}
	if !service.Valid {
		return ServiceGroup{}, total, false, nil
	}
	var flags [5]bool
	for i := range rawFlags {
		flags[i] = rawFlags[i].Bool
	}
	return ServiceGroup{
		Service:          service.String,
		Product:          product.String,
		Version:          version.String,
		Category:         cat.String,
		Ports:            sortPortLabels(ports),
		HostCount:        int(hostCnt.Int64),
		PortCount:        int(portCnt.Int64),
		ServiceHostCount: int(svcHost.Int64),
		VersionCount:     int(verCnt.Int64),
		FirstSeen:        nullTimePtr(firstSeen),
		LastSeen:         nullTimePtr(lastSeen),
		Signals:          serviceSignalsFromFlags(flags),
	}, total, true, nil
}

func serviceSignalsFromFlags(flags [5]bool) []string {
	signals := make([]string, 0, len(ServiceSignals))
	for i, signal := range ServiceSignals {
		if flags[i] {
			signals = append(signals, signal)
		}
	}
	return signals
}

func nullTimePtr(t sql.NullTime) *time.Time {
	if !t.Valid {
		return nil
	}
	return &t.Time
}

// sortPortLabels orders "port/protocol" labels by port number, then protocol.
func sortPortLabels(labels []string) []string {
	out := make([]string, len(labels))
	copy(out, labels)
	portOf := func(label string) int {
		num, _, _ := strings.Cut(label, "/")
		n, _ := strconv.Atoi(num)
		return n
	}
	sort.SliceStable(out, func(i, j int) bool {
		pi, pj := portOf(out[i]), portOf(out[j])
		if pi != pj {
			return pi < pj
		}
		return out[i] < out[j]
	})
	return out
}

// ListServiceHosts returns one page of the open ports that run a service, and
// the total number of matching ports.
func (r *ServiceInventoryRepository) ListServiceHosts(
	ctx context.Context, filters *ServiceHostFilters, offset, limit int,
) ([]ServiceHost, int64, error) {
	cte, args, err := r.observations(ctx, filters.ServiceScope, filters.Service)
	if err != nil {
		return nil, 0, err
	}
	where := "WHERE service = " + args.add(strings.ToLower(filters.Service))
	if filters.Product != nil {
		where += " AND product = " + args.add(*filters.Product)
	}
	if filters.Version != nil {
		where += " AND version = " + args.add(*filters.Version)
	}

	// The query text is assembled from fixed fragments, $N placeholders and
	// whitelisted column names only; every filter value travels in args.
	listQ := cte + `,
	filtered AS MATERIALIZED (
		SELECT host_id, ip_address, hostname, status, port, protocol,
			service, product, version, banner, first_seen, last_seen
		FROM obs ` + where + `
	)
	SELECT c.total, f.host_id, HOST(f.ip_address), f.hostname, f.status, f.port, f.protocol,
		f.service, f.product, f.version, f.banner, f.first_seen, f.last_seen
	FROM (SELECT COUNT(*) AS total FROM filtered) c
	LEFT JOIN (
		SELECT * FROM filtered
		ORDER BY ip_address ASC, port ASC, protocol ASC
		LIMIT ` + args.add(limit) + " OFFSET " + args.add(offset) + `
	) f ON true
	ORDER BY f.ip_address ASC, f.port ASC, f.protocol ASC`

	rows, err := r.db.QueryContext(ctx, listQ, args.values...)
	if err != nil {
		return nil, 0, sanitizeDBError("list service hosts", err)
	}
	defer closeRows(rows)

	var total int64
	hosts := make([]ServiceHost, 0)
	for rows.Next() {
		h, rowTotal, ok, err := scanServiceHostWithTotal(rows)
		if err != nil {
			return nil, 0, err
		}
		total = rowTotal
		if ok {
			hosts = append(hosts, h)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("failed to iterate service host rows: %w", err)
	}
	return hosts, total, nil
}

func scanServiceHostWithTotal(rows rowScanner) (host ServiceHost, total int64, ok bool, err error) {
	var (
		hostID                     uuid.NullUUID
		ipAddr, hostname, status   sql.NullString
		port                       sql.NullInt64
		protocol, service, product sql.NullString
		version, banner            sql.NullString
		firstSeen, lastSeen        sql.NullTime
	)
	if err = rows.Scan(
		&total, &hostID, &ipAddr, &hostname, &status, &port, &protocol,
		&service, &product, &version, &banner, &firstSeen, &lastSeen,
	); err != nil {
		return ServiceHost{}, 0, false, fmt.Errorf("failed to scan service host row: %w", err)
	}
	if !hostID.Valid {
		return ServiceHost{}, total, false, nil
	}
	return ServiceHost{
		HostID:    hostID.UUID,
		IPAddress: ipAddr.String,
		Hostname:  hostname.String,
		Status:    status.String,
		Port:      int(port.Int64),
		Protocol:  protocol.String,
		Service:   service.String,
		Product:   product.String,
		Version:   version.String,
		Banner:    banner.String,
		FirstSeen: nullTimePtr(firstSeen),
		LastSeen:  nullTimePtr(lastSeen),
	}, total, true, nil
}

// GetServiceSummary returns the inventory totals, the number of service
// groups per signal and the products that run in more than one version.
func (r *ServiceInventoryRepository) GetServiceSummary(
	ctx context.Context, filters ServiceListFilters,
) (*ServiceSummary, error) {
	scope := filters.ServiceScope
	cte, args, err := r.serviceGroupQuery(ctx, scope, "")
	if err != nil {
		return nil, err
	}
	// Each count predicts switching to that signal, regardless of the active one.
	filters.Attention = ""
	// The query text is assembled from fixed fragments, $N placeholders and
	// whitelisted column names only; every filter value travels in args.
	totalsQ := cte + // nosemgrep: go.lang.security.audit.database.string-formatted-query.string-formatted-query
		`
		SELECT
			(SELECT COUNT(*) FROM obs),
			(SELECT COUNT(DISTINCT host_id) FROM obs),
			(SELECT COUNT(*) FROM svc),
			(SELECT COUNT(*) FROM prod),
			COUNT(*),
			COUNT(*) FILTER (WHERE is_cleartext),
			COUNT(*) FILTER (WHERE is_database),
			COUNT(*) FILTER (WHERE is_single_host),
			COUNT(*) FILTER (WHERE is_new),
			COUNT(*) FILTER (WHERE is_version_spread)
		FROM flagged ` + serviceListWhere(&filters, args)

	totalsQ, err = r.db.distinctDevices(ctx, totalsQ, args)
	if err != nil {
		return nil, err
	}
	s := &ServiceSummary{}
	err = r.db.QueryRowContext(ctx, totalsQ, args.values...).Scan(
		&s.OpenPorts, &s.Hosts, &s.Services, &s.Products,
		&s.Attention.All, &s.Attention.Cleartext, &s.Attention.Database, &s.Attention.SingleHost,
		&s.Attention.New, &s.Attention.VersionSpread,
	)
	if err != nil {
		return nil, sanitizeDBError("summarize services", err)
	}

	s.VersionSpread, err = r.versionSpread(ctx, filters)
	if err != nil {
		return nil, err
	}
	s.VersionSpreadTotal = len(s.VersionSpread)
	return s, nil
}

// versionSpread returns the products seen in at least ServiceVersionSpreadThreshold
// versions, the widest spread first, each with its versions oldest first.
func (r *ServiceInventoryRepository) versionSpread(
	ctx context.Context, filters ServiceListFilters,
) ([]ServiceVersionSpread, error) {
	cte, args, err := r.serviceGroupQuery(ctx, filters.ServiceScope, "")
	if err != nil {
		return nil, err
	}
	// The (service, product) grouping set carries the distinct host count of
	// the product; its version column is NULL.
	filters.Attention = ServiceSignalVersionSpread
	query := cte + `,
	matching_products AS (
		SELECT DISTINCT service, product FROM flagged ` + serviceListWhere(&filters, args) + `
	)
		SELECT service, product, version, COUNT(DISTINCT host_id),
			CASE WHEN GROUPING(version) = 1 THEN ARRAY_AGG(DISTINCT port || '/' || protocol) END,
			MAX(last_seen)
		FROM obs
		JOIN matching_products USING (service, product)
		WHERE product <> '' AND version <> ''
		GROUP BY GROUPING SETS ((service, product, version), (service, product))
		ORDER BY service ASC, product ASC, version ASC NULLS FIRST`
	query, err = r.db.distinctDevices(ctx, query, args)
	if err != nil {
		return nil, err
	}

	rows, err := r.db.QueryContext(ctx, query, args.values...)
	if err != nil {
		return nil, sanitizeDBError("list service version spread", err)
	}
	defer closeRows(rows)

	spreads := make([]ServiceVersionSpread, 0)
	for rows.Next() {
		var (
			service, product string
			version          *string
			hosts            int
			ports            []string
			lastSeen         *time.Time
		)
		if err := rows.Scan(&service, &product, &version, &hosts, pq.Array(&ports), &lastSeen); err != nil {
			return nil, fmt.Errorf("failed to scan service version row: %w", err)
		}
		if version == nil {
			spreads = append(spreads, ServiceVersionSpread{
				Service: service, Product: product, HostCount: hosts, Versions: make([]ServiceVersionCount, 0),
				Ports: ports, LastSeen: lastSeen,
			})
			continue
		}
		if len(spreads) == 0 {
			continue // a version row always follows its product row
		}
		last := &spreads[len(spreads)-1]
		last.Versions = append(last.Versions, ServiceVersionCount{Version: *version, HostCount: hosts})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to iterate service version rows: %w", err)
	}
	return widestSpreads(spreads), nil
}

// widestSpreads orders each product's versions oldest first and the products by version count.
func widestSpreads(spreads []ServiceVersionSpread) []ServiceVersionSpread {
	out := make([]ServiceVersionSpread, 0, len(spreads))
	for _, s := range spreads {
		if len(s.Versions) < ServiceVersionSpreadThreshold {
			continue
		}
		sort.SliceStable(s.Versions, func(i, j int) bool {
			return CompareVersions(s.Versions[i].Version, s.Versions[j].Version) < 0
		})
		out = append(out, s)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if len(out[i].Versions) != len(out[j].Versions) {
			return len(out[i].Versions) > len(out[j].Versions)
		}
		return out[i].HostCount > out[j].HostCount
	})
	return out
}

// CompareVersions orders version strings naturally: runs of digits compare as
// numbers, everything else as text, so "9.6p1" sorts before "10.0p2". It
// returns a negative number, zero or a positive number.
func CompareVersions(a, b string) int {
	for a != "" && b != "" {
		ca, ra := versionChunk(a)
		cb, rb := versionChunk(b)
		if c := compareVersionChunks(ca, cb); c != 0 {
			return c
		}
		a, b = ra, rb
	}
	return len(a) - len(b)
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// versionChunk splits off the leading run of digits or of non-digits.
func versionChunk(s string) (chunk, rest string) {
	i := 1
	for i < len(s) && isDigit(s[i]) == isDigit(s[0]) {
		i++
	}
	return s[:i], s[i:]
}

func compareVersionChunks(a, b string) int {
	if isDigit(a[0]) && isDigit(b[0]) {
		a, b = strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")
		if len(a) != len(b) {
			return len(a) - len(b)
		}
	}
	return strings.Compare(a, b)
}
