package macidentity

import (
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVirtualRouterProtocol(t *testing.T) {
	for mac, want := range map[string]string{
		"00:00:5e:00:01:05":       "VRRP/CARP",
		"00:00:5E:00:02:ff":       "VRRP IPv6",
		"00:00:0c:07:ac:01":       "HSRP",
		"00:00:0c:9f:f0:00":       "HSRP",
		"00:00:0c:9f:ff:ff":       "HSRP",
		"00:00:0c:9f:ef:ff":       "",
		"00:05:73:a0:00:01":       "HSRP",
		"00:07:b4:00:0a:01":       "GLBP",
		"00:07:b4:03:ff:ff":       "GLBP",
		"00:07:b4:04:00:01":       "",
		"bc:24:11:10:00:01":       "",
		"00:00:5e:00:01:05:00:00": "",
	} {
		hw, err := net.ParseMAC(mac)
		require.NoError(t, err)
		assert.Equal(t, want, VirtualRouterProtocol(hw), mac)
	}
	assert.Empty(t, VirtualRouterProtocol(nil))
}
