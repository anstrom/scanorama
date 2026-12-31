package scanning

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Ullaakut/nmap/v4"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/nmapexec"
	"github.com/anstrom/scanorama/internal/osfamily"
)

func TestConvertNmapHost_ProductLineFamilyNormalized(t *testing.T) {
	match := nmap.OSMatch{
		Name:     "Crestron XPanel control system",
		Accuracy: 97,
		Classes: []nmap.OSClass{
			{Vendor: "Crestron", Family: "2-Series", Type: "specialized"},
		},
	}
	h := makeNmapHost("192.168.0.115", nil, []nmap.OSMatch{match})

	result := convertNmapHost(&h)
	require.NotNil(t, result)
	assert.Equal(t, osfamily.Embedded, result.OSFamily)
	assert.Equal(t, "2-Series", result.OSRawFamily)
	assert.Equal(t, "Crestron", result.OSVendor)
	assert.Equal(t, "specialized", result.OSDeviceClass)
	assert.Equal(t, osMethodNmap, result.OSMethod)
}

func TestConvertNmapHost_AmbiguousFamilies(t *testing.T) {
	const name = "Apple macOS 10.13 (High Sierra) - 10.15 (Catalina) or iOS 11.0 - 13.4 (Darwin 17.0.0 - 19.6.0)"
	phone := nmap.OSClass{Vendor: "Apple", Family: "iOS", Type: "phone", OSGeneration: "11.X"}
	mac := nmap.OSClass{Vendor: "Apple", Family: "Mac OS X", Type: "general purpose", OSGeneration: "10.13.X"}
	for _, tt := range []struct {
		name    string
		classes []nmap.OSClass
	}{
		{"phone first", []nmap.OSClass{phone, mac}},
		{"Mac first", []nmap.OSClass{mac, phone}},
		{"different family last", []nmap.OSClass{mac, {Family: "macOS"}, phone}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := makeNmapHost("192.168.0.115", nil, []nmap.OSMatch{{Name: name, Accuracy: 94, Classes: tt.classes}})
			host := convertNmapHost(&h)
			require.NotNil(t, host)
			assert.Empty(t, host.OSFamily)
			assert.Empty(t, host.OSVersion)
			assert.Empty(t, host.OSDeviceClass)

			// A rescan must replace the old phone guess.
			family, version := phone.Family, phone.OSGeneration
			row := &db.Host{OSFamily: &family, OSVersion: &version, OSDetails: db.JSONB(`{"device_class":"phone"}`)}
			applyOSData(row, host)
			require.NotNil(t, row.OSFamily)
			require.NotNil(t, row.OSVersion)
			assert.Empty(t, *row.OSFamily)
			assert.Empty(t, *row.OSVersion)
			require.NotNil(t, row.OSName)
			assert.Equal(t, name, *row.OSName)

			var details map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(row.OSDetails, &details))
			for _, key := range []string{"os_family", "family", "vendor", "generation", "device_class"} {
				assert.NotContains(t, details, key)
			}
			assert.JSONEq(t, fmt.Sprintf("%q", name), string(details["name"]))
			assert.JSONEq(t, "94", string(details["accuracy"]))
			assert.JSONEq(t, `"nmap"`, string(details["method"]))
			assert.Contains(t, details, "open_and_closed_tcp")
			assert.JSONEq(t, "true", string(details["ambiguous_classes"]))
			var classes []map[string]string
			require.NoError(t, json.Unmarshal(details["classes"], &classes))
			require.Len(t, classes, len(tt.classes))
			for i, class := range tt.classes {
				assert.Equal(t, map[string]string{
					"vendor": class.Vendor, "osfamily": class.Family, "type": class.Type, "osgen": class.OSGeneration,
				}, classes[i])
			}
		})
	}
}

