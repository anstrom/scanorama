package identity

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/anstrom/scanorama/internal/devicetype"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func nmapReport(t *testing.T, raw string) Report {
	t.Helper()
	var item ObservedItem
	require.NoError(t, json.Unmarshal([]byte(raw), &item))
	item.Signal = "os"
	reports := testCatalog(t).ObservedReports(&Observation{
		ID: "scan", Source: "host-os", Subject: Subject{Address: testAddress}, ObservedAt: resolvedAt,
	}, []ObservedItem{item})
	require.Len(t, reports, 1)
	reports[0].Period = testPeriod
	return reports[0]
}

func TestLegacyEmbeddedFingerprintDoesNotReplaceSMB(t *testing.T) {
	guess := &ObservedItem{
		Evidence: Evidence{Name: "Microsoft Windows CE 5.0"}, Family: "Windows",
		Accuracy: 100, OpenAndClosedTCP: new(true),
	}
	now := time.Now()
	before, after := now.Add(-time.Hour), now.Add(time.Hour)
	assert.False(t, guess.ReplacesSMB(before, now, "Linux", "Debian"))
	assert.False(t, guess.ReplacesSMB(after, now, "Linux", "Debian"))
	guess.Name = "Microsoft Windows 10"
	assert.True(t, guess.ReplacesSMB(after, now, "Linux", "Debian"))
}

func TestOSApplicability(t *testing.T) {
	r, _ := testResolver(t)
	for _, role := range devicetype.All() {
		in := testInput()
		in.Host.DeviceType = role
		want := "embedded"
		switch role {
		case devicetype.Server, devicetype.Workstation, devicetype.Laptop, devicetype.Phone, devicetype.Tablet,
			devicetype.Hypervisor, devicetype.VirtualMachine:
			want = "general"
		case devicetype.Unknown:
			want = "undetermined"
		case devicetype.ClusterAddress, devicetype.ServiceAddress:
			want = ""
		}
		assert.Equal(t, want, r.DetectedOS(in, resolvedAt).Applicability, role)
	}
	in := testInput(hardwareReport("apple-iphone-15", "device", StrengthDevice))
	in.Host.DeviceType = devicetype.Printer
	assert.Equal(t, "general", r.DetectedOS(in, resolvedAt).Applicability)
	in.Reports[0].Strength = StrengthHint
	assert.Equal(t, "embedded", r.DetectedOS(in, resolvedAt).Applicability)
}

func TestNmapPortsAndAccuracy(t *testing.T) {
	const raw = `{"family":"Linux","name":"Ubuntu","version":"24","accuracy":100}`
	for _, tc := range []struct {
		name         string
		open, closed bool
		recorded     *bool
		accuracy     int
		want         OS
	}{
		{"zero accuracy", true, true, new(true), 0, OS{}},
		{"no ports", false, false, nil, 100, OS{}},
		{"closed alone", false, true, nil, 100, OS{}},
		{"open alone", true, false, nil, 100, OS{}},
		{"both stored", true, true, nil, 100, OS{Family: "Linux"}},
		{"recorded false wins", true, true, new(false), 100, OS{}},
		{"recorded true wins", false, false, new(true), 100, OS{"Linux", "Ubuntu", "24"}},
		{"fuzzy", true, true, new(true), 95, OS{Family: "Linux"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scan := nmapReport(t, raw)
			scan.Guess.OpenAndClosedTCP, scan.Guess.Accuracy = tc.recorded, tc.accuracy
			in := testInput(scan)
			if tc.open {
				in.Host.OpenPorts = []devicetype.Port{{Protocol: "tcp"}}
			}
			in.Host.HasClosedTCP = tc.closed
			c := testCatalog(t)
			got := c.DetectedOS(in, resolvedAt, 0)
			assert.True(t, c.ShowsOS(&got, tc.want))
			assert.Equal(t, tc.want != (OS{}), got.State == AnswerAccepted)
			require.NotNil(t, got.NmapGuess)
			assert.Equal(t, "Ubuntu", got.NmapGuess.Name)
		})
	}
}

