package scanning

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Ullaakut/nmap/v4"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
	"github.com/anstrom/scanorama/internal/nmapexec"
)

// Scans run nmap with -Pn, which reports every target as up with reason
// "user-set". These tests feed nmap XML for such hosts through the real
// parser and check the host status derived from it (#1275).

// pnRunXML wraps one <host> element in an nmaprun document.
func pnRunXML(host string) string {
	return `<?xml version="1.0"?><nmaprun scanner="nmap" args="nmap -Pn">` + host +
		`<runstats><finished time="1"/><hosts up="1" down="0" total="1"/></runstats></nmaprun>`
}

// parsePnHost parses a document holding one host.
func parsePnHost(t *testing.T, hostXML string) *nmap.Host {
	t.Helper()
	run, parseErr := nmapexec.Parse([]byte(pnRunXML(hostXML)))
	require.NoError(t, parseErr)
	require.Len(t, run.Hosts, 1)
	return &run.Hosts[0]
}

const (
	// Unused address, connect scan of 22,80: nothing answers.
	pnXMLFilteredOnly = `<host><status state="up" reason="user-set" reason_ttl="0"/>
<address addr="10.0.1.249" addrtype="ipv4"/><ports>
<port protocol="tcp" portid="22"><state state="filtered" reason="no-response" reason_ttl="0"/></port>
<port protocol="tcp" portid="80"><state state="filtered" reason="no-response" reason_ttl="0"/></port>
</ports></host>`

	// Unused address, wide scan: nmap collapses the ports into extraports.
	pnXMLFilteredExtraports = `<host><status state="up" reason="user-set" reason_ttl="0"/>
<address addr="10.0.1.249" addrtype="ipv4"/><ports>
<extraports state="filtered" count="51"><extrareasons reason="no-response" count="51"/></extraports>
</ports></host>`

	// Live host answering RST everywhere (nmap -Pn -sT -p 1000-1050):
	// only an extraports summary, no <port> element.
	pnXMLClosedExtraports = `<host><status state="up" reason="user-set" reason_ttl="0"/>
<address addr="10.0.1.250" addrtype="ipv4"/><ports>
<extraports state="closed" count="51"><extrareasons reason="conn-refused" count="51"/></extraports>
</ports></host>`

	pnXMLOneOpen = `<host><status state="up" reason="user-set" reason_ttl="0"/>
<address addr="10.0.1.251" addrtype="ipv4"/><ports>
<port protocol="tcp" portid="22"><state state="open" reason="syn-ack" reason_ttl="0"/></port>
<port protocol="tcp" portid="80"><state state="filtered" reason="no-response" reason_ttl="0"/></port>
</ports></host>`

	pnXMLOneClosed = `<host><status state="up" reason="user-set" reason_ttl="0"/>
<address addr="10.0.1.252" addrtype="ipv4"/><ports>
<port protocol="tcp" portid="22"><state state="closed" reason="conn-refused" reason_ttl="0"/></port>
<port protocol="tcp" portid="80"><state state="filtered" reason="no-response" reason_ttl="0"/></port>
</ports></host>`

	// ACK scan of a host without a stateful firewall: RST on every port.
	pnXMLUnfilteredExtraports = `<host><status state="up" reason="user-set" reason_ttl="0"/>
<address addr="10.0.1.253" addrtype="ipv4"/><ports>
<extraports state="unfiltered" count="100"><extrareasons reason="reset" count="100"/></extraports>
</ports></host>`

	// UDP scan of an unused address: no reply, so open|filtered.
	pnXMLUDPOpenFiltered = `<host><status state="up" reason="user-set" reason_ttl="0"/>
<address addr="10.0.1.249" addrtype="ipv4"/><ports>
<port protocol="udp" portid="161"><state state="open|filtered" reason="no-response" reason_ttl="0"/></port>
</ports></host>`

	// Host with a REJECT firewall rule: the ICMP comes from the target.
	pnXMLRejectFromTarget = `<host><status state="up" reason="user-set" reason_ttl="0"/>
<address addr="10.0.1.254" addrtype="ipv4"/><ports>
<port protocol="tcp" portid="22"><state state="filtered" reason="host-prohibited" reason_ttl="64"/></port>
</ports></host>`

	// Same reject, but sent by a router on behalf of an unused address.
	pnXMLRejectFromRouter = `<host><status state="up" reason="user-set" reason_ttl="0"/>
<address addr="10.0.1.249" addrtype="ipv4"/><ports>
<port protocol="tcp" portid="22"><state state="filtered" reason="admin-prohibited" reason_ttl="254"
 reason_ip="10.0.1.1"/></port>
</ports></host>`

	// Unused address on the local LAN: host-unreach. Under a SYN scan the
	// kernel's ICMP carries the scanner's own address as reason_ip; under a
	// connect scan nmap gets EHOSTUNREACH and sets none. Either way
	// host-unreach is not counted, so the reason_ip is left out here.
	pnXMLHostUnreach = `<host><status state="up" reason="user-set" reason_ttl="0"/>
<address addr="10.0.1.249" addrtype="ipv4"/><ports>
<port protocol="tcp" portid="22"><state state="filtered" reason="host-unreach" reason_ttl="0"/></port>
</ports></host>`

	// A real reply (ARP) is kept even with only filtered ports.
	pnXMLARPReply = `<host><status state="up" reason="arp-response" reason_ttl="0"/>
<address addr="10.0.1.248" addrtype="ipv4"/><ports>
<port protocol="tcp" portid="22"><state state="filtered" reason="no-response" reason_ttl="0"/></port>
</ports></host>`

	pnXMLDown = `<host><status state="down" reason="no-response" reason_ttl="0"/>
<address addr="10.0.1.247" addrtype="ipv4"/></host>`
)

