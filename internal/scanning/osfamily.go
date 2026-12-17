package scanning

import (
	"encoding/json"
	"strings"

	"github.com/Ullaakut/nmap/v3"
)

// OS detection methods stored in hosts.os_method.
const (
	osMethodNmap = "nmap"
	osMethodSMB  = "smb"
)

// osDetails is the JSON stored in hosts.os_details: nmap's best osclass
// before normalization, so the product line and device class stay available,
// and whether nmap had the ports it needs for a reliable fingerprint.
type osDetails struct {
	Vendor      string `json:"vendor,omitempty"`
	Family      string `json:"family,omitempty"`
	Generation  string `json:"generation,omitempty"`
	DeviceClass string `json:"device_class,omitempty"`
	// OpenAndClosedTCP is true when nmap fingerprinted against an open and a
	// closed TCP port. The device type classifier reads it under this key.
	OpenAndClosedTCP *bool `json:"open_and_closed_tcp,omitempty"`
}

// marshalOSDetails returns the os_details JSON for host, or nil when nmap
// reported no class attributes.
func marshalOSDetails(host *Host) []byte {
	d := osDetails{
		Vendor:           host.OSVendor,
		Family:           host.OSRawFamily,
		Generation:       host.OSVersion,
		DeviceClass:      host.OSDeviceClass,
		OpenAndClosedTCP: host.OSPortEvidence,
	}
	if d == (osDetails{}) {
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
