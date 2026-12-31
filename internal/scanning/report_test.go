package scanning

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Ullaakut/nmap/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/nmapexec"
)

func TestParseReportTextEncoding(t *testing.T) {
	result, err := ParseReport([]byte(`<nmaprun><host><status state="up"/>
		<address addr="192.0.2.8" addrtype="ipv4"/>
		<hostnames><hostname type="PTR" name="bl&#xc3;&#xa5;.example"/></hostnames>
		<ports><port portid="80" protocol="tcp"><state state="open"/>
			<service name="http" product="M&#xc3;&#xa4;rk" version="1&#xce;&#xb2;"/>
			<script id="http-title" output="Caf&#xc3;&#xa9; &amp; Co"/>
		</port></ports>
		<hostscript><script id="nbstat">
			<elem key="NetBIOS_Computer_Name">B&#xc3;&#xbc;ro</elem>
		</script></hostscript></host></nmaprun>`))
	require.NoError(t, err)
	require.Len(t, result.Hosts, 1)
	h := result.Hosts[0]
	assert.Equal(t, "blå.example", h.Hostname)
	assert.Equal(t, "Büro", h.SMBHostname)
	require.Len(t, h.Ports, 1)
	assert.Equal(t, "Märk", h.Ports[0].ServiceInfo)
	assert.Equal(t, "1β", h.Ports[0].Version)
	require.NotNil(t, h.Ports[0].NSE)
	assert.Equal(t, "Café & Co", h.Ports[0].NSE.HTTPTitle)
}

// reportMAC is the MAC that answered in reportXML.
const reportMAC = "AA:BB:CC:00:11:22"

// reportXML is a privileged scan of two addresses on the scanner's own
// subnet: one answered ARP and has an open port, the other did not answer.
// start is 2026-01-01T00:00:00Z.
const reportXML = `<?xml version="1.0"?>
<nmaprun scanner="nmap" args="nmap -sS -Pn -p 22,80 10.48.60.1-2" start="1767225600" version="7.95">
<host starttime="1767225600" endtime="1767225603"><status state="up" reason="arp-response" reason_ttl="0"/>
<address addr="10.48.60.1" addrtype="ipv4"/><address addr="` + reportMAC + `" addrtype="mac"/><ports>
<port protocol="tcp" portid="22"><state state="open" reason="syn-ack" reason_ttl="64"/>
<service name="ssh" product="OpenSSH" version="9.6"/></port>
<port protocol="tcp" portid="80"><state state="closed" reason="reset" reason_ttl="64"/></port>
</ports></host>
<host><status state="down" reason="no-response" reason_ttl="0"/>
<address addr="10.48.60.2" addrtype="ipv4"/></host>
<runstats><finished time="1767225612" elapsed="12.50" exit="success"/>
<hosts up="1" down="1" total="2"/></runstats></nmaprun>`

var reportStart = time.Unix(1767225600, 0)

func TestParseReport_ReadsHostsAndRunTimes(t *testing.T) {
	result, err := parseReportAt([]byte(reportXML), reportStart.Add(time.Hour))

	require.NoError(t, err)
	assert.Equal(t, "7.95", result.NmapVersion)
	assert.Equal(t, HostStats{Up: 1, Down: 1, Total: 2}, result.Stats)
	assert.True(t, result.StartTime.Equal(reportStart), "start is the run's own: %s", result.StartTime)
	assert.Equal(t, 12500*time.Millisecond, result.Duration)
	assert.True(t, result.EndTime.Equal(reportStart.Add(result.Duration)))

	require.Len(t, result.Hosts, 2)
	up := result.Hosts[0]
	assert.Equal(t, "10.48.60.1", up.Address)
	assert.Equal(t, db.HostStatusUp, up.Status)
	assert.Equal(t, reportMAC, up.MACAddress)
	require.Len(t, up.Ports, 2)
	assert.Equal(t, Port{Number: 22, Protocol: "tcp", State: "open", Service: "ssh", Version: "9.6",
		ServiceInfo: "OpenSSH"}, up.Ports[0])
	assert.Equal(t, db.HostStatusDown, result.Hosts[1].Status)
}

// scan --local saves a report with the server's snapshot in a comment after
// nmap's XML, and sends the file as it is.
func TestParseReport_ReadsAReportWithACommentAfterIt(t *testing.T) {
	result, err := ParseReport([]byte(reportXML + "\n<!-- scanorama snapshot 731:740:735 -->\n"))

	require.NoError(t, err)
	assert.Len(t, result.Hosts, 2)
}

// A scanner whose clock is ahead must not give the scan a start in the
// future: the scan would show a negative duration once it completes.
func TestParseReport_StartInTheFutureCountsBackFromNow(t *testing.T) {
	now := reportStart.Add(-time.Hour)

	result, err := parseReportAt([]byte(reportXML), now)

	require.NoError(t, err)
	assert.True(t, result.StartTime.Equal(now.Add(-result.Duration)), "start: %s", result.StartTime)
}

