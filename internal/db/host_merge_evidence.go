package db

// Ownership survives temporary MAC conflicts. Eligibility for display can
// change after the merge, so do not discard a held read in favor of one
// from a retired address. Keep the target when neither origin is known.
func preferSourceRead(column string) string {
	owned := func(side string) string {
		return originAt(side+"."+column, "", "").sql(`(NOT hosts.ip_vacated
			AND @address = hosts.ip_address AND @period = address_period(hosts.ip_address)
			AND (hosts.is_vip OR (@mac <> hosts.mac_address) IS NOT TRUE))`)
	}
	return owned("s") + " AND " + owned("t") + " IS NOT TRUE"
}

// The grabber and scripts share a row but have independent origins. Replace
// each read as a unit, including empty fields. For a certificate or SNMP
// answer make room for the whole source row. The ordinary host_id updates
// then move it along with all noncolliding rows.
var mergeEvidenceStatements = []struct{ name, query string }{
	// Different jobs stay in history. Only a collision on the same
	// scan's unique key can require displacing a result here.
	{"choose merged port scans", `DELETE FROM port_scans t USING port_scans s, hosts
		WHERE hosts.id = $1 AND t.host_id = $1 AND s.host_id = $2 AND t.job_id = s.job_id
		  AND t.port = s.port AND t.protocol = s.protocol AND ` +
		preferSourceRead("origin")},
	{"choose merged certificates", `DELETE FROM certificates t USING certificates s, hosts
		WHERE hosts.id = $1 AND t.host_id = $1 AND s.host_id = $2 AND t.port = s.port AND ` +
		preferSourceRead("origin")},
	{"choose merged SNMP data", `DELETE FROM host_snmp_data t USING host_snmp_data s, hosts
		WHERE hosts.id = $1 AND t.host_id = $1 AND s.host_id = $2 AND ` +
		preferSourceRead("origin")},
	{"choose merged banners", `UPDATE port_banners t SET
		(raw_banner, service, service_guessed, version, http_status_code, http_redirect,
		 http_response_headers, http_title, ssh_key_fingerprint, scanned_at, origin) =
		(s.raw_banner, s.service, s.service_guessed, s.version, s.http_status_code, s.http_redirect,
		 s.http_response_headers, s.http_title, s.ssh_key_fingerprint, s.scanned_at, s.origin)
		FROM port_banners s, hosts
		WHERE hosts.id = $1 AND t.host_id = $1 AND s.host_id = $2
		  AND t.port = s.port AND t.protocol = s.protocol AND ` +
		preferSourceRead("origin")},
	{"choose merged extended probes", `UPDATE port_banners t SET
		(extended_probe_done, extended_probe_origin, extended_probe_service) =
		(s.extended_probe_done, s.extended_probe_origin, s.extended_probe_service)
		FROM port_banners s, hosts
		WHERE hosts.id = $1 AND t.host_id = $1 AND s.host_id = $2
		  AND t.port = s.port AND t.protocol = s.protocol AND ` +
		preferSourceRead("extended_probe_origin")},
	{"choose merged scripts", `UPDATE port_banners t SET
		(script_origin, script_banner, script_title) = (s.script_origin, s.script_banner, s.script_title)
		FROM port_banners s, hosts
		WHERE hosts.id = $1 AND t.host_id = $1 AND s.host_id = $2
		  AND t.port = s.port AND t.protocol = s.protocol AND ` +
		preferSourceRead("script_origin")},
}
