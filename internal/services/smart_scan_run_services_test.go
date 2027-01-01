package services

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/scanning"
)

func tcpKey(port int) portKey { return portKey{port, db.ProtocolTCP} }

func TestSmartRunSummarizesServicesByUsefulness(t *testing.T) {
	webPorts := func(checks map[string]string, ports ...int) map[portKey]string {
		stored := make(map[portKey]string)
		for _, p := range ports {
			checks[fmt.Sprintf("service_match/tcp/%d", p)] = "answered|Example Object Manager httpd"
			stored[tcpKey(p)] = "http"
		}
		return stored
	}
	many := map[string]string{"greeting/tcp/22": "answered|ssh OpenSSH_9.9p1"}
	stored := webPorts(many, 8001, 8002, 8003, 8004, 8005, 8006, 8007)
	for p := 9001; p <= 9005; p++ {
		many[fmt.Sprintf("service_match/tcp/%d", p)] = "asked|No match."
	}
	silent := map[string]string{"greeting/tcp/22": "answered|ssh OpenSSH_9.9p1"}
	for p := 9001; p <= 9012; p++ {
		silent[fmt.Sprintf("service_match/tcp/%d", p)] = "answered|tcpwrapped"
	}
	for _, tt := range []struct {
		name   string
		after  runFacts
		checks map[string]string
		want   string
	}{
		{"product, page, plain name, silence",
			runFacts{products: map[portKey]runProduct{tcpKey(8006): {"Example Cluster", "Example Cluster"}},
				servicesByPort: map[portKey]string{tcpKey(111): "rpcbind", {111, db.ProtocolUDP}: "rpcbind"}},
			map[string]string{
				"greeting/tcp/22":       "answered|ssh OpenSSH_10.0p2",
				"service_match/tcp/22":  "answered|OpenSSH 10.0p2 Debian 7",
				"service_match/tcp/111": "answered|rpcbind", "service_match/udp/111": "answered|rpcbind",
				"greeting/tcp/111": "no_reply|", "service_match/tcp/3128": "answered|tcpwrapped",
				"web_page/tcp/8006": "answered|node - Example Cluster", "service_match/tcp/8006": "answered|tcpwrapped",
			},
			"OpenSSH 10.0p2 on port 22, Example Cluster on port 8006 and rpcbind on port 111. " +
				"Port 3128 did not say what it is."},
		{"same answer on several ports", runFacts{servicesByPort: stored}, many,
			"OpenSSH 9.9p1 on port 22 and a web server on 7 ports. 5 other ports did not say what they are."},
		{"many silent ports", runFacts{}, silent,
			"OpenSSH 9.9p1 on port 22. 12 other ports did not say what they are."},
		{"only silent ports", runFacts{},
			map[string]string{"service_match/tcp/1": "asked|No match.", "service_match/tcp/2": "answered|unknown"},
			"None of the 2 ports said what they are."},
		{"one silent port", runFacts{}, map[string]string{"service_match/tcp/3128": "answered|tcpwrapped"},
			"Port 3128 did not say what it is."},
		{"one web server", runFacts{}, map[string]string{"web_page/tcp/80": "answered|"}, "A web server on port 80."},
		{"one more than shown", runFacts{}, map[string]string{
			"service_match/tcp/1": "answered|a1", "service_match/tcp/2": "answered|b2",
			"service_match/tcp/3": "answered|c3", "service_match/tcp/4": "answered|d4"},
			"a1 on port 1, b2 on port 2 and c3 on port 3. 1 more service is in the check details."},
		{"two more than shown", runFacts{}, map[string]string{
			"service_match/tcp/1": "answered|a1", "service_match/tcp/2": "answered|b2",
			"service_match/tcp/5": "answered|e5",
			"service_match/tcp/3": "answered|c3", "service_match/tcp/4": "answered|d4"},
			"a1 on port 1, b2 on port 2 and c3 on port 3. 2 more services are in the check details."},
		{"known product did not answer", runFacts{products: map[portKey]runProduct{
			tcpKey(9330): {"Example Server", "Example Server 2.1"}}},
			map[string]string{"service_match/tcp/9330": "asked|No match."}, "Port 9330 did not say what it is."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			step := SmartRunStage{ID: db.StageServices}
			step.describeChecks(tt.after, tt.checks)
			assert.Equal(t, tt.want, step.Result)
		})
	}
}

