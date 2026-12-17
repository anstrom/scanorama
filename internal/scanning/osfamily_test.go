package scanning

import (
	"encoding/json"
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
	assert.NotContains(t, raw, "generation", "empty fields are omitted")
}

func TestApplyOSData_NoClassLeavesDetailsAlone(t *testing.T) {
	existing := db.JSONB(`{"family":"Linux"}`)
	dbHost := &db.Host{OSDetails: existing}

	applyOSData(dbHost, &Host{OSName: "Windows 10", OSFamily: osfamily.Windows, OSMethod: osMethodSMB})

	assert.Equal(t, existing, dbHost.OSDetails)
	require.NotNil(t, dbHost.OSMethod)
	assert.Equal(t, "smb", *dbHost.OSMethod)
	assert.Nil(t, dbHost.OSConfidence, "zero accuracy must not be stored")
}
