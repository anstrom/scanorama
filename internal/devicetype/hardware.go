package devicetype

import (
	"net"
	"regexp"
	"slices"
	"strings"

	"github.com/anstrom/scanorama/internal/macidentity"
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
	OSFamily                                   string
	OSManual, SharedMAC                        bool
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
	mac, _ := net.ParseMAC(s.MAC)
	if macidentity.VirtualRouterProtocol(mac) != "" {
		return unknown
	}
	nic, virtual := virtualNIC(s.Vendor, mac)
	device, physical := physicalDevice(s)
	switch {
	case virtual && physical:
		unknown.Evidence = []Evidence{nic, device}
		return unknown
	case physical:
		return HardwareResult{Physical, device.Points, []Evidence{device}}
	case virtual:
		// A hypervisor management interface can use its own virtual NIC.
		// Check the observed ports before accepting SSH or another service.
		if key := hypervisorPort(s.OpenPorts); key != "" {
			unknown.Evidence = []Evidence{nic, {Source: EvidencePort, Detail: key}}
			return unknown
		}
		for _, key := range rules.Guest.HostPorts {
			if slices.Contains(s.OpenPorts, key) {
				service := Evidence{Source: EvidencePort, Detail: key, Points: rules.Guest.ServicePoints}
				return HardwareResult{Virtual, min(maxConfidence, nic.Points+service.Points), []Evidence{nic, service}}
			}
		}
		// A floating service address can inherit its node's OS and NIC.
		family := strings.TrimSpace(s.OSFamily)
		if !s.SharedMAC && slices.Contains(rules.Guest.OSFamilies, strings.ToLower(family)) {
			source := EvidenceOSGuess
			if s.OSManual {
				source = EvidenceOSManual
			}
			os := Evidence{Source: source, Detail: family, Points: rules.Guest.OSPoints}
			return HardwareResult{Virtual, min(maxConfidence, nic.Points+os.Points), []Evidence{nic, os}}
		}
		unknown.Evidence = []Evidence{nic}
	}
	return unknown
}

func hypervisorPort(ports []string) string {
	// List and detail can supply ports in different orders.
	var match string
	for _, key := range ports {
		if rules.Port[key][Hypervisor] >= Threshold && (match == "" || key < match) {
			match = key
		}
	}
	return match
}

func virtualNIC(vendor string, mac net.HardwareAddr) (Evidence, bool) {
	for _, r := range compiledVendorRules {
		if r.hardware == Virtual && r.re.MatchString(vendor) {
			return Evidence{Source: EvidenceVendor, Detail: vendor, Points: rules.Guest.NICPoints}, true
		}
	}
	const ethernetAddressBytes = 6
	if len(mac) == ethernetAddressBytes {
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
		// hostLabel leaves free text intact, including spaced mDNS names.
		label := hostLabel(name)
		base, suffix, _ := strings.Cut(label, ".")
		if strings.EqualFold(strings.TrimSuffix(suffix, "."), "local") {
			label = base
		}
		for _, re := range physicalNames {
			if re.MatchString(label) {
				return Evidence{Source: EvidenceHostname, Detail: label, Points: rules.PhysicalNamePoints}, true
			}
		}
	}
	return Evidence{}, false
}
