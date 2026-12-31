package scanning

import (
	"encoding/json"
	"strings"

	"github.com/Ullaakut/nmap/v4"

	"github.com/anstrom/scanorama/internal/osfamily"
)

// OS detection methods stored in hosts.os_method.
const (
	osMethodNmap = "nmap"
	osMethodSMB  = "smb"
)

// Equal top matches are alternatives. Keep their names for inspection,
// and a family only if every top match identifies the same one.
func applyNmapMatches(host *Host, h *nmap.Host, folded []foldedPorts) {
	if len(h.OS.Matches) == 0 {
		return
	}
	best := 0
	for i := range h.OS.Matches {
		best = max(best, h.OS.Matches[i].Accuracy)
	}
	host.OSMethod, host.OSAccuracy = osMethodNmap, best
	host.OSPortEvidence = new(osPortEvidence(h, folded))
	var names []string
	for i := range h.OS.Matches {
		m := &h.OS.Matches[i]
		if m.Accuracy != best {
			continue
		}
		if len(names) == 0 {
			host.OSName = m.Name
			applyNmapClasses(host, m.Classes)
		} else {
			next := Host{OSName: m.Name}
			applyNmapClasses(&next, m.Classes)
			if next.OSFamily != host.OSFamily {
				host.OSFamily = ""
			}
			host.OSVersion, host.OSVendor, host.OSDeviceClass, host.OSRawFamily = "", "", "", ""
		}
		names = append(names, m.Name)
	}
	if len(names) > 1 {
		host.tiedNames = names
		host.OSName = strings.Join(names, " or ")
	}
}

// applyNmapClasses keeps the first class per normalized family. A fingerprint
// can describe both an appliance and its underlying OS, in either order.
func applyNmapClasses(host *Host, classes []nmap.OSClass) {
	first := make(map[string]*nmap.OSClass)
	for i := range classes {
		c := &classes[i]
		family := osfamily.FromNmap(c.Vendor, c.Family, c.Type, host.OSName)
		if first[family] == nil {
			first[family] = c
		}
	}

	// Resolve specializations only after seeing every class. Android can
	// itself be listed alongside both an embedded device and Linux.
	if first[osfamily.Embedded] != nil {
		delete(first, osfamily.Linux)
		delete(first, osfamily.BSD)
		delete(first, osfamily.Windows)
		delete(first, osfamily.Other)
	}
	if first[osfamily.Android] != nil {
		delete(first, osfamily.Linux)
		delete(first, osfamily.Embedded)
	}

	if len(first) > 1 {
		// Peer families like macOS and iOS have no confidence ranking.
		// Preserve the alternatives without scoring any one device class.
		for _, c := range classes {
			host.ambiguousClasses = append(host.ambiguousClasses, osClassDetails{
				Vendor: c.Vendor, Family: c.Family, Type: c.Type, Generation: c.OSGeneration,
			})
		}
		return
	}
	for family, c := range first {
		host.OSFamily = family
		host.OSRawFamily = c.Family
		host.OSVendor = c.Vendor
		host.OSDeviceClass = c.Type
		host.OSVersion = c.OSGeneration
	}
}

type osClassDetails struct {
	Vendor     string `json:"vendor"`
	Family     string `json:"osfamily"`
	Type       string `json:"type"`
	Generation string `json:"osgen"`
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
	MatchNames       []string         `json:"match_names,omitempty"`
	SMB              string           `json:"smb_os,omitempty"`
	SMBFamily        string           `json:"smb_family,omitempty"`
	Name             string           `json:"name,omitempty"`
	OSFamily         string           `json:"os_family,omitempty"`
	Method           string           `json:"method,omitempty"`
	Accuracy         int              `json:"accuracy,omitempty"`
	Vendor           string           `json:"vendor,omitempty"`
	Family           string           `json:"family,omitempty"`
	Generation       string           `json:"generation,omitempty"`
	DeviceClass      string           `json:"device_class,omitempty"`
	AmbiguousClasses bool             `json:"ambiguous_classes,omitempty"`
	Classes          []osClassDetails `json:"classes,omitempty"`
	// OpenAndClosedTCP is true when nmap fingerprinted against an open and a
	// closed TCP port. The device type classifier reads it under this key.
	OpenAndClosedTCP *bool `json:"open_and_closed_tcp,omitempty"`
}

func (h *Host) hasOSReport() bool {
	return h.OSMethod == osMethodNmap || h.OSName != "" || h.OSFamily != "" || len(h.ambiguousClasses) > 0
}

// marshalOSDetails returns the os_details JSON for host, or nil when the
// scan made no attempt to detect the OS.
func marshalOSDetails(host *Host) []byte {
	d := osDetails{
		MatchNames:       host.tiedNames,
		SMB:              host.smbOS,
		SMBFamily:        host.smbFamily,
		Name:             host.OSName,
		OSFamily:         host.OSFamily,
		Method:           host.OSMethod,
		Accuracy:         host.OSAccuracy,
		Vendor:           host.OSVendor,
		Family:           host.OSRawFamily,
		Generation:       host.OSVersion,
		DeviceClass:      host.OSDeviceClass,
		AmbiguousClasses: len(host.ambiguousClasses) > 0,
		Classes:          host.ambiguousClasses,
		OpenAndClosedTCP: host.OSPortEvidence,
	}
	if d.Method != osMethodNmap &&
		d.Name == "" && d.OSFamily == "" && d.Vendor == "" && d.Family == "" && d.DeviceClass == "" &&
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
// that is missing the port list and the summarized ports are used instead.
// Closed ports usually arrive only in an <extraports> summary ("Not shown:
// 997 closed tcp ports"), which is never stored per port, so this has to be
// decided at scan time. A scan that also probed UDP has a summary for each
// protocol, so one counts only when nmap says it is TCP.
func osPortEvidence(h *nmap.Host, folded []foldedPorts) bool {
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
	for _, f := range folded {
		note(f.Protocol, f.State)
	}
	return open && closed
}
