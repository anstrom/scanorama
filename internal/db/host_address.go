package db

import "database/sql"

// A probe answers for whatever device holds the probed address, so its result
// belongs to a host only while that host's row still has that address and is not
// ip_vacated. A write of such a result by host ID checks this in the statement
// that writes it: a check made before the write can be outdated by then.

// hostHoldsAddress returns the condition on hosts that a host still holds a
// probed address. id and ip are the placeholders of the host ID and the address,
// such as "$1" and "$2".
//
// Use it as it is in an UPDATE of hosts: PostgreSQL checks it again on the
// current row after waiting for another transaction that changed it.
func hostHoldsAddress(id, ip string) string {
	return "id = " + id + " AND ip_address = " + ip + "::inet AND NOT ip_vacated"
}

// withHeldHost returns a WITH clause for a write to a table other than hosts:
// held has the host's id while hostHoldsAddress is true, and no row otherwise.
// Its lock keeps the address with the host until the write is committed. Take
// the rows to write from it: INSERT ... SELECT ... FROM held.
func withHeldHost(id, ip string) string {
	return "WITH held AS (SELECT id FROM hosts WHERE " + hostHoldsAddress(id, ip) + " FOR SHARE)"
}

// anyRows reports whether a conditional write wrote something. action names the
// write in an error.
func anyRows(result sql.Result, err error, action string) (bool, error) {
	if err != nil {
		return false, sanitizeDBError(action, err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return false, sanitizeDBError(action, err)
	}
	return n > 0, nil
}
