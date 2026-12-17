package scanning

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/Ullaakut/nmap/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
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

func TestApplyOSData_NoDetectionLeavesDetailsAlone(t *testing.T) {
	existing := db.JSONB(`{"family":"Linux"}`)
	dbHost := &db.Host{OSDetails: existing}
	applyOSData(dbHost, &Host{})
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
<extraports state="closed" count="997"><extrareasons reason="reset" count="997"/></extraports>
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
	var run nmap.Run
	require.NoError(t, nmap.Parse([]byte(fmt.Sprintf(nmapHostXML, portsUsed)), &run))
	require.Len(t, run.Hosts, 1)
	return &run.Hosts[0]
}

func TestOSPortEvidence(t *testing.T) {
	t.Run("portused with open and closed tcp", func(t *testing.T) {
		assert.True(t, osPortEvidence(parseNmapHost(t, nmapPortsUsed)))
	})
	t.Run("closed ports only in extraports", func(t *testing.T) {
		h := parseNmapHost(t, "")
		require.Empty(t, h.OS.PortsUsed)
		require.NotEmpty(t, h.ExtraPorts)
		assert.True(t, osPortEvidence(h), "997 closed ports folded into <extraports> count")
	})
	t.Run("portused without a closed tcp port", func(t *testing.T) {
		h := parseNmapHost(t, `<portused state="open" proto="tcp" portid="22"/>
<portused state="closed" proto="udp" portid="31337"/>`)
		assert.False(t, osPortEvidence(h))
	})
	t.Run("no open port", func(t *testing.T) {
		h := parseNmapHost(t, "")
		h.Ports = nil
		assert.False(t, osPortEvidence(h))
	})
}

func TestConvertNmapHost_StoresOSPortEvidence(t *testing.T) {
	result := convertNmapHost(parseNmapHost(t, ""))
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
