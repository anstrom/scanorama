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
// An empty name means the address has no PTR record. host is the host as the
// caller read it before the lookup.
//
// Only a hostname with the source ptr is replaced or removed, and a host
// without a hostname gets the name. Any other hostname stays, also one without
// a recorded source, which a user may have typed.
//
// It returns false, and writes nothing, when the address, the hostname or its
// source is no longer the one in host: the lookup then says nothing about the
// host as it is now.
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
		WHERE id = $1
		  AND ip_address = $2::inet AND NOT ip_vacated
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
