package probe

// UDPPorts returns a snapshot of the registered endpoints for recording
// closures. A first reply may still be in flight when another scan closes
// its port. Reading this list never runs plugin code.
func (e *Engine) UDPPorts() []uint16 {
	if !e.Enabled() {
		return nil
	}
	ports := make([]uint16, 0, len(e.plugins))
	seen := make(map[uint16]bool)
	for i := range e.plugins {
		port := e.plugins[i].UDPPort
		if !seen[port] {
			ports = append(ports, port)
			seen[port] = true
		}
	}
	return ports
}
