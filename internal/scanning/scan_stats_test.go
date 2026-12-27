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

	"github.com/anstrom/scanorama/internal/nmapexec"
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

func TestNewAdhocScanJobServiceDetection(t *testing.T) {
	for _, tc := range []struct {
		scanType string
		detect   bool
	}{
		{scanTypeSYN, true},
		{scanTypeSYN, false},
		{scanTypeComprehensive, false},
	} {
		config := &ScanConfig{ScanType: tc.scanType, ServiceDetection: tc.detect}
		job, err := newAdhocScanJob(config, &ScanResult{}, uuid.Nil)
		require.NoError(t, err)

		var details map[string]any
		require.NoError(t, json.Unmarshal(job.ExecutionDetails, &details))
		assert.Equal(t, tc.scanType, details["scan_type"])
		if tc.detect {
			assert.Equal(t, map[string]any{"service_detection": true}, details["run_options"])
		} else {
			assert.NotContains(t, details, "run_options")
		}
	}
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

	t.Run("with skipped targets", func(t *testing.T) {
		out, err := scanStatsJSON(&ScanResult{SkippedTargets: nmapexec.Skipped{
			Targets: []nmapexec.SkippedTarget{{Target: "nosuch.example", Reason: "host name does not resolve"}},
			Total:   3,
		}})
		require.NoError(t, err)

		var raw map[string]any
		require.NoError(t, json.Unmarshal([]byte(out), &raw))
		assert.Equal(t, []any{
			map[string]any{"target": "nosuch.example", "reason": "host name does not resolve"},
		}, raw["skipped_targets"])
		assert.Equal(t, float64(3), raw["skipped_target_count"])
	})

	t.Run("preserves sub-second duration", func(t *testing.T) {
		out, err := scanStatsJSON(&ScanResult{
			StartTime: time.Now().Add(-time.Second),
			Duration:  250 * time.Millisecond,
		})
		require.NoError(t, err)

		var raw map[string]any
		require.NoError(t, json.Unmarshal([]byte(out), &raw))
		assert.Equal(t, 0.25, raw["duration_seconds"])
	})

	t.Run("without nmap version", func(t *testing.T) {
		out, err := scanStatsJSON(&ScanResult{})
		require.NoError(t, err)

		var raw map[string]any
		require.NoError(t, json.Unmarshal([]byte(out), &raw))
		assert.NotContains(t, raw, "nmap_version", "an unknown version is left out, not stored as \"\"")
		assert.Contains(t, raw, "hosts_up")
		assert.Equal(t, float64(0), raw["duration_seconds"])
	})
}

type expectedScanStats struct {
	version    string
	minSeconds float64
}

func (m expectedScanStats) Match(v driver.Value) bool {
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
		NmapVersion     string  `json:"nmap_version"`
		DurationSeconds float64 `json:"duration_seconds"`
	}
	return json.Unmarshal(b, &stats) == nil && stats.NmapVersion == m.version && stats.DurationSeconds >= m.minSeconds
}

func TestStoreScanResults_Mock_StoresNmapVersionAndDuration(t *testing.T) {
	database, mock, cleanup := newMockScanDB(t)
	defer cleanup()

	scanID := uuid.New()
	config := &ScanConfig{Targets: []string{"10.0.0.1"}, Ports: "80", ScanType: "connect", ScanID: &scanID}
	// RunScanWithContext stores results before its deferred Complete runs.
	result := &ScanResult{StartTime: time.Now().Add(-time.Second), Hosts: []Host{}, NmapVersion: "7.993"}

	mock.ExpectExec(`UPDATE scan_jobs`).
		WithArgs(expectedScanStats{version: "7.993", minSeconds: 1}, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))

	require.NoError(t, storeScanResults(context.Background(), database, config, result, &scanID))
	assert.NoError(t, mock.ExpectationsWereMet())
}