func TestStaleFingerprintSupportingOSChoice(t *testing.T) {
	r, _ := testResolver(t)
	scan := nmapReport(t, `{"family":"Linux","accuracy":100,"open_and_closed_tcp":true}`)
	scan.ObservedAt = resolvedAt.Add(-200 * 24 * time.Hour)
	pin := selection("pin", "", 300*24*time.Hour)
	pin.Kind, pin.Release.Family = scan.Kind, "Linux"
	for _, tc := range []struct {
		name     string
		accuracy int
		ports    bool
		source   string
		at       time.Time
	}{
		{"poor match", 50, false, string(SourceOperator), pin.DecidedAt},
		{"missing ports", 100, false, string(SourceOperator), pin.DecidedAt},
		{"usable match", 100, true, NmapSource, scan.ObservedAt},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scan.Guess.Accuracy, scan.Guess.OpenAndClosedTCP = tc.accuracy, &tc.ports
			in := testInput(scan)
			in.Decisions = []OperatorDecision{pin}
			got := r.Resolve(in, resolvedAt).Identity.OS
			require.Equal(t, AnswerAccepted, got.State)
			require.NotNil(t, got.Evidence)
			assert.Equal(t, EvidenceStale, got.Evidence.State)
			assert.Equal(t, tc.source, got.Evidence.Source)
			assert.Equal(t, tc.at, got.Evidence.ObservedAt)
			require.NotNil(t, got.Shown)
			assert.Equal(t, string(SourceOperator), got.Shown.Source)
			assert.Equal(t, &tc.at, got.Shown.ObservedAt)
			assert.Nil(t, got.NmapGuess)
			assert.False(t, got.FingerprintAccepted)
		})
	}
}

func TestNmapEvidencePrecedence(t *testing.T) {
	scan := nmapReport(t, `{"family":"Linux","name":"Ubuntu","accuracy":100,"open_and_closed_tcp":true}`)
	r, _ := testResolver(t)
	for _, source := range []string{"snmp", "smb", "banner-grab", "structured"} {
		t.Run(source, func(t *testing.T) {
			reports := testCatalog(t).ObservedReports(&Observation{
				Source: source, Subject: Subject{Address: testAddress}, ObservedAt: resolvedAt.Add(-time.Hour),
			}, []ObservedItem{{Evidence: Evidence{Signal: "os", Name: "Debian"}, Family: "Linux"}})
			require.Len(t, reports, 1)
			direct := reports[0]
			direct.Period = testPeriod
			require.Equal(t, StrengthObserved, direct.Strength)
			got := r.Resolve(testInput(scan, direct), resolvedAt).Identity.OS
			require.Equal(t, AnswerAccepted, got.State)
			assert.Equal(t, new("debian"), got.ProductID)
			require.NotNil(t, got.Evidence)
			assert.Equal(t, source, got.Evidence.Source)
			assert.Empty(t, got.Suggestions)
		})
	}
	derived := osReport("debian", "Linux", NmapSource, 0)
	derived.Strength, derived.ID = StrengthHint, "z"
	got := r.DetectedOS(testInput(scan, derived), resolvedAt)
	assert.Equal(t, new("ubuntu"), got.ProductID)
	assert.NotNil(t, got.NmapGuess)

	poor := nmapReport(t, `{"family":"Linux","name":"Debian","open_and_closed_tcp":false}`)
	scan.ObservedAt = resolvedAt.Add(-time.Hour)
	in := testInput(scan, poor)
	assert.Equal(t, AnswerUnidentified, r.DetectedOS(in, resolvedAt).State)
	smb := nmapReport(t, `{"family":"Windows","name":"Windows","method":"smb"}`)
	smb.ObservedAt = resolvedAt.Add(-2 * time.Hour)
	answer := r.DetectedOS(testInput(smb, scan), resolvedAt)
	assert.Equal(t, new("Linux"), answer.Family)
	scan.Guess.Accuracy = 98
	answer = r.DetectedOS(testInput(smb, scan), resolvedAt)
	assert.Equal(t, new("Windows"), answer.Family)
	scan.Guess.Accuracy = 100
	smb.ObservedAt = scan.ObservedAt
	answer = r.DetectedOS(testInput(smb, scan), resolvedAt)
	assert.Equal(t, new("Windows"), answer.Family)
	assert.Equal(t, AnswerAccepted, answer.State)
	assert.NotNil(t, answer.NmapGuess)
}

