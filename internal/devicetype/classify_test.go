package devicetype

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/oui"
)

func tcp(n int) Port                 { return Port{Number: n, Protocol: "tcp"} }
func udp(n int) Port                 { return Port{Number: n, Protocol: "udp"} }
func cat(n int, c string) Port       { return Port{Number: n, Protocol: "tcp", Category: c} }
func pc(n int, proto, c string) Port { return Port{Number: n, Protocol: proto, Category: c} }
func ports(p ...Port) []Port         { return p }
func names(n ...string) []string     { return n }

// macOSOrIOS is an nmap match that cannot tell macOS from iOS; its first
// osclass is iOS (a phone), which older scans stored as the only class.
const macOSOrIOS = "Apple macOS 10.13 (High Sierra) - 10.15 (Catalina) or iOS 11.0 - 13.4 " +
	"(Darwin 17.0.0 - 19.6.0)"

// exact marks the OS match in s as exact: accuracy 100, with the open and
// closed TCP port nmap needs (port 80 has no rule, so it adds no points).
func exact(s Signals) Signals {
	s.OSAccuracy = 100
	s.OSPortEvidence = OSPortsOpenAndClosed
	s.OpenPorts = append(s.OpenPorts, tcp(80))
	return s
}

func TestClassify_EachType(t *testing.T) {
	tests := []struct {
		name string
		in   Signals
		want Type
	}{
		// Network infrastructure.
		{"router: RouterOS from nmap", exact(Signals{OSFamily: "Embedded", OSName: "MikroTik RouterOS 6.X"}), Router},
		{"router: winbox port", Signals{OpenPorts: ports(tcp(8291), tcp(22))}, Router},
		{"router: SNMP sysObjectID MikroTik", Signals{SNMPSysObjectID: ".1.3.6.1.4.1.14988.1"}, Router},
		{"router: hostname fritz.box", Signals{Hostnames: names("fritz.box")}, Router},
		{"router: OpenWrt banner", Signals{Banners: []string{"LuCI on OpenWrt 23.05"}}, Router},
		{"switch: Catalyst sysDescr", Signals{SNMPSysDescr: "Cisco IOS Software, Catalyst 2960 Software"}, Switch},
		{"switch: hostname with vendor", Signals{Hostnames: names("core-sw01"), Vendor: "Netgear"}, Switch},
		{
			"switch: ProCurve",
			Signals{SNMPSysDescr: "HP J9773A 2530-24G-PoEP Switch, revision YA.16.10, ProCurve"},
			Switch,
		},
		{
			"access point: Ubiquiti + uap hostname",
			Signals{Vendor: "Ubiquiti Inc", Hostnames: names("uap-lr-office")},
			AccessPoint,
		},
		{"access point: Ruckus OID", Signals{SNMPSysObjectID: "1.3.6.1.4.1.25053.3.1.4"}, AccessPoint},
		{"access point: Aironet sysDescr", Signals{SNMPSysDescr: "Cisco Aironet 1850 Series"}, AccessPoint},
		{"firewall: pfSense OS", exact(Signals{OSFamily: "BSD", OSName: "pfSense 2.7"}), Firewall},
		{"firewall: Fortinet vendor", Signals{Vendor: "Fortinet, Inc."}, Firewall},
		{"firewall: Palo Alto OID", Signals{SNMPSysObjectID: "1.3.6.1.4.1.25461.2.3.40"}, Firewall},

		// Computers.
		{
			"server: Linux with database and ssh",
			Signals{OSFamily: "Linux", OpenPorts: ports(tcp(22), cat(5432, "database"))},
			Server,
		},
		{
			"server: Windows Server",
			exact(Signals{OSFamily: "Windows", OSName: "Microsoft Windows Server 2019"}),
			Server,
		},
		{
			"server: domain controller ports",
			Signals{OpenPorts: ports(tcp(88), tcp(389), tcp(445))},
			Server,
		},
		{
			"server: hostname db01 on Linux",
			exact(Signals{OSFamily: "Linux", OSName: "Linux 5.15", Hostnames: names("db01.corp.lan")}),
			Server,
		},
		{
			"workstation: Windows 10 with RDP",
			exact(Signals{
				OSFamily: "Windows", OSName: "Microsoft Windows 10 1809", OpenPorts: ports(tcp(3389), tcp(445)),
			}),
			Workstation,
		},
		{"workstation: DESKTOP- hostname", Signals{Hostnames: names("DESKTOP-4F2K9QZ")}, Workstation},
		{"workstation: iMac hostname", Signals{Hostnames: names("Annas-iMac.local")}, Workstation},
		{"workstation: default Mac hostname", Signals{Hostnames: names("Mac")}, Workstation},
		{"workstation: possessive Mac hostname", Signals{Hostnames: names("Annas-Mac.local")}, Workstation},
		{"workstation: duplicate Mac hostname", Signals{Hostnames: names("Mac-2")}, Workstation},
		{
			// Older scans stored the first class (iOS phone), splitting
			// the guess between workstation and phone. The hostname decides.
			"workstation: Mac hostname with macOS-or-iOS guess and AirPlay",
			Signals{
				OSFamily:       "iOS",
				OSName:         macOSOrIOS,
				OSAccuracy:     94,
				OSDeviceClass:  "phone",
				OSPortEvidence: OSPortsOpenAndClosed,
				OpenPorts:      ports(tcp(5000), tcp(7000), udp(5353)),
				Hostnames:      names("Mac"),
			},
			Workstation,
		},
		{
			"workstation: macOS",
			exact(Signals{OSFamily: "macOS", OSName: "Apple macOS 13", Vendor: "Apple, Inc."}),
			Workstation,
		},
		{
			"laptop: MacBook mDNS name",
			Signals{Hostnames: names("Johns-MacBook-Pro.local"), Vendor: "Apple, Inc."},
			Laptop,
		},
		{"laptop: LAPTOP- hostname", Signals{Hostnames: names("LAPTOP-8H3J2K")}, Laptop},
		{"hypervisor: ESXi", Signals{OSName: "VMware ESXi 7.0.3", OpenPorts: ports(tcp(443), tcp(902))}, Hypervisor},
		{"hypervisor: Proxmox web port", Signals{OSFamily: "Linux", OpenPorts: ports(tcp(22), tcp(8006))}, Hypervisor},
		{"hypervisor: pve hostname", Signals{Hostnames: names("pve01")}, Hypervisor},
		{"nas: Synology vendor", Signals{Vendor: "Synology Incorporated"}, NAS},
		{"nas: DS hostname + iSCSI", Signals{Hostnames: names("ds920"), OpenPorts: ports(tcp(3260))}, NAS},
		{"nas: TrueNAS banner", Signals{Banners: []string{"TrueNAS SCALE web interface"}}, NAS},
		{"nas: HTTP banner with page title", Signals{Banners: []string{"HTTP 200 http - Synology DiskStation"}}, NAS},
		{"nas: QNAP OID", Signals{SNMPSysObjectID: "1.3.6.1.4.1.24681.1"}, NAS},

		// Peripherals and personal devices.
		{"printer: jetdirect + ipp", Signals{OpenPorts: ports(tcp(9100), tcp(631))}, Printer},
		{"printer: HP vendor + 9100", Signals{Vendor: "HP Inc.", OpenPorts: ports(tcp(80), tcp(9100))}, Printer},
		{"printer: Brother hostname", Signals{Hostnames: names("BRW008092005305")}, Printer},
		{"printer: mDNS ipp", Signals{MDNSServices: []string{"_ipp._tcp.local."}}, Printer},
		{"printer: HP printer OID beats generic HP", Signals{SNMPSysObjectID: "1.3.6.1.4.1.11.2.3.9.1"}, Printer},
		{
			"printer: LaserJet OS name",
			exact(Signals{OSFamily: "Embedded", OSName: "HP LaserJet M402 printer"}),
			Printer,
		},
		{"camera: Hikvision vendor", Signals{Vendor: "Hangzhou Hikvision Digital Technology Co.,Ltd."}, Camera},
		{"camera: rtsp + cam hostname", Signals{OpenPorts: ports(tcp(554)), Hostnames: names("cam-garage")}, Camera},
		{"camera: Dahua port", Signals{OpenPorts: ports(tcp(37777), tcp(80))}, Camera},
		{"camera: mDNS axis-video", Signals{MDNSServices: []string{"_axis-video._tcp"}}, Camera},
		{"phone: iPhone hostname", Signals{Hostnames: names("Annas-iPhone"), Vendor: "Apple, Inc."}, Phone},
		{
			"phone: Apple lockdownd port + Apple vendor",
			Signals{Vendor: "Apple, Inc.", OpenPorts: ports(tcp(62078))},
			Phone,
		},
		{"phone: Android OS", Signals{OSFamily: "Android", OSName: "Android 13", Vendor: "OnePlus Technology"}, Phone},
		{
			"phone: Apple iOS family",
			exact(Signals{OSFamily: "iOS", OSName: "Apple iOS 16", Vendor: "Apple, Inc."}),
			Phone,
		},
		{"tablet: iPad hostname", Signals{Hostnames: names("Kids-iPad")}, Tablet},
		{"tablet: iPadOS", exact(Signals{OSFamily: "iOS", OSName: "Apple iPadOS 17"}), Tablet},
		{"tv_media: Chromecast mDNS", Signals{MDNSServices: []string{"_googlecast._tcp"}}, TVMedia},
		{"tv_media: Roku port", Signals{OpenPorts: ports(tcp(8060))}, TVMedia},
		{"tv_media: Sonos vendor", Signals{Vendor: "Sonos, Inc."}, TVMedia},
		{"tv_media: Apple TV", Signals{OSName: "Apple tvOS 17", Hostnames: names("Living-Room-Apple-TV")}, TVMedia},

		// Embedded and special purpose.
		{"iot: Espressif vendor", Signals{Vendor: "Espressif Inc."}, IoT},
		{"iot: ESP hostname", Signals{Hostnames: names("ESP_1A2B3C"), Vendor: "Espressif Inc."}, IoT},
		{
			"iot: APC UPS card",
			Signals{
				SNMPSysDescr:    "APC Web/SNMP Management Card (MB:v4.1.0 PF:v6.4.6)",
				SNMPSysObjectID: "1.3.6.1.4.1.318.1.3.27",
			},
			IoT,
		},
		{"iot: CoAP", exact(Signals{OpenPorts: ports(udp(5683)), OSFamily: "Embedded", OSName: "Contiki OS"}), IoT},
		{"smart_home: Home Assistant", Signals{OSFamily: "Linux", OpenPorts: ports(tcp(8123))}, SmartHome},
		{"smart_home: HomeKit mDNS", Signals{MDNSServices: []string{"_hap._tcp"}}, SmartHome},
		{
			"smart_home: Shelly",
			Signals{Vendor: "Allterco Robotics", Hostnames: names("shellyplus1pm-a8032ab12345")},
			SmartHome,
		},
		{"smart_home: Hue vendor", Signals{Vendor: "Signify Netherlands B.V."}, SmartHome},
		{"game_console: Nintendo vendor", Signals{Vendor: "Nintendo Co.,Ltd"}, GameConsole},
		{"game_console: Xbox hostname", Signals{Hostnames: names("XboxOne")}, GameConsole},
		{"game_console: PlayStation OS", exact(Signals{OSName: "Sony PlayStation 4"}), GameConsole},
		{"game_console: Nintendo Switch beats switch", Signals{Hostnames: names("nintendo-switch")}, GameConsole},
		{"voip: Yealink vendor", Signals{Vendor: "Yealink(Xiamen) Network Technology Co.,Ltd."}, VoIP},
		{
			"voip: SIP port + phone hostname",
			Signals{OpenPorts: ports(udp(5060)), Hostnames: names("phone-reception")},
			VoIP,
		},
		{
			"voip: Asterisk banner + SIP",
			Signals{Banners: []string{"Asterisk PBX 18.0"}, OpenPorts: ports(udp(5060))},
			VoIP,
		},

		// Unknown.
		{"unknown: no signals", Signals{}, Unknown},
		{"unknown: bare Linux", Signals{OSFamily: "Linux", OSName: "Linux 5.3 - 5.4"}, Unknown},
		{"unknown: Linux with ssh only", Signals{OSFamily: "Linux", OpenPorts: ports(tcp(22))}, Unknown},
		{"unknown: Apple vendor alone", Signals{Vendor: "Apple, Inc."}, Unknown},
		{"unknown: web only", Signals{OpenPorts: ports(tcp(80), tcp(443))}, Unknown},
		{
			// Seen live: Linux hosts whose only open port is node_exporter.
			"unknown: Linux with node_exporter on 9100",
			Signals{OSFamily: "Linux", OSName: "Linux 5.3 - 5.4", OpenPorts: ports(cat(9100, "monitoring"))},
			Unknown,
		},
		// Server software says nothing about the device that it runs on.
		{"unknown: Roon hostname", Signals{Hostnames: names("roon")}, Unknown},
		{"unknown: Plex hostname", Signals{Hostnames: names("plex")}, Unknown},
		{"unknown: Roon banner", Signals{Banners: []string{"RoonServer", "Roon Labs"}}, Unknown},
		{"nas: named after Roon", Signals{Vendor: "Synology Incorporated", Hostnames: names("roon")}, NAS},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Classify(tt.in)
			assert.Equal(t, tt.want, got.Type, "scores: %v", got.Scores)
			if tt.want == Unknown {
				assert.Zero(t, got.Confidence)
			} else {
				assert.GreaterOrEqual(t, got.Confidence, Threshold)
				assert.LessOrEqual(t, got.Confidence, maxConfidence)
			}
		})
	}
}

