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

// Every prefix handed out for matching elsewhere is one the classifier knows,
// and holds nothing that would need escaping in a SQL pattern.
func TestVirtualRouterPrefixes(t *testing.T) {
	const fullMAC = "00:00:00:00:00:00"
	prefixes := VirtualRouterPrefixes()
	require.Len(t, prefixes, 9)
	for _, prefix := range prefixes {
		assert.Regexp(t, `^[0-9a-f:]+$`, prefix)
		hw, err := net.ParseMAC(prefix + fullMAC[len(prefix):])
		require.NoError(t, err, prefix)
		assert.NotEmpty(t, VirtualRouterProtocol(hw), prefix)
	}
}
