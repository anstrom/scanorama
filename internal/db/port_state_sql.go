package db

import "strings"

// newestFirst orders the observations of one port, in port_scans and
// retained_port_states, like record_port_state. It orders them by the time the port
// was seen and puts closed before open at the same time. One of unknown origin
// comes after those that have one, by the time it was stored.
const newestFirst = `(origin).observed_at DESC NULLS LAST,
		CASE WHEN (origin).observed_at IS NULL THEN scanned_at END DESC NULLS LAST,
		port_state_rank(state) DESC, id DESC`

// Rank records in the current period first, including a closed listener.
// A result with an unknown origin cannot outrank one with a known owner.
const ownedPort = `((origin).address = owner.ip_address AND (origin).period = owner.period
		AND ((origin).mac <> owner.mac) IS NOT TRUE) IS TRUE`

// hostPortsSQL has one row for each host, port and protocol, with its latest state.
// Every list, count and filter of ports uses it, so they agree.
//
// The state comes from current_ports, the state of the listeners that are there now.
// Only a port that it does not have is taken from the history, from port_scans or,
// for deleted scans, from what the retention task kept: it was found in an earlier
// period of the address, has no recorded origin, or has a pending MAC conflict. A port
// that was open once and closed later is not open here. A NULL protocol counts as tcp.
//
// columns come from the newest record of the current owner, falling back to
// the newest historical record. identifies tells whether that record says what runs there now: it is
// of the current period of the address and of the device that holds it, no MAC
// conflict is pending, and the port was not found closed since (see evidenceAt).
// Unlike evidenceAt.eligible it has no age limit. last_seen is when the port was
// found in its state.
//
// Use it as a derived table. A condition on host_id or port with a constant,
// a parameter or a correlated subplan (a scalar subquery, or EXISTS inside a
// FILTER or SET expression) is pushed into both sides. The history can use
// idx_port_scans_host_id or idx_port_scans_port for selective lookups. In a WHERE
// EXISTS the planner turns it into a join instead and deduplicates the whole
// table, so check the plan before using it there. A condition on state stays
// outside, which is what makes it apply to the latest row only.
//
// Keep the live and retained rows together until ownership has been
// compared. A newer historical scan may have arrived after a merge.
func hostPortsSQL(columns ...string) string {
	return selectedPortsSQL("", columns...)
}

// selectedPortsSQL is hostPortsSQL for the hosts whose IDs the query hosts returns, or
// for all of them if it is empty. PostgreSQL then reads the ports of a set of hosts at
// once. A lateral join would do so host by host, which it estimates to cost so much
// for a whole inventory that it compiles the query, for longer than it runs.
func selectedPortsSQL(hosts string, columns ...string) string {
	return portRowsSQL(hosts, false, columns...)
}

// portRowsSQL can restrict coverage to listeners in current_ports, leaving
// the historical fallback for hostPortsSQL and the history views.
func portRowsSQL(hosts string, liveOnly bool, columns ...string) string {
	names, selected := "", ""
	join, observed := "FULL JOIN", ""
	if liveOnly {
		join = "RIGHT JOIN"
		observed = ", (record.origin).observed_at AS scan_observed_at"
	}
	if len(columns) > 0 {
		names = ", " + strings.Join(columns, ", ")
	}
	if hosts != "" {
		selected = " WHERE host_id IN (" + hosts + ")"
	}
	return `(
	SELECT DISTINCT ON (host_id, port, protocol) host_id, port, protocol,
		COALESCE(owner.current_state, record.state) AS state,
		COALESCE(owner.observed_at, record.scanned_at) AS last_seen,
		(` + ownedPort + ` AND ((origin).observed_at <= owner.closed_at) IS NOT TRUE) AS identifies` +
		names + observed + `
	FROM (
		SELECT host_id, port, COALESCE(protocol, 'tcp') AS protocol, state, scanned_at, id, origin` + names + `
		FROM port_observations` + selected + `
	) record
	` + join + ` (
		SELECT host_id, port, transport AS protocol, state AS current_state, observed_at,
			ip_address, period, closed_at, mac
		FROM current_ports` + selected + `
	) owner USING (host_id, port, protocol)
	ORDER BY host_id, port, protocol, ` + ownedPort + ` DESC, ` + newestFirst + `
)`
}