func TestNmapConflicts(t *testing.T) {
	scan := nmapReport(t, `{"family":"iOS","name":"iOS","accuracy":100,"open_and_closed_tcp":true}`)
	r, _ := testResolver(t)
	in := testInput(scan)
	in.HardwareMaker, in.HardwareDescription = "Example", "Printer"
	got := r.Resolve(in, resolvedAt).Identity
	assert.Equal(t, AnswerUnidentified, got.Hardware.State)
	assert.Equal(t, new("Example · Printer"), got.Hardware.Description)
	assert.Nil(t, got.Hardware.Label)
	assert.Equal(t, AnswerAccepted, got.OS.State, "display text alone cannot contradict a fingerprint")
	assert.True(t, got.OS.FingerprintAccepted)
	in.Host.AdapterVendor = "Example Components"
	assert.Equal(t, AnswerUnidentified, r.DetectedOS(in, resolvedAt).State)
	in.Host.AdapterVendor = ""
	in.Host.DeviceType = devicetype.Printer
	assert.Equal(t, AnswerUnidentified, r.DetectedOS(in, resolvedAt).State)
	in.Host.DeviceType = devicetype.Unknown
	in.Reports = append(in.Reports, hardwareReport("apple-mac", "model", StrengthObserved))
	assert.Equal(t, AnswerUnidentified, r.DetectedOS(in, resolvedAt).State)
}

func TestNmapOSNames(t *testing.T) {
	for _, tc := range []struct{ name, family, class, want, product string }{
		{"Acme NAS device (Linux 4.14)", "Linux", "", "Linux", ""},
		{"Acme NAS device (Linux 4.14)", "Linux", "general purpose", "Linux", ""},
		{"Windows or Linux", "", "", "", ""},
		{"", "Embedded", "router", "", ""},
		{"Windows 10", "Linux", "", "", ""},
		{"MikroTik RouterOS 7.1", "Embedded", "router", "", ""},
		{"Ubiquiti EdgeOS 2.0", "Embedded", "router", "", ""},
		{"Cisco IOS 15.2", "Embedded", "router", "", ""},
		{"Windows 10", "Windows", "", "Windows", ""},
		{"Apple macOS 13", "macOS", "", "macOS", "apple-macos"},
		{"Linux 6.1", "Linux", "", "Linux", ""},
		{"FreeBSD 14", "BSD", "", "BSD", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			version := tc.name[strings.LastIndex(tc.name, " ")+1:]
			data, err := json.Marshal(map[string]any{"family": tc.family, "name": tc.name, "accuracy": 100,
				"open_and_closed_tcp": true, "device_class": tc.class, "version": version})
			require.NoError(t, err)
			in := testInput(nmapReport(t, string(data)))
			in.Host.DeviceType = devicetype.Unknown
			got := testCatalog(t).DetectedOS(in, resolvedAt, 0)
			assert.Equal(t, nullable(tc.want), got.Family)
			if tc.product == "" {
				assert.Nil(t, got.Label)
				assert.Nil(t, got.Version)
			} else {
				assert.NotNil(t, got.Label)
				assert.Equal(t, &version, got.Version)
				assert.Equal(t, new(tc.product), got.ProductID)
			}
		})
	}
}

