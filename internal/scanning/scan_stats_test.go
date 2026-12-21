package scanning

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Ullaakut/nmap/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConvertNmapResults_NmapVersion(t *testing.T) {
	doc := `<?xml version="1.0"?><nmaprun scanner="nmap" args="nmap -sT" version="7.94SVN">` +
		`<runstats><finished time="1"/><hosts up="0" down="0" total="0"/></runstats></nmaprun>`
	var run nmap.Run
	require.NoError(t, nmap.Parse([]byte(doc), &run))

	res := &ScanResult{}
	convertNmapResults(&run, res)

	assert.Equal(t, "7.94SVN", res.NmapVersion)
}

func TestScanStatsJSON(t *testing.T) {
	t.Run("with nmap version", func(t *testing.T) {
		out, err := scanStatsJSON(&ScanResult{
			Stats:       HostStats{Up: 2, Down: 1, Total: 3},
			Duration:    90 * time.Second,
			NmapVersion: "7.94SVN",
		})
		require.NoError(t, err)

		var raw map[string]any
		require.NoError(t, json.Unmarshal([]byte(out), &raw))
		assert.Equal(t, map[string]any{
			"hosts_up":         float64(2),
			"hosts_down":       float64(1),
			"total_hosts":      float64(3),
			"duration_seconds": float64(90),
			"nmap_version":     "7.94SVN",
		}, raw)
	})

	t.Run("without nmap version", func(t *testing.T) {
		out, err := scanStatsJSON(&ScanResult{})
		require.NoError(t, err)

		var raw map[string]any
		require.NoError(t, json.Unmarshal([]byte(out), &raw))
		assert.NotContains(t, raw, "nmap_version", "an unknown version is left out, not stored as \"\"")
		assert.Contains(t, raw, "hosts_up")
	})
}

// statsWithNmapVersion matches a scan_stats argument whose nmap_version is
// want.
type statsWithNmapVersion struct{ want string }

func (m statsWithNmapVersion) Match(v driver.Value) bool {
	var b []byte
	switch x := v.(type) {
	case []byte:
		b = x
	case string:
		b = []byte(x)
	default:
		return false
	}
	var stats struct {
		NmapVersion string `json:"nmap_version"`
	}
	return json.Unmarshal(b, &stats) == nil && stats.NmapVersion == m.want
}

// TestStoreScanResults_Mock_StoresNmapVersion verifies that the scan job's
// stats record the nmap version that ran the scan.
func TestStoreScanResults_Mock_StoresNmapVersion(t *testing.T) {
	database, mock, cleanup := newMockScanDB(t)
	defer cleanup()

	scanID := uuid.New()
	config := &ScanConfig{Targets: []string{"10.0.0.1"}, Ports: "80", ScanType: "connect", ScanID: &scanID}
	result := &ScanResult{StartTime: time.Now(), Hosts: []Host{}, NmapVersion: "7.993"}

	mock.ExpectExec(`UPDATE scan_jobs`).
		WithArgs(statsWithNmapVersion{want: "7.993"}, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))

	require.NoError(t, storeScanResults(context.Background(), database, config, result, &scanID))
	assert.NoError(t, mock.ExpectationsWereMet())
}