// currentPortScans is hostPortsSQL for what only needs the state of the ports.
var currentPortScans = hostPortsSQL()

// openPortStates supplies state for service lists and filters. A recognized service
// belongs to a current listener. Historical port states cannot contribute a service.
const openPortStates = `(SELECT host_id, port, transport AS protocol, observed_at AS last_seen
	FROM current_ports WHERE state = 'open')`

// scannedServicesSQL reads actual scan replies, including the last one saved
// by retention. Port state and the time of the service reply are independent.
func scannedServicesSQL(selected string) string {
	return scannedServiceFieldsSQL(selected, "")
}

func scannedServiceFieldsSQL(selected, fields string) string {
	return `SELECT host_id, port, COALESCE(protocol, 'tcp') AS protocol, id,
		service_name, service_product, service_version, service_tls, banner, origin` + fields + `
	FROM port_scans
	WHERE recognized_scan_service(state, service_name, service_product, service_method)` + selected + `
	UNION ALL
	SELECT host_id, port, protocol, id,
		service_name, service_product, service_version, service_tls, banner, origin` + fields + `
	FROM retained_service_scans WHERE true` + selected
}

// confirmedServicesSQL selects the reply that describes a current listener.
// Product, version and time all come from that reply. A port sweep can update
// current_ports without supplying a candidate here. current_ports already
// checks ownership and MAC conflicts, including the exception for a VIP.
// Inventory can display a scan's service for as long as the listener remains
// open. Recognition and coverage always use a dated reply. A dedicated SNMP
// read names the listener when there is no recognized scan or banner.
func confirmedServicesSQL(hosts, since, until string, keepScans bool, ignoredProducts string) string {
	replySince := since
	if keepScans {
		replySince = "(CASE WHEN reply.scan_id IS NULL THEN " + since + "::timestamptz ELSE '-infinity' END)"
	}
	selected := ""
	if hosts != "" {
		selected = " AND host_id IN (" + hosts + ")"
	}
	// Do the comparison once for the request. A parent nested loop can then
	// reuse the result without rerunning the comparison for each outer row.
	replies := currentServiceRepliesSQL(selected, replySince, until, ignoredProducts)
	return "(WITH confirmed_rows AS MATERIALIZED " + replies + " SELECT * FROM confirmed_rows)"
}