func TestFingerprintProductFamily(t *testing.T) {
	for _, tc := range []struct {
		name, family, want string
		role               devicetype.Type
	}{
		{"Android 4.1.1", "Linux", "", devicetype.Printer},
		{"Android 10 - 11 (Linux 4.9 - 4.14)", "Linux", "", devicetype.Printer},
		{"Android 11 (Linux 4.19)", "Linux", "", devicetype.Printer},
		{"Android 4.1.1", "Linux", "Android", devicetype.Phone},
		{"Ubuntu", "Windows", "", devicetype.Workstation},
		{"MikroTik RouterOS 7.1", "Windows", "", devicetype.Router},
		{"Ubiquiti EdgeOS 2.0", "Linux", "", devicetype.Router},
		{"pfSense", "Linux", "", devicetype.Router},
		{"pfSense", "BSD", "", devicetype.Router},
		{"Debian", "Linux", "Linux", devicetype.Server},
		{"Cisco IOS 15.2", "Embedded", "", devicetype.Router},
		{"iOS", "Windows", "", devicetype.Phone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(map[string]any{
				"family": tc.family, "name": tc.name, "accuracy": 100, "open_and_closed_tcp": true,
			})
			require.NoError(t, err)
			in := testInput(nmapReport(t, string(raw)))
			in.Host.DeviceType = tc.role
			answer := testCatalog(t).DetectedOS(in, resolvedAt, 0)
			assert.Equal(t, nullable(tc.want), answer.Family)
			assert.Equal(t, tc.want != "", answer.State == AnswerAccepted)
			assert.Equal(t, tc.want != "", answer.ProductID != nil)
		})
	}
}

// Exercise the names used by the scanner and classifier through the resolver.
// The class can identify a family even when the release is a range.
func TestNmapReleaseNames(t *testing.T) {
	const mixed = "Apple macOS 10.13 (High Sierra) - 10.15 (Catalina) or iOS 11.0 - 13.4 (Darwin 17.0.0 - 19.6.0)"
	for _, tc := range []struct {
		name, family, want, version string
	}{
		{"Android 11 (Linux 4.19)", "Android", "Android", "11"},
		{"Android 13", "Android", "Android", "13"},
		{"Apple iOS 13.7 (Darwin 19.6.0)", "iOS", "iOS", "13.7"},
		{"Apple iOS 14.0 - 15.6", "iOS", "", ""},
		{"Apple iOS 16", "iOS", "iOS", ""},
		{"Apple iOS 17", "iOS", "iOS", ""},
		{"Apple iPadOS 17", "iOS", "iOS", ""},
		{"Apple tvOS", "iOS", "", ""},
		{"Apple tvOS 17", "iOS", "", ""},
		{"watchOS 10", "iOS", "", ""},
		{"Apple macOS 12 (Monterey)", "macOS", "macOS", "12"},
		{"Apple macOS 13", "macOS", "macOS", ""},
		{"Apple OS X 10.10", "macOS", "macOS", ""},
		{"Apple OS X 10.10 (Yosemite)", "macOS", "macOS", "10.10"},
		{"Apple OS X 10.8 (Mountain Lion) - 10.9 (Mavericks)", "macOS", "macOS", ""},
		{"Mac OS X 10.9", "macOS", "macOS", ""},
		{"Linux 2.6.32", "Linux", "Linux", ""},
		{"Linux 3.10 - 4.11", "Linux", "Linux", ""},
		{"Linux 3.2 - 4.9", "Linux", "Linux", ""},
		{"Linux 4.4", "Linux", "Linux", ""},
		{"Linux 5.15", "Linux", "Linux", ""},
		{"Linux 5.3 - 5.4", "Linux", "Linux", ""},
		{"Linux 5.4", "Linux", "Linux", ""},
		{"Linux 6.1", "Linux", "Linux", ""},
		{"Microsoft Windows 10 1809", "Windows", "Windows", ""},
		{"Microsoft Windows Server 2019", "Windows", "Windows", ""},
		{"Microsoft Windows Server 2022", "Windows", "Windows", ""},
		{"Windows 10 Pro 19045", "Windows", "Windows", ""},
		{"OpenWrt 21.02 (Linux 5.4)", "Linux", "", ""},
		{"OpenWrt Kamikaze 7.09 (Linux 2.6.22)", "Linux", "Linux", ""},
		{"Oracle VM Server 3.4.2 (Linux 4.1)", "Linux", "Linux", ""},
		{"VMware ESXi 7.0.3", "Other", "Other", ""},
		{"pfSense 2.7", "BSD", "", ""},
		{"pfSense", "BSD", "", ""},
		{"Cisco IOS 15.X", "Embedded", "", ""},
		{"MikroTik RouterOS 6.X", "Embedded", "", ""},
		{"Contiki OS", "Embedded", "", ""},
		{"Example WAP (Linux 2.6)", "Embedded", "", ""},
		{"Windows appliance", "Embedded", "", ""},
		{"Android appliance", "Android", "", ""},
		{"Android appliance on Linux", "Android", "", ""},
		{"Example control system", "Embedded", "", ""},
		{"Example printer", "Embedded", "", ""},
		{"Example game console", "Embedded", "", ""},
		{"Example switch", "Embedded", "", ""},
		{"Example wireless broadband router", "Embedded", "", ""},
		{"Example VoIP doorbell", "Embedded", "", ""},
		{"Example action camera", "Embedded", "", ""},
		{"Example data logger", "Embedded", "", ""},
		{"Example Dashboard", "Embedded", "", ""},
		{"BSD appliance", "Embedded", "", ""},
		{"Other appliance", "Embedded", "", ""},
		{"Unknown device", "", "", ""},
		{"lwIP 1.4.0 - 2.1", "Embedded", "", ""},
		{"Windows or Linux", "", "", ""},
		{mixed, "iOS", "", ""},
		{"Android 11 (Windows 10)", "Android", "", ""},
		{"Apple macOS 12 (Linux 4.19)", "macOS", "", ""},
		{"Apple macOS 12 (Android)", "macOS", "", ""},
		{"Apple iOS 13.7 (Darwin 19.6.0)", "Windows", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, accuracy := range []int{94, 100} {
				raw, err := json.Marshal(map[string]any{
					"family": tc.family, "name": tc.name, "accuracy": accuracy, "open_and_closed_tcp": true,
				})
				require.NoError(t, err)
				in := testInput(nmapReport(t, string(raw)))
				got := testCatalog(t).DetectedOS(in, resolvedAt, 0)
				want := tc.want
				if accuracy < 100 && (want == "Android" || want == "iOS" || want == "Other") {
					want = ""
				}
				assert.Equal(t, nullable(want), got.Family, "accuracy %d", accuracy)
				require.NotNil(t, got.NmapGuess)
				assert.Equal(t, tc.name, got.NmapGuess.Name)
				if accuracy == 100 && tc.version != "" {
					assert.Equal(t, &tc.version, got.Version)
				}
				if accuracy < 100 || tc.want == "" {
					assert.Nil(t, got.Label)
					assert.Nil(t, got.Version)
				}
			}
		})
	}
}