func TestParseReport_NegativeElapsedTimeCountsAsNone(t *testing.T) {
	report := strings.Replace(reportXML, `elapsed="12.50"`, `elapsed="-12.50"`, 1)

	result, err := ParseReport([]byte(report))

	require.NoError(t, err)
	assert.Zero(t, result.Duration)
	assert.True(t, result.EndTime.Equal(result.StartTime), "end: %s", result.EndTime)
}

// reportHosts returns a result with a host at each address.
func reportHosts(addresses ...string) *ScanResult {
	result := &ScanResult{}
	for _, address := range addresses {
		result.Hosts = append(result.Hosts, Host{Address: address, Status: db.HostStatusUp})
	}
	return result
}

func TestCheckReportHosts_AcceptsHostsTheTargetsCover(t *testing.T) {
	for name, tc := range map[string]struct {
		targets []string
		hosts   []string
	}{
		"addresses":          {[]string{"10.48.60.1", "10.48.60.2"}, []string{"10.48.60.1", "10.48.60.2"}},
		"a CIDR":             {[]string{"10.48.60.0/24"}, []string{"10.48.60.1", "10.48.60.254"}},
		"a CIDR with a host": {[]string{"10.48.60.9/24"}, []string{"10.48.60.1"}},
		"IPv6":               {[]string{"2001:db8::/64"}, []string{"2001:db8::17"}},
		"a mapped address":   {[]string{"10.48.60.1"}, []string{"::ffff:10.48.60.1"}},
		"a mapped CIDR":      {[]string{"::ffff:192.0.2.0/120"}, []string{"192.0.2.1"}},
		"no hosts":           {[]string{"10.48.60.1"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			assert.NoError(t, checkReportHosts(reportHosts(tc.hosts...), tc.targets))
		})
	}
}

func TestCheckReportHosts_RejectsHostsOutsideTheTargets(t *testing.T) {
	result := reportHosts("10.48.60.1", "10.48.61.7", "192.0.2.5")

	err := checkReportHosts(result, []string{"10.48.60.0/24"})

	require.Error(t, err)
	assert.True(t, errors.IsCode(err, errors.CodeValidation), "got %v", err)
	assert.Contains(t, err.Error(), "2 host(s) outside the scan's targets (10.48.61.7, 192.0.2.5)")
}

// What a host name or an nmap range covers was decided by the scanner, so
// hosts are not held against targets that include one.
func TestCheckReportHosts_DoesNotJudgeNamesAndRanges(t *testing.T) {
	for name, targets := range map[string][]string{
		"a host name":           {"printer.lan"},
		"an nmap range":         {"10.48.60.1-20"},
		"a name among the rest": {"10.48.60.0/24", "printer.lan"},
	} {
		t.Run(name, func(t *testing.T) {
			assert.NoError(t, checkReportHosts(reportHosts("192.0.2.5"), targets))
		})
	}
}

func TestCheckReportHosts_RejectsAHostWithoutAnIPAddress(t *testing.T) {
	for name, targets := range map[string][]string{
		"address targets": {"10.48.60.1"},
		"a host name":     {"printer.lan"},
	} {
		t.Run(name, func(t *testing.T) {
			err := checkReportHosts(reportHosts(reportMAC), targets)

			require.Error(t, err)
			assert.True(t, errors.IsCode(err, errors.CodeValidation), "got %v", err)
		})
	}
}

func TestParseReport_RejectsWhatIsNotAnNmapReport(t *testing.T) {
	for name, report := range map[string]string{
		"not XML":   "PORT STATE SERVICE\n22/tcp open ssh",
		"other XML": `<?xml version="1.0"?><html><body/></html>`,
		"truncated": reportXML[:len(reportXML)/2],
		"empty":     "",
		"nmap's error": `<nmaprun><runstats><finished exit="error" errormsg="Error resolving name"/>` +
			`</runstats></nmaprun>`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ParseReport([]byte(report))

			require.Error(t, err)
			assert.True(t, errors.IsCode(err, errors.CodeValidation), "got %v", err)
		})
	}
}

func TestRemoveExcludedHosts_DropsCoveredHostsAndTheirCounts(t *testing.T) {
	result, err := ParseReport([]byte(reportXML))
	require.NoError(t, err)

	dropped := removeExcludedHosts(result, db.ParseExclusionList([]string{"10.48.60.1/32"}))

	assert.Equal(t, 1, dropped)
	require.Len(t, result.Hosts, 1)
	assert.Equal(t, "10.48.60.2", result.Hosts[0].Address)
	assert.Equal(t, HostStats{Up: 0, Down: 1, Total: 1}, result.Stats)
}