func currentServiceRepliesSQL(selected, since, until, ignoredProducts string) string {
	const recentFirst = "(reply.origin).observed_at DESC, reply.scan_id DESC NULLS FIRST"
	const replyOrder = "reply.snmp, " + recentFirst
	// Select the scoped replies once. Small estimates on a fresh inventory
	// otherwise make PostgreSQL rescan every reply source for every listener,
	// including expanding the page's host IDs again when all sources are empty.
	// Join the two sets before filtering unmatched rows so underestimated pages
	// with replies use a hash or merge join instead of a nested loop.

	// Walk back only as far as the previous service, so a new name without a
	// product never revives an earlier occupant. For HTTP, use the latest
	// name (or the TLS banner if the latest scan lacks tunnel metadata).
	// Parse the two finalists to compare details without parsing the history.
	// Distribution text after a leading version token doesn't change that version.
	return `(
	WITH replies AS MATERIALIZED (
		SELECT host_id, port, protocol,
			CASE WHEN service_tls AND LOWER(BTRIM(service_name)) = 'http' THEN 'https'
				ELSE NULLIF(LOWER(BTRIM(service_name)), '') END AS service,
			` + nmapProductFieldsSQL(ignoredProducts) + `, banner, NULL::text AS banner_service,
			NULL::text AS banner_version, id AS scan_id, false AS snmp,
			service_tls IS NULL AND LOWER(BTRIM(service_name)) = 'http' AS legacy_http, origin
		FROM (` + scannedServicesSQL(selected) + `) scans
		UNION ALL
		SELECT host_id, port, COALESCE(protocol, 'tcp'), LOWER(BTRIM(service)),
			NULL, NULL, raw_banner, service, version, NULL, false, false, origin
		FROM port_banners WHERE NOT service_guessed
			AND regexp_replace(LOWER(BTRIM(service)), '^ssl/', '')
				NOT IN ('', 'unknown', 'tcpwrapped')` + selected + `
		UNION ALL
		SELECT host_id, 161, 'udp', 'snmp', NULL, NULL, NULL, NULL, NULL, NULL, true, false, origin
		FROM host_snmp_data WHERE true` + selected + `
	), listeners AS MATERIALIZED (
		SELECT host_id, port, transport, ip_address, period, mac, closed_at
		FROM public.current_ports WHERE EXISTS (SELECT 1 FROM replies)` + selected + `
	), matched AS MATERIALIZED (
		SELECT reply.*, cp.ip_address, cp.period, cp.mac, cp.closed_at
		FROM replies reply
		FULL JOIN listeners cp ON cp.host_id = reply.host_id AND cp.port = reply.port AND cp.transport = reply.protocol
	), eligible AS (
		SELECT reply.*,
			CASE WHEN reply.service IN ('http', 'https') THEN 'http' ELSE reply.service END AS service_family,
			COALESCE(NULLIF(BTRIM(reply.service_product), ''), NULLIF(BTRIM(reply.banner_version), ''))
				IS NOT NULL AS has_details
		FROM matched reply
		WHERE reply.host_id IS NOT NULL AND ` +
		originAt("reply.origin", "reply.protocol", "reply.port").eligibleForCurrentPort(since, until, "reply") + `
	), ranked AS (
		SELECT reply.*,
			FIRST_VALUE(service_family) OVER port_history AS newest_family,
			FIRST_VALUE(service) OVER port_history AS newest_service,
			FIRST_VALUE(legacy_http) OVER port_history AS newest_legacy_http
		FROM eligible reply
		WINDOW port_history AS (PARTITION BY host_id, port, protocol ORDER BY ` + replyOrder + `)
	), current_run AS (
		SELECT reply.*, BOOL_AND(service_family IS NOT DISTINCT FROM newest_family) OVER (
			PARTITION BY host_id, port, protocol ORDER BY ` + replyOrder + ` ROWS UNBOUNDED PRECEDING
		) AS same_service
		FROM ranked reply
	), finalists AS MATERIALIZED (
		SELECT DISTINCT ON (host_id, port, protocol, (scan_id IS NOT NULL)) reply.*
		FROM current_run reply
		WHERE same_service
		ORDER BY host_id, port, protocol, (scan_id IS NOT NULL), snmp, has_details DESC, ` + recentFirst + `
	)
	SELECT host_id, port, protocol,
		CASE WHEN COALESCE(scan.newest_legacy_http, banner.newest_legacy_http)
			AND LOWER(banner.banner_service) = 'https' THEN 'https'
			ELSE COALESCE(scan.newest_service, banner.newest_service) END AS service,
		CASE WHEN chosen.use_scan THEN scan.service_product END AS service_product,
		CASE WHEN chosen.use_scan THEN scan.service_version END AS service_version,
		CASE WHEN chosen.use_scan THEN scan.banner ELSE banner.banner END AS banner,
		CASE WHEN NOT chosen.use_scan THEN banner.banner_service END AS banner_service,
		CASE WHEN NOT chosen.use_scan THEN banner.banner_version END AS banner_version,
		CASE WHEN chosen.use_scan THEN scan.scan_id END AS scan_id,
		CASE WHEN chosen.use_scan AND comparison.agrees AND comparison.same_product
			THEN (banner.origin).observed_at END AS agreeing_banner_seen,
		CASE WHEN chosen.use_scan THEN (scan.origin).observed_at ELSE (banner.origin).observed_at END AS service_seen
	FROM (SELECT * FROM finalists WHERE scan_id IS NOT NULL) scan
	FULL JOIN (SELECT * FROM finalists WHERE scan_id IS NULL) banner USING (host_id, port, protocol)
	LEFT JOIN LATERAL (
		SELECT (bare_banner.version IS NOT NULL OR banner_details.product = '' OR scan_details.product IS NULL
			OR LOWER(banner_details.product) = LOWER(scan_details.product))
			AND (COALESCE(bare_banner.version, banner_details.version) = '' OR scan_details.version IS NULL
				OR COALESCE(bare_banner.version, banner_details.version) = scan_details.version) AS agrees,
			bare_banner.version IS NULL AND LOWER(banner_details.product) = LOWER(scan_details.product) AS same_product
		FROM (SELECT 1 WHERE scan.has_details AND banner.has_details OFFSET 0) comparable
		` + splitServiceProductSQL("banner.banner_version", "banner_details") +
		splitScanProductSQL("scan.service_product", "scan.service_version") + `
		LEFT JOIN LATERAL (
			SELECT COALESCE(scan_name.parts[1], NULLIF(BTRIM(scan.service_product), '')) AS product,
				SUBSTRING(COALESCE(NULLIF(BTRIM(scan.service_version), ''), scan_name.parts[2])
					FROM '^[^[:space:]]+') AS version
		) scan_details ON true
		LEFT JOIN LATERAL (
			SELECT CASE WHEN NOT banner_details_token.coded THEN
				SUBSTRING(banner_details_token.text FROM '^[0-9][^[:space:],;()]*') END AS version
		) bare_banner ON true
		OFFSET 0) comparison ON true
	LEFT JOIN LATERAL (
		SELECT CASE
			WHEN scan.host_id IS NULL THEN false
			WHEN banner.host_id IS NULL OR banner.snmp THEN true
			WHEN scan.has_details <> banner.has_details THEN scan.has_details
			WHEN comparison.agrees THEN true
			ELSE (scan.origin).observed_at > (banner.origin).observed_at
		END AS use_scan
		OFFSET 0) chosen ON true
)`
}

