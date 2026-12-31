package scanning

import (
	"context"
	"net"
	"testing"

	"github.com/Ullaakut/nmap/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/localiface"
	"github.com/anstrom/scanorama/internal/nmapexec"
)

func TestLocalScanUsesScannerInterfaceMAC(t *testing.T) {
	const address = "2001:db8::53"
	const rawMAC = "bc:24:11:00:53:01"
	mac, err := net.ParseMAC(rawMAC)
	require.NoError(t, err)
	cfg := &ScanConfig{
		Targets: []string{address}, Ports: "22", ScanType: scanTypeConnect,
		localInterfaces: func() []localiface.Interface {
			return []localiface.Interface{{Flags: net.FlagUp, MAC: mac, IPs: []net.IP{net.ParseIP(address)}}}
		},
	}
	report := []byte(`<nmaprun scanner="nmap"><host><status state="up" reason="syn-ack"/>
		<address addr="2001:db8::53" addrtype="ipv6"/></host>
		<host><status state="up" reason="syn-ack"/><address addr="2001:db8::54" addrtype="ipv6"/></host>
		<runstats><hosts up="2" down="0" total="2"/></runstats></nmaprun>`)
	nmapexec.SetForTest(t, func(context.Context, string, ...nmap.Option) (*nmapexec.Report, []string, error) {
		run, parseErr := nmapexec.Parse(report)
		return run, nil, parseErr
	})
	result, err := RunScanWithContext(t.Context(), cfg, nil)
	require.NoError(t, err)
	require.Len(t, result.Hosts, 2)
	assert.Equal(t, rawMAC, result.Hosts[0].MACAddress)
	assert.Empty(t, result.Hosts[1].MACAddress)

	result, err = ParseReport(report)
	require.NoError(t, err)
	require.Len(t, result.Hosts, 2)
	assert.Empty(t, result.Hosts[0].MACAddress, "a report cannot get the server's own MAC")

	assigned := cfg.localInterfaces
	reads := 0
	cfg.localInterfaces = func() []localiface.Interface {
		reads++
		if reads == 1 {
			return assigned()
		}
		return nil
	}
	result, err = RunScanWithContext(t.Context(), cfg, nil)
	require.NoError(t, err)
	assert.Empty(t, result.Hosts[0].MACAddress, "the address moved during the scan")

	cfg.Source = db.ScanSourceRemote
	cfg.localInterfaces = func() []localiface.Interface {
		t.Fatal("remote-source scans must not read interfaces")
		return nil
	}
	result, err = RunScanWithContext(t.Context(), cfg, nil)
	require.NoError(t, err)
	assert.Empty(t, result.Hosts[0].MACAddress)
}

func TestScannerInterfaceMACLeavesNmapEvidenceAndDownHosts(t *testing.T) {
	const address = "192.0.2.53"
	mac, err := net.ParseMAC("bc:24:11:00:53:01")
	require.NoError(t, err)
	macs := map[string]string{address: mac.String()}
	hosts := []Host{
		{Address: address, Status: db.HostStatusUp, MACAddress: "02:00:00:00:00:02"},
		{Address: address, Status: db.HostStatusDown},
	}
	applyScannerMACs(hosts, macs)
	assert.Equal(t, "02:00:00:00:00:02", hosts[0].MACAddress)
	assert.Empty(t, hosts[1].MACAddress)
}
