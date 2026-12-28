package db

import "strings"

// newestFirst orders the observations of one port, in port_scans and
// retained_port_states, as record_port_state (migration 102) does: by the time the
// port was seen, and closed before open at the same time. One of unknown origin
// comes after those that have one, by the time it was stored.
const newestFirst = `(origin).observed_at DESC NULLS LAST,
		CASE WHEN (origin).observed_at IS NULL THEN scanned_at END DESC NULLS LAST,
		port_state_rank(state) DESC, id DESC`

// hostPortsSQL has one row for each host, port and protocol, with its latest state.
// Every list, count and filter of ports uses it, so they agree.
//
// The state comes from current_ports, the state of the listeners that are there now.
// Only a port that it does not have is taken from the history, from port_scans or,
// for deleted scans, from what the retention task kept: it was found in an earlier
// period of the address or before migration 102, or a MAC conflict is pending. A port
// that was open once and closed later is not open here. A NULL protocol counts as tcp.
//
// columns are taken from the newest record of the port in the history. They are NULL
// without one. identifies tells whether that record says what runs there now: it is
// of the current period of the address and of the device that holds it, no MAC
// conflict is pending, and the port was not found closed since (see evidenceAt).
// Unlike evidenceAt.eligible it has no age limit. last_seen is when the port was
// found in its state.
//
// Use it as a derived table. A condition on host_id or port with a constant,
// a parameter or a correlated subplan (a scalar subquery, or EXISTS inside a
// FILTER or SET expression) is pushed into both sides, which then read only
// that host's or port's rows through idx_port_scans_latest_state. In a WHERE
// EXISTS the planner turns it into a join instead and deduplicates the whole
// table, so check the plan before using it there. A condition on state stays
// outside, which is what makes it apply to the latest row only.
//
// port_scans is reduced on its own first. Over the union of both tables
// (port_observations) the planner cannot use that index and sorts every row.
func hostPortsSQL(columns ...string) string {
	return selectedPortsSQL("", columns...)
}

// selectedPortsSQL is hostPortsSQL for the hosts whose IDs the query hosts returns, or
// for all of them if it is empty. PostgreSQL then reads the ports of a set of hosts at
// once. A lateral join would do so host by host, which it estimates to cost so much
// for a whole inventory that it compiles the query, for longer than it runs.
func selectedPortsSQL(hosts string, columns ...string) string {
	names, selected := "", ""
	if len(columns) > 0 {
		names = ", " + strings.Join(columns, ", ")
	}
	if hosts != "" {
		selected = " WHERE host_id IN (" + hosts + ")"
	}
	return `(
	SELECT host_id, port, protocol,
		COALESCE(listener.current_state, record.state) AS state,
		COALESCE(listener.observed_at, record.scanned_at) AS last_seen,
		COALESCE((record.origin).address = listener.ip_address AND (record.origin).period = listener.period
			AND ((record.origin).mac <> listener.mac) IS NOT TRUE
			AND ((record.origin).observed_at <= listener.closed_at) IS NOT TRUE, false) AS identifies` + names + `
	FROM (
		SELECT DISTINCT ON (host_id, port, protocol) *
		FROM (
			SELECT * FROM (
				SELECT DISTINCT ON (host_id, port, COALESCE(protocol, 'tcp'))
					host_id, port, COALESCE(protocol, 'tcp') AS protocol, state, scanned_at, id, origin` + names + `
				FROM port_scans` + selected + `
				ORDER BY host_id, port, COALESCE(protocol, 'tcp'), ` + newestFirst + `
			) live
			UNION ALL
			SELECT host_id, port, protocol, state, scanned_at, id, origin` + names + `
			FROM retained_port_states` + selected + `
		) observed
		ORDER BY host_id, port, protocol, ` + newestFirst + `
	) record
	FULL JOIN (
		SELECT host_id, port, transport AS protocol, state AS current_state, observed_at,
			ip_address, period, closed_at, mac
		FROM current_ports` + selected + `
	) listener USING (host_id, port, protocol)
)`
}

// currentPortScans is hostPortsSQL for what only needs the state of the ports.
var currentPortScans = hostPortsSQL()

// hostHasOpenPortSQL is a condition that holds when the host in the outer
// query's h has at least one port whose latest state is open.
var hostHasOpenPortSQL = `EXISTS (
	SELECT 1 FROM ` + currentPortScans + ` cps
	WHERE cps.host_id = h.id AND cps.state = 'open'
)`

// portBannersSQL joins the banners of the ports in ports, as alias. Only one whose
// origin says that it may tell what runs there now counts (see evidenceAt.eligible).
func portBannersSQL(alias, origin, ports, since, until string) string {
	return "LEFT JOIN port_banners " + alias + " ON " + alias + ".host_id = " + ports + ".host_id AND " +
		alias + ".port = " + ports + ".port AND " + alias + ".protocol = " + ports + ".protocol AND " +
		originAt(alias+"."+origin, alias+".protocol", alias+".port").eligibleWithin(since, until)
}

// snmpAnswersSQL holds for the port of SNMP in ports while an answer of its host counts.
func snmpAnswersSQL(ports, since, until string) string {
	return "(" + ports + ".port = 161 AND " + ports + ".protocol = 'udp' AND EXISTS (" +
		"SELECT 1 FROM host_snmp_data snmp WHERE snmp.host_id = " + ports + ".host_id AND " +
		originAt("snmp.origin", "'udp'", "161").eligibleWithin(since, until) + "))"
}