// Every type except Unknown must be reachable from at least one case above;
// this guards against adding a type without rules.
func TestClassify_EveryTypeHasRules(t *testing.T) {
	reachable := map[Type]bool{}
	for _, prefix := range rules.Guest.GuestPrefixes {
		reachable[Classify(Signals{MAC: prefix + ":00:53:01"}).Type] = true
	}
	for _, role := range []string{"cluster_address", "service_address"} {
		reachable[Classify(Signals{KubernetesRole: role}).Type] = true
	}
	collect := func(w weights) {
		for k := range w {
			reachable[k] = true
		}
	}
	for _, r := range rules.Vendor {
		collect(r.Add)
	}
	for _, r := range rules.Text {
		collect(r.Add)
	}
	for _, w := range rules.Port {
		collect(w)
	}
	for _, r := range rules.Hostname {
		collect(r.Add)
	}
	for _, typ := range All() {
		if typ == Unknown {
			continue
		}
		assert.True(t, reachable[typ], "no rule scores %s", typ)
	}
}

func TestClassify_CiscoIOSIsNotApple(t *testing.T) {
	got := Classify(exact(Signals{OSFamily: "IOS", OSName: "Cisco IOS 15.X"}))
	assert.Zero(t, got.Scores[Phone], "Cisco IOS must not score as an Apple phone")
	assert.Positive(t, got.Scores[Router])
}

func TestClassify_ConfidenceCapped(t *testing.T) {
	got := Classify(Signals{
		Vendor:          "Synology Incorporated",
		SNMPSysObjectID: "1.3.6.1.4.1.6574.1",
		SNMPSysDescr:    "Linux DiskStation 4.4.180+",
		Hostnames:       names("diskstation"),
		OpenPorts:       ports(tcp(5000), tcp(3260), cat(2049, "storage")),
	})
	assert.Equal(t, NAS, got.Type)
	assert.Equal(t, maxConfidence, got.Confidence)
}

func TestClassify_BannersWeighLess(t *testing.T) {
	fromOS := Classify(exact(Signals{OSName: "pfSense"}))
	fromBanner := Classify(Signals{Banners: []string{"pfSense"}})
	assert.Greater(t, fromOS.Scores[Firewall], fromBanner.Scores[Firewall])
}

func TestClassify_SignalsCountOnce(t *testing.T) {
	once := Classify(Signals{OpenPorts: ports(tcp(9100))})
	twice := Classify(Signals{OpenPorts: ports(tcp(9100), tcp(9100), cat(631, "printing"), cat(515, "printing"))})
	// Port 9100 twice counts once. The printing category adds nothing: both
	// of its ports have a printer rule at least as strong (#1416).
	assert.Equal(t, once.Scores[Printer]+rules.Port["631/tcp"][Printer]+rules.Port["515/tcp"][Printer],
		twice.Scores[Printer])

	multi := Classify(Signals{Hostnames: names("printer-1", "printer-1.lan", "PRINTER-1.local")})
	assert.Equal(t, 45, multi.Scores[Printer], "a hostname rule fires once across names")
}

func TestClassify_CategoryNormalisation(t *testing.T) {
	for _, c := range []string{"smart-home", "Smart Home", "smart_home"} {
		got := Classify(Signals{OpenPorts: ports(cat(12345, c))})
		assert.Equal(t, rules.Category["smart_home"][SmartHome], got.Scores[SmartHome], c)
	}
	got := Classify(Signals{OpenPorts: ports(cat(12345, "something-new"))})
	assert.Empty(t, got.Scores, "unknown categories are ignored")
}

func TestClassify_TieBreakFollowsOrder(t *testing.T) {
	// Both NAS and Server reach 50; NAS is listed first in all.
	got := pick(&tally{scores: scores{Server: 50, NAS: 50}, evidence: map[Type][]Evidence{}})
	assert.Equal(t, NAS, got.Type)
	assert.Equal(t, 50, got.Confidence)
}

func TestClassify_HostnameMatchesHostLabelOnly(t *testing.T) {
	tests := []struct {
		name string
		host string
		want Type
	}{
		// The DNS suffix of a home router must not make every host a router.
		{"fritz.box suffix alone", "kitchen-speaker.fritz.box", Unknown},
		{"phone behind fritz.box", "android-1234.fritz.box", Phone},
		{"domain label gw", "nas01.gw.example.com", NAS},
		{"router's own name still counts", "fritz.box", Router},
		{"free-text custom name keeps all words", "Living room TV", TVMedia},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Classify(Signals{Hostnames: names(tt.host)})
			assert.Equal(t, tt.want, got.Type, "scores: %v", got.Scores)
		})
	}
}

func TestClassify_HostnameBoundaries(t *testing.T) {
	assert.Zero(t, Classify(Signals{Hostnames: names("answer")}).Scores[Switch], "sw inside a word")
	assert.Zero(t, Classify(Signals{Hostnames: names("annas-iphone")}).Scores[VoIP], "phone inside iphone")
	assert.Zero(t, Classify(Signals{Hostnames: names("campaign")}).Scores[Camera], "cam inside a word")
	assert.Positive(t, Classify(Signals{Hostnames: names("cam01")}).Scores[Camera])
	assert.Zero(t, Classify(Signals{Hostnames: names("smartphone")}).Scores[Energy], "sma inside a word")
	assert.Zero(t, Classify(Signals{Hostnames: names("proven-01")}).Scores[Appliance], "oven inside a word")
	assert.Zero(t, Classify(Signals{Hostnames: names("pulseaudio")}).Scores[Energy], "pulse needs a MAC")
	assert.Zero(t, Classify(Signals{Hostnames: names("milling-01")}).Scores[Climate], "mill inside a word")
	assert.Zero(t, Classify(Signals{Hostnames: names("machine01")}).Scores[Workstation], "mac inside a word")
	assert.Zero(t, Classify(Signals{Hostnames: names("emacs-build")}).Scores[Workstation], "mac inside a word")
	assert.Zero(t, Classify(Signals{Hostnames: names("Johns-MacBook-Pro")}).Scores[Workstation], "MacBook is a laptop")
	assert.Equal(t, 45, Classify(Signals{Hostnames: names("Annas-Mac-mini")}).Scores[Workstation],
		"Mac and Mac mini count once")
	assert.Zero(t, Classify(Signals{Hostnames: names("mac-0a1b2c")}).Scores[Workstation], "name from a MAC address")
	assert.Zero(t, Classify(Signals{Hostnames: names("MAC filter AP")}).Scores[Workstation], "MAC in free text")
}

// The AirPlay receiver of a Mac opens the same ports as a media device, so a
// Mac with no OS match was tv_media unless its name said otherwise (#2028).
func TestClassify_ShortMacBookNames(t *testing.T) {
	airPlay := ports(cat(7000, "media"), cat(5000, "media"), tcp(49152))
	tests := []struct {
		name  string
		hosts []string
		want  Type
	}{
		{"no name", nil, TVMedia},
		{"MacBook Pro", names("office-MBP"), Laptop},
		{"MacBook Air", names("lab-MBA"), Laptop},
		{"lower case in a DNS name", names("office-mbp.example.com"), Laptop},
		{"first word", names("MBA-lab"), Laptop},
		{"word in free text", names("Office MBP"), Laptop},
		{"underscore", names("lab_mba"), Laptop},
		{"screen size", names("office-MBP16"), Laptop},
		{"duplicate name", names("lab-MBA-2"), Laptop},
		{"domain only", names("speaker.mbp.example.com"), TVMedia},
		{"start of a word", names("mbarrier"), TVMedia},
		{"end of a word", names("thumba"), TVMedia},
		{"inside a word", names("bombay"), TVMedia},
		{"beside another letter", names("åmba"), TVMedia},
		{"in a serial number", names("speaker-7MBP3K2"), TVMedia},
		{"Apple TV", names("lab-AppleTV"), TVMedia},
		{"television", names("office-tv"), TVMedia},
		{"AV receiver", names("Denon-AVC-X4800H"), TVMedia},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Classify(Signals{OpenPorts: airPlay, Hostnames: tt.hosts})
			assert.Equal(t, tt.want, got.Type, "scores: %v", got.Scores)
			assert.GreaterOrEqual(t, got.Scores[TVMedia], 50, "the AirPlay ports keep their points")
			if tt.want != Laptop {
				assert.Zero(t, got.Scores[Laptop])
				return
			}
			assert.Equal(t, 55, got.Confidence)
			want := []Evidence{{Source: EvidenceHostname, Detail: hostLabel(tt.hosts[0]), Points: 55}}
			assert.Equal(t, want, got.Evidence)
		})
	}

	assert.Equal(t, 55, Classify(Signals{Hostnames: names("office-MBP", "Office-MacBook-Pro")}).Scores[Laptop],
		"the short and the long name count once")
	assert.Equal(t, Workstation, Classify(Signals{Hostnames: names("DESKTOP-7MBP3K2")}).Type)
	assert.Equal(t, TVMedia, Classify(Signals{OpenPorts: airPlay, MDNSModel: "AppleTV11,1"}).Type)
}