func confirmedServiceJoin(ports, hosts, since, until string, keepScans bool, ignoredProducts string) string {
	replies := confirmedServicesSQL(hosts, since, until, keepScans, ignoredProducts)
	return "LEFT JOIN " + replies + " confirmed ON confirmed.host_id = " + ports + ".host_id AND confirmed.port = " +
		ports + ".port AND confirmed.protocol = " + ports + ".protocol"
}

// displayServiceSQL includes the cluster listener names derived from cluster
// membership. Unnamed ports use the caller's display fallback.
func displayServiceSQL(host, port string) string {
	return "COALESCE(" + kubernetesService(host, port+".protocol", port+".port", "confirmed.service") +
		", confirmed.service)"
}

// portBannersSQL joins the banners of the ports in ports, as alias. Only one whose
// origin says that it may tell what runs there now counts (see evidenceAt.eligible).
// Callers must join address_periods as held on held.ip_address = hosts.ip_address.
func portBannersSQL(alias, origin, ports, since, until string) string {
	elig := originAt(alias+"."+origin, alias+".protocol", alias+".port").
		inPeriod("held.period").eligibleWithin(since, until)
	return "LEFT JOIN port_banners " + alias + " ON " + alias + ".host_id = " + ports + ".host_id AND " +
		alias + ".port = " + ports + ".port AND " + alias + ".protocol = " + ports + ".protocol AND " + elig
}
