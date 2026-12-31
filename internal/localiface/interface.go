// Package localiface reads the addresses assigned to the scanner's interfaces.
package localiface

import (
	"net"

	"github.com/anstrom/scanorama/internal/macidentity"
)

// Interface is the address and hardware information of a local interface.
type Interface struct {
	Flags net.Flags
	MAC   net.HardwareAddr
	IPs   []net.IP
}

// List reads the interfaces in the scanner's network namespace.
type List func() []Interface

// MACs returns the MAC of each unambiguous address assigned to an active
// interface. It never uses subnet membership or a route to infer ownership.
func MACs(list List) map[string]string {
	if list == nil {
		list = read
	}
	macs := make(map[string]string)
	for _, iface := range list() {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		mac := interfaceMAC(iface.MAC)
		seen := make(map[string]bool)
		for _, ip := range iface.IPs {
			// Link-local addresses need an interface scope that an inventory
			// address does not carry. IsGlobalUnicast also excludes loopback.
			address := ip.String()
			if !ip.IsGlobalUnicast() || seen[address] {
				continue
			}
			seen[address] = true
			if _, exists := macs[address]; exists {
				macs[address] = ""
			} else {
				macs[address] = mac
			}
		}
	}
	return macs
}

// StillAssigned returns the assignments that agree with an earlier snapshot.
func StillAssigned(before map[string]string, list List) map[string]string {
	if len(before) == 0 {
		return nil
	}
	after := MACs(list)
	for ip, mac := range after {
		if mac != before[ip] {
			delete(after, ip)
		}
	}
	return after
}

func interfaceMAC(mac net.HardwareAddr) string {
	const ethernetLength = 6
	const multicastBit = 1
	if len(mac) != ethernetLength || mac[0]&multicastBit != 0 ||
		mac.String() == "00:00:00:00:00:00" || macidentity.VirtualRouterProtocol(mac) != "" {
		return ""
	}
	return mac.String()
}

func read() []Interface {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	result := make([]Interface, 0, len(ifaces))
	for _, iface := range ifaces {
		addrs, err := iface.Addrs()
		if err != nil {
			// An incomplete read cannot rule out a duplicate assignment.
			return nil
		}
		item := Interface{Flags: iface.Flags, MAC: iface.HardwareAddr}
		for _, addr := range addrs {
			switch a := addr.(type) {
			case *net.IPNet:
				item.IPs = append(item.IPs, a.IP)
			case *net.IPAddr:
				item.IPs = append(item.IPs, a.IP)
			}
		}
		result = append(result, item)
	}
	return result
}
