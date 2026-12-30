package db

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	controlPlane   = "control_plane"
	worker         = "worker"
	clusterAddress = "cluster_address"
	serviceAddress = "service_address"
	vipUser        = "user"
	vipDetected    = "detected"
)

// kubernetesService names the listener of a cluster node, or is NULL. detected
// is the service recognized by talking to the port.
func kubernetesService(host, protocol, port, detected string) string {
	return fmt.Sprintf("kubernetes_service(%[1]s.kubernetes_role, %[1]s.kubernetes_platform, %[2]s, %[3]s, %[4]s)",
		host, protocol, port, detected)
}

// recognizedService takes a row of hostPortsSQL with service_name and
// service_product, for a row of hosts. Without a product, nmap took the name
// from its port table, and only a banner that isn't a guess counts.
func recognizedService(host, row string) string {
	return fmt.Sprintf(`CASE WHEN %[2]s.identifies AND BTRIM(%[2]s.service_product) <> '' THEN %[2]s.service_name
		ELSE (SELECT known.service FROM port_banners known WHERE known.host_id = %[2]s.host_id
			AND known.port = %[2]s.port AND known.protocol = %[2]s.protocol AND NOT known.service_guessed
			AND (known.origin).address = %[1]s.ip_address AND %[3]s) END`,
		host, row, originAt("known.origin", "known.protocol", "known.port").current())
}

type kubeHost struct {
	id                        uuid.UUID
	ip, mac                   string
	names                     []string
	up, conflict, vip         bool
	origin                    string
	nodePorts, kubelet, proxy bool
	health                    bool
	openAt                    time.Time
	api, agent                kubeCert
	platform                  string
	previous                  membership
}

type kubeCert struct {
	key, fingerprint, subject string
	ips, names                []string
	at                        time.Time
}

type membership struct {
	role, group string
	platform    string
	seen        time.Time
}

func (m membership) equal(other membership) bool {
	return m.role == other.role && m.group == other.group && m.platform == other.platform && m.seen.Equal(other.seen)
}

func (h *Host) IsClusterAddress() bool {
	return h.KubernetesRole == clusterAddress || h.KubernetesRole == serviceAddress
}

func (m membership) address() bool {
	return m.role == clusterAddress || m.role == serviceAddress
}

func (h *kubeHost) allowed() bool { return h.origin != vipUser || h.vip }

func (h *kubeHost) apiServer() bool {
	return slices.Contains(h.api.ips, h.ip) &&
		(slices.Contains(h.api.names, "kubernetes.default.svc") ||
			(h.api.subject == "kube-apiserver" && slices.Contains(h.api.names, "kubernetes.default")))
}

// The certificate can appear on both addresses. A name for this address is
// independent of it.
func (h *kubeHost) namedNode() bool {
	for _, name := range h.names {
		name = strings.ToLower(strings.TrimSuffix(name, "."))
		short, _, _ := strings.Cut(name, ".")
		if short == "" || short == "kubernetes" || short == "localhost" {
			continue
		}
		for _, san := range h.api.names {
			if strings.EqualFold(san, name) || strings.EqualFold(san, short) {
				return true
			}
		}
	}
	return false
}

// nodeRatherThan tells two addresses with one certificate apart. Cilium serves
// its health port on the node's own address, never on a floating one. Without a
// node address it listens on all of them, so two open ports decide nothing.
// Only a shared MAC shows that both addresses lead to one machine.
func (h *kubeHost) nodeRatherThan(peer *kubeHost) bool {
	if h.health != peer.health && h.mac != "" && h.mac == peer.mac {
		return h.health
	}
	return h.namedNode() && !peer.namedNode()
}

// A detected address with an open health port is compared again, so that a
// first answer from partial scans can be corrected.
func (h *kubeHost) nodeEligible() bool {
	floating := h.vip && (h.origin != vipDetected || !h.health)
	return !h.conflict && !floating && h.apiServer()
}

type kubeInventory map[string]*kubeHost

// Count distinct leaves, never endpoints. A second copy of one leaf adds
// no evidence. Only addresses in this inventory can join a cluster.
func (hosts kubeInventory) certificatesByIP() map[string]map[string]bool {
	out := make(map[string]map[string]bool)
	for _, h := range hosts {
		if !h.nodeEligible() || h.api.fingerprint == "" {
			continue
		}
		for _, ip := range h.api.ips {
			if hosts[ip] == nil {
				continue
			}
			if out[ip] == nil {
				out[ip] = make(map[string]bool)
			}
			out[ip][h.api.fingerprint] = true
		}
	}
	return out
}

func (hosts kubeInventory) controlNodes() map[string]membership {
	byIP := hosts.certificatesByIP()
	nodes := make(map[string]membership)
	for ip, h := range hosts {
		if !h.nodeEligible() || len(byIP[ip]) > 1 {
			continue
		}
		// A shared leaf is ambiguous unless a name, the health port or
		// independent certificates establish which IP is shared.
		if !hosts.ownsLeaf(h, byIP) {
			continue
		}
		group := "node:" + ip
		if h.api.key != "" {
			group = "ca:" + h.api.key
		}
		nodes[ip] = membership{role: controlPlane, group: group, seen: h.api.at}
	}
	return nodes
}