func TestRejectedReportDoesNotDisplaceFingerprint(t *testing.T) {
	scan := nmapReport(t, `{"name":"Ubuntu","family":"Linux","accuracy":100,"open_and_closed_tcp":true}`)
	direct := osReport("debian", "Linux", "snmp", time.Hour)
	in := testInput(scan, direct)
	reject := selection("reject", "debian", 0)
	reject.Action, reject.Kind = ActionReject, direct.Kind
	in.Decisions = []OperatorDecision{reject}
	r, _ := testResolver(t)
	got := r.Resolve(in, resolvedAt).Identity.OS
	require.Equal(t, AnswerAccepted, got.State)
	assert.Equal(t, new("ubuntu"), got.ProductID)
	assert.Equal(t, got, r.DetectedOS(in, resolvedAt))
	assert.False(t, got.establishedOS().Settled(), "a rejected report can't stop the scan from being renewed")
}

func TestTiedOSReleases(t *testing.T) {
	for _, tc := range []struct{ family, first, second, want string }{
		{"macOS", "Apple macOS 13 (Ventura)", "Apple macOS 14 (Sonoma)", "macOS"},
		{"iOS", "Apple iOS 14.2", "Apple iOS 15.4", ""},
		{"Android", "Android 12", "Android 13", ""},
		{"Android", "Android 12", "Example device", ""},
		{"macOS", "Example device", "Apple macOS 13 (Ventura)", "macOS"},
		{"iOS", "Apple iOS 13.7", "Apple macOS 12", ""},
	} {
		name := tc.first + " or " + tc.second
		t.Run(name, func(t *testing.T) {
			for _, matches := range [][]string{nil, {tc.first, tc.second}} {
				raw, err := json.Marshal(map[string]any{"name": name, "match_names": matches, "family": tc.family,
					"accuracy": 100, "open_and_closed_tcp": true})
				require.NoError(t, err)
				in := testInput(nmapReport(t, string(raw)))
				answer := testCatalog(t).DetectedOS(in, resolvedAt, 0)
				assert.Equal(t, nullable(tc.want), answer.Family)
				assert.Nil(t, answer.Label)
				assert.Nil(t, answer.ProductID)
				assert.Nil(t, answer.Version)
				require.NotNil(t, answer.NmapGuess)
				assert.Equal(t, name, answer.NmapGuess.Name)
			}
		})
	}
}