func TestHostStatusFromNmap_XML(t *testing.T) {
	tests := []struct {
		name   string
		xml    string
		status string
	}{
		{"user-set, only filtered ports", pnXMLFilteredOnly, db.HostStatusUnknown},
		{"user-set, only filtered extraports", pnXMLFilteredExtraports, db.HostStatusUnknown},
		{"user-set, closed extraports and no ports", pnXMLClosedExtraports, db.HostStatusUp},
		{"user-set, one open port", pnXMLOneOpen, db.HostStatusUp},
		{"user-set, one closed port", pnXMLOneClosed, db.HostStatusUp},
		{"ACK scan, unfiltered extraports", pnXMLUnfilteredExtraports, db.HostStatusUp},
		{"UDP, only open|filtered", pnXMLUDPOpenFiltered, db.HostStatusUnknown},
		{"filtered by a reject from the target", pnXMLRejectFromTarget, db.HostStatusUp},
		{"filtered by a reject from a router", pnXMLRejectFromRouter, db.HostStatusUnknown},
		{"filtered, host-unreach", pnXMLHostUnreach, db.HostStatusUnknown},
		{"real reply, only filtered ports", pnXMLARPReply, db.HostStatusUp},
		{"down", pnXMLDown, db.HostStatusDown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := parsePnHost(t, tt.xml)
			got := convertNmapHost(h)
			require.NotNil(t, got)
			assert.Equal(t, tt.status, got.Status)
		})
	}
}

// TestHostStatusFromNmap_RejectNamingTarget verifies that a reject whose
// reason_ip is the target's own address counts as a reply.
func TestHostStatusFromNmap_RejectNamingTarget(t *testing.T) {
	h := parsePnHost(t, `<host><status state="up" reason="user-set" reason_ttl="0"/>
<address addr="10.0.1.254" addrtype="ipv4"/><ports>
<port protocol="tcp" portid="22"><state state="filtered" reason="port-unreach" reason_ttl="64"
 reason_ip="10.0.1.254"/></port>
</ports></host>`)
	assert.Equal(t, db.HostStatusUp, hostStatusFromNmap(h))
}

// TestConvertNmapResults_PnStatsUp verifies that hosts_up only counts hosts
// with evidence, not every address -Pn made nmap call up, and that the
// downgraded hosts are not counted as down either.
func TestConvertNmapResults_PnStatsUp(t *testing.T) {
	doc := `<?xml version="1.0"?><nmaprun scanner="nmap" args="nmap -Pn">` +
		pnXMLFilteredOnly + pnXMLFilteredExtraports + pnXMLOneOpen +
		`<runstats><finished time="1"/><hosts up="3" down="0" total="3"/></runstats></nmaprun>`
	run, parseErr := nmapexec.Parse([]byte(doc))
	require.NoError(t, parseErr)

	res := &ScanResult{}
	convertNmapResults(run, res)

	require.Len(t, res.Hosts, 3)
	assert.Equal(t, 1, res.Stats.Up)
	assert.Equal(t, 0, res.Stats.Down)
	assert.Equal(t, 3, res.Stats.Total)
}