func (hosts kubeInventory) ownsLeaf(h *kubeHost, byIP map[string]map[string]bool) bool {
	shared := false
	for _, ip := range h.api.ips {
		if len(byIP[ip]) > 1 {
			shared = true
			continue
		}
		peer := hosts[ip]
		if peer == nil || peer == h || !peer.nodeEligible() {
			continue
		}
		if peer.api.fingerprint == h.api.fingerprint && !h.nodeRatherThan(peer) {
			return false
		}
	}
	return h.namedNode() || h.kubelet || h.proxy || h.health || shared
}

func (hosts kubeInventory) apiAddresses(nodes map[string]membership) {
	owners := make(map[string][]*kubeHost)
	for ip := range nodes {
		for _, address := range hosts[ip].api.ips {
			h := hosts[address]
			if h != nil && h.allowed() && nodes[address].role == "" && !slices.Contains(owners[address], hosts[ip]) {
				owners[address] = append(owners[address], hosts[ip])
			}
		}
	}
	links := make(map[string][]string)
	for ip, peers := range owners {
		if !hosts[ip].apiAddress(peers) {
			continue
		}
		for _, peer := range peers {
			links[ip] = append(links[ip], peer.ip)
			links[peer.ip] = append(links[peer.ip], ip)
		}
	}
	for ip := range links {
		hosts.joinCluster(nodes, links, ip)
	}
}

// Several shared IPs can connect the same nodes. Resolve the entire set
// together so a missing key cannot bridge two different authorities.
func (hosts kubeInventory) joinCluster(nodes map[string]membership, links map[string][]string, start string) {
	queue := []string{start}
	var key, first string
	var seen time.Time
	var members []string
	conflict := false
	for len(queue) > 0 {
		ip := queue[0]
		queue = queue[1:]
		if len(links[ip]) == 0 {
			continue
		}
		queue = append(queue, links[ip]...)
		delete(links, ip)
		members = append(members, ip)
		if nodes[ip].role != controlPlane {
			continue
		}
		if first == "" || ip < first {
			first = ip
		}
		cert := hosts[ip].api
		if seen.IsZero() || cert.at.Before(seen) {
			seen = cert.at
		}
		if cert.key != "" {
			conflict = conflict || key != "" && key != cert.key
			key = cert.key
		}
	}
	if conflict {
		return
	}
	group := "node:" + first
	if key != "" {
		group = "ca:" + key
	}
	for _, ip := range members {
		m := nodes[ip]
		if m.role == "" {
			m = membership{role: clusterAddress, seen: seen}
		}
		m.group = group
		nodes[ip] = m
	}
}

func distinctLeaves(peers []*kubeHost) bool {
	var first string
	for _, node := range peers {
		if node.api.fingerprint == "" {
			continue
		}
		if first != "" && first != node.api.fingerprint {
			return true
		}
		first = node.api.fingerprint
	}
	return false
}

func (h *kubeHost) apiAddress(peers []*kubeHost) bool {
	if h.api.at.IsZero() {
		return distinctLeaves(peers)
	}
	return h.apiServer() && h.api.fingerprint != "" && slices.ContainsFunc(peers, func(node *kubeHost) bool {
		return node.api.fingerprint == h.api.fingerprint
	})
}

func (h *kubeHost) workerNode(knownCA bool) bool {
	if h.vip || h.conflict || !h.kubelet || !h.api.at.IsZero() {
		return false
	}
	return h.proxy || (slices.Contains(h.agent.ips, h.ip) &&
		(strings.HasPrefix(h.agent.subject, "system:node:") || knownCA))
}

func (hosts kubeInventory) addWorkers(found map[string]membership) {
	authorities := make(map[string]bool)
	for ip, m := range found {
		if m.role == controlPlane && hosts[ip].api.key != "" {
			authorities[hosts[ip].api.key] = true
		}
	}
	for ip, h := range hosts {
		if found[ip].role != "" || !h.workerNode(authorities[h.agent.key]) {
			continue
		}
		group := "node:" + ip
		if h.agent.key != "" {
			group = "ca:" + h.agent.key
		}
		found[ip] = membership{role: worker, group: group, seen: h.openAt}
	}
}

func (h *kubeHost) activeNode(m membership) bool {
	return h.up && h.mac != "" && (m.role == worker || m.role == controlPlane)
}

func (h *kubeHost) serviceCandidate() bool {
	return h.allowed() && h.up && !h.nodePorts && !h.openAt.IsZero() && h.agent.at.IsZero() && h.api.at.IsZero()
}

func (hosts kubeInventory) detect() map[string]membership {
	found := hosts.controlNodes()
	hosts.apiAddresses(found)
	hosts.addWorkers(found)
	reserved := make(map[string]bool)
	owners := make(map[string][]*kubeHost)
	for ip, h := range hosts {
		for _, san := range h.api.ips {
			reserved[san] = true
		}
		if found[ip].role == worker {
			for _, san := range h.agent.ips {
				reserved[san] = true
			}
		}
		if h.activeNode(found[ip]) {
			owners[h.mac] = append(owners[h.mac], h)
		}
	}
	for ip, h := range hosts {
		if found[ip].role != "" || reserved[ip] || !h.serviceCandidate() || len(owners[h.mac]) != 1 {
			continue
		}
		node := found[owners[h.mac][0].ip]
		seen := h.openAt
		if node.seen.Before(seen) {
			seen = node.seen
		}
		found[ip] = membership{role: serviceAddress, group: node.group, seen: seen}
	}
	return found
}
