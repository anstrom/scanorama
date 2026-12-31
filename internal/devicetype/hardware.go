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
	ReverseNames                               []string
	OpenPorts                                  []string
	VIP, Vacated, Hypervisor                   bool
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

// ClassifyHardware uses guest-specific allocations only after ruling out
// floating addresses, physical device evidence and hypervisor management.
func ClassifyHardware(s HardwareSignals) HardwareResult {
	unknown := HardwareResult{Hardware: HardwareUnknown}
	if s.VIP || s.Vacated {
		return unknown
	}
	mac, _ := net.ParseMAC(s.MAC)
	if macidentity.VirtualRouterProtocol(mac) != "" {
		return unknown
	}
	nic, guestOnly := virtualNIC(s.Vendor, mac)
	virtual := nic.Source != ""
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
		if s.Hypervisor {
			unknown.Evidence = []Evidence{nic}
			return unknown
		}
		for _, key := range rules.Guest.HostPorts {
			if slices.Contains(s.OpenPorts, key) {
				service := Evidence{Source: EvidencePort, Detail: key, Points: rules.Guest.ServicePoints}
				return HardwareResult{Virtual, min(maxConfidence, nic.Points+service.Points), []Evidence{nic, service}}
			}
		}
		family := strings.TrimSpace(s.OSFamily)
		if slices.Contains(rules.Guest.OSFamilies, strings.ToLower(family)) {
			source := EvidenceOSGuess
			if s.OSManual {
				source = EvidenceOSManual
			}
			os := Evidence{Source: source, Detail: family, Points: rules.Guest.OSPoints}
			return HardwareResult{Virtual, min(maxConfidence, nic.Points+os.Points), []Evidence{nic, os}}
		}
		if guestOnly {
			return HardwareResult{Virtual, nic.Points, []Evidence{nic}}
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

// The bool distinguishes a guest allocation from a shared virtual prefix.
func virtualNIC(vendor string, mac net.HardwareAddr) (Evidence, bool) {
	const ethernetAddressBytes = 6
	if len(mac) == ethernetAddressBytes {
		prefix := mac.String()[:len("00:00:00")]
		guest := slices.Contains(rules.Guest.GuestPrefixes, prefix)
		// vCenter allocates 80-bf in the fourth octet to guests.
		const vCenterMask, vCenterRange = 0xc0, 0x80
		if prefix == "00:50:56" && mac[3]&vCenterMask == vCenterRange {
			prefix, guest = mac.String()[:len("00:00:00:00")], true
		}
		if guest || slices.Contains(rules.Guest.VirtualPrefixes, prefix) {
			return Evidence{Source: EvidenceMACPrefix, Detail: prefix, Points: rules.Guest.NICPoints}, guest
		}
	}
	for _, r := range compiledVendorRules {
		if r.hardware == Virtual && r.matchesVendor(vendor) {
			return Evidence{Source: EvidenceVendor, Detail: vendor, Points: rules.Guest.NICPoints}, false
		}
	}
	return Evidence{}, false
}

func physicalDevice(s HardwareSignals) (Evidence, bool) {
	model := MDNSModelName(s.MDNSModel)
	if _, ok := rules.MacModels[strings.ToLower(model)]; ok {
		return Evidence{Source: EvidenceMDNSModel, Detail: model, Points: rules.MacModelPoints}, true
	}
	for _, r := range compiledModelRules {
		if r.hardware == Physical && r.re.MatchString(model) {
			return Evidence{Source: EvidenceMDNSModel, Detail: model, Points: rules.MacModelPoints}, true
		}
	}
	for _, name := range append([]string{s.Hostname, s.MDNSName}, s.ReverseNames...) {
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
