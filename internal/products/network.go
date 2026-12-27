package products

import (
	"net/netip"

	"github.com/google/uuid"
)

// AddressKey identifies one inventory host at one address in a network.
// The same address reassigned to a different host gets a separate history.
type AddressKey struct {
	Scope   string
	Address netip.Addr
	HostID  uuid.UUID
}

// Endpoint distinguishes services sharing an IP, including named routes on
// the same listener. An empty VirtualHost means no named route was observed.
type Endpoint struct {
	Transport   string
	Port        uint16
	VirtualHost string
}

// AddressHistory keeps direct host observations separate from evidence about
// services reached through the address. Neither implies physical ownership.
type AddressHistory struct {
	Host      []ObservedMatch
	Endpoints map[Endpoint][]ObservedMatch
}

// MapNetwork groups the supplied history by address and endpoint. A discovery
// observation alone creates an entry, even without any signals or open ports.
// Histories are chronological, not a claim that all endpoints are still live.
func (c *Catalog) MapNetwork(observations []Observation) (map[AddressKey]*AddressHistory, error) {
	timeline, err := c.Timeline(observations)
	if err != nil {
		return nil, err
	}
	network := make(map[AddressKey]*AddressHistory)
	for i := range timeline {
		m := &timeline[i]
		key := AddressKey{Scope: m.Scope, Address: m.Address.Unmap(), HostID: m.HostID}
		history := network[key]
		if history == nil {
			history = &AddressHistory{Endpoints: make(map[Endpoint][]ObservedMatch)}
			network[key] = history
		}
		if m.Port == 0 {
			history.Host = append(history.Host, *m)
			continue
		}
		endpoint := Endpoint{Transport: m.Transport, Port: m.Port, VirtualHost: m.VirtualHost}
		history.Endpoints[endpoint] = append(history.Endpoints[endpoint], *m)
	}
	return network, nil
}
