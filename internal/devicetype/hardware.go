package devicetype

import (
	"net"
	"regexp"
	"slices"
	"strings"
)

// Hardware describes the host independently of its device type and products.
const (
	Physical        = "physical"
	Virtual         = "virtual"
	HardwareUnknown = "unknown"
)

// HardwareSignals are available on both inventory lists and detailed hosts.
// OpenPorts contains the latest open port/protocol keys, e.g. 22/tcp.
type HardwareSignals struct {
	Vendor, MAC, MDNSModel, Hostname, MDNSName string
	OpenPorts                                  []string
	VIP, Vacated                               bool
}

type HardwareResult struct {
	Hardware   string
	Confidence int
	Evidence   []Evidence
}

var physicalNames = func() []*regexp.Regexp {
	out := make([]*regexp.Regexp, 0, len(rules.PhysicalNames))
	for _, pattern := range rules.PhysicalNames {
		out = append(out, regexp.MustCompile("(?i)"+pattern))
	}
	return out
}()

// ClassifyHardware only evaluates observed inventory data. A floating address
// can borrow a node's MAC. Never infer a host from the NIC alone.
func ClassifyHardware(s HardwareSignals) HardwareResult {
	unknown := HardwareResult{Hardware: HardwareUnknown}
	if s.VIP || s.Vacated {
		return unknown
	}
	nic, virtual := virtualNIC(s)
	device, physical := physicalDevice(s)
	switch {
	case virtual && physical:
		unknown.Evidence = []Evidence{nic, device}
		return unknown
	case physical:
		return HardwareResult{Physical, device.Points, []Evidence{device}}
	case virtual:
		for _, key := range rules.Guest.HostPorts {
			if slices.Contains(s.OpenPorts, key) {
				service := Evidence{Source: EvidencePort, Detail: key, Points: rules.Guest.ServicePoints}
				return HardwareResult{Virtual, min(maxConfidence, nic.Points+service.Points), []Evidence{nic, service}}
			}
		}
		unknown.Evidence = []Evidence{nic}
	}
	return unknown
}

func virtualNIC(s HardwareSignals) (Evidence, bool) {
	for _, r := range compiledVendorRules {
		if r.hardware == Virtual && r.re.MatchString(s.Vendor) {
			return Evidence{Source: EvidenceVendor, Detail: s.Vendor, Points: rules.Guest.NICPoints}, true
		}
	}
	const ethernetAddressBytes = 6
	if s.MAC == "" {
		return Evidence{}, false
	}
	if mac, err := net.ParseMAC(s.MAC); err == nil && len(mac) == ethernetAddressBytes {
		prefix := mac.String()[:len("00:00:00")]
		if slices.Contains(rules.Guest.VirtualPrefixes, prefix) {
			return Evidence{Source: EvidenceMACPrefix, Detail: prefix, Points: rules.Guest.NICPoints}, true
		}
	}
	return Evidence{}, false
}

func physicalDevice(s HardwareSignals) (Evidence, bool) {
	model, _, _ := strings.Cut(strings.TrimSpace(s.MDNSModel), "@")
	if _, ok := rules.MacModels[strings.ToLower(model)]; ok {
		return Evidence{Source: EvidenceMDNSModel, Detail: model, Points: rules.MacModelPoints}, true
	}
	for _, r := range compiledModelRules {
		if r.hardware == Physical && r.re.MatchString(model) {
			return Evidence{Source: EvidenceMDNSModel, Detail: model, Points: rules.MacModelPoints}, true
		}
	}
	for _, name := range []string{s.Hostname, s.MDNSName} {
		label := hostLabel(name)
		for _, re := range physicalNames {
			if re.MatchString(label) {
				return Evidence{Source: EvidenceHostname, Detail: label, Points: rules.PhysicalNamePoints}, true
			}
		}
	}
	return Evidence{}, false
}