func TestConvertNmapHost_SpecializedFamilies(t *testing.T) {
	linux := nmap.OSClass{Vendor: "Linux", Family: "Linux", Type: "general purpose", OSGeneration: "4.X"}
	android := nmap.OSClass{Vendor: "Google", Family: "Android", Type: "phone", OSGeneration: "11"}
	wap := nmap.OSClass{Vendor: "Actiontec", Family: "embedded", Type: "WAP", OSGeneration: "3"}
	for _, tt := range []struct {
		name       string
		classes    []nmap.OSClass
		wantFamily string
		wantClass  nmap.OSClass
	}{
		{"Android 11 (Linux 4.19)", []nmap.OSClass{linux, android}, osfamily.Android, android},
		{"Android appliance", []nmap.OSClass{android, wap}, osfamily.Android, android},
		{"Android appliance on Linux", []nmap.OSClass{wap, linux, android}, osfamily.Android, android},
		{"Actiontec WAP (Linux 2.6)", []nmap.OSClass{wap, linux}, osfamily.Embedded, wap},
		{"BSD appliance", []nmap.OSClass{{Family: "FreeBSD"}, wap}, osfamily.Embedded, wap},
		{"Windows appliance", []nmap.OSClass{{Family: "Windows"}, wap}, osfamily.Embedded, wap},
		{"Other appliance", []nmap.OSClass{{Family: "Other"}, wap}, osfamily.Embedded, wap},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := makeNmapHost("192.168.0.115", nil, []nmap.OSMatch{{Name: tt.name, Classes: tt.classes}})
			host := convertNmapHost(&h)
			require.NotNil(t, host)
			assert.Equal(t, tt.wantFamily, host.OSFamily)
			assert.Equal(t, tt.wantClass.Family, host.OSRawFamily)
			assert.Equal(t, tt.wantClass.Vendor, host.OSVendor)
			assert.Equal(t, tt.wantClass.OSGeneration, host.OSVersion)
			assert.Equal(t, tt.wantClass.Type, host.OSDeviceClass)
			assert.NotContains(t, string(marshalOSDetails(host)), `"classes"`)
			assert.NotContains(t, string(marshalOSDetails(host)), `"ambiguous_classes"`)
		})
	}
}

// expectOSDetection expects that a detection is stored as an observation.
func expectOSDetection(mock sqlmock.Sqlmock, at time.Time) *sqlmock.ExpectedQuery {
	mock.ExpectBegin()
	return mock.ExpectQuery(`INSERT INTO identity_observations`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "observed_at"}).AddRow(uuid.NewString(), at))
}

func TestPersistOSData_AmbiguousRescanClearsPreviousGuess(t *testing.T) {
	database, mock, cleanup := newMockScanDB(t)
	defer cleanup()

	const name = "Windows or Linux"
	h := makeNmapHost("192.168.0.115", nil, []nmap.OSMatch{{
		Name: name, Classes: []nmap.OSClass{{Family: "Windows"}, {Family: "Linux"}},
	}})
	host := convertNmapHost(&h)
	require.NotNil(t, host)
	host.answeredAt = time.Now()
	family, version := "Windows", "10"
	row := &db.Host{ID: uuid.New(), OSFamily: &family, OSVersion: &version}

	// Empty strings clear the old guess.
	anyArg := sqlmock.AnyArg()
	expectOSDetection(mock, host.answeredAt).
		WithArgs(row.ID, host.Address, nil, nil, nil, "", name, "", nil, anyArg, anyArg, "nmap")
	mock.ExpectExec(`UPDATE hosts SET .*ELSE NULLIF\(\$2, ''\) END.*ELSE NULLIF\(\$4, ''\) END`).
		WithArgs(row.ID, "", name, "", nil, "nmap", anyArg, anyArg, anyArg).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	persistOSData(context.Background(), db.NewHostRepository(database), row, host)
	require.NoError(t, mock.ExpectationsWereMet())
}

