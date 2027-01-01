package db

import "strings"

// newestFirst orders the observations of one port, in port_scans and
// retained_port_states, as record_port_state (migration 102) does: by the time the
// port was seen, and closed before open at the same time. One of unknown origin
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
// period of the address or before migration 102, or a MAC conflict is pending. A port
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

// confirmedServicesSQL has the last service that a reply confirmed on each port:
// nmap recognized a product, or the grabber a banner. A later scan that
// recognized nothing, or only took the usual name of the port from nmap's table,
// doesn't end it. The port being found closed does, and so does a new owner of
// the address or a pending MAC conflict (see evidenceAt.eligible).
//
// nmap calls a web server http with and without TLS, so a banner that says https
// decides between the two.
//
// hosts is a query for the IDs of the hosts, empty for all of them. since and until
// are the expressions of the window. Use it as a derived table.
func confirmedServicesSQL(hosts, since, until string) string {
	selected := ""
	if hosts != "" {
		selected = " AND host_id IN (" + hosts + ")"
	}
	return `(
	SELECT DISTINCT ON (reply.host_id, reply.port, reply.protocol) reply.host_id, reply.port, reply.protocol,
		CASE WHEN NOT reply.banner AND reply.service = 'http' AND bool_or(reply.banner AND reply.service = 'https')
			OVER (PARTITION BY reply.host_id, reply.port, reply.protocol)
			THEN 'https' ELSE reply.service END AS service
	FROM (
		SELECT host_id, port, COALESCE(protocol, 'tcp') AS protocol, LOWER(BTRIM(service_name)) AS service,
			false AS banner, origin
		FROM port_observations WHERE state = 'open' AND BTRIM(service_product) <> ''
			AND LOWER(BTRIM(service_name)) NOT IN ('', 'unknown', 'tcpwrapped')` + selected + `
		UNION ALL
		SELECT host_id, port, protocol, LOWER(BTRIM(service)), true, origin
		FROM port_banners WHERE NOT service_guessed AND BTRIM(service) <> ''` + selected + `
	) reply
	JOIN hosts ON hosts.id = reply.host_id
	JOIN address_periods held ON held.ip_address = hosts.ip_address
	WHERE ` + originAt("reply.origin", "reply.protocol", "reply.port").
		inPeriod("held.period").eligibleWithin(since, until) + `
	ORDER BY reply.host_id, reply.port, reply.protocol, (reply.origin).observed_at DESC, reply.banner DESC
)`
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

// snmpAnswersSQL holds for the port of SNMP in ports while an answer of its host counts.
// Callers must join address_periods as held on held.ip_address = hosts.ip_address.
func snmpAnswersSQL(ports, since, until string) string {
	return "(" + ports + ".port = 161 AND " + ports + ".protocol = 'udp' AND EXISTS (" +
		"SELECT 1 FROM host_snmp_data snmp WHERE snmp.host_id = " + ports + ".host_id AND " +
		originAt("snmp.origin", "'udp'", "161").inPeriod("held.period").eligibleWithin(since, until) + "))"
}