func TestTiedOSMatchesDoNotNameADeviceType(t *testing.T) {
	r, _ := testResolver(t)
	in := testInput(nmapReport(t, `{"name":"Linux 4.15 - 5.19 or MikroTik RouterOS 7.2 - 7.5 (Linux 5.6.3)",
		"match_names":["Linux 4.15 - 5.19","MikroTik RouterOS 7.2 - 7.5 (Linux 5.6.3)"],
		"family":"Linux","accuracy":100,"open_and_closed_tcp":true}`))
	in.RoleSignals = &devicetype.Signals{
		OpenPorts: []devicetype.Port{{Number: 22, Protocol: "tcp", Category: "remote", Service: "ssh"}},
	}
	got := r.Resolve(in, resolvedAt)
	assert.Equal(t, new("Linux"), got.Identity.OS.Family)
	require.NotNil(t, got.Established.Role)
	assert.NotEqual(t, devicetype.Router, got.Established.Role.Type)
	assert.Zero(t, got.Established.Role.Scores[devicetype.Router])
}

func TestOnlyFinalAnswersCanRenewSupport(t *testing.T) {
	r, assessed := testResolver(t)
	known := osReport(testUbuntu, "Linux", smbSource, time.Hour)
	scan := nmapReport(t, `{"name":"Windows","family":"Windows","accuracy":100,"open_and_closed_tcp":true}`)
	scan.ObservedAt = resolvedAt
	in := testInput(known, scan)
	in.Form = &devicetype.HardwareSignals{MAC: "52:54:00:00:00:01"}
	got := r.Resolve(in, resolvedAt)
	require.Equal(t, new("Windows"), got.Established.OS.Family)
	assert.Equal(t, devicetype.Virtual, got.Identity.Form.Hardware, "the direct OS settles the form first")
	for _, input := range *assessed {
		assert.NotEqual(t, testUbuntu, input.Product)
	}
}

func TestMobileGuessCannotSettleGuestHardware(t *testing.T) {
	for _, reason := range []string{"expired", "rejected", "contradicts model"} {
		t.Run(reason, func(t *testing.T) {
			scan := nmapReport(t, `{"name":"Android 12","family":"Android","accuracy":100,"open_and_closed_tcp":true}`)
			linux := osReport("ubuntu", "Linux", "inventory-import", time.Hour)
			hardware := hardwareReport("apple-mac", "mdns.device", StrengthDevice)
			in := testInput(scan, linux, hardware)
			in.Form = &devicetype.HardwareSignals{MAC: "52:54:00:00:00:01"}
			switch reason {
			case "expired":
				in.Reports[0].ObservedAt = resolvedAt.Add(-90 * 24 * time.Hour)
			case "rejected":
				reject := selection("reject", "android", 0)
				reject.Kind, reject.Action = scan.Kind, ActionReject
				in.Decisions = []OperatorDecision{reject}
			}
			r, _ := testResolver(t)
			got := r.Resolve(in, resolvedAt).Identity
			assert.Equal(t, devicetype.Virtual, got.Form.Hardware)
			if reason == "contradicts model" {
				// The relayed model is only a hint. It cannot veto Android.
				assert.Nil(t, got.OS.Family)
				assert.Equal(t, SuggestionsConflicting, got.OS.SuggestionState)
			} else {
				require.Equal(t, new("Linux"), got.OS.Family)
			}
			assert.Equal(t, AnswerUnidentified, got.Hardware.State)
			if reason == "expired" {
				assert.Nil(t, got.OS.NmapGuess)
			}
		})
	}
}

