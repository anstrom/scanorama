// Package productrules contains the trusted, weighted recognition catalog.
// Only built-in Go definitions can supply points. Community definitions are
// evaluated independently in products and cannot contribute a second score.
package productrules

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

// Rule tables for the classifier. Each entry adds points to one or more types
// when its signal is present. Weights are tuned so that one strong signal
// (a printer-only port, a camera vendor, a RouterOS banner) clears Threshold
// alone, while weak or ambiguous signals (Linux, SSH, an Apple MAC) need
// corroboration from another source.

// Weights maps a device type to the points a matching rule adds.
type Weights map[Type]int

// Catalog groups rules by how the device classifier consumes them.
// Slice order is significant for equal-point evidence and first matches.
type Catalog struct {
	Vendor    []KeywordRule
	Text      []KeywordRule
	Title     []KeywordRule
	OSFamily  map[string]Weights
	OSClass   map[string]Weights
	Port      map[string]Weights
	Category  map[string]Weights
	MDNS      map[string]Weights
	OID       []OIDRule
	MacModels map[string]Type
	MDNSModel []PatternRule
	Hostname  []PatternRule
}

// Builtin returns a fresh catalog. Callers cannot mutate another instance.
func Builtin() Catalog {
	return Catalog{
		Vendor:    vendorRules(),
		Text:      textRules(),
		Title:     titleRules(),
		OSFamily:  osFamilyRules(),
		OSClass:   osClassRules(),
		Port:      portRules(),
		Category:  categoryRules(),
		MDNS:      mdnsRules(),
		OID:       oidRules(),
		MacModels: macModels(),
		MDNSModel: mdnsModelRules(),
		Hostname:  hostnameRules(),
	}
}