// The OS write leaves the MAC and vendor out: the host as UpsertForScan read
// it may be stale.
func TestPersistOSData_LeavesMACAndVendorOut(t *testing.T) {
	database, mock, cleanup := newMockScanDB(t)
	defer cleanup()

	mac, err := net.ParseMAC("bc:24:11:00:00:01")
	require.NoError(t, err)
	vendor := "Proxmox Server Solutions GmbH"
	row := &db.Host{ID: uuid.New(), MACAddress: &db.MACAddr{HardwareAddr: mac}, Vendor: &vendor}
	host := &Host{Address: "192.168.0.115", OSName: "Linux 6.1", OSFamily: "linux", answeredAt: time.Now()}

	anyArg := sqlmock.AnyArg()
	expectOSDetection(mock, host.answeredAt).
		WithArgs(row.ID, host.Address, nil, nil, nil, "linux", "Linux 6.1", "", nil, anyArg, anyArg, nil)
	mock.ExpectExec(`UPDATE hosts SET os_family`).
		WithArgs(row.ID, "linux", "Linux 6.1", "", nil, nil, anyArg, anyArg, anyArg).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	persistOSData(context.Background(), db.NewHostRepository(database), row, host)
	require.NoError(t, mock.ExpectationsWereMet())
	require.NotNil(t, row.MACAddress, "the caller's host keeps its MAC")
	assert.Equal(t, "bc:24:11:00:00:01", row.MACAddress.String())
	assert.Equal(t, &vendor, row.Vendor)
}

func TestConvertNmapHost_SameNormalizedFamily(t *testing.T) {
	match := nmap.OSMatch{Name: "Apple OS X 10.10", Classes: []nmap.OSClass{
		{Family: "Mac OS X", Type: "general purpose", OSGeneration: "10.10"},
		{Family: "macOS", OSGeneration: "10.11"},
	}}
	h := makeNmapHost("192.168.0.115", nil, []nmap.OSMatch{match})
	host := convertNmapHost(&h)
	require.NotNil(t, host)
	assert.Equal(t, osfamily.MacOS, host.OSFamily)
	assert.Equal(t, "Mac OS X", host.OSRawFamily)
	assert.Equal(t, "general purpose", host.OSDeviceClass)
	assert.Equal(t, "10.10", host.OSVersion)
	assert.NotContains(t, string(marshalOSDetails(host)), `"classes"`)
}

func TestApplyOSData_KeepsNmapClassInOSDetails(t *testing.T) {
	host := &Host{
		OSName:        "Microsoft Xbox 360 Dashboard",
		OSFamily:      osfamily.Embedded,
		OSRawFamily:   "Xbox 360",
		OSVendor:      "Microsoft",
		OSDeviceClass: "game console",
		OSAccuracy:    100,
		OSMethod:      osMethodNmap,
	}
	dbHost := &db.Host{}

	applyOSData(dbHost, host)

	require.NotNil(t, dbHost.OSFamily)
	assert.Equal(t, osfamily.Embedded, *dbHost.OSFamily)
	require.NotNil(t, dbHost.OSMethod)
	assert.Equal(t, "nmap", *dbHost.OSMethod)
	require.NotNil(t, dbHost.OSConfidence)
	assert.Equal(t, 100, *dbHost.OSConfidence)

	var raw map[string]any
	require.NoError(t, json.Unmarshal(dbHost.OSDetails, &raw))
	assert.Equal(t, "Xbox 360", raw["family"])
	assert.Equal(t, "Microsoft", raw["vendor"])
	assert.Equal(t, "game console", raw["device_class"])
	assert.Equal(t, "Microsoft Xbox 360 Dashboard", raw["name"], "kept for hosts with a manual OS")
	assert.Equal(t, osfamily.Embedded, raw["os_family"], "kept for hosts with a manual OS")
	assert.NotContains(t, raw, "generation", "empty fields are omitted")
}