func TestRemoveExcludedHosts_KeepsHostsNoExclusionCovers(t *testing.T) {
	result, err := ParseReport([]byte(reportXML))
	require.NoError(t, err)

	dropped := removeExcludedHosts(result, db.ParseExclusionList([]string{"192.168.0.0/16"}))

	assert.Zero(t, dropped)
	assert.Len(t, result.Hosts, 2)
	assert.Equal(t, HostStats{Up: 1, Down: 1, Total: 2}, result.Stats)
}

func TestRunReport_ReturnsNmapsReportUnchanged(t *testing.T) {
	var ranWith []string
	nmapexec.SetForTest(t, func(
		ctx context.Context, _ string, opts ...nmap.Option,
	) (*nmapexec.Report, []string, error) {
		scanner, err := nmap.NewScanner(append(opts, nmap.WithBinaryPath("/bin/true"))...)
		require.NoError(t, err)
		ranWith = scanner.Args()
		run, parseErr := nmapexec.Parse([]byte(reportXML))
		require.NoError(t, parseErr)
		return run, nil, nil
	})
	config := &ScanConfig{
		Targets: []string{"10.48.60.0/30"}, Exclusions: []string{"10.48.60.3/32"}, Ports: "22,80",
		ScanType: scanTypeConnect,
	}

	report, err := RunReport(context.Background(), config)

	require.NoError(t, err)
	assert.Equal(t, reportXML, string(report))
	assert.Contains(t, ranWith, "10.48.60.0/30")
	assert.Contains(t, ranWith, "--exclude", "the exclusions given are passed to nmap")
	assert.Contains(t, ranWith, "-Pn")
}

func TestRunReport_RejectsAnInvalidConfig(t *testing.T) {
	_, err := RunReport(context.Background(), &ScanConfig{ScanType: scanTypeConnect})

	require.Error(t, err)
	assert.True(t, errors.IsCode(err, errors.CodeValidation), "got %v", err)
}

func TestRunReport_NamesAPrivilegeFailure(t *testing.T) {
	installFakeNmap(t, "echo 'You requested a scan type which requires root privileges.' >&2\nexit 1\n")
	config := fakeScanConfig(scanTypeSYN, 0)

	_, err := RunReport(context.Background(), config)

	require.ErrorIs(t, err, ErrRawSocketsRequired)
	assert.Contains(t, err.Error(), "requires root privileges", "nmap's own words are kept")
}

func TestRunReport_ReportsATimeout(t *testing.T) {
	installFakeNmap(t, "exec sleep 5\n")

	_, err := RunReport(context.Background(), fakeScanConfig(scanTypeConnect, 1))

	require.Error(t, err)
	assert.True(t, errors.IsCode(err, errors.CodeTimeout), "got %v", err)
}

func TestNeedsRawSockets(t *testing.T) {
	for _, tc := range []struct {
		name   string
		config ScanConfig
		want   bool
	}{
		{"connect", ScanConfig{ScanType: scanTypeConnect, Ports: "22,80"}, false},
		{"connect drops UDP ports", ScanConfig{ScanType: scanTypeConnect, Ports: "T:22,U:53"}, false},
		{"syn", ScanConfig{ScanType: scanTypeSYN, Ports: "22"}, true},
		{"UDP ports", ScanConfig{ScanType: scanTypeSYN, Ports: "T:22,U:53"}, true},
		{"OS detection", ScanConfig{ScanType: scanTypeConnect, Ports: "22", OSDetection: true}, true},
		{"aggressive", ScanConfig{ScanType: scanTypeAggressive, Ports: "22"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ports := tc.config.Ports

			assert.Equal(t, tc.want, NeedsRawSockets(&tc.config))
			assert.Equal(t, ports, tc.config.Ports, "the config is left as it was")
		})
	}
}

func TestScanConfigExclude(t *testing.T) {
	config := &ScanConfig{
		Targets:    []string{"10.48.61.0/24", "10.48.62.5", "scanner.example"},
		Exclusions: []string{"10.48.61.9/32"},
	}

	skipped := config.Exclude(db.ParseExclusionList([]string{"10.48.62.0/24", "10.48.61.7/32"}))

	assert.Equal(t, 1, skipped)
	assert.Equal(t, []string{"10.48.61.0/24", "scanner.example"}, config.Targets,
		"a target that is excluded entirely is dropped")
	assert.ElementsMatch(t, []string{"10.48.62.0/24", "10.48.61.7/32", "10.48.61.9/32"}, config.Exclusions)
}

func TestScanConfigExclude_NothingExcluded(t *testing.T) {
	config := &ScanConfig{Targets: []string{"10.48.61.0/24"}}

	skipped := config.Exclude(nil)

	assert.Zero(t, skipped)
	assert.Equal(t, []string{"10.48.61.0/24"}, config.Targets)
	assert.Empty(t, config.Exclusions)
}
