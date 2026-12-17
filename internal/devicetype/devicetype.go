// Package devicetype defines the fixed set of host device types and a pure,
// rule-based classifier that infers a type from scan and enrichment signals.
//
// The package imports only the standard library so that both the db layer
// (which loads signals and persists results) and the scanning pipeline (which
// triggers classification after enrichment) can use it without an import
// cycle through internal/services.
package devicetype

// Type is a host device type. The set is fixed and mirrored by the CHECK
// constraint in migration 040_host_device_type.sql.
type Type string

// The device types. Unknown is assigned when no type scores above Threshold.
// Appliance covers household appliances (washers, ovens, fridges, robot
// vacuums), Climate heating, cooling and ventilation, and Energy EV
// chargers, solar inverters, home batteries and energy meters. SmartHome
// keeps hubs, bridges, plugs and voice assistants.
const (
	Router      Type = "router"
	Switch      Type = "switch"
	AccessPoint Type = "access_point"
	Firewall    Type = "firewall"
	Server      Type = "server"
	Workstation Type = "workstation"
	Laptop      Type = "laptop"
	Hypervisor  Type = "hypervisor"
	NAS         Type = "nas"
	Printer     Type = "printer"
	Camera      Type = "camera"
	Phone       Type = "phone"
	Tablet      Type = "tablet"
	TVMedia     Type = "tv_media"
	Appliance   Type = "appliance"
	Climate     Type = "climate"
	Energy      Type = "energy"
	IoT         Type = "iot"
	SmartHome   Type = "smart_home"
	GameConsole Type = "game_console"
	VoIP        Type = "voip"
	Unknown     Type = "unknown"
)

// Source records where a host's device type came from.
type Source string

// Device type sources.
const (
	// SourceInferred marks a type set by the classifier.
	SourceInferred Source = "inferred"
	// SourceManual marks a type set by a user. The classifier never
	// overwrites it.
	SourceManual Source = "manual"
)

// all lists every type in tie-break order: when two types score the same,
// the one listed first wins. More specific kinds come before generic ones
// (a NAS is also a server; a laptop is also a workstation).
var all = []Type{
	Printer, Camera, NAS, Hypervisor, Firewall, Router, AccessPoint, Switch,
	VoIP, GameConsole, TVMedia, Appliance, Climate, Energy, SmartHome, IoT, Phone, Tablet, Laptop,
	Workstation, Server, Unknown,
}

// All returns every device type, Unknown last.
func All() []Type {
	out := make([]Type, len(all))
	copy(out, all)
	return out
}

// Valid reports whether s names a device type.
func Valid(s string) bool {
	for _, t := range all {
		if string(t) == s {
			return true
		}
	}
	return false
}

// ShouldApply reports whether an inferred result may be written to a host
// whose current device_type_source is currentSource. A manual value is never
// replaced by inference; anything else (NULL/empty or inferred) is.
func ShouldApply(currentSource string) bool {
	return Source(currentSource) != SourceManual
}
