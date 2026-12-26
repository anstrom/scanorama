package db

import "database/sql"

// enrichment_host locks and returns the host only if it still holds the
// probed address without a pending MAC conflict (migration 086).
const (
	probeHostCondition = "id = (SELECT enrichment_host($1, $2))"
	checkProbeHost     = "SELECT 1 FROM enrichment_host($1, $2)"
)

// withHeldHost supplies the host ID to INSERT ... SELECT ... FROM held.
func withHeldHost(id, ip string) string {
	return "WITH held AS (SELECT enrichment_host(" + id + ", " + ip + ") AS id)"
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
