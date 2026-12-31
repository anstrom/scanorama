package discovery

import (
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

func TestIPv6DiscoveryNetwork(t *testing.T) {
	engine := NewEngine(nil)
	_, network, err := net.ParseCIDR("2001:db8::/32")
	require.NoError(t, err)
	require.Error(t, ValidateNetworkSize(*network))
	_, err = engine.generateTargetsFromCIDR(*network, 10)
	require.Error(t, err)

	_, network, err = net.ParseCIDR("2001:db8::/126")
	require.NoError(t, err)
	require.NoError(t, ValidateNetworkSize(*network))
	targets, err := engine.generateTargetsFromCIDR(*network, 10)
	require.NoError(t, err)
	assert.Equal(t, []string{"2001:db8::", "2001:db8::1", "2001:db8::2", "2001:db8::3"}, targets)
}

func TestIPv6DiscoveryRejectsARPBeforeCreatingJob(t *testing.T) {
	_, err := NewEngine(nil).Discover(t.Context(), &Config{Network: "2001:db8::/126", Method: methodARP})
	require.ErrorContains(t, err, "ARP discovery is IPv4 only")
}

func TestIPv6SweepReportSkipsExcludedAddresses(t *testing.T) {
	calls := argRecordingNmapResult(t, `<host><status state="up"/><address addr="2001:db8::" addrtype="ipv6"/></host>`)
	engine := &Engine{rawSockets: rawSockets(true)}
	report, err := engine.SweepReport(t.Context(), &Config{Network: "2001:db8::/127", Method: methodPing},
		db.ParseExclusionList([]string{"2001:db8::1/128"}))

	require.NoError(t, err)
	assert.Equal(t, 1, report.Hosts)
	args := readArgs(t, calls)
	assert.Contains(t, args, "-6")
	assert.Contains(t, args, "2001:db8::")
	assert.NotContains(t, args, "2001:db8::1")
}
