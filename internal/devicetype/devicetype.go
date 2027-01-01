// Package devicetype defines the fixed set of host device types and a pure,
// rule-based classifier that infers a type from scan and enrichment signals.
//
// Both persistence and scanning can depend on this package without importing
// services or the community product evaluator.
package devicetype

import (
	"strings"

	"github.com/anstrom/scanorama/internal/productrules"
)

// Type is a host device type.
type Type = productrules.Type

// Device types in the built-in recognition catalog.
const (
	Router         = productrules.Router
	Switch         = productrules.Switch
	AccessPoint    = productrules.AccessPoint
	Firewall       = productrules.Firewall
	Server         = productrules.Server
	Workstation    = productrules.Workstation
	Laptop         = productrules.Laptop
	VirtualMachine = productrules.VirtualMachine
	Hypervisor     = productrules.Hypervisor
	NAS            = productrules.NAS
	Printer        = productrules.Printer
	Camera         = productrules.Camera
	Phone          = productrules.Phone
	Tablet         = productrules.Tablet
	Wearable       = productrules.Wearable
	TVMedia        = productrules.TVMedia
	Appliance      = productrules.Appliance
	Climate        = productrules.Climate
	Energy         = productrules.Energy
	IoT            = productrules.IoT
	SmartHome      = productrules.SmartHome
	GameConsole    = productrules.GameConsole
	VoIP           = productrules.VoIP
	ClusterAddress = productrules.ClusterAddress
	ServiceAddress = productrules.ServiceAddress
	Unknown        = productrules.Unknown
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
	// SourceConfirmed marks an inferred type a user confirmed. The classifier
	// never overwrites it either.
	SourceConfirmed Source = "confirmed"
)

// UserDecided reports whether a user settled the device type: set it by hand
// or confirmed the inferred one.
func UserDecided(source string) bool {
	return Source(source) == SourceManual || Source(source) == SourceConfirmed
}

var all = productrules.TypeOrder()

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
// whose current device_type_source is currentSource. A value a user
// decided on is never replaced by inference; anything else (NULL/empty or
// inferred) is.
func ShouldApply(currentSource string) bool {
	return !UserDecided(currentSource)
}

// Label names a type as it is written in the middle of a sentence.
func Label(t Type) string {
	switch t {
	case NAS:
		return "NAS"
	case TVMedia:
		return "TV / media"
	case IoT:
		return "IoT"
	case VoIP:
		return "VoIP phone"
	default:
		return strings.ReplaceAll(string(t), "_", " ")
	}
}
