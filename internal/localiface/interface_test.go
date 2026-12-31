package localiface

import (
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMACsMatchesOnlyAnExactAssignedAddress(t *testing.T) {
	makeInterface := func(flags net.Flags, rawMAC string, ips ...string) Interface {
		mac, err := net.ParseMAC(rawMAC)
		require.NoError(t, err)
		iface := Interface{Flags: flags, MAC: mac}
		for _, ip := range ips {
			iface.IPs = append(iface.IPs, net.ParseIP(ip))
		}
		return iface
	}

	const regularMAC = "bc:24:11:00:53:01"
	const bridgeMAC = "02:00:00:00:00:02"
	macs := MACs(func() []Interface {
		return []Interface{
			makeInterface(net.FlagUp, regularMAC, "::ffff:192.0.2.11", "2001:db8::11", "192.0.2.13"),
			makeInterface(net.FlagUp, bridgeMAC, "192.0.2.12", "192.0.2.13", "fe80::1"),
			makeInterface(net.FlagLoopback|net.FlagUp, regularMAC, "127.0.0.1", "192.0.2.14"),
			makeInterface(0, regularMAC, "192.0.2.15"),
			makeInterface(net.FlagUp, "00:00:5e:00:01:01", "192.0.2.16"),
			makeInterface(net.FlagUp, "00:00:00:00:00:00", "192.0.2.17"),
			makeInterface(net.FlagUp, "01:00:5e:00:00:01", "192.0.2.18"),
		}
	})
	assert.Equal(t, regularMAC, macs["192.0.2.11"])
	assert.Equal(t, regularMAC, macs["2001:db8::11"])
	assert.Equal(t, bridgeMAC, macs["192.0.2.12"])
	for _, ip := range []string{
		"192.0.2.13", "192.0.2.14", "192.0.2.15", "192.0.2.16", "192.0.2.17", "192.0.2.18",
		"192.0.2.19", "fe80::1", "127.0.0.1",
	} {
		assert.Empty(t, macs[ip], ip)
	}
}