func TestValid(t *testing.T) {
	for _, typ := range All() {
		assert.True(t, Valid(string(typ)), typ)
	}
	assert.False(t, Valid(""))
	assert.False(t, Valid("Router"))
	assert.False(t, Valid("toaster"))
}

func TestAll_ReturnsCopy(t *testing.T) {
	a := All()
	require.Len(t, a, 26)
	assert.Equal(t, Unknown, a[len(a)-1])
	a[0] = "mutated"
	assert.Equal(t, Printer, All()[0])
}

func TestShouldApply_ManualOverride(t *testing.T) {
	tests := []struct {
		source string
		want   bool
	}{
		{"", true},                     // never classified
		{string(SourceInferred), true}, // re-inference replaces inference
		{string(SourceManual), false},  // a user's choice is never overwritten
		{string(SourceConfirmed), false},
	}
	for _, tt := range tests {
		t.Run("source="+tt.source, func(t *testing.T) {
			assert.Equal(t, tt.want, ShouldApply(tt.source))
		})
	}
}

// closedTCP is the closed-port evidence nmap needs for a reliable OS match.
const closedTCP = true

func TestOSWeight(t *testing.T) {
	open := ports(tcp(80))
	recorded := func(e OSPortEvidence, acc int, p ...Port) Signals {
		return Signals{OSAccuracy: acc, OSPortEvidence: e, OpenPorts: p}
	}
	tests := []struct {
		name    string
		in      Signals
		wantPct int
		wantMax int
	}{
		// Recorded at scan time.
		{"exact, recorded open and closed", recorded(OSPortsOpenAndClosed, 100, open...), 100, noOSCap},
		{"fuzzy guess scaled and capped", recorded(OSPortsOpenAndClosed, 85, open...), 85, fuzzyOSCap},
		{"unknown accuracy is capped", recorded(OSPortsOpenAndClosed, 0, open...), 100, fuzzyOSCap},
		{"recorded as missing", recorded(OSPortsMissing, 100, open...), 25, unreliableOSCap},
		// Not recorded (scanned before it was stored): inferred from ports.
		{"legacy: open and closed stored", Signals{OSAccuracy: 100, OpenPorts: open, HasClosedPort: closedTCP},
			100, noOSCap},
		{"legacy: no open port", Signals{OSAccuracy: 100, HasClosedPort: closedTCP}, 25, unreliableOSCap},
		{"legacy: only a udp port open", Signals{OSAccuracy: 100, OpenPorts: ports(udp(53)), HasClosedPort: closedTCP},
			25, unreliableOSCap},
		{"legacy: open port, closed ones maybe folded away", Signals{OSAccuracy: 96, OpenPorts: open}, 96, fuzzyOSCap},
		{"legacy: exact match, undetermined ports", Signals{OSAccuracy: 100, OpenPorts: open}, 100, fuzzyOSCap},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pct, maxPoints := osWeight(tt.in)
			assert.Equal(t, tt.wantPct, pct)
			assert.Equal(t, tt.wantMax, maxPoints)
		})
	}
}

func TestClassify_FamilyIsNotScoredAsText(t *testing.T) {
	got := Classify(exact(Signals{OSFamily: "Embedded", OSName: "Crestron XPanel control system"}))
	assert.Zero(t, got.Scores[IoT], "the normalized family Embedded must not add IoT points")
}

func TestClassify_IPadFromOSName(t *testing.T) {
	got := Classify(exact(Signals{OSFamily: "iOS", OSName: "Apple iPadOS 17"}))
	assert.Equal(t, Tablet, got.Type)
	phone := Classify(exact(Signals{OSFamily: "iOS", OSName: "Apple iOS 17"}))
	assert.Greater(t, phone.Scores[Phone], phone.Scores[Tablet])
}

// TestClassify_FuzzyOSGuesses replays hosts from the live test instance
// (#1383) whose types came from a fuzzy nmap OS guess alone.
func TestClassify_FuzzyOSGuesses(t *testing.T) {
	garmin := Signals{OSFamily: "Embedded", OSName: "Garmin Virb Elite action camera", OSDeviceClass: "specialized"}
	withPorts := func(s Signals, acc int, closed bool, open ...Port) Signals {
		s.OSAccuracy, s.HasClosedPort, s.OpenPorts = acc, closed, open
		return s
	}
	named := func(s Signals, n ...string) Signals {
		s.Hostnames = n
		return s
	}
	openwrt := Signals{OSFamily: "Linux", OSName: "OpenWrt Kamikaze 7.09 (Linux 2.6.22)"}
	oracleVM := Signals{OSFamily: "Linux", OSName: "Oracle VM Server 3.4.2 (Linux 4.1)"}
	unifiPorts := ports(pc(53, "tcp", "network"), pc(53, "udp", "network"), cat(80, "web"),
		cat(443, "web"), pc(5353, "udp", "network"), cat(8080, "web"), cat(8443, "web"))

	tests := []struct {
		name string
		in   Signals
		want Type
	}{
		// #1409: the host name decides once a rule knows it.
		{"camera guess, no open port", named(withPorts(garmin, 96, closedTCP), "Easee-EH000001"), Energy},
		{"camera guess, only 80 open", named(withPorts(garmin, 88, closedTCP, cat(80, "web")), "heater"), Climate},
		{"camera guess, unnamed", withPorts(garmin, 88, closedTCP, cat(80, "web")), Unknown},
		{
			"appliance guessed as Catalyst switch",
			named(withPorts(Signals{OSFamily: "Embedded", OSName: "Cisco Catalyst 1900 switch"}, 85, closedTCP,
				pc(53, "tcp", "network"), pc(53, "udp", "network"), cat(80, "web"),
				pc(123, "udp", "network"), pc(161, "udp", "network"), pc(500, "udp", "security")),
				"Miele-001D63FFFE005301"),
			Appliance,
		},
		{
			"OpenWrt guess with Dropbear ssh only is an access point",
			func() Signals {
				s := named(withPorts(openwrt, 95, closedTCP, cat(22, "remote")), "Cellar")
				s.Banners = []string{"ssh dropbear_2024.86 SSH dropbear_2024.86"}
				return s
			}(),
			AccessPoint,
		},
		{
			"OpenWrt guess loses to Hue hostname",
			named(withPorts(openwrt, 98, closedTCP, cat(80, "web"), cat(443, "web"), cat(8080, "web")), "Hue-Bridge"),
			SmartHome,
		},
		{
			"Oracle VM Server guess is not a hypervisor",
			withPorts(oracleVM, 99, closedTCP, unifiPorts...),
			Unknown,
		},
		{
			"UniFi gateway by its default name",
			named(withPorts(oracleVM, 99, closedTCP, unifiPorts...), "unifi"),
			Router,
		},
		{
			"gateway named by the user stays a router",
			named(withPorts(oracleVM, 99, closedTCP, unifiPorts...), "unifi", "Core Gateway"),
			Router,
		},
		{
			"exact Xbox match without an open port",
			named(withPorts(Signals{OSFamily: "Embedded", OSName: "Microsoft Xbox 360 Dashboard"}, 100, closedTCP),
				"lounge"),
			Unknown,
		},
		{
			"ESP-IDF default hostname without an open port",
			named(withPorts(Signals{OSFamily: "Embedded", OSName: "2N Helios IP VoIP doorbell"}, 96, closedTCP),
				"espressif"),
			IoT,
		},
		// A fuzzy guess still counts once a second signal agrees.
		{"OpenWrt guess plus gateway hostname", named(withPorts(openwrt, 96, closedTCP, cat(22, "remote")), "gw-D8E7"),
			Router},
		{
			"fuzzy router device class plus DNS",
			withPorts(Signals{OSFamily: "Embedded", OSName: "Netgear WGR614v7 wireless broadband router",
				OSDeviceClass: "broadband router"}, 91, closedTCP,
				pc(53, "tcp", "network"), pc(53, "udp", "network")),
			Router,
		},
		// An exact match with port evidence still decides on its own.
		{"exact Catalyst match", exact(Signals{OSFamily: "Embedded", OSName: "Cisco Catalyst 2960 switch"}), Switch},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Classify(tt.in)
			assert.Equal(t, tt.want, got.Type, "scores: %v", got.Scores)
		})
	}
}

func TestClassify_FuzzyOSGuessAloneStaysBelowThreshold(t *testing.T) {
	// The strongest OS text rules plus a matching device class, at 99%.
	got := Classify(Signals{
		OSName: "Sony PlayStation 4 game console", OSDeviceClass: "game console", OSAccuracy: 99,
		OpenPorts: ports(tcp(80)), HasClosedPort: closedTCP,
	})
	assert.Equal(t, Unknown, got.Type)
	assert.Equal(t, fuzzyOSCap, got.Scores[GameConsole])
}

func TestClassify_Evidence(t *testing.T) {
	t.Run("lists the signals behind the type, most points first", func(t *testing.T) {
		got := Classify(Signals{
			OSFamily: "Linux", OSName: "OpenWrt Kamikaze 7.09 (Linux 2.6.22)", OSAccuracy: 96,
			OpenPorts: ports(cat(22, "remote")), HasClosedPort: closedTCP,
			Hostnames: names("gw-D8E7.fritz.box"),
		})
		require.Equal(t, Router, got.Type)
		assert.Equal(t, []Evidence{
			{Source: EvidenceOSGuess, Detail: "OpenWrt Kamikaze 7.09 (Linux 2.6.22) (96%)", Points: fuzzyOSCap},
			{Source: EvidenceHostname, Detail: "gw-D8E7", Points: 25},
		}, got.Evidence)
	})
	t.Run("ports, vendor and banner keywords", func(t *testing.T) {
		got := Classify(Signals{
			Vendor:    "Routerboard.com",
			OpenPorts: ports(tcp(8291)),
			Banners:   []string{"MikroTik RouterOS 7.12"},
		})
		require.Equal(t, Router, got.Type)
		assert.Contains(t, got.Evidence, Evidence{Source: EvidencePort, Detail: "8291/tcp", Points: 55})
		assert.Contains(t, got.Evidence, Evidence{Source: EvidenceVendor, Detail: "Routerboard.com", Points: 45})
		assert.Contains(t, got.Evidence, Evidence{Source: EvidenceBanner, Detail: "RouterOS", Points: 40})
	})
	t.Run("unknown has no evidence", func(t *testing.T) {
		got := Classify(Signals{OSName: "Garmin Virb Elite action camera", OSAccuracy: 96})
		assert.Equal(t, Unknown, got.Type)
		assert.NotNil(t, got.Evidence)
		assert.Empty(t, got.Evidence)
	})
}

