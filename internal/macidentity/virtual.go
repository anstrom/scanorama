// Package macidentity classifies MAC addresses used for host identity.
package macidentity

import (
	"net"
	"strings"
)

// VirtualRouterProtocol identifies first-hop redundancy MACs that can float
// between devices. An empty result means no recognized virtual prefix.
func VirtualRouterProtocol(hw net.HardwareAddr) string {
	const ethernetLen = 6
	if len(hw) != ethernetLen {
		return ""
	}
	mac := hw.String()
	switch {
	case strings.HasPrefix(mac, "00:00:5e:00:01:"):
		return "VRRP/CARP"
	case strings.HasPrefix(mac, "00:00:5e:00:02:"):
		return "VRRP IPv6"
	case strings.HasPrefix(mac, "00:00:0c:07:ac:"), strings.HasPrefix(mac, "00:00:0c:9f:f"),
		strings.HasPrefix(mac, "00:05:73:a0:0"):
		return "HSRP"
	case strings.HasPrefix(mac, "00:07:b4:00:"), strings.HasPrefix(mac, "00:07:b4:01:"),
		strings.HasPrefix(mac, "00:07:b4:02:"), strings.HasPrefix(mac, "00:07:b4:03:"):
		return "GLBP"
	}
	return ""
}
