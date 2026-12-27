package db

// currentPortScans is the latest observation of each host, port and protocol,
// from port_scans or, for deleted scans, from what the retention task kept.
// The host detail panel and the inventory's Open Ports count use the same
// rule. A port that was open once and closed later is not open here. A NULL
// protocol counts as tcp. service_name and service_product are the latest
// observation's.
//
// Use it as a derived table. A condition on host_id or port with a constant,
// a parameter or a correlated subplan (a scalar subquery, or EXISTS inside a
// FILTER or SET expression) is pushed into the subquery, which then reads only
// that host's or port's rows through idx_port_scans_latest_state. In a WHERE
// EXISTS the planner turns it into a join instead and deduplicates the whole
// table, so check the plan before using it there. A condition on state stays
// outside, which is what makes it apply to the latest row only.
//
// port_scans is reduced on its own first. Over the union of both tables
// (port_observations) the planner cannot use that index and sorts every row.
const currentPortScans = `(
	SELECT DISTINCT ON (host_id, port, protocol) host_id, port, protocol, state, service_name, service_product
	FROM (
		SELECT * FROM (
			SELECT DISTINCT ON (host_id, port, COALESCE(protocol, 'tcp'))
				host_id, port, COALESCE(protocol, 'tcp') AS protocol, state, service_name, service_product,
				scanned_at, id
			FROM port_scans
			ORDER BY host_id, port, COALESCE(protocol, 'tcp'), scanned_at DESC NULLS LAST, id DESC
		) live
		UNION ALL
		SELECT host_id, port, protocol, state, service_name, service_product, scanned_at, id
		FROM retained_port_states
	) observed
	ORDER BY host_id, port, protocol, scanned_at DESC NULLS LAST, id DESC
)`

// hostHasOpenPortSQL is a condition that holds when the host in the outer
// query's h has at least one port whose latest state is open.
const hostHasOpenPortSQL = `EXISTS (
	SELECT 1 FROM ` + currentPortScans + ` cps
	WHERE cps.host_id = h.id AND cps.state = 'open'
)`
