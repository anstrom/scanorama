package db

// HostName is the name a host goes by, for rows that show a host without being
// one. Repositories leave it empty: the name is resolved from several tables by
// services.HostNamer.
type HostName struct {
	// DisplayName is the winning name chosen by the identity resolver, as in
	// the host list. A host without a usable name has its IP address here.
	DisplayName string `json:"display_name"`
	// DisplayNameSource says where DisplayName came from; ip when the address
	// stands in for a name.
	DisplayNameSource string `json:"display_name_source" enums:"custom,manual,mdns,snmp,dns_zone,ptr,cert,cast.info,airplay.info,hostname,ip"` //nolint:lll // swagger enum list
}
