package devicetype

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func tcp(n int) Port             { return Port{Number: n, Protocol: "tcp"} }
func udp(n int) Port             { return Port{Number: n, Protocol: "udp"} }
func cat(n int, c string) Port   { return Port{Number: n, Protocol: "tcp", Category: c} }
func ports(p ...Port) []Port     { return p }
func names(n ...string) []string { return n }

func TestClassify_EachType(t *testing.T) {
	tests := []struct {
		name string
		in   Signals
		want Type
	}{
		// Network infrastructure.
		{"router: RouterOS from nmap", Signals{OSFamily: "RouterOS", OSName: "MikroTik RouterOS 6.X"}, Router},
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
		{"firewall: pfSense OS", Signals{OSFamily: "FreeBSD", OSName: "pfSense 2.7"}, Firewall},
		{"firewall: Fortinet vendor", Signals{Vendor: "Fortinet, Inc."}, Firewall},
		{"firewall: Palo Alto OID", Signals{SNMPSysObjectID: "1.3.6.1.4.1.25461.2.3.40"}, Firewall},

		// Computers.
		{
			"server: Linux with database and ssh",
			Signals{OSFamily: "Linux", OpenPorts: ports(tcp(22), cat(5432, "database"))},
			Server,
		},
		{"server: Windows Server", Signals{OSFamily: "Windows", OSName: "Microsoft Windows Server 2019"}, Server},
		{
			"server: domain controller ports",
			Signals{OpenPorts: ports(tcp(88), tcp(389), tcp(445))},
			Server,
		},
		{"server: hostname db01 on Linux", Signals{OSFamily: "Linux", Hostnames: names("db01.corp.lan")}, Server},
		{
			"workstation: Windows 10 with RDP",
			Signals{OSFamily: "Windows", OSName: "Microsoft Windows 10 1809", OpenPorts: ports(tcp(3389), tcp(445))},
			Workstation,
		},
		{"workstation: DESKTOP- hostname", Signals{Hostnames: names("DESKTOP-4F2K9QZ")}, Workstation},
		{"workstation: iMac hostname", Signals{Hostnames: names("Annas-iMac.local")}, Workstation},
		{
			"workstation: macOS",
			Signals{OSFamily: "Mac OS X", OSName: "Apple macOS 13", Vendor: "Apple, Inc."},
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
		{"printer: Brother hostname", Signals{Hostnames: names("BRW0080927AFBEA")}, Printer},
		{"printer: mDNS ipp", Signals{MDNSServices: []string{"_ipp._tcp.local."}}, Printer},
		{"printer: HP printer OID beats generic HP", Signals{SNMPSysObjectID: "1.3.6.1.4.1.11.2.3.9.1"}, Printer},
		{"printer: LaserJet OS name", Signals{OSFamily: "embedded", OSName: "HP LaserJet M402 printer"}, Printer},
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
		{"phone: Apple iOS family", Signals{OSFamily: "iOS", OSName: "Apple iOS 16", Vendor: "Apple, Inc."}, Phone},
		{"tablet: iPad hostname", Signals{Hostnames: names("Kids-iPad")}, Tablet},
		{"tablet: iPadOS", Signals{OSFamily: "iPadOS", OSName: "Apple iPadOS 17"}, Tablet},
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
		{"iot: CoAP", Signals{OpenPorts: ports(udp(5683)), OSFamily: "embedded"}, IoT},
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
		{"game_console: PlayStation OS", Signals{OSName: "Sony PlayStation 4"}, GameConsole},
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
		{"tv_media: Roon server hostname", Signals{Hostnames: names("roon")}, TVMedia},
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
	collect := func(w weights) {
		for k := range w {
			reachable[k] = true
		}
	}
	for _, r := range vendorRules {
		collect(r.add)
	}
	for _, r := range textRules {
		collect(r.add)
	}
	for _, w := range portRules {
		collect(w)
	}
	for _, r := range hostnameRules {
		collect(r.add)
	}
	for _, typ := range All() {
		if typ == Unknown {
			continue
		}
		assert.True(t, reachable[typ], "no rule scores %s", typ)
	}
}

func TestClassify_CiscoIOSIsNotApple(t *testing.T) {
	got := Classify(Signals{OSFamily: "IOS", OSName: "Cisco IOS 15.X"})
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
	fromOS := Classify(Signals{OSName: "pfSense"})
	fromBanner := Classify(Signals{Banners: []string{"pfSense"}})
	assert.Greater(t, fromOS.Scores[Firewall], fromBanner.Scores[Firewall])
}

func TestClassify_SignalsCountOnce(t *testing.T) {
	once := Classify(Signals{OpenPorts: ports(tcp(9100))})
	twice := Classify(Signals{OpenPorts: ports(tcp(9100), tcp(9100), cat(631, "printing"), cat(515, "printing"))})
	// Port 9100 twice counts once; the printing category counts once.
	assert.Equal(t, once.Scores[Printer]+portRules["631/tcp"][Printer]+portRules["515/tcp"][Printer]+
		categoryRules["printing"][Printer], twice.Scores[Printer])

	multi := Classify(Signals{Hostnames: names("printer-1", "printer-1.lan", "PRINTER-1.local")})
	assert.Equal(t, 45, multi.Scores[Printer], "a hostname rule fires once across names")
}

func TestClassify_CategoryNormalisation(t *testing.T) {
	for _, c := range []string{"smart-home", "Smart Home", "smart_home"} {
		got := Classify(Signals{OpenPorts: ports(cat(12345, c))})
		assert.Equal(t, categoryRules["smart_home"][SmartHome], got.Scores[SmartHome], c)
	}
	got := Classify(Signals{OpenPorts: ports(cat(12345, "something-new"))})
	assert.Empty(t, got.Scores, "unknown categories are ignored")
}

func TestClassify_TieBreakFollowsOrder(t *testing.T) {
	// Both NAS and Server reach 50; NAS is listed first in all.
	got := pick(scores{Server: 50, NAS: 50})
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
	require.Len(t, a, 19)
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
	}
	for _, tt := range tests {
		t.Run("source="+tt.source, func(t *testing.T) {
			assert.Equal(t, tt.want, ShouldApply(tt.source))
		})
	}
}
