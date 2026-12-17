package scanning

import (
	"encoding/json"
)

// OS detection methods stored in hosts.os_method.
const (
	osMethodNmap = "nmap"
	osMethodSMB  = "smb"
)

// osDetails is the JSON stored in hosts.os_details: nmap's best osclass
// before normalization, so the product line and device class stay available.
type osDetails struct {
	Vendor      string `json:"vendor,omitempty"`
	Family      string `json:"family,omitempty"`
	Generation  string `json:"generation,omitempty"`
	DeviceClass string `json:"device_class,omitempty"`
}

// marshalOSDetails returns the os_details JSON for host, or nil when nmap
// reported no class attributes.
func marshalOSDetails(host *Host) []byte {
	d := osDetails{
		Vendor:      host.OSVendor,
		Family:      host.OSRawFamily,
		Generation:  host.OSVersion,
		DeviceClass: host.OSDeviceClass,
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
