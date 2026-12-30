package devicetype

import (
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// IdentificationPorts returns every port the classifier has a port rule, node
// rule or platform rule for, once each: TCP ports first, then UDP, each in
// ascending order. A scan of these ports collects all the port evidence the classifier can use, and the
// set follows the rules, so a new port rule is probed without further changes.
func IdentificationPorts() []Port {
	keys := slices.Collect(maps.Keys(rules.Port))
	keys = append(keys, rules.NodePorts...)
	for i := range rules.Platforms {
		keys = append(keys, rules.Platforms[i].Ports...)
	}
	slices.Sort(keys)
	keys = slices.Compact(keys)
	out := make([]Port, 0, len(keys))
	for _, key := range keys {
		num, proto, ok := strings.Cut(key, "/")
		if !ok {
			continue
		}
		n, err := strconv.Atoi(num)
		if err != nil {
			continue
		}
		out = append(out, Port{Number: n, Protocol: proto})
	}
	sortPorts(out)
	return out
}

// httpTitlePorts are the common web UI ports. They have no port rule, but
// the page titles served there are classifier signals (HTTPTitles).
var httpTitlePorts = []int{80, 443, 8080, 8443}

// clusterPorts supplies Kubernetes inventory evidence outside the classifier's
// rules: etcd peer, Cilium health and Hubble peer, and Talos trustd.
var clusterPorts = []int{2380, 4240, 4244, 50001}

// IdentificationPortSpec returns the ports an identification scan probes as
// an nmap port list, "T:22,80,...,U:53,161,...": IdentificationPorts plus
// the common web UI ports, whose page titles the classifier reads, and
// clusterPorts.
func IdentificationPortSpec() string {
	ports := IdentificationPorts()
	have := make(map[string]bool, len(ports))
	for _, p := range ports {
		have[portKey(p)] = true
	}
	for _, n := range slices.Concat(httpTitlePorts, clusterPorts) {
		p := Port{Number: n, Protocol: protoTCP}
		if !have[portKey(p)] {
			ports = append(ports, p)
		}
	}
	sortPorts(ports)
	return PortSpec(ports)
}

// PortSpec formats ports as an nmap port list with T: and U: sections, in
// the order given. Protocols other than tcp and udp are left out.
func PortSpec(ports []Port) string {
	var tcpPorts, udpPorts []string
	for _, p := range ports {
		switch strings.ToLower(p.Protocol) {
		case protoTCP:
			tcpPorts = append(tcpPorts, strconv.Itoa(p.Number))
		case protoUDP:
			udpPorts = append(udpPorts, strconv.Itoa(p.Number))
		}
	}
	parts := make([]string, 0, 2)
	if len(tcpPorts) > 0 {
		parts = append(parts, "T:"+strings.Join(tcpPorts, ","))
	}
	if len(udpPorts) > 0 {
		parts = append(parts, "U:"+strings.Join(udpPorts, ","))
	}
	return strings.Join(parts, ",")
}

const (
	protoTCP = "tcp"
	protoUDP = "udp"
)

// sortPorts orders ports TCP first, then UDP, then by number.
func sortPorts(ports []Port) {
	sort.Slice(ports, func(i, j int) bool {
		ri, rj := protoRank(ports[i].Protocol), protoRank(ports[j].Protocol)
		if ri != rj {
			return ri < rj
		}
		return ports[i].Number < ports[j].Number
	})
}

// protoRank orders protocols in port lists: tcp, udp, anything else.
func protoRank(proto string) int {
	switch strings.ToLower(proto) {
	case protoTCP:
		return 0
	case protoUDP:
		return 1
	default:
		return 2
	}
}