func TestSMBAlongsideEmptyFingerprint(t *testing.T) {
	h := Host{Status: db.HostStatusUp, OSName: "Windows Server", OSFamily: osfamily.Windows,
		OSMethod: osMethodSMB, OSAccuracy: 60}
	h.recordOSAttempt(true)
	assert.Equal(t, osMethodNmap, h.OSMethod)
	assert.Empty(t, h.OSName)
	assert.Empty(t, h.OSFamily)
	assert.Zero(t, h.OSAccuracy)
	assert.JSONEq(t, `{"method":"nmap","smb_os":"Windows Server","smb_family":"Windows"}`, string(marshalOSDetails(&h)))
}

func TestApplyOSData_SMBReplacesAnOlderNmapMatch(t *testing.T) {
	// #1411: an SMB-only detection used to leave os_details alone, so the
	// panel showed SMB's OS next to an older nmap match.
	existing := db.JSONB(`{"name":"Linux 2.6.32","os_family":"Linux","family":"Linux"}`)
	dbHost := &db.Host{OSDetails: existing}

	applyOSData(dbHost, &Host{
		OSName: "Windows 10 Pro 19045", OSFamily: osfamily.Windows, OSMethod: osMethodSMB, OSAccuracy: 60,
	})

	var raw map[string]any
	require.NoError(t, json.Unmarshal(dbHost.OSDetails, &raw))
	assert.Equal(t, map[string]any{
		"name": "Windows 10 Pro 19045", "os_family": "Windows", "method": "smb", "accuracy": float64(60),
	}, raw)
	require.NotNil(t, dbHost.OSMethod)
	assert.Equal(t, "smb", *dbHost.OSMethod)
}

// #1773: fields a new detection leaves empty must not keep the values of the
// previous one. Each is an empty string, which UpdateDetectedOS stores as NULL.
func TestApplyOSData_DetectionReplacesFamilyNameAndVersion(t *testing.T) {
	for _, tt := range []struct {
		name       string
		match      nmap.OSMatch
		wantFamily string
	}{
		{"class without a version", nmap.OSMatch{Name: "lwIP 1.4.0 - 2.1", Accuracy: 95, Classes: []nmap.OSClass{
			{Vendor: "lwIP", Family: "lwIP", Type: "specialized"},
		}}, osfamily.Embedded},
		{"no class", nmap.OSMatch{Name: "Unknown device", Accuracy: 90}, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			family, name, version := osfamily.Windows, "Microsoft Windows 10 1709", "10"
			dbHost := &db.Host{OSFamily: &family, OSName: &name, OSVersion: &version}
			h := makeNmapHost("192.0.2.115", nil, []nmap.OSMatch{tt.match})
			host := convertNmapHost(&h)
			require.NotNil(t, host)

			applyOSData(dbHost, host)

			require.NotNil(t, dbHost.OSFamily)
			assert.Equal(t, tt.wantFamily, *dbHost.OSFamily)
			require.NotNil(t, dbHost.OSName)
			assert.Equal(t, tt.match.Name, *dbHost.OSName)
			require.NotNil(t, dbHost.OSVersion)
			assert.Empty(t, *dbHost.OSVersion)
		})
	}
}

// #1941: an OS was detected when nmap was done with the host, which for one of
// many targets can be long before its result is stored.
func TestApplyOSData_DetectionTime(t *testing.T) {
	end := time.Now().Add(-time.Hour).Truncate(time.Second)
	h := makeNmapHost("192.0.2.115", nil, []nmap.OSMatch{{Name: "Linux 6.1", Accuracy: 95}})
	h.EndTime = nmap.Timestamp(end)
	started := end.Add(-time.Minute)
	for name, tc := range map[string]struct{ reported, want time.Time }{
		"endtime":    {end, end},
		"no endtime": {time.Time{}, started},
		"endtime 0":  {time.Unix(0, 0), started},
	} {
		h.EndTime = nmap.Timestamp(tc.reported)
		hosts := []Host{*convertNmapHost(&h)}
		markAnswerTimes(hosts, started, time.Now())
		dbHost := &db.Host{}
		applyOSData(dbHost, &hosts[0])
		require.NotNil(t, dbHost.OSDetectedAt, name)
		assert.True(t, tc.want.Equal(*dbHost.OSDetectedAt), name)
	}
}