func TestClassify_RandomizedMACLabelIsNotAVendorSignal(t *testing.T) {
	withLabel := Classify(Signals{Vendor: oui.RandomizedLabel})
	without := Classify(Signals{})
	assert.Equal(t, without.Type, withLabel.Type)
	assert.Equal(t, without.Confidence, withLabel.Confidence)
	for _, e := range withLabel.Evidence {
		assert.NotEqual(t, EvidenceVendor, e.Source)
	}
}

// TestClassify_HouseholdHosts replays household devices from the live test
// instance (#1409), with the signals stored for them, under the names they
// have there.
func TestClassify_HouseholdHosts(t *testing.T) {
	garmin := func(acc int, open ...Port) Signals {
		return Signals{OSFamily: "Embedded", OSName: "Garmin Virb Elite action camera", OSAccuracy: acc,
			OSDeviceClass: "specialized", OpenPorts: open}
	}
	helios := Signals{OSFamily: "Embedded", OSName: "2N Helios IP VoIP doorbell", OSAccuracy: 96}
	named := func(s Signals, n string) Signals {
		s.Hostnames = names(n)
		return s
	}
	web := cat(80, "web")

	tests := []struct {
		name string
		in   Signals
		want Type
	}{
		{"Gaggenau dishwasher", named(Signals{OSFamily: "Linux", OSName: "Linux 3.2 - 4.9", OSAccuracy: 96,
			OpenPorts: ports(udp(53), udp(123), udp(161), cat(443, "web"), udp(500))},
			"gaggenau-dishwasher-123456789012345678"), Appliance},
		{"Gaggenau fridge", named(Signals{OSFamily: "Embedded", OSName: "Crestron XPanel control system",
			OSAccuracy: 97, OpenPorts: ports(web)}, "GAGGENAU-RB472305-68A40E005303"), Appliance},
		{"Miele appliance", named(Signals{OSFamily: "Embedded", OSName: "British Gas GS-Z3 data logger",
			OSAccuracy: 95, OpenPorts: ports(web)}, "Miele-001D63FFFE005302"), Appliance},
		{"robot vacuum", named(Signals{}, "roborock-vacuum-a70"), Appliance},
		{"Tibber Pulse", named(helios, "Pulse0a1b2c3d4e"), Energy},
		{"heater, first", named(garmin(88, web), "heater"), Climate},
		{"Easee charger", named(garmin(96), "Easee-EH000001"), Energy},
		{"ChargeR3 charger", named(garmin(96), "ChargeR3"), Energy},
		// Brand defaults (#1409).
		{"Home Connect brand alone", named(Signals{}, "BOSCH-WAV28G44-68A40E005303"), Appliance},
		{"Neff brand alone", named(Signals{}, "neff-oven-1234"), Appliance},
		{"Siemens brand with a fuzzy camera guess", named(garmin(96, web), "SIEMENS-KI86SADE0-1234"), Appliance},
		{"Bosch camera with camera ports and banner", Signals{
			Hostnames: names("BOSCH-DINION-5000"),
			OpenPorts: ports(tcp(554), web),
			Banners:   []string{"Bosch network camera DINION IP 5000"},
		}, Camera},
		{"Bosch Security Systems vendor is not an appliance", Signals{Vendor: "Bosch Security Systems"}, Unknown},
		{"Siemens AG vendor is not an appliance", Signals{Vendor: "Siemens AG"}, Unknown},
		{"BSH vendor", Signals{Vendor: "BSH Hausgeräte GmbH"}, Appliance},
		{"BSH vendor, ASCII spelling", Signals{Vendor: "BSH Hausgeraete GmbH"}, Appliance},
		{"Miele vendor", Signals{Vendor: "Miele & Cie. KG"}, Appliance},
		// Other household rules.
		{"panel heater vendor", Signals{Vendor: "Mill International AS"}, Climate},
		{"heat pump name", named(Signals{}, "nibe-s1255"), Climate},
		{"ecobee is a thermostat", Signals{Vendor: "ecobee inc"}, Climate},
		{"Zaptec charger vendor", Signals{Vendor: "Zaptec AS"}, Energy},
		{"Fronius inverter banner with Modbus", Signals{
			OpenPorts: ports(web, cat(502, "iot")),
			Banners:   []string{"http Fronius Solar API"},
		}, Energy},
		{"Modbus alone is not enough", Signals{OpenPorts: ports(cat(502, "iot"))}, Unknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Classify(tt.in)
			assert.Equal(t, tt.want, got.Type, "scores: %v", got.Scores)
		})
	}
}

// TestClassify_NamedAfterProduct covers hosts from the live test instance
// that lost their type when #1403 capped fuzzy OS guesses, and other names
// the rules now know (#1409).
func TestClassify_NamedAfterProduct(t *testing.T) {
	linux := Signals{OSFamily: "Linux", OSName: "Linux 3.2 - 4.9", OSAccuracy: 100}
	with := func(s Signals, name string, open ...Port) Signals {
		s.Hostnames, s.OpenPorts = names(name), open
		return s
	}
	tests := []struct {
		name string
		in   Signals
		want Type
	}{
		{"Switch24PoE", with(linux, "Switch24PoE", cat(22, "remote")), Switch},
		{"USW-Flex-2", with(Signals{OSFamily: "Embedded", OSName: "British Gas GS-Z3 data logger", OSAccuracy: 95},
			"USW-Flex-2", cat(22, "remote")), Switch},
		{"bare switch name", with(Signals{}, "switch"), Switch},
		{"sw abbreviation alone stays weak", with(Signals{}, "sw01"), Unknown},
		{"UniFi Dream Machine", with(Signals{}, "UDM-Pro"), Router},
		{"UniFi Cloud Gateway", with(Signals{}, "ucg-ultra"), Router},
		{"unifi as a prefix is not a gateway", with(Signals{Vendor: "Ubiquiti Inc"}, "unifi-ap-office"), AccessPoint},
		{"Denon AV receiver", with(Signals{OSFamily: "Linux", OSName: "Linux 3.10 - 4.11", OSAccuracy: 97},
			"Denon-AVC-X4800H", cat(23, "remote"), cat(80, "web"), cat(443, "web"), cat(8080, "web")), TVMedia},
		{"Marantz receiver", with(Signals{}, "Marantz-SR8015"), TVMedia},
		{"Devialet Phantom", with(Signals{}, "Phantom108dB-Q00P000001U00", tcp(7000)), TVMedia},
		{"Devialet vendor", Signals{Vendor: "Devialet SA"}, TVMedia},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Classify(tt.in)
			assert.Equal(t, tt.want, got.Type, "scores: %v", got.Scores)
		})
	}
}

// TestClassify_PortScoresRuleOrCategory pins #1416: a port scores the higher
// of its port rule and its category, never both, and a category still counts
// once per host.
func TestClassify_PortScoresRuleOrCategory(t *testing.T) {
	camera := rules.Category["camera"][Camera]
	rule := rules.Port["37777/tcp"][Camera]
	require.Greater(t, rule, camera)

	got := Classify(Signals{OpenPorts: ports(cat(37777, "camera"))})
	assert.Equal(t, rule, got.Scores[Camera], "the rule wins; the category adds nothing")

	// A category port without a rule still adds the category once.
	got = Classify(Signals{OpenPorts: ports(cat(37777, "camera"), cat(12345, "camera"), cat(23456, "camera"))})
	assert.Equal(t, rule+camera, got.Scores[Camera])

	// A category stronger than the port's rule adds the difference.
	got = Classify(Signals{OpenPorts: ports(cat(8554, "camera")), Hostnames: names("cam01")})
	ruleRTSP := rules.Port["8554/tcp"][Camera]
	assert.Equal(t, 45+camera, got.Scores[Camera])
	assert.Contains(t, got.Evidence, Evidence{Source: EvidencePort, Detail: "8554/tcp", Points: ruleRTSP})
	assert.Contains(t, got.Evidence, Evidence{Source: EvidencePortCategory, Detail: "camera",
		Points: camera - ruleRTSP})
}

// TestClassify_RandomHighPorts pins #1416: unidentified listeners on random
// ports in the Linux ephemeral range do not score once a host has several.
func TestClassify_RandomHighPorts(t *testing.T) {
	// nmap names a port it cannot identify "unknown".
	high := func(n ...int) []Port {
		out := make([]Port, 0, len(n))
		for _, p := range n {
			out = append(out, Port{Number: p, Protocol: "tcp", Service: "unknown"})
		}
		return out
	}
	// The Devialet Phantom on the live test instance (192.168.0.134).
	phantomPorts := append(ports(
		Port{Number: 22, Protocol: "tcp", Category: "remote", Service: "ssh"},
		Port{Number: 80, Protocol: "tcp", Category: "web", Service: "http"},
		Port{Number: 7000, Protocol: "tcp", Category: "media", Service: "afs3-fileserver"},
		Port{Number: 8090, Protocol: "tcp", Category: "web", Service: "opsmessaging"},
		Port{Number: 24243, Protocol: "tcp", Service: "unknown"},
		Port{Number: 37777, Protocol: "tcp", Category: "camera", Service: "unknown"},
	), high(33889, 33997, 34217, 35463, 35765, 36023, 37087, 37195, 37523, 37695, 38039, 38113, 39675,
		41583, 43295, 46427)...)

	t.Run("Phantom is tv_media, never camera", func(t *testing.T) {
		got := Classify(Signals{
			OSFamily: "Linux", OSName: "Linux 3.2 - 4.9", OSAccuracy: 100,
			Hostnames: names("Phantom108dB-Q00P000001U00"), OpenPorts: phantomPorts,
		})
		assert.Equal(t, TVMedia, got.Type, "scores: %v", got.Scores)
		assert.Zero(t, got.Scores[Camera])
	})
	t.Run("unnamed Phantom is not a camera either", func(t *testing.T) {
		got := Classify(Signals{OpenPorts: phantomPorts})
		assert.Zero(t, got.Scores[Camera], "scores: %v", got.Scores)
	})
	t.Run("Dahua camera with few high ports stays camera", func(t *testing.T) {
		got := Classify(Signals{
			OpenPorts: ports(cat(80, "web"), cat(554, "network"), cat(37777, "camera"), tcp(40001)),
			Banners:   []string{"http DNVRS-Webs"},
		})
		assert.Equal(t, Camera, got.Type, "scores: %v", got.Scores)
	})
	t.Run("Dahua vendor and many random ports", func(t *testing.T) {
		got := Classify(Signals{
			Vendor:    "Zhejiang Dahua Technology Co., Ltd.",
			OpenPorts: append(ports(cat(37777, "camera")), high(33001, 33002, 33003, 33004, 33005)...),
		})
		assert.Equal(t, Camera, got.Type, "the vendor still decides")
		assert.Equal(t, 50, got.Scores[Camera], "37777 is ignored among random ports")
	})
	t.Run("an identified service in the range still counts", func(t *testing.T) {
		got := Classify(Signals{OpenPorts: append(
			ports(Port{Number: 37777, Protocol: "tcp", Category: "camera", Service: "dvr"}),
			high(33001, 33002, 33003, 33004, 33005)...,
		)})
		assert.Equal(t, rules.Port["37777/tcp"][Camera], got.Scores[Camera])
	})
	t.Run("fewer than five random ports count", func(t *testing.T) {
		got := Classify(Signals{OpenPorts: append(ports(cat(37777, "camera")), high(33001, 33002, 33003)...)})
		assert.Equal(t, rules.Port["37777/tcp"][Camera], got.Scores[Camera])
	})
	t.Run("ports above the range are not random", func(t *testing.T) {
		got := Classify(Signals{OpenPorts: append(ports(tcp(62078)), high(33001, 33002, 33003, 33004, 33005)...)})
		assert.Equal(t, rules.Port["62078/tcp"][Phone], got.Scores[Phone])
	})
}

