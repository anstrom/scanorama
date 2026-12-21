package scanning

import (
	"encoding/json"
	"strings"

	"github.com/Ullaakut/nmap/v3"

	"github.com/anstrom/scanorama/internal/osfamily"
)

// OS detection methods stored in hosts.os_method.
const (
	osMethodNmap = "nmap"
	osMethodSMB  = "smb"
)

// applyNmapClasses keeps the first class when all classes normalize to
// the same family. Neither class order nor the order of names in a match
// like "macOS or iOS" ranks the alternatives. Keep those classes only in
// os_details so filters, profiles and device scoring see no guessed family
// or device class. The classifier can still use the full match name.
func applyNmapClasses(host *Host, classes []nmap.OSClass) {
	if len(classes) == 0 {
		return
	}
	first := classes[0]
	family := osfamily.FromNmap(first.Vendor, first.Family, first.Type, host.OSName)
	for _, c := range classes[1:] {
		if osfamily.FromNmap(c.Vendor, c.Family, c.Type, host.OSName) != family {
			host.ambiguousClasses = classes
			return
		}
	}
	host.OSFamily = family
	host.OSRawFamily = first.Family
	host.OSVendor = first.Vendor
	host.OSDeviceClass = first.Type
	host.OSVersion = first.OSGeneration
}

// osDetails is the JSON stored in hosts.os_details: nmap's best osclass
// before normalization, so the product line and device class stay available,
// and whether nmap had the ports it needs for a reliable fingerprint. Name,
// OSFamily, Method and Accuracy repeat the detected OS (nmap -O or SMB), so
// it is still known when a user has overridden the OS (os_source =
// 'manual'), which scans leave alone; clearing the override restores it
// from here. Every detection rewrites the whole object, so an SMB result
// does not sit next to an older nmap match.
type osDetails struct {
	Name        string `json:"name,omitempty"`
	OSFamily    string `json:"os_family,omitempty"`
	Method      string `json:"method,omitempty"`
	Accuracy    int    `json:"accuracy,omitempty"`
	Vendor      string `json:"vendor,omitempty"`
	Family      string `json:"family,omitempty"`
	Generation  string `json:"generation,omitempty"`
	DeviceClass string `json:"device_class,omitempty"`
	// Classes preserves nmap's raw alternatives for a multi-family match.
	Classes []nmap.OSClass `json:"classes,omitempty"`
	// OpenAndClosedTCP is true when nmap fingerprinted against an open and a
	// closed TCP port. The device type classifier reads it under this key.
	OpenAndClosedTCP *bool `json:"open_and_closed_tcp,omitempty"`
}

// marshalOSDetails returns the os_details JSON for host, or nil when the
// scan detected no OS.
func marshalOSDetails(host *Host) []byte {
	d := osDetails{
		Name:             host.OSName,
		OSFamily:         host.OSFamily,
		Method:           host.OSMethod,
		Accuracy:         host.OSAccuracy,
		Vendor:           host.OSVendor,
		Family:           host.OSRawFamily,
		Generation:       host.OSVersion,
		DeviceClass:      host.OSDeviceClass,
		Classes:          host.ambiguousClasses,
		OpenAndClosedTCP: host.OSPortEvidence,
	}
	if d.Name == "" && d.OSFamily == "" && d.Vendor == "" && d.Family == "" && d.DeviceClass == "" &&
		d.Generation == "" && len(d.Classes) == 0 && d.OpenAndClosedTCP == nil {
		return nil
	}
	b, err := json.Marshal(d)
	if err != nil {
		return nil
	}
	return b
}

// osPortEvidence reports whether nmap had an open and a closed TCP port to
// fingerprint h against. nmap lists the ports it used in <portused>; when
// that is missing the port list and <extraports> are used instead. Closed
// ports usually arrive only as an <extraports> count ("Not shown: 997
// closed tcp ports"), which is never stored per port, so this has to be
// decided at scan time.
func osPortEvidence(h *nmap.Host) bool {
	var open, closed bool
	note := func(proto, state string) {
		if !strings.EqualFold(proto, "tcp") {
			return
		}
		switch state {
		case portStateOpen:
			open = true
		case portStateClosed:
			closed = true
		}
	}
	for _, p := range h.OS.PortsUsed {
		note(p.Proto, p.State)
	}
	if len(h.OS.PortsUsed) > 0 {
		return open && closed
	}
	for i := range h.Ports {
		note(h.Ports[i].Protocol, h.Ports[i].State.State)
	}
	for _, x := range h.ExtraPorts {
		// <extraports> carries no protocol; OS detection probes TCP.
		if x.State == portStateClosed && x.Count > 0 {
			closed = true
		}
	}
	return open && closed
}