func TestApplyOSData_NoDetectionLeavesDetailsAlone(t *testing.T) {
	existing := db.JSONB(`{"family":"Linux"}`)
	family, version, detectedAt := "Linux", "5.X", time.Now().Add(-time.Hour)
	dbHost := &db.Host{OSFamily: &family, OSVersion: &version, OSDetectedAt: &detectedAt, OSDetails: existing}
	h := makeNmapHost("192.168.0.115", nil, nil)
	host := convertNmapHost(&h)
	require.NotNil(t, host)
	applyOSData(dbHost, host)
	assert.Equal(t, &family, dbHost.OSFamily)
	assert.Equal(t, &version, dbHost.OSVersion)
	assert.Equal(t, &detectedAt, dbHost.OSDetectedAt)
	assert.Equal(t, existing, dbHost.OSDetails)
	assert.Nil(t, dbHost.OSConfidence, "zero accuracy must not be stored")
}

// nmapHostXML is a typical nmap -O result: three open ports, the 997 closed
// ones folded into <extraports>, and the ports nmap used in <portused>.
const nmapHostXML = `<?xml version="1.0"?>
<nmaprun>
<host>
<status state="up" reason="arp-response"/>
<address addr="192.168.0.40" addrtype="ipv4"/>
<ports>
<extraports state="closed" count="997">
<extrareasons reason="reset" count="997" proto="tcp" ports="1-21,23-79,81-442,444-1000"/></extraports>
<port protocol="tcp" portid="22"><state state="open" reason="syn-ack"/><service name="ssh"/></port>
<port protocol="tcp" portid="80"><state state="open" reason="syn-ack"/><service name="http"/></port>
<port protocol="tcp" portid="443"><state state="open" reason="syn-ack"/><service name="https"/></port>
</ports>
<os>
%s
<osmatch name="Linux 5.3 - 5.4" accuracy="100" line="1">
<osclass type="general purpose" vendor="Linux" osfamily="Linux" osgen="5.X" accuracy="100"/>
</osmatch>
</os>
</host>
</nmaprun>`

const nmapPortsUsed = `<portused state="open" proto="tcp" portid="22"/>
<portused state="closed" proto="tcp" portid="1"/>
<portused state="closed" proto="udp" portid="31337"/>`

func parseNmapHost(t *testing.T, portsUsed string) *nmap.Host {
	t.Helper()
	run, parseErr := nmapexec.Parse([]byte(fmt.Sprintf(nmapHostXML, portsUsed)))
	require.NoError(t, parseErr)
	require.Len(t, run.Hosts, 1)
	return &run.Hosts[0]
}

// summarizedPorts is the fixture's <extraports>, as a scan passes them on.
func summarizedPorts(t *testing.T) []foldedPorts {
	t.Helper()
	run, parseErr := nmapexec.Parse([]byte(fmt.Sprintf(nmapHostXML, "")))
	require.NoError(t, parseErr)
	return foldedPortsByAddress(run)["192.168.0.40"]
}