func TestSmartRunWordsServiceResultsPerPort(t *testing.T) {
	for _, tt := range []struct{ check, raw, outcome, result string }{
		{runServiceMatch, "answered|tcpwrapped", runAsked, closedRunService},
		{runServiceMatch, "answered|TCPwrapped", runAsked, closedRunService},
		{runServiceMatch, "answered|unknown", runAsked, "No match."},
		{runServiceMatch, "answered|ssl/unknown", runAsked, "No match."},
		{runServiceMatch, "answered|rpcbind", runAnswered, "rpcbind"},
		{"greeting", "answered|ssh OpenSSH_10.0p2", runAnswered, "OpenSSH 10.0p2"},
		{"greeting", "answered|ssh OpenSSH_for_Windows_9.5", runAnswered, "OpenSSH for Windows 9.5"},
		{"greeting", "answered|ssh dropbear_2022.83", runAnswered, "dropbear 2022.83"},
		{"greeting", "answered|ftp 220 files ready", runAnswered, "ftp 220 files ready"},
		{"greeting", "no_reply|", runNoReply, "No reply."},
		{"web_page", "answered|", runAnswered, untitledRunPage},
		{"web_page", "answered|Media library", runAnswered, "Media library"},
	} {
		outcome, result := servicePortResult(tt.check, tt.raw)
		assert.Equal(t, tt.outcome, outcome, tt.raw)
		assert.Equal(t, tt.result, result, tt.raw)
	}
	step := SmartRunStage{ID: db.StageServices}
	step.describeChecks(runFacts{}, map[string]string{
		"service_match/tcp/22": "answered|tcpwrapped", "greeting/tcp/22": "answered|ftp 220 files ready"})
	require.Len(t, step.Checks, 2)
	assert.Equal(t, runAnswered, step.Checks[0].Outcome)
	assert.Equal(t, runAsked, step.Checks[1].Outcome)
	assert.Equal(t, "ftp on port 22.", step.Result)
}

func TestSmartRunGroupsServiceChanges(t *testing.T) {
	compare := func(before runFacts, after runFacts, checks map[string]string) (*SmartRunReport, string) {
		report := newSmartRunReport(before)
		step := report.stage(db.ScanDecision{Stage: db.StageServices})
		step.State, step.observed = db.RunDone, &after
		step.describeChecks(after, checks)
		report.compare(before, true)
		return &report, step.serviceChange(before)
	}
	http := map[portKey]string{tcpKey(8001): "http", tcpKey(8002): "http", tcpKey(8003): "http"}
	checks := map[string]string{
		"service_match/tcp/8001": "answered|Example httpd", "service_match/tcp/8002": "answered|http",
		"service_match/tcp/8003": "answered|http", "service_match/tcp/9332": "answered|tcpwrapped",
		"service_match/tcp/9333": "answered|unknown",
	}

	// ndmps is nmap's usual name for the port, so no reply gave it.
	table := runFacts{servicesByPort: map[portKey]string{tcpKey(8002): "ndmps", tcpKey(9332): "squid-http"}}
	report, change := compare(table, runFacts{servicesByPort: http}, checks)
	assert.Equal(t, []SmartRunChange{{Label: "Services", Value: "Web server on 3 ports"}}, report.Changes)
	assert.Empty(t, report.Unchanged)
	assert.Equal(t, runNew, change)

	detected := runFacts{servicesByPort: map[portKey]string{
		tcpKey(8001): "ftp", tcpKey(8002): "ndmps", tcpKey(8003): "http"},
		confirmed: map[portKey]string{tcpKey(8001): "ftp", tcpKey(8002): "http"}}
	report, change = compare(detected, runFacts{servicesByPort: http}, checks)
	assert.Equal(t, []SmartRunChange{
		{Label: "Service on port 8001/tcp", Value: "Web server", OldValue: new("ftp")}}, report.Changes)
	assert.Equal(t, []SmartRunChange{
		{Label: "Services", Value: "Web server on 2 ports", OldValue: new("Web server on 2 ports")}}, report.Unchanged)
	assert.Equal(t, runChanged, change)

	rpc := map[portKey]string{tcpKey(111): "rpcbind", {111, db.ProtocolUDP}: "rpcbind"}
	rpcChecks := map[string]string{"service_match/tcp/111": "answered|rpcbind",
		"service_match/udp/111": "answered|rpcbind"}
	report, change = compare(runFacts{}, runFacts{servicesByPort: rpc}, rpcChecks)
	assert.Equal(t, []SmartRunChange{{Label: "Service on port 111", Value: "rpcbind"}}, report.Changes)
	assert.Equal(t, runNew, change)
	_, change = compare(runFacts{servicesByPort: rpc}, runFacts{servicesByPort: rpc}, rpcChecks)
	assert.Equal(t, runSame, change)

	silent := map[string]string{"service_match/tcp/3128": "answered|tcpwrapped"}
	report, change = compare(table, runFacts{}, silent)
	assert.Empty(t, report.Changes)
	assert.Equal(t, runSame, change)
}

