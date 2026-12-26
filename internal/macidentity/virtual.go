// Package macidentity classifies MAC addresses used for host identity.
package macidentity

import (
	"net"
	"strings"
)

// virtualRouterPrefixes maps the start of a first-hop redundancy MAC, in the
// lowercase colon form of net.HardwareAddr and PostgreSQL's macaddr, to its
// protocol. A prefix may end within an octet.
var virtualRouterPrefixes = []struct{ prefix, protocol string }{
	{"00:00:5e:00:01:", "VRRP/CARP"},
	{"00:00:5e:00:02:", "VRRP IPv6"},
	{"00:00:0c:07:ac:", protocolHSRP},
	{"00:00:0c:9f:f", protocolHSRP},
	{"00:05:73:a0:0", protocolHSRP},
	{"00:07:b4:00:", protocolGLBP},
	{"00:07:b4:01:", protocolGLBP},
	{"00:07:b4:02:", protocolGLBP},
	{"00:07:b4:03:", protocolGLBP},
}

const (
	protocolHSRP = "HSRP"
	protocolGLBP = "GLBP"
)

// VirtualRouterProtocol identifies first-hop redundancy MACs that can float
// between devices. An empty result means no recognized virtual prefix.
func VirtualRouterProtocol(hw net.HardwareAddr) string {
	const ethernetLen = 6
	if len(hw) != ethernetLen {
		return ""
	}
	mac := hw.String()
	for _, v := range virtualRouterPrefixes {
		if strings.HasPrefix(mac, v.prefix) {
			return v.protocol
		}
	}
	return ""
}

// VirtualRouterPrefixes returns the prefixes VirtualRouterProtocol recognizes,
// for code that has to match them outside Go, such as SQL. They hold only
// hexadecimal digits and colons.
func VirtualRouterPrefixes() []string {
	prefixes := make([]string, 0, len(virtualRouterPrefixes))
	for _, v := range virtualRouterPrefixes {
		prefixes = append(prefixes, v.prefix)
	}
	return prefixes
}