func TestClassify_ManualOSCountsAsReliable(t *testing.T) {
	// lounge: nmap had no open and closed port pair, so its OS guess barely
	// counts. A user correcting the OS to tvOS makes it decisive.
	guess := Signals{OSFamily: "iOS", OSName: "Apple tvOS", OSAccuracy: 100, OSPortEvidence: OSPortsMissing}
	assert.NotEqual(t, TVMedia, Classify(guess).Type, "an unreliable guess alone stays below the threshold")

	manual := guess
	manual.OSManual = true
	res := Classify(manual)
	assert.Equal(t, TVMedia, res.Type)
	require.NotEmpty(t, res.Evidence)
	assert.Equal(t, EvidenceOSManual, res.Evidence[0].Source)
	assert.Equal(t, "Apple tvOS", res.Evidence[0].Detail, "no accuracy suffix for a manual OS")
}

func TestClassify_WatchOS(t *testing.T) {
	res := Classify(Signals{
		OSManual: true, OSFamily: "iOS", OSName: "watchOS 10",
		OpenPorts: ports(tcp(62078)),
	})
	assert.Equal(t, Wearable, res.Type)
}

func TestClassify_OSXName(t *testing.T) {
	for _, tt := range []struct {
		name                string
		workstation, laptop int
	}{
		{"Apple OS X 10.10 (Yosemite)", 30, 10},
		{"Apple OS X 10.8 (Mountain Lion) - 10.9 (Mavericks)", 30, 10},
		{"(os x)", 30, 10},
		{"Mac OS X 10.9", 30, 10}, // overlapping keywords score once
		{"Cisco IOS XR", 0, 0},
		{"RouterOS X", 0, 0},
		{"OS Xpress", 0, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := Classify(exact(Signals{OSName: tt.name}))
			assert.Equal(t, tt.workstation, got.Scores[Workstation])
			assert.Equal(t, tt.laptop, got.Scores[Laptop])
		})
	}
}

// TestClassify_MacWithoutLockdown covers an Apple OS guess that names macOS
// on a host whose 62078/tcp, which every iPhone, iPad and Apple TV opens, was
// probed and found closed: the host is a Mac. The signals are those of an
// unnamed Mac with its AirPlay receiver on.
func TestClassify_MacWithoutLockdown(t *testing.T) {
	mac := Signals{
		OSFamily: "iOS", OSName: macOSOrIOS, OSAccuracy: 94, OSDeviceClass: "phone",
		OSPortEvidence: OSPortsOpenAndClosed,
		OpenPorts:      ports(tcp(5000), tcp(7000), udp(5353)),
	}
	withClosed := func(s Signals, closed ...Port) Signals {
		s.ClosedPorts = closed
		return s
	}
	tests := []struct {
		name string
		in   Signals
		want Type
	}{
		{"legacy iOS class, 62078 closed", withClosed(mac, tcp(62078), tcp(22)), Workstation},
		{"macOS or iOS without a chosen class, 62078 closed",
			withClosed(Signals{OSName: macOSOrIOS, OSAccuracy: 94,
				OSPortEvidence: OSPortsOpenAndClosed, OpenPorts: mac.OpenPorts}, tcp(62078)), Workstation},
		{"macOS guess, 62078 closed",
			withClosed(Signals{OSFamily: "macOS", OSName: "Apple macOS 12 (Monterey)", OSAccuracy: 91,
				OSPortEvidence: OSPortsOpenAndClosed, OpenPorts: ports(tcp(7000))}, tcp(62078)),
			Workstation},
		{"62078 not probed proves nothing", mac, Unknown},
		{"62078 closed over udp is not lockdown", withClosed(mac, udp(62078)), Unknown},
		{"iOS guess without macOS, 62078 closed",
			withClosed(Signals{OSFamily: "iOS", OSName: "Apple iOS 14.0 - 15.6", OSAccuracy: 94,
				OSPortEvidence: OSPortsOpenAndClosed, OpenPorts: ports(tcp(7000))}, tcp(62078)),
			Unknown},
		// nmap names iOS fingerprints after their Darwin kernel too.
		{"iOS guess with a Darwin suffix, 62078 closed",
			withClosed(Signals{OSFamily: "iOS", OSName: "Apple iOS 13.7 (Darwin 19.6.0)", OSAccuracy: 94,
				OSPortEvidence: OSPortsOpenAndClosed, OpenPorts: ports(tcp(7000))}, tcp(62078)),
			Unknown},
		{"non-Apple guess, 62078 closed",
			withClosed(Signals{OSFamily: "Linux", OSName: "Linux 5.4", OSAccuracy: 94,
				OSPortEvidence: OSPortsOpenAndClosed, OpenPorts: ports(tcp(22))}, tcp(62078)),
			Unknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Classify(tt.in)
			assert.Equal(t, tt.want, got.Type, "scores: %v", got.Scores)
		})
	}

	res := Classify(withClosed(mac, tcp(62078)))
	assert.Contains(t, res.Evidence, Evidence{Source: EvidenceClosedPort, Detail: "62078/tcp", Points: 25})

	osX := Classify(exact(Signals{OSName: "Apple OS X 10.10", ClosedPorts: ports(tcp(62078))}))
	assert.Equal(t, Workstation, osX.Type)
	assert.Equal(t, 30+25, osX.Scores[Workstation])
}

// TestClassify_IdentificationPortRules covers the port rules added for the
// identification profile (#1415).
func TestClassify_IdentificationPortRules(t *testing.T) {
	// lounge on the live test instance is an Apple TV that nmap took for an
	// Xbox 360 when it had no open port; the identification scan finds
	// AirPlay. The guess was made without an open port, so it barely counts.
	xbox := Signals{OSFamily: "Embedded", OSName: "Microsoft Xbox 360 Dashboard", OSAccuracy: 100,
		OSPortEvidence: OSPortsMissing, Hostnames: names("lounge")}
	with := func(s Signals, open ...Port) Signals {
		s.OpenPorts = open
		return s
	}
	tests := []struct {
		name string
		in   Signals
		want Type
	}{
		{"lounge: AirPlay 7000 and 7100", with(xbox, cat(7000, "media"), tcp(7100)), TVMedia},
		{"AirPlay pair alone", Signals{OpenPorts: ports(tcp(7000), tcp(7100))}, TVMedia},
		{"Apple TV with lockdownd", Signals{OpenPorts: ports(tcp(7000), tcp(7100), tcp(62078))}, TVMedia},
		{"iPhone: lockdownd alone", Signals{OpenPorts: ports(tcp(62078))}, Phone},
		{"AirPlay receiver port alone stays weak", Signals{OpenPorts: ports(tcp(7000))}, Unknown},
		{"Android TV remote", Signals{OpenPorts: ports(tcp(6466), tcp(8008), tcp(8009))}, TVMedia},
		{"Android TV pairing port alone", Signals{OpenPorts: ports(tcp(6467))}, TVMedia},
		{"Ubiquiti discovery alone stays weak", Signals{OpenPorts: ports(udp(10001))}, Unknown},
		{"Ubiquiti discovery with vendor stays weak", Signals{Vendor: "Ubiquiti Inc", OpenPorts: ports(udp(10001))},
			Unknown},
		{"UniFi switch named so", Signals{Hostnames: names("USW-Lite-8"), OpenPorts: ports(udp(10001))}, Switch},
		{"weak media ports alone", Signals{OpenPorts: ports(tcp(5000), tcp(49152), tcp(4070))}, Unknown},
		{"Spotify Connect speaker named so", Signals{Hostnames: names("sonos-kitchen"),
			OpenPorts: ports(tcp(4070))}, TVMedia},
		{"Synology on 5000 with its name", Signals{Hostnames: names("diskstation"),
			OpenPorts: ports(tcp(5000), tcp(5001))}, NAS},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Classify(tt.in)
			assert.Equal(t, tt.want, got.Type, "scores: %v", got.Scores)
		})
	}
}