func TestSmartRunIgnoresStoredPlaceholderNames(t *testing.T) {
	host := &db.Host{Ports: []db.PortInfo{
		{Port: 22, Protocol: db.ProtocolTCP, State: db.PortStateOpen, Service: "ssh"},
		{Port: 3128, Protocol: db.ProtocolTCP, State: db.PortStateOpen, Service: "tcpwrapped"},
		{Port: 9000, Protocol: db.ProtocolTCP, State: db.PortStateOpen, Service: "unknown"},
	}}
	facts := snapshotRunFacts(host, identity.HostIdentity{}, db.HostName{})
	assert.Equal(t, map[portKey]string{tcpKey(22): "ssh"}, facts.servicesByPort)
	assert.Len(t, facts.ports, 3)
}

func TestSmartRunCountsPortsInWords(t *testing.T) {
	sweep := func(tcp, udp []int, tally scanning.RunPortTally) SmartRunStage {
		step := SmartRunStage{ID: db.StagePorts}
		step.TCP.Open, step.UDP.Open = tcp, udp
		step.UDP.Checked = tally.UDP
		step.describePortSweep(scanTypeSYN, tally)
		return step
	}
	one := sweep([]int{22}, []int{111}, scanning.RunPortTally{UDP: 3, UDPClosed: 1, UDPNoReply: 1})
	assert.Equal(t, "Found 1 open TCP port. 1 UDP port replied. 1 UDP port is closed. 1 UDP port did not reply.",
		one.Result)
	assert.Equal(t, runAnswered, one.Checks[0].Outcome)
	assert.Equal(t, runAnswered, one.Checks[1].Outcome)
	several := sweep([]int{22, 80}, []int{111, 123}, scanning.RunPortTally{UDP: 6, UDPClosed: 2, UDPNoReply: 2})
	assert.Equal(t, "Found 2 open TCP ports. 2 UDP ports replied. 2 UDP ports are closed. 2 UDP ports did not reply.",
		several.Result)
	none := sweep(nil, nil, scanning.RunPortTally{UDP: 1, UDPNoReply: 1})
	assert.Equal(t, "Found 0 open TCP ports. 1 UDP port did not reply.", none.Result)
	assert.Equal(t, runAsked, none.Checks[0].Outcome)
	assert.Equal(t, runNoReply, none.Checks[1].Outcome)
	closed := sweep(nil, nil, scanning.RunPortTally{Ranges: []scanning.RunPortRange{
		{Protocol: db.ProtocolTCP, State: db.PortStateClosed, First: 1, Last: 9}}})
	assert.Equal(t, runAnswered, closed.Checks[0].Outcome)
	assert.Equal(t, "1 TCP port", countOf(1, "TCP port"))
	assert.Equal(t, "0 TCP ports", countOf(0, "TCP port"))
}

