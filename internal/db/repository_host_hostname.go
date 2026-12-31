package db

import (
	"context"
)

// Values of hosts.hostname_source written with a hostname. NULL means the
// origin of the name is not known.
const (
	HostnameSourceManual = "manual"
	HostnameSourcePTR    = "ptr"
)

// SetPTRHostname makes a host's hostname follow the PTR record of its address.
// Pass an empty name to clear the PTR hostname after evaluating the lookup and
// the retained names. host is the host as the caller read it before the lookup.
//
// Only a hostname with the source ptr is replaced or removed, and a host
// without a hostname gets the name. Any other hostname stays, also one without
// a recorded source, which a user may have typed.
//
// It returns false, and writes nothing, when a MAC conflict holds the host or
// its address, hostname or hostname source has changed since the lookup began.
func (r *HostRepository) SetPTRHostname(ctx context.Context, host *Host, name string) (bool, error) {
	hostname, source := host.Hostname, host.HostnameSource
	unnamed := hostname == nil || *hostname == ""
	if unnamed || (source != nil && *source == HostnameSourcePTR) {
		hostname, source = nil, nil
		if name != "" {
			ptr := HostnameSourcePTR
			hostname, source = &name, &ptr
		}
	}

	// A host read by UpsertForScan has NULL for an empty hostname.
	const query = `
		UPDATE hosts SET hostname = $5, hostname_source = $6
		WHERE id = (SELECT enrichment_host($1, $2))
		  AND NULLIF(hostname, '') IS NOT DISTINCT FROM NULLIF($3::text, '')
		  AND hostname_source IS NOT DISTINCT FROM $4::text`
	result, err := r.db.ExecContext(ctx, query,
		host.ID, host.IPAddress.String(), host.Hostname, host.HostnameSource, hostname, source)
	if err != nil {
		return false, sanitizeDBError("set PTR hostname", err)
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return false, sanitizeDBError("set PTR hostname", err)
	}
	return updated > 0, nil
}
