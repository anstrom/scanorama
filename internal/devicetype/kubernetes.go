package devicetype

func kubernetesType(role string) Result {
	const points = 95
	typ, detail := Server, "Kubernetes control plane"
	switch role {
	case "worker":
		detail = "Kubernetes worker"
	case string(ClusterAddress):
		typ, detail = ClusterAddress, "Shared Kubernetes API address"
	case string(ServiceAddress):
		typ, detail = ServiceAddress, "Service address on a Kubernetes node"
	}
	t := newTally()
	t.addPoints(EvidenceStructured, detail, typ, points)
	return pick(t)
}