func TestSmartRunSaysWhatAStageIsDoing(t *testing.T) {
	report := newSmartRunReport(runFacts{})
	sweep := report.stage(db.ScanDecision{Stage: db.StagePorts})
	sweep.TCP.Open, sweep.UDP.Open = []int{22, 9200, 9330}, []int{111}
	asked := askedPorts(&ScanStage{Stage: db.StageServices, Ports: "T:22,9200,9330,111,9331,9332,U:111"})
	assert.Equal(t, []int{22, 9200, 9330, 111, 9331, 9332}, asked)
	assert.Equal(t, "Also asks 2 ports found open in an earlier scan.", report.earlierPorts(asked))
	assert.Equal(t, "Also asks 1 port found open in an earlier scan.", report.earlierPorts([]int{22, 9331}))
	assert.Equal(t, "Asks 1 port found open in an earlier scan.", report.earlierPorts([]int{9331}))
	assert.Empty(t, report.earlierPorts([]int{22}))

	services := db.ScanDecision{Stage: db.StageServices}
	assert.Equal(t, "Asking 13 ports what runs on them. This can take a few minutes.",
		runningText(services, 13, &report))
	assert.Equal(t, "Asking 1 port what runs on it. This can take a few minutes.", runningText(services, 1, &report))
	assert.Equal(t, "Comparing network replies with known operating systems.",
		runningText(db.ScanDecision{Stage: db.StageOS}, 0, &report))
	assert.Equal(t, "Running the direct check for Roon Server.",
		runningText(db.ScanDecision{Stage: db.StageIdentify, Variant: "roon.discovery"}, 0, &report))
	for _, d := range []db.ScanDecision{
		{Stage: db.StagePorts}, {Stage: db.StageIdentity}, {Stage: db.StageIdentify, Variant: db.VariantFull}} {
		assert.NotEmpty(t, runningText(d, 0, &report), d.Stage)
	}
}

func TestSmartRunSaysWhereTheNameComesFrom(t *testing.T) {
	for source, want := range map[Source]string{
		SourceCert: ", from its certificate", SourceMDNS: ", from mDNS", SourceSNMP: ", from SNMP",
		SourceDNSZone: ", from a DNS zone", SourcePTR: ", from reverse DNS", SourceCustom: ", set by you",
		SourceManual: ", set by you", SourceHostname: ", from its stored host name", "other": "",
	} {
		facts := snapshotRunFacts(&db.Host{}, identity.HostIdentity{},
			db.HostName{DisplayName: "node.example", DisplayNameSource: string(source)})
		result, change := stepAnswer(db.StageIdentity, runFacts{}, facts)
		assert.Equal(t, "The name is node.example"+want+".", result)
		assert.Equal(t, runNew, change)
	}
	result, _ := stepAnswer(db.StageIdentity, runFacts{}, runFacts{})
	assert.Equal(t, "No name was found.", result)
}

func shownSoftware(id, label, version, source string, port int) identity.SoftwareAnswer {
	answer := identity.SoftwareAnswer{Answer: identity.Answer{
		State:    identity.AnswerReported,
		Shown:    &identity.Shown{State: "reported", Label: label, Target: &identity.ShownTarget{ProductID: &id}},
		Scope:    identity.EndpointScope(identity.Endpoint{Transport: db.ProtocolTCP, Port: port}),
		Evidence: &identity.AnswerEvidence{Source: source, ObservedAt: time.Now()},
	}}
	if version != "" {
		answer.Version = &version
	}
	return answer
}

func TestSmartRunBestAnswerNamesDeviceAndMainProduct(t *testing.T) {
	maker := &identity.Shown{State: "description", Source: "adapter", Label: "Example Boards"}
	linux := identity.OSAnswer{Answer: identity.Answer{Shown: &identity.Shown{Label: "Linux"}}}
	ssh := shownSoftware("openssh", "OpenSSH", "10.0p2", "banner", 22)
	cluster := shownSoftware("example-cluster", "Example Cluster", "", "http_title", 8006)
	roon := shownSoftware("roon-server", "Roon Server", "2.1", "roon.discovery", 9330)
	title := `[{"source":"http_title","detail":"Example Cluster"},{"source":"port","detail":"8006/tcp"}]`
	for _, tt := range []struct {
		name, role, clues string
		hardware          *identity.Shown
		software          []identity.SoftwareAnswer
		want              string
	}{
		{"adapter maker is no device", "hypervisor", title, maker, []identity.SoftwareAnswer{ssh, cluster},
			"Hypervisor running Linux with Example Cluster"},
		{"suggested model is no device", "server", "[]", &identity.Shown{State: "suggested", Label: "Model S"}, nil,
			"Server running Linux"},
		{"reported model", "server", "[]", &identity.Shown{State: "reported", Label: "Model R"}, nil,
			"Model R running Linux"},
		{"accepted model", "server", "[]", &identity.Shown{State: "accepted", Label: "Model A"}, nil,
			"Model A running Linux"},
		{"product check", "server", "[]", nil, []identity.SoftwareAnswer{ssh, roon},
			"Server running Linux with Roon Server 2.1"},
		{"none stands out", "server", "[]", nil, []identity.SoftwareAnswer{ssh, cluster}, "Server running Linux"},
		{"only one", "server", "[]", nil, []identity.SoftwareAnswer{ssh}, "Server running Linux with OpenSSH 10.0p2"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			host := &db.Host{DeviceType: &tt.role, DeviceTypeEvidence: db.JSONB(tt.clues)}
			answer := identity.HostIdentity{OS: linux, Software: tt.software}
			answer.Hardware.Shown = tt.hardware
			facts := snapshotRunFacts(host, answer, db.HostName{})
			assert.Equal(t, tt.want, facts.bestAnswer())
		})
	}
	older := shownSoftware("roon-server", "Roon Server", "", "port", 9332)
	facts := snapshotRunFacts(&db.Host{}, identity.HostIdentity{
		Software: []identity.SoftwareAnswer{older, roon, ssh}}, db.HostName{})
	assert.Equal(t, "Unidentified device with Roon Server 2.1", facts.bestAnswer())
	assert.Equal(t, runProduct{"Roon Server", "Roon Server 2.1"}, facts.products[tcpKey(9330)])
	assert.Equal(t, []string{"OpenSSH 10.0p2", "Roon Server 2.1"}, facts.software)
}

