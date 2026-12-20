package db

// currentPortScans is port_scans reduced to the latest observation of each
// host, port and protocol: the rule the host detail panel and the inventory's
// Open Ports count use. A port that was open once and closed later is not
// open here. A NULL protocol counts as tcp. service_name is the latest
// observation's.
//
// Use it as a derived table. A condition on host_id or port with a constant,
// a parameter or a correlated subplan (a scalar subquery, or EXISTS inside a
// FILTER or SET expression) is pushed into the subquery, which then reads only
// that host's or port's rows through idx_port_scans_latest_state. In a WHERE
// EXISTS the planner turns it into a join instead and deduplicates the whole
// table, so check the plan before using it there. A condition on state stays
// outside, which is what makes it apply to the latest row only.
const currentPortScans = `(
	SELECT DISTINCT ON (host_id, port, COALESCE(protocol, 'tcp'))
		host_id, port, COALESCE(protocol, 'tcp') AS protocol, state, service_name
	FROM port_scans
	ORDER BY host_id, port, COALESCE(protocol, 'tcp'), scanned_at DESC NULLS LAST, id DESC
)`

// inventoryOpenPortsFrom limits aggregate counts to current occupants.
// Keep currentPortScans available for historical lookups by host ID.
const inventoryOpenPortsFrom = `
	FROM ` + currentPortScans + ` cps
	JOIN hosts h ON h.id = cps.host_id
	WHERE h.retired_at IS NULL AND cps.state = 'open'`

// hostHasOpenPortSQL is a condition that holds when the host in the outer
// query's h has at least one port whose latest state is open.
const hostHasOpenPortSQL = `EXISTS (
	SELECT 1 FROM ` + currentPortScans + ` cps
	WHERE cps.host_id = h.id AND cps.state = 'open'
)`