// TestClassify_HTTPTitles covers HTTP page titles as a signal (#1415).
func TestClassify_HTTPTitles(t *testing.T) {
	web := Port{Number: 80, Protocol: "tcp", Category: "web", Service: "http"}
	garmin := Signals{OSFamily: "Embedded", OSName: "Garmin Virb Elite action camera", OSAccuracy: 88}
	// OpenWrt APs on the live test instance: ssh and a web UI on 8080.
	openwrt := func(name string, titles ...string) Signals {
		return Signals{OSFamily: "Linux", OSName: "OpenWrt Kamikaze 7.09 (Linux 2.6.22)", OSAccuracy: 95,
			Hostnames: names(name), OpenPorts: ports(cat(22, "remote"), cat(8080, "web")), HasClosedPort: true,
			Banners: []string{"ssh dropbear_2025.89 SSH dropbear_2025.89"}, HTTPTitles: titles}
	}
	titled := func(title string, open ...Port) Signals {
		return Signals{OpenPorts: open, HTTPTitles: []string{title}}
	}
	tests := []struct {
		name string
		in   Signals
		want Type
	}{
		{"Mill heater: port 80 and its title", Signals{
			OSFamily: garmin.OSFamily, OSName: garmin.OSName, OSAccuracy: garmin.OSAccuracy,
			OpenPorts: ports(web), HTTPTitles: []string{"Mill"},
		}, Climate},
		{"Devialet Phantom, unnamed", Signals{
			OpenPorts:  ports(web, cat(7000, "media")),
			Banners:    []string{"http nginx/1.24.0 HTTP 200 http - Devialet Configuration"},
			HTTPTitles: []string{"Devialet Configuration"},
		}, TVMedia},
		{"OpenWrt AP with a LuCI title", openwrt("Bedroom", "Bedroom - LuCI"), AccessPoint},
		{"LuCI title alone, no DNS or DHCP", Signals{HTTPTitles: []string{"OpenWrt - LuCI"}}, AccessPoint},
		{"LuCI title on a host serving DNS and DHCP", Signals{HTTPTitles: []string{"OpenWrt - LuCI"},
			OpenPorts: ports(tcp(22), udp(53), udp(67))}, Router},
		{"MikroTik", titled("RouterOS router configuration page", web), Router},
		{"Fritz!Box", titled("FRITZ!Box", web), Router},
		{"generic router UI", titled("TP-LINK Wireless Router WR841N", web), Router},
		{"UniFi gateway", Signals{
			Hostnames:  names("unifi"),
			Banners:    []string{"https nginx HTTP 200 https - UniFi OS"},
			HTTPTitles: []string{"UniFi OS"},
		}, Router},
		{"pfSense", titled("pfSense - Login", web), Firewall},
		{"switch title alone stays weak", titled("TL-SG108E Easy Smart Switch", web), Unknown},
		{"smart plug calling itself a switch", titled("Smart Switch", web), Unknown},
		{"managed switch named so", Signals{Hostnames: names("sw-garage"),
			OpenPorts: ports(web), HTTPTitles: []string{"TL-SG108E Easy Smart Switch"}}, Switch},
		{"Netgear ProSAFE", titled("NETGEAR ProSAFE GS108Ev3", web), Switch},
		{"Envoy alone stays weak", titled("Envoy Admin", web), Unknown},
		{"Enphase Envoy", titled("Enphase Envoy", web), Energy},
		{"NVR software alone stays weak", titled("Blue Iris NVR", web), Unknown},
		{"HP Embedded Web Server alone stays weak", titled("HP Embedded Web Server", web), Unknown},
		{"HP Embedded Web Server on a JetDirect port", titled("HP Embedded Web Server", web, tcp(9100)), Printer},
		{"Router Login", titled("Router Login", web), Router},
		{"Synology", titled("Synology DiskStation - nas01", web), NAS},
		{"Proxmox", titled("pve - Proxmox Virtual Environment", tcp(8006)), Hypervisor},
		{"Ricoh printer", titled("Web Image Monitor", web), Printer},
		{"HP printer", titled("HP Color LaserJet MFP M281fdw", web), Printer},
		{"Xiongmai DVR", titled("NETSurveillance WEB", web), Camera},
		{"Home Assistant", titled("Home Assistant", tcp(8123)), SmartHome},
		{"Shelly relay", titled("Shelly 1PM", web), SmartHome},
		{"Easee charger", titled("Easee", web), Energy},
		{"Victron GX", titled("Venus OS", web), Energy},
		{"robot vacuum on Valetudo", titled("Valetudo", web), Appliance},
		{"Grandstream phone", titled("Grandstream Device Configuration", web), VoIP},
		{"APC UPS card", titled("APC | Network Management Card", web), IoT},
		{"Pi-hole with ssh", titled("Pi-hole - raspberrypi", web, tcp(22)), Server},
		{"server software alone stays weak", titled("Grafana", tcp(3000)), Unknown},
		{"unknown title scores nothing", titled("Login", web), Unknown},
		{"blank titles are ignored", Signals{HTTPTitles: []string{"", "  "}}, Unknown},
		{"title words inside other words do not match", titled("Windmill Gallery", web), Unknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Classify(tt.in)
			assert.Equal(t, tt.want, got.Type, "scores: %v", got.Scores)
		})
	}
}

// TestClassify_HTTPTitleCountsOnce pins that a title repeated in a banner
// scores through the title rules only, and shows as http_title evidence.
func TestClassify_HTTPTitleCountsOnce(t *testing.T) {
	titleOnly := Classify(Signals{HTTPTitles: []string{"Synology DiskStation"}})
	both := Classify(Signals{
		Banners:    []string{"http nginx HTTP 200 http - Synology DiskStation"},
		HTTPTitles: []string{"Synology DiskStation"},
	})
	assert.Equal(t, titleOnly.Scores[NAS], both.Scores[NAS], "the banner adds nothing for the title")
	assert.Equal(t, NAS, both.Type)
	assert.Equal(t, []Evidence{{Source: EvidenceHTTPTitle, Detail: "Synology", Points: 55}}, both.Evidence)

	// The rest of the banner still counts.
	got := Classify(Signals{
		Banners:    []string{"ssh OpenSSH Synology", "http HTTP 200 http - Login"},
		HTTPTitles: []string{"Login"},
	})
	assert.Positive(t, got.Scores[NAS])
}

// TestClassify_GatewayHostnames covers smart-home hubs that call themselves a
// gateway: "gateway" and "gw" alone do not make a host a router.
func TestClassify_GatewayHostnames(t *testing.T) {
	linux := Signals{OSFamily: "Linux", OSName: "Linux 2.6.32", OSAccuracy: 96}
	openwrt := Signals{OSFamily: "Linux", OSName: "OpenWrt Kamikaze 7.09 (Linux 2.6.22)", OSAccuracy: 96}
	with := func(s Signals, name string, open ...Port) Signals {
		s.Hostnames, s.OpenPorts, s.HasClosedPort = names(name), open, closedTCP
		return s
	}
	https := cat(443, "web")
	dnsTCP, dnsUDP := pc(53, "tcp", "network"), pc(53, "udp", "network")

	tests := []struct {
		name string
		in   Signals
		want Type
	}{
		{"numbered hub", with(linux, "gateway-2026-0000-0001", https), Unknown},
		{"MAC-suffixed hub", with(linux, "gw-D8E7", https), Unknown},
		{"unlisted vendor gateway", with(linux, "Example-Gateway", https), Unknown},
		{"Plejd lighting gateway", with(linux, "Plejd-Gateway", https), SmartHome},
		{"Plejd name on a DNS server", with(Signals{}, "Plejd-Gateway", dnsTCP, dnsUDP), Router},
		{"gateway with one DNS port", with(Signals{}, "gateway", dnsTCP), Unknown},
		{"gateway serving DNS", with(Signals{}, "gateway", dnsTCP, dnsUDP), Router},
		{"gateway serving DHCP", with(Signals{}, "gateway", udp(67)), Router},
		{"gw with an OpenWrt guess", with(openwrt, "gw-D8E7", cat(22, "remote")), Router},
		{"router name still decides alone", with(Signals{}, "router"), Router},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Classify(tt.in)
			assert.Equal(t, tt.want, got.Type, "scores: %v", got.Scores)
		})
	}
}

// TestClassify_OpenWrt covers the OpenWrt access points on the live test
// instance: a stale "OpenWrt Kamikaze" OS guess (no closed-port evidence),
// a Dropbear banner, ssh and 8080, no MAC, room names.
func TestClassify_OpenWrt(t *testing.T) {
	kamikaze := func(name, dropbear string, open ...Port) Signals {
		s := Signals{OSFamily: "Linux", OSName: "OpenWrt Kamikaze 7.09 (Linux 2.6.22)", OSAccuracy: 95,
			Hostnames: names(name), OpenPorts: open}
		if dropbear != "" {
			s.Banners = []string{"ssh " + dropbear + " SSH " + dropbear + " SHA256:abc"}
		}
		return s
	}
	ssh := Port{Number: 22, Protocol: "tcp", Category: "remote", Service: "ssh"}
	web := Port{Number: 8080, Protocol: "tcp", Category: "web", Service: "http-proxy"}
	// An exact fingerprint (accuracy 100 with an open and a closed port)
	// counts in full; the DNS/DHCP decision must still win.
	accurate := func(open ...Port) Signals {
		return Signals{OSFamily: "Linux", OSName: "OpenWrt 21.02 (Linux 5.4)", OSAccuracy: 100,
			OSPortEvidence: OSPortsOpenAndClosed, OpenPorts: open,
			Banners: []string{"ssh dropbear_2022.82 SSH dropbear_2022.82"}}
	}

	tests := []struct {
		name   string
		in     Signals
		want   Type
		detail string
	}{
		{"Bedroom", kamikaze("Bedroom", "dropbear_2025.89", ssh, web), AccessPoint, "OpenWrt without DNS/DHCP"},
		{"Cellar", kamikaze("Cellar", "dropbear_2024.86", ssh), AccessPoint, "OpenWrt without DNS/DHCP"},
		{"Basement", kamikaze("Basement", "dropbear_2025.89", ssh, web), AccessPoint,
			"OpenWrt without DNS/DHCP"},
		{"OpenWrt router serving DNS and DHCP", kamikaze("openwrt", "dropbear_2025.89", ssh,
			Port{Number: 53, Protocol: "tcp", Category: "network"}, Port{Number: 53, Protocol: "udp"},
			Port{Number: 67, Protocol: "udp"}), Router, "OpenWrt with DNS/DHCP"},
		{"Hue bridge with the same OS guess stays smart home", func() Signals {
			s := kamikaze("Hue-Bridge", "", Port{Number: 80, Protocol: "tcp", Category: "web", Service: "http"},
				Port{Number: 443, Protocol: "tcp", Category: "web", Service: "https"})
			s.Banners = []string{"http nginx HTTP 200 http", "https nginx HTTP 200 https"}
			return s
		}(), SmartHome, ""},
		{"accurate OpenWrt fingerprint, no DNS or DHCP", accurate(ssh, tcp(80)), AccessPoint,
			"OpenWrt without DNS/DHCP"},
		{"accurate OpenWrt fingerprint serving DNS", accurate(ssh, tcp(80), udp(53)), Router,
			"OpenWrt with DNS/DHCP"},
		{"OpenWrt guess without Dropbear is not OpenWrt evidence", kamikaze("Cellar", "", ssh), Unknown, ""},
		{"Dropbear without the OpenWrt guess is not OpenWrt evidence",
			Signals{Banners: []string{"ssh dropbear_2022.83"}, OpenPorts: ports(ssh)}, Unknown, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Classify(tt.in)
			assert.Equal(t, tt.want, got.Type, "scores: %v", got.Scores)
			if tt.detail != "" {
				assert.Contains(t, got.Evidence, Evidence{Source: EvidenceOpenWrt, Detail: tt.detail, Points: 45})
			}
		})
	}
}

func TestClassifyMDNSModel(t *testing.T) {
	for _, tc := range []struct {
		model string
		want  Type
	}{
		{"MacBookPro18,3", Laptop}, {"MacBook", Laptop},
		{"iMac21,1", Workstation}, {"Macmini9,1", Workstation},
		{"MacPro7,1", Workstation}, {"Mac14,3", Workstation}, {"Mac13,1", Workstation},
		{"Mac14,2", Laptop}, {"Mac15,12", Laptop}, {"mac16,13", Laptop}, {"Mac16,11", Workstation},
		{"Mac17,2", Laptop}, {"Mac17,3", Laptop}, {"Mac17,4", Laptop},
		{"Mac17,6", Laptop}, {"Mac17,7", Laptop}, {"Mac17,8", Laptop}, {"Mac17,9", Laptop},
		{"Mac17,10", Laptop}, {"Mac17,11", Laptop}, {"mac17,12", Laptop}, {"Mac17,13", Laptop},
		{"Mac17,14", Workstation}, {"Mac17,15", Workstation}, {"Mac17,16", Workstation},
		{"Mac18,1", Laptop}, {"Mac18,3", Workstation}, {"Mac18,4", Workstation}, {"Mac18,5", Workstation},
		{"Mac17,12x", Unknown}, {"Mac18,5 Pro", Unknown},
		{"WatchGuard", Unknown}, {"iPhoneCase", Unknown}, {"iPadStand", Unknown}, {"iMacPro", Unknown},
		{"AppleTV11,1", TVMedia}, {"AudioAccessory5,1", TVMedia},
		{"iPhone15,2", Phone}, {"iPad13,4", Tablet}, {"Watch6,1", Wearable},
		{"mACbookAir10,1", Laptop},
		{"MacBook10,1", Laptop}, {"MacBookPro", Laptop},
		{"Mac14", Unknown}, {"Macintosh", Unknown}, {"not-iPad", Unknown}, {"", Unknown},
		// Only a complete identifier counts.
		{"MacBookPro18,3 x", Unknown}, {"MacBookPro18,", Unknown}, {"MacBook Pro", Unknown},
		{"iMac21,1 x", Unknown}, {"Mac14,2 x", Unknown}, {"AppleTV11,1 x", Unknown}, {"AudioAccessory5,", Unknown},
		{"iPhone15,2\nx", Unknown}, {"iPad13,4x", Unknown}, {"Watch6,1,2", Unknown},
	} {
		t.Run(tc.model, func(t *testing.T) {
			got := Classify(Signals{MDNSModel: " " + tc.model + " "})
			require.Equal(t, tc.want, got.Type)
			if tc.want == Unknown {
				assert.Empty(t, got.Scores)
				return
			}
			assert.Equal(t, 90, got.Scores[tc.want])
			assert.Len(t, got.Scores, 1)
			require.Len(t, got.Evidence, 1)
			assert.Equal(t, EvidenceMDNSModel, got.Evidence[0].Source)
			assert.Equal(t, tc.model, got.Evidence[0].Detail)
		})
	}
}