func TestSmartRunNamesKnownDeviceClues(t *testing.T) {
	host := &db.Host{DeviceTypeEvidence: db.JSONB(`[{"source":"port_category","detail":"database"},
		{"source":"os_guess","detail":"Linux 5"},{"source":"made_up","detail":"container"}]`)}
	facts := snapshotRunFacts(host, identity.HostIdentity{OS: identity.OSAnswer{Answer: identity.Answer{
		Shown: &identity.Shown{Label: "Linux", Family: new("Linux")}}}}, db.HostName{})
	assert.Equal(t, "The strongest clue was the kind of service found: database.", facts.roleEvidence)
	step := SmartRunStage{ID: db.StageIdentify}
	step.describeChecks(facts, nil)
	require.Len(t, step.Checks, 2)
	for i, want := range [][2]string{{"Kind of service found", "database"}, {"Operating system family", "Linux"}} {
		assert.Equal(t, want[0], step.Checks[i].Name)
		assert.Equal(t, want[1], step.Checks[i].Result)
		assert.Equal(t, runKnown, step.Checks[i].Outcome)
		assert.Empty(t, step.Checks[i].Reason)
	}
	hidden := snapshotRunFacts(&db.Host{DeviceTypeEvidence: db.JSONB(`[{"source":"made_up","detail":"x"}]`)},
		identity.HostIdentity{}, db.HostName{})
	assert.Empty(t, hidden.roleEvidence)
	empty := SmartRunStage{ID: db.StageIdentify}
	empty.describeChecks(hidden, nil)
	require.Len(t, empty.Checks, 1)
	assert.Equal(t, runNotAsked, empty.Checks[0].Outcome)
	assert.NotEmpty(t, clueNames[devicetype.EvidenceVendor])
}

func TestSmartRunJoinsPortsWithTheSameChange(t *testing.T) {
	udp := func(port int) portKey { return portKey{port, db.ProtocolUDP} }
	before := runFacts{
		ports:      []portKey{tcpKey(22), tcpKey(111), tcpKey(3128), tcpKey(8006), udp(111), tcpKey(25), tcpKey(445)},
		portStates: map[portKey]string{tcpKey(80): db.PortStateClosed, tcpKey(81): db.PortStateClosed},
	}
	report := newSmartRunReport(before)
	stage := report.stage(db.ScanDecision{Stage: db.StagePorts})
	stage.State = db.RunDone
	stage.TCP.Open, stage.UDP.Open = []int{22, 80, 81, 111, 3128, 8006, 9330, 9331}, []int{111, 123}
	stage.scanned = []scanning.RunPortRange{
		{Protocol: db.ProtocolTCP, State: db.PortStateClosed, First: 25, Last: 25},
		{Protocol: db.ProtocolTCP, State: db.PortStateClosed, First: 445, Last: 445},
	}
	report.compare(before, true)
	assert.Equal(t, []SmartRunChange{
		{Label: "Ports", Value: "22, 111, 3128 and 8006/tcp open", OldValue: new("22, 111, 3128 and 8006/tcp open")},
		{Label: "Ports", Value: "111/udp open", OldValue: new("111/udp open")},
	}, report.Unchanged)
	assert.Equal(t, []SmartRunChange{
		{Label: "Ports", Value: "25 and 445/tcp closed", OldValue: new("25 and 445/tcp open")},
		{Label: "Ports", Value: "80 and 81/tcp open", OldValue: new("80 and 81/tcp closed")},
		{Label: "Ports", Value: "123/udp open"},
		{Label: "Ports", Value: "9330 and 9331/tcp open"},
	}, report.Changes)
}