func TestFingerprintCannotIdentifyFirmware(t *testing.T) {
	for _, name := range []string{
		"OpenWrt 22.03 (Linux 5.10)",
		"Synology DiskStation Manager 7.1 (Linux 5.10)",
		"MikroTik RouterOS 7.12 (Linux 5.10)",
		"OpenWrt",
	} {
		raw := `{"family":"Linux","version":"5.X","accuracy":100,"open_and_closed_tcp":true,"name":"` + name + `"}`
		got := testCatalog(t).DetectedOS(testInput(nmapReport(t, raw)), resolvedAt, 0)
		assert.Nil(t, got.ProductID, name)
		assert.Nil(t, got.Version, name)
		assert.Equal(t, "5.X", got.NmapGuess.Version)
	}
}

func TestMobileOSCompatibleTypes(t *testing.T) {
	for _, kind := range devicetype.All() {
		for _, system := range []string{"Android", "iOS"} {
			raw := `{"family":"` + system + `","name":"` + system + ` 12","accuracy":100,"open_and_closed_tcp":true}`
			in := testInput(nmapReport(t, raw))
			in.Host.DeviceType = kind
			got := testCatalog(t).DetectedOS(in, resolvedAt, 0)
			switch kind {
			case devicetype.Phone, devicetype.Tablet, devicetype.Unknown:
				assert.Equal(t, AnswerAccepted, got.State, kind)
			default:
				assert.Equal(t, AnswerUnidentified, got.State, kind)
			}
		}
	}
}

func TestApplicabilityGuardsOnlyGuesses(t *testing.T) {
	r, _ := testResolver(t)
	scan := nmapReport(t, `{"family":"Linux","name":"Ubuntu","accuracy":100,"open_and_closed_tcp":true}`)
	for _, product := range []string{"hp-printers", "airthings-hub", "wiim", "synology-diskstation"} {
		in := testInput(hardwareReport(product, "device", StrengthDevice), scan)
		in.Host.DeviceType = devicetype.Server
		got := r.Resolve(in, resolvedAt).Identity
		require.Equal(t, AnswerAccepted, got.Hardware.State, product)
		if product == "synology-diskstation" {
			assert.Equal(t, new("synology-dsm"), got.OS.ProductID)
			assert.Equal(t, new(SourceCatalog), got.OS.Source)
		} else {
			assert.Equal(t, AnswerUnidentified, got.OS.State, product)
		}
		assert.False(t, got.OS.FingerprintAccepted)
		assert.Empty(t, got.OS.Suggestions)
		require.NotNil(t, got.OS.NmapGuess)
		in.Host.Virtual = true
		in.Host.DeviceType = devicetype.NAS
		assert.Equal(t, new("ubuntu"), r.DetectedOS(in, resolvedAt).ProductID)
	}
	in := testInput(scan)
	in.Host.DeviceType = devicetype.NAS
	assert.Equal(t, AnswerUnidentified, r.DetectedOS(in, resolvedAt).State)
	in.Reports = append(in.Reports, osReport("ubuntu", "Linux", "smb", time.Hour))
	a := r.DetectedOS(in, resolvedAt)
	require.Equal(t, new("ubuntu"), a.ProductID)
	assert.Equal(t, "smb", a.Evidence.Source)
}

func TestFingerprintNeverNamesFirmwareOrDevices(t *testing.T) {
	for _, name := range []string{"Lovebox", "RouterOS", "DSM", "FRITZ!OS", "OPNsense", "webOS", "UniFi OS"} {
		scan := nmapReport(t, `{"family":"Embedded","name":"`+name+`","accuracy":100,"open_and_closed_tcp":true}`)
		a := testCatalog(t).DetectedOS(testInput(scan), resolvedAt, 0)
		assert.Equal(t, AnswerUnidentified, a.State, name)
		require.NotNil(t, a.NmapGuess)
		assert.Equal(t, name, a.NmapGuess.Name)
	}
}

func TestInventoryGroupDoesNotUseUncatalogedText(t *testing.T) {
	a := OSAnswer{Answer: Answer{State: AnswerAccepted, Label: new("Example OS")}}
	a.show(nil, nil, "")
	assert.Equal(t, new("Other"), a.InventoryGroup())
}