func TestClassifyMDNSModel_DropsColorSuffix(t *testing.T) {
	for _, tc := range []struct {
		model, detail string
		want          Type
	}{
		{"iMac21,1@ECOLOR=226,226,224", "iMac21,1", Workstation},
		{"Mac14,2@ECOLOR=226,226,224", "Mac14,2", Laptop},
	} {
		t.Run(tc.model, func(t *testing.T) {
			got := Classify(Signals{MDNSModel: tc.model})
			assert.Equal(t, tc.want, got.Type)
			assert.Equal(t, []Evidence{{Source: EvidenceMDNSModel, Detail: tc.detail, Points: 90}}, got.Evidence)
		})
	}
}

func TestClassifyUnknownMacModel(t *testing.T) {
	for _, model := range []string{"Mac17,99", "Mac18,99"} {
		assert.Equal(t, Unknown, Classify(Signals{MDNSModel: model}).Type, model)
	}
	s := Signals{MDNSModel: "Mac99,1"}
	got := Classify(s)
	assert.Equal(t, Unknown, got.Type)
	assert.Equal(t, 25, got.Scores[Workstation])
	assert.Equal(t, 20, got.Scores[Laptop])

	s.Hostnames = names("Alexs-MacBook-Air")
	assert.Equal(t, Laptop, Classify(s).Type)
}

// TestClassify_VMGuests covers Linux guests behind a hypervisor's virtual NIC:
// the OUI counts as a server only with corroboration, and a hint of another
// type keeps the OUI from deciding.
func TestGuestRoleUsesResolvedForm(t *testing.T) {
	s := Signals{MAC: "52:54:00:00:00:01", OSFamily: "Linux", OSReported: true}
	assert.Equal(t, VirtualMachine, Classify(s).Type)
	s.Form = &HardwareResult{Hardware: HardwareUnknown}
	assert.NotEqual(t, VirtualMachine, Classify(s).Type)
	s.OSFamily, s.OSReported = "", false
	s.Form = &HardwareResult{Hardware: Virtual, Confidence: Threshold}
	assert.Equal(t, VirtualMachine, Classify(s).Type)
}

func TestClassify_VMGuests(t *testing.T) {
	const (
		proxmox = "Proxmox Server Solutions GmbH"
		vmware  = "VMware, Inc."
		xen     = "XenSource, Inc."
	)
	vm := func(vendor string, open ...Port) Signals { return Signals{Vendor: vendor, OpenPorts: open} }
	nginx := []string{"http nginx/1.24.0"}

	linux := func(open ...Port) Signals {
		return exact(Signals{Vendor: proxmox, OSFamily: "Linux", OSName: "Linux 5.15", OpenPorts: open})
	}
	// An ingress or LoadBalancer VIP answers with its node's virtual NIC, but
	// serves only the apps behind it: no SSH.
	vip := func(banner, title string, open ...Port) Signals {
		s := linux(open...)
		s.VIP = true
		s.Banners, s.HTTPTitles = []string{banner}, []string{title}
		return s
	}

	tests := []struct {
		name string
		in   Signals
		want Type
	}{
		{"Proxmox with ssh and Linux", Signals{Vendor: proxmox, OSFamily: "Linux", OpenPorts: ports(tcp(22))}, Server},
		{"Proxmox with ssh and http", vm(proxmox, tcp(22), tcp(80)), Server},
		{"VMware with ssh and https", vm(vmware, tcp(22), tcp(443)), Server},
		{"XenSource with ssh and Linux", Signals{Vendor: xen, OSFamily: "Linux", OpenPorts: ports(tcp(22))}, Server},
		{"ssh and nginx banner", Signals{Vendor: proxmox, OpenPorts: ports(tcp(22)), Banners: nginx}, Server},
		{"Kubernetes control plane", linux(tcp(22), tcp(6443), tcp(10250)), Server},
		{"database without ssh", vm(proxmox, tcp(5432)), Server},
		{"database on another port", vm(proxmox, cat(15432, "database")), Server},
		{"IIS banner", Signals{Vendor: vmware, OpenPorts: ports(tcp(80)),
			Banners: []string{"http Microsoft-IIS/10.0"}}, Server},

		{"envoy ingress VIP", vip("http envoy", "", tcp(80), tcp(443)), Unknown},
		{"envoy ingress VIP with UDP services",
			vip("http envoy", "", tcp(80), tcp(443), udp(53), udp(123), udp(161)), Unknown},
		{"nginx ingress VIP", vip("http nginx/1.24.0", "", tcp(80), tcp(443)), Unknown},
		{"app VIP with a server UI title", vip("http nginx", "Grafana", tcp(80), tcp(443)), Unknown},
		{"DNS VIP", vip("", "", udp(53), tcp(53)), Unknown},
		{"named VIP", func() Signals {
			s := vip("http envoy", "", tcp(80), tcp(443))
			s.Hostnames = names("k8s-ingress.lan")
			return s
		}(), Unknown},
		{"VIP answering SNMP for its node", func() Signals {
			s := vip("http envoy", "", tcp(80), tcp(443), udp(161))
			s.SNMPSysDescr = "Linux worker1 5.15.0-91-generic x86_64"
			s.SNMPSysObjectID = ".1.3.6.1.4.1.8072.3.2.10"
			return s
		}(), Unknown},
		{"named VIP taken for an embedded device", Signals{Vendor: proxmox, OSFamily: "Embedded",
			OpenPorts: ports(tcp(80), tcp(443)), Hostnames: names("k8s-ingress")}, Unknown},
		{"named VIP taken for BSD", Signals{Vendor: proxmox, OSFamily: "BSD",
			OpenPorts: ports(tcp(80), tcp(443)), Hostnames: names("k8s-ingress")}, Unknown},
		{"Windows guest keeps its own evidence", exact(Signals{Vendor: vmware, OSFamily: "Windows",
			OSName: "Microsoft Windows Server 2022"}), Server},
		{"mail without ssh", vm(proxmox, tcp(25)), Server},
		{"mail category without ssh", vm(proxmox, cat(2525, "email")), Server},
		{"MQTT VIP", vip("", "", tcp(1883)), Unknown},
		{"Plex VIP", vip("", "", tcp(32400)), Unknown},

		// A vendor alone cannot establish a guest allocation.
		{"bare Proxmox guest", vm(proxmox), Unknown},
		{"bare VMware guest", vm(vmware), Unknown},
		{"ssh alone", vm(proxmox, tcp(22)), VirtualMachine},
		{"http alone", vm(proxmox, tcp(80)), Unknown},
		{"guessed Linux family", Signals{Vendor: xen, OSFamily: "Linux"}, Unknown},
		{"reported Linux family", Signals{Vendor: xen, OSFamily: "Linux", OSReported: true}, VirtualMachine},

		// Server software is no hint of another type.
		{"Roon server", Signals{Vendor: proxmox, OSFamily: "Linux", OpenPorts: ports(tcp(22), tcp(80)),
			Hostnames: names("roon")}, Server},
		{"Roon banner is no rival hint", Signals{Vendor: proxmox, OpenPorts: ports(tcp(22)),
			Banners: []string{"RoonServer"}}, VirtualMachine},

		// Other types keep winning, and a hint of one blocks the guess.
		{"pfSense", Signals{Vendor: proxmox, OpenPorts: ports(tcp(22), tcp(443)),
			HTTPTitles: []string{"pfSense - Login"}}, Firewall},
		{"TrueNAS", Signals{Vendor: vmware, OpenPorts: ports(tcp(22), tcp(80)),
			HTTPTitles: []string{"TrueNAS"}}, NAS},
		{"Home Assistant", Signals{Vendor: proxmox, OSFamily: "Linux", OpenPorts: ports(tcp(22), tcp(8123))},
			SmartHome},
		{"Windows family", Signals{Vendor: vmware, OSFamily: "Windows", OpenPorts: ports(tcp(80))}, Unknown},
		{"RDP is a workstation hint", vm(vmware, tcp(3389)), Unknown},

		// Without a virtual NIC nothing changes.
		{"physical Linux with ssh", Signals{OSFamily: "Linux", OpenPorts: ports(tcp(22))}, Unknown},
		{"physical Linux with ssh, http and nginx", Signals{Vendor: "Espressif Inc.", OSFamily: "Linux",
			OpenPorts: ports(tcp(22), tcp(80))}, IoT},
		{"embedded Linux with ssh and nginx", Signals{OSFamily: "Linux", OSName: "Linux 4.4",
			OpenPorts: ports(tcp(22), tcp(80)), Banners: nginx}, Unknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Classify(tt.in)
			assert.Equal(t, tt.want, got.Type, "scores: %v", got.Scores)
		})
	}

	t.Run("evidence is attributed to the vendor", func(t *testing.T) {
		got := Classify(vm(proxmox, tcp(22), tcp(80)))
		assert.Equal(t, []Evidence{
			{Source: EvidenceVendor, Detail: proxmox, Points: 45},
			{Source: EvidencePort, Detail: "22/tcp", Points: 10},
		}, got.Evidence)
	})
}

func TestClassify_KubernetesRoles(t *testing.T) {
	const guest = "Proxmox Server Solutions GmbH"
	for _, role := range []string{"control_plane", "worker"} {
		t.Run(role, func(t *testing.T) {
			for _, tc := range []struct {
				in             Signals
				ordinary, node Type
			}{
				{Signals{Vendor: "Synology Incorporated"}, NAS, NAS},
				{Signals{OpenPorts: ports(tcp(8006))}, Hypervisor, Hypervisor},
				{Signals{Vendor: guest, OpenPorts: ports(tcp(22))}, VirtualMachine, Server},
				{Signals{Vendor: guest, OSFamily: "Linux", OpenPorts: ports(tcp(22))}, Server, Server},
				{Signals{}, Unknown, Server},
			} {
				require.Equal(t, tc.ordinary, Classify(tc.in).Type)
				tc.in.KubernetesRole = role
				tc.in.OpenPorts = append(tc.in.OpenPorts, cat(9100, "printer"))
				got := Classify(tc.in)
				assert.Equal(t, tc.node, got.Type)
				assert.Zero(t, got.Scores[Printer])
				if tc.node == Server {
					require.NotEmpty(t, got.Evidence)
					assert.Contains(t, got.Evidence[0].Detail, "Kubernetes")
				}
			}
		})
	}
	for _, role := range []Type{ClusterAddress, ServiceAddress} {
		assert.Equal(t, role, Classify(Signals{Vendor: "Synology Incorporated", KubernetesRole: string(role)}).Type)
	}
}