func TestSmartRunTakesProductsFromThisRun(t *testing.T) {
	stored := map[portKey]runProduct{tcpKey(22): {"OpenSSH", "OpenSSH 9.2"}}
	for _, tt := range []struct {
		name   string
		checks map[string]string
		want   string
	}{
		{"another service answered", map[string]string{"greeting/tcp/22": "answered|ftp 220 files ready"},
			"ftp on port 22."},
		{"another product answered", map[string]string{"greeting/tcp/22": "answered|ssh dropbear_2022.83"},
			"dropbear 2022.83 on port 22."},
		{"another match", map[string]string{"service_match/tcp/22": "answered|Example SSH 3"},
			"Example SSH 3 on port 22."},
		{"another version", map[string]string{"service_match/tcp/22": "answered|OpenSSH 10.0p2"},
			"OpenSSH 10.0p2 on port 22."},
		{"the same product adds its version", map[string]string{"service_match/tcp/22": "answered|OpenSSH"},
			"OpenSSH 9.2 on port 22."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			step := SmartRunStage{ID: db.StageServices}
			step.describeChecks(runFacts{products: stored}, tt.checks)
			assert.Equal(t, tt.want, step.Result)
		})
	}
	assert.False(t, runProduct{"SSH", "SSH 1"}.supportedBy("OpenSSH 9.2"))
	assert.False(t, runProduct{}.supportedBy("OpenSSH 9.2"))
}

func TestSmartRunComparesConfirmedServicesBeforeWordingThem(t *testing.T) {
	for _, tt := range []struct {
		name              string
		stored, confirmed map[portKey]string
		after             runFacts
		checks            map[string]string
		changed, same     []SmartRunChange
		change            string
	}{
		{"a guessed name hides no change",
			map[portKey]string{tcpKey(22): "ssh"}, map[portKey]string{tcpKey(22): "ftp"}, runFacts{},
			map[string]string{"greeting/tcp/22": "answered|ssh OpenSSH_9.2"},
			[]SmartRunChange{{Label: "Service on port 22/tcp", Value: "ssh", OldValue: new("ftp")}}, nil, runChanged},
		{"TLS gone on one of three web servers",
			nil, map[portKey]string{tcpKey(443): "https", tcpKey(444): "https", tcpKey(80): "http"},
			runFacts{confirmed: map[portKey]string{tcpKey(443): "http", tcpKey(444): "https", tcpKey(80): "http"}},
			map[string]string{"web_page/tcp/443": "answered|", "web_page/tcp/444": "answered|",
				"web_page/tcp/80": "answered|"},
			[]SmartRunChange{{Label: "Service on port 443/tcp", Value: "Web server (HTTP)",
				OldValue: new("Web server (HTTPS)")}},
			[]SmartRunChange{{Label: "Services", Value: "Web server on 2 ports",
				OldValue: new("Web server on 2 ports")}},
			runChanged},
		{"a guessed name does not hide a confirmed one",
			map[portKey]string{tcpKey(8080): "http-proxy"}, map[portKey]string{tcpKey(8080): "http"}, runFacts{},
			map[string]string{"web_page/tcp/8080": "answered|"}, nil,
			[]SmartRunChange{{Label: "Service on port 8080/tcp", Value: "Web server",
				OldValue: new("Web server")}}, runSame},
	} {
		t.Run(tt.name, func(t *testing.T) {
			before := runFacts{servicesByPort: tt.stored, confirmed: tt.confirmed}
			report := newSmartRunReport(before)
			step := report.stage(db.ScanDecision{Stage: db.StageServices})
			step.State, step.observed = db.RunDone, &tt.after
			step.describeChecks(tt.after, tt.checks)
			report.compare(before, true)
			assert.ElementsMatch(t, tt.changed, report.Changes)
			assert.ElementsMatch(t, tt.same, report.Unchanged)
			assert.Equal(t, tt.change, step.serviceChange(before))
		})
	}
}
