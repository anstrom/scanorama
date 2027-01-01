package probe

const tcpProtocol = "tcp"

// Endpoint is the only listener this plugin may use.
func (p *Plugin) Endpoint() Endpoint {
	if p.HTTP.Port != 0 {
		return Endpoint{Protocol: tcpProtocol, Port: p.HTTP.Port}
	}
	if p.IPPPort != 0 {
		return Endpoint{Protocol: tcpProtocol, Port: p.IPPPort}
	}
	return Endpoint{Protocol: "udp", Port: p.UDPPort}
}

// Endpoints returns a snapshot of the registered endpoints for recording
// closures. A first reply may still be in flight when another scan closes
// its port. Reading this list never runs plugin code.
func (e *Engine) Endpoints() []Endpoint {
	if !e.Enabled() {
		return nil
	}
	ports := make([]Endpoint, 0, len(e.plugins))
	seen := make(map[Endpoint]bool)
	for i := range e.plugins {
		port := e.plugins[i].Endpoint()
		if !seen[port] {
			ports = append(ports, port)
			seen[port] = true
		}
	}
	return ports
}