// TestClassify_KubernetesNodes pins #1754. Ports carry the category the port
// catalog gives them, as the classifier sees stored hosts: the Kubernetes API
// server, kubelet and etcd are "container" ports.
func TestClassify_KubernetesNodes(t *testing.T) {
	// guess is an OS match below 100% accuracy, as nmap's usually are.
	guess := func(family, name string, open ...Port) Signals {
		return Signals{
			OSFamily: family, OSName: name, OSAccuracy: 96,
			OSPortEvidence: OSPortsOpenAndClosed, OpenPorts: open,
		}
	}
	linux := func(open ...Port) Signals { return guess("Linux", "Linux 5.15", open...) }
	windows := func(open ...Port) Signals { return guess("Windows", "Microsoft Windows 11", open...) }
	with := func(s Signals, vendor string, hostnames ...string) Signals {
		s.Vendor, s.Hostnames = vendor, hostnames
		return s
	}
	const proxmox = "Proxmox Server Solutions GmbH"
	ssh, smb, netbios, msrpc := cat(22, "remote"), cat(445, "windows"), cat(139, "windows"), cat(135, "windows")
	apiServer, kubelet, etcd := cat(6443, "container"), cat(10250, "container"), cat(2379, "container")
	nodeExporter := cat(9100, "monitoring")

	tests := []struct {
		name string
		in   Signals
		want Type
	}{
		{"control plane node", linux(ssh, apiServer, kubelet, etcd), Server},
		{"worker node with node_exporter", linux(ssh, kubelet, nodeExporter), Server},
		{"worker node without ssh", linux(kubelet), Server},
		{"plain Linux server on a VM", with(linux(ssh, nodeExporter), proxmox), Server},

		{"physical Linux with ssh and node_exporter", linux(ssh, nodeExporter), Unknown},
		{"Kubernetes ports without an OS guess", Signals{OpenPorts: ports(ssh, kubelet)}, Unknown},
		{"container port alone", Signals{OpenPorts: ports(etcd)}, Unknown},
		{"API server address on a VM's virtual NIC", with(linux(apiServer), proxmox), Unknown},
		// An accepted cost of the rule: "pc" alone (workstation 35) is below the
		// threshold, so this desktop goes from unknown to server.
		{"desktop with a weak name running k3s", with(linux(ssh, apiServer, kubelet), "", "anna-pc"), Server},

		// Other hosts that run Kubernetes or containers keep their type.
		// "thinkpad" scores exactly the threshold, which is enough.
		{"laptop at the threshold running k3s", with(linux(ssh, apiServer, kubelet), "", "thinkpad"), Laptop},
		{"laptop running k3s", with(linux(ssh, apiServer, kubelet), "", "anna-laptop"), Laptop},
		{"desktop running k3s", with(linux(ssh, apiServer, kubelet), "", "anna-desktop"), Workstation},
		{"NAS with Docker", with(linux(ssh, netbios, smb, cat(2376, "container")), "QNAP Systems, Inc."), NAS},
		{"Home Assistant with a kubelet", linux(ssh, cat(8123, "smart-home"), kubelet), SmartHome},
		{"printer with a kubelet", with(linux(kubelet, nodeExporter), "HP Inc."), Printer},
		{
			"Mac running Kubernetes",
			with(guess("macOS", "Apple macOS 14", ssh, smb, apiServer), "Apple, Inc."),
			Workstation,
		},
		{
			"Windows desktop running Kubernetes",
			windows(msrpc, netbios, smb, cat(5985, "windows"), apiServer),
			Workstation,
		},
		// Neither a server nor a confident workstation.
		{"Windows host with SMB and Docker", windows(smb, cat(2375, "container")), Unknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Classify(tt.in)
			assert.Equal(t, tt.want, got.Type, "scores: %v", got.Scores)
		})
	}

	t.Run("evidence names one Kubernetes port", func(t *testing.T) {
		got := Classify(linux(ssh, apiServer, kubelet, etcd))
		assert.Equal(t, 54, got.Confidence)
		assert.Contains(t, got.Evidence, Evidence{Source: EvidencePort, Detail: "10250/tcp", Points: 20})
	})
}

func TestMDNSServicesRespectModelFamily(t *testing.T) {
	s := Signals{MDNSModel: "Mac17,12", MDNSServices: []string{"_airplay._tcp", "_raop._tcp", "_companion-link._tcp"}}
	assert.Zero(t, Classify(s).Scores[TVMedia])
	s.MDNSModel = "iPhone15,4"
	assert.Equal(t, Phone, Classify(s).Type)
	assert.Zero(t, Classify(s).Scores[TVMedia])
	s.MDNSModel = "AppleTV6,2"
	assert.Equal(t, TVMedia, Classify(s).Type)
	s.MDNSModel = "Receiver"
	assert.Equal(t, TVMedia, Classify(s).Type)
}

func TestMDNSCorroboration(t *testing.T) {
	for service, role := range map[string]Type{
		"_homeconnect._tcp": Appliance, "_mieleathome._tcp": Appliance,
		"_nanoleafapi._tcp": SmartHome, "_shelly._tcp": SmartHome,
		"_heos-audio._tcp": TVMedia, "_openevse._tcp": Energy, "_ecobee._tcp": Climate,
	} {
		got := Classify(Signals{MDNSServices: []string{service, service}})
		assert.Equal(t, Unknown, got.Type, service)
		assert.Positive(t, got.Scores[role], service)
	}
	got := Classify(Signals{MDNSServices: []string{"_octoprint._tcp", "_plexmediasvr._tcp",
		"_xbmc-jsonrpc-h._tcp", "_wyoming._tcp", "_unknown._tcp"}})
	assert.Empty(t, got.Scores)
	assert.Empty(t, got.Evidence)
}

func TestMDNSHintsDoNotStack(t *testing.T) {
	const nas = "Synology Incorporated"
	for _, tc := range []struct {
		vendor   string
		services []string
		want     Type
		scores   weights
	}{
		{"", []string{"_gasleser._tcp", "_gaspulse._tcp"}, Unknown, weights{Energy: 20}},
		{nas, []string{"_gasleser._tcp", "_gaspulse._tcp", "_openevse._tcp"}, NAS, weights{NAS: 50, Energy: 20}},
		{nas, []string{"_spotify-connect._tcp", "_smoip._tcp", "_stream-magic._tcp"},
			NAS, weights{NAS: 50, TVMedia: 25}},
		{nas, []string{"_airplay._tcp", "_mediaremotetv._tcp"}, NAS, weights{NAS: 50, TVMedia: 40}},
		{"", []string{"_spotify-connect._tcp", "_musc._tcp"}, Unknown, weights{TVMedia: 25}},
		{"", []string{"_solarman._tcp", "_shelly._tcp"}, Unknown, weights{Energy: 10, SmartHome: 15}},
		{"", []string{"_solarman._tcp", "_gasleser._tcp", "_shelly._tcp"}, Unknown, weights{Energy: 20, SmartHome: 15}},
		{"", []string{"_bbxsrv._tcp", "_plugwise._tcp", "_lutron._tcp", "_solaredge-modbus._tcp"}, Unknown, weights{}},
	} {
		for range 2 {
			got := Classify(Signals{Vendor: tc.vendor, MDNSServices: tc.services})
			assert.Equal(t, tc.want, got.Type, tc.services)
			assert.Equal(t, tc.scores, weights(got.Scores), tc.services)
			slices.Reverse(tc.services)
		}
	}
}

// TestClassify_TiedOSMatches covers fingerprints that nmap gives several equally
// good matches: only what they all say about the device counts.
func TestClassify_TiedOSMatches(t *testing.T) {
	tied := func(s Signals, family string, names ...string) Signals {
		s.OSFamily, s.OSName, s.OSMatches = family, strings.Join(names, " or "), names
		s.OSAccuracy, s.OSPortEvidence = 100, OSPortsOpenAndClosed
		return s
	}
	ssh := Signals{OpenPorts: []Port{{Number: 22, Protocol: "tcp", Category: "remote", Service: "ssh"}}}
	guest := ssh
	guest.Vendor, guest.MAC = "Proxmox Server Solutions GmbH", "bc:24:11:00:00:01"

	linux := []string{"Linux 4.15 - 5.19", "OpenWrt 21.02 (Linux 5.4)", "MikroTik RouterOS 7.2 - 7.5 (Linux 5.6.3)"}
	for _, names := range [][]string{linux, {linux[2], linux[1], linux[0]}} {
		got := Classify(tied(guest, "Linux", names...))
		assert.Equal(t, Classify(tied(guest, "Linux", linux[0])).Type, got.Type)
		assert.NotEqual(t, Router, got.Type)
		assert.Zero(t, got.Scores[Router])
	}

	dropbear := ssh
	dropbear.Banners = []string{"SSH-2.0-dropbear_2020.81"}
	got := Classify(tied(dropbear, "Linux", linux[:2]...))
	assert.Zero(t, got.Scores[AccessPoint], "Dropbear doesn't make one of the matches OpenWrt")
	dropbear.OpenPorts = append(slices.Clone(dropbear.OpenPorts), tcp(53))
	assert.NotEqual(t, Router, Classify(tied(dropbear, "Linux", linux[:2]...)).Type)
	assert.Equal(t, Router, Classify(tied(dropbear, "Linux", "OpenWrt 21.02 (Linux 5.4)", "OpenWrt 19.07")).Type)

	module := Signals{Vendor: "Murata Manufacturing Co., Ltd."}
	assert.Equal(t, Classify(module).Scores[IoT], Classify(tied(module, "", "Linux 5.4", "lwIP 2.1")).Scores[IoT])
	assert.Greater(t, Classify(tied(module, "", "lwIP 2.1")).Scores[IoT], Classify(module).Scores[IoT])
	assert.Equal(t, Classify(tied(module, "", "lwIP 2.1")).Scores[IoT],
		Classify(tied(module, "", "lwIP 2.1", "lwIP 2.2")).Scores[IoT])

	web := Signals{OpenPorts: []Port{tcp(80)}}
	assert.Equal(t, Server, Classify(tied(web, "Windows",
		"Microsoft Windows 2000 Server", "Microsoft Windows Server 2003")).Type)

	got = Classify(tied(ssh, "Linux", linux[1:]...))
	assert.Equal(t, Router, got.Type, "every match is router firmware")
	assert.Equal(t, Classify(tied(ssh, "Linux", linux[1])).Scores[Router], got.Scores[Router],
		"the matches are alternatives, so their points don't add up")
}