// TestProcessHostForScan_Mock_PnFilteredOnly verifies that an -Pn host with
// only filtered ports writes nothing. sqlmock errors on any SQL it was not
// told to expect, so this holds whether or not the address has a host row:
// a known up host is neither marked down nor re-upserted (its status and
// last_seen stay), and an unused address gets no row.
func TestProcessHostForScan_Mock_PnFilteredOnly(t *testing.T) {
	for name, hostXML := range map[string]string{
		"ports":      pnXMLFilteredOnly,
		"extraports": pnXMLFilteredExtraports,
	} {
		t.Run(name, func(t *testing.T) {
			database, mock, cleanup := newMockScanDB(t)
			defer cleanup()

			host := convertNmapHost(parsePnHost(t, hostXML))
			require.NotNil(t, host)

			dbHost, portScans, err := processHostForScan(context.Background(), database,
				db.NewHostRepository(database), host, uuid.New())
			require.NoError(t, err)
			assert.Nil(t, dbHost)
			assert.Empty(t, portScans)

			stored, _, err := storeHostResults(context.Background(), database, uuid.New(), []Host{*host})
			require.NoError(t, err)
			assert.Empty(t, stored, "a host with no answering port must not reach the post-scan hook")
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

// TestStoreHostResults_Mock_PnOpenPort verifies that an -Pn host with an open
// port is still stored as up with its port results.
func TestStoreHostResults_Mock_PnOpenPort(t *testing.T) {
	database, mock, cleanup := newMockScanDB(t)
	defer cleanup()

	now := time.Now()
	hostID := uuid.New()
	mock.ExpectQuery(`INSERT INTO hosts`).
		WithArgs("10.0.1.251", db.HostStatusUp, "", nil, "", nil, "", uuid.Nil, false, nil, nil, db.MACSourceARP).
		WillReturnRows(sqlmock.NewRows(upsertForScanColumns).AddRow(
			hostID, "10.0.1.251", nil, nil, nil,
			nil, nil, nil, nil,
			nil, nil, nil,
			nil, nil, false,
			now, now, db.HostStatusUp, nil,
		))
	expectOwner(mock, hostID)
	// One INSERT per port: the open one and the filtered one.
	insert := mock.ExpectPrepare(`INSERT INTO port_scans`)
	insert.ExpectExec().
		WillReturnResult(sqlmock.NewResult(0, 1))
	insert.ExpectExec().
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	host := convertNmapHost(parsePnHost(t, pnXMLOneOpen))
	require.NotNil(t, host)

	stored, _, err := storeHostResults(context.Background(), database, uuid.New(), []Host{*host})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	assert.Equal(t, hostID, stored[0].ID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestWantsSNMPEnrichment verifies that probes require evidence the host is up
// and that UDP 161 might be open.
func TestSNMPPortObservation(t *testing.T) {
	wantsSNMPEnrichment := func(h *Host) bool {
		probe, _ := snmpPortObservation(h)
		return probe
	}
	snmp := []Port{{Number: snmpPort, Protocol: "udp", State: portStateOpen}}
	assert.True(t, wantsSNMPEnrichment(&Host{Status: db.HostStatusUp, Ports: snmp}))
	assert.False(t, wantsSNMPEnrichment(&Host{Status: db.HostStatusUnknown, Ports: snmp}))
	assert.False(t, wantsSNMPEnrichment(&Host{Status: db.HostStatusDown, Ports: snmp}))
	assert.False(t, wantsSNMPEnrichment(&Host{Status: db.HostStatusUp}))
	assert.False(t, wantsSNMPEnrichment(&Host{Status: db.HostStatusUp, Ports: []Port{
		{Number: snmpPort, Protocol: "udp", State: portStateFiltered},
		{Number: snmpPort, Protocol: "tcp", State: portStateOpen},
	}}))

	phantom := convertNmapHost(parsePnHost(t, pnXMLUDPOpenFiltered))
	require.NotNil(t, phantom)
	assert.False(t, wantsSNMPEnrichment(phantom))
}

func TestConvertNmapHost_UnansweredUDP(t *testing.T) {
	host := convertNmapHost(parsePnHost(t, `<host><status state="up" reason="user-set"/>
		<address addr="192.0.2.10" addrtype="ipv4"/>
		<ports><port protocol="tcp" portid="22"><state state="open" reason="syn-ack"/></port>
		<port protocol="udp" portid="53"><state state="open|filtered" reason="no-response"/></port>
		<port protocol="udp" portid="161"><state state="open|filtered" reason="no-response"/></port>
		<port protocol="udp" portid="123"><state state="open" reason="udp-response"/></port></ports></host>`))
	require.NotNil(t, host)
	assert.Equal(t, db.HostStatusUp, host.Status)
	require.Len(t, host.Ports, 4)
	assert.Equal(t, portStateOpen, host.Ports[0].State)
	assert.Equal(t, portStateFiltered, host.Ports[1].State)
	assert.Equal(t, portStateFiltered, host.Ports[2].State)
	assert.Equal(t, portStateOpen, host.Ports[3].State)
	wantProbe, confirmed := snmpPortObservation(host)
	assert.True(t, wantProbe)
	assert.False(t, confirmed)
}

func TestHostTimingIncludesSummarizedPorts(t *testing.T) {
	host := convertNmapHost(parsePnHost(t, `<host starttime="100" endtime="115">
        <status state="up"/><address addr="192.0.2.10" addrtype="ipv4"/>
        <ports><extraports state="closed" count="998"/><extraports state="filtered" count="1"/>
        <port protocol="tcp" portid="22"><state state="open"/></port></ports></host>`))
	require.NotNil(t, host.ScanDurationMs)
	assert.Equal(t, 15000, *host.ScanDurationMs)
	assert.Equal(t, 1000, host.PortCount)
	assert.Nil(t, convertNmapHost(parsePnHost(t, pnXMLOneOpen)).ScanDurationMs)
}

// nmap reports whole seconds. A scan within one second still says the host is fast.
func TestHostTimingOfFastHost(t *testing.T) {
	for times, want := range map[string]*int{
		`starttime="100" endtime="100"`: new(1000),
		`starttime="100" endtime="101"`: new(1000),
		`starttime="100" endtime="99"`:  nil,
		`starttime="0" endtime="0"`:     nil,
		`endtime="100"`:                 nil,
	} {
		host := convertNmapHost(parsePnHost(t, `<host `+times+`>
        <status state="up"/><address addr="192.0.2.10" addrtype="ipv4"/>
        <ports><port protocol="tcp" portid="22"><state state="open"/></port></ports></host>`))
		assert.Equal(t, want, host.ScanDurationMs, times)
	}
}

func TestMixedDiscoveryScanAdmitsRoutedHost(t *testing.T) {
	const addr = "192.0.2.30"
	cfg := &ScanConfig{Targets: []string{addr}, ScanType: scanTypeSYN, Ports: "T:9330,U:9003"}
	args := scanArgs(t, buildScanOptions(cfg))
	assert.Contains(t, args, "-sS")
	assert.Contains(t, args, "-sU")
	assert.Contains(t, args, "T:9330,U:9003")

	host := convertNmapHost(parsePnHost(t, `<host><status state="up" reason="user-set"/>
		<address addr="192.0.2.30" addrtype="ipv4"/><ports>
		<port protocol="tcp" portid="9330"><state state="open" reason="syn-ack"/></port>
		<port protocol="udp" portid="9003"><state state="open|filtered" reason="no-response"/></port>
		</ports></host>`))
	require.NotNil(t, host)
	stored := &db.Host{ID: uuid.New(), IPAddress: db.IPAddr{IP: net.ParseIP(addr)}, Status: host.Status}
	admitted := pluginHosts(cfg, []*db.Host{stored}, []Host{*host})
	require.Len(t, admitted, 1)
	assert.Equal(t, probe.OpenOrFiltered, admitted[0].PortState(probe.Endpoint{Protocol: "udp", Port: 9003}))
}