func TestOSPortEvidence(t *testing.T) {
	t.Run("portused with open and closed tcp", func(t *testing.T) {
		assert.True(t, osPortEvidence(parseNmapHost(t, nmapPortsUsed), nil))
	})
	t.Run("closed ports only in extraports", func(t *testing.T) {
		h := parseNmapHost(t, "")
		require.Empty(t, h.OS.PortsUsed)
		assert.True(t, osPortEvidence(h, summarizedPorts(t)), "997 closed ports folded into <extraports> count")
	})
	t.Run("portused without a closed tcp port", func(t *testing.T) {
		h := parseNmapHost(t, `<portused state="open" proto="tcp" portid="22"/>
<portused state="closed" proto="udp" portid="31337"/>`)
		assert.False(t, osPortEvidence(h, summarizedPorts(t)))
	})
	t.Run("no open port", func(t *testing.T) {
		h := parseNmapHost(t, "")
		h.Ports = nil
		assert.False(t, osPortEvidence(h, summarizedPorts(t)))
	})
}

// A combined TCP and UDP scan summarizes each protocol on its own (#1412).
func TestConvertNmapResults_OSPortEvidenceFromSummarizedPorts(t *testing.T) {
	const report = `<?xml version="1.0"?>
<nmaprun><host>
<status state="up" reason="arp-response"/>
<address addr="192.168.0.41" addrtype="ipv4"/>
<ports>
%s
<port protocol="tcp" portid="22"><state state="open" reason="syn-ack"/></port>
</ports>
<os><osmatch name="Linux 5.3 - 5.4" accuracy="100" line="1">
<osclass type="general purpose" vendor="Linux" osfamily="Linux" osgen="5.X" accuracy="100"/>
</osmatch></os>
</host></nmaprun>`
	tests := []struct {
		name       string
		extraports string
		want       bool
	}{
		{
			name: "only udp ports closed",
			extraports: `<extraports state="filtered" count="99">
<extrareasons reason="no-response" count="99" proto="tcp" ports="23-121"/></extraports>
<extraports state="closed" count="100">
<extrareasons reason="port-unreach" count="100" proto="udp" ports="1-100"/></extraports>`,
		},
		{
			name: "tcp ports closed as well",
			extraports: `<extraports state="closed" count="99">
<extrareasons reason="reset" count="99" proto="tcp" ports="23-121"/></extraports>
<extraports state="closed" count="100">
<extrareasons reason="port-unreach" count="100" proto="udp" ports="1-100"/></extraports>`,
			want: true,
		},
		{
			name: "protocol not reported",
			extraports: `<extraports state="closed" count="99">
<extrareasons reason="reset" count="99"/></extraports>`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			run, parseErr := nmapexec.Parse([]byte(fmt.Sprintf(report, tt.extraports)))
			require.NoError(t, parseErr)
			result := NewScanResult()

			convertNmapResults(run, result)

			require.Len(t, result.Hosts, 1)
			require.NotNil(t, result.Hosts[0].OSPortEvidence)
			assert.Equal(t, tt.want, *result.Hosts[0].OSPortEvidence)
		})
	}
}

func TestConvertNmapHost_StoresOSPortEvidence(t *testing.T) {
	result := convertNmapHost(parseNmapHost(t, ""), summarizedPorts(t)...)
	require.NotNil(t, result)
	require.NotNil(t, result.OSPortEvidence)
	assert.True(t, *result.OSPortEvidence)

	dbHost := &db.Host{}
	applyOSData(dbHost, result)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(dbHost.OSDetails, &raw))
	assert.Equal(t, true, raw["open_and_closed_tcp"])
	assert.Equal(t, "general purpose", raw["device_class"])
}

// #1394: without times in the report a scan has no duration. The number of
// ports it probed is still known.
func TestConvertNmapHost_PortCountWithoutDuration(t *testing.T) {
	host := convertNmapHost(&nmap.Host{
		Addresses:  []nmap.Address{{Addr: "192.0.2.1", AddrType: "ipv4"}},
		Ports:      []nmap.Port{{ID: 22, Protocol: "tcp"}},
		ExtraPorts: []nmap.ExtraPort{{State: "closed", Count: 999}},
	})

	require.NotNil(t, host)
	assert.Nil(t, host.ScanDurationMs)
	assert.Equal(t, 1000, host.PortCount)
}
