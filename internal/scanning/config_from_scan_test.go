package scanning

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

func TestConfigFromScan_ProfileRunOptionsReachNmapArgs(t *testing.T) {
	retries := 1
	scan := &db.Scan{
		ID:       uuid.New(),
		Targets:  []string{"192.168.1.10"},
		ScanType: "syn",
		Ports:    "22,80",
		Options:  map[string]interface{}{"os_detection": true},
		RunOptions: &db.ScanRunOptions{
			Timing:           "aggressive",
			Scripts:          []string{"banner", "http-title"},
			ServiceDetection: true,
			DefaultScripts:   true,
			MaxRetries:       &retries,
			MaxRatePPS:       200,
			ScanDelay:        "250ms",
		},
	}

	cfg := ConfigFromScan(scan, "connect")
	require.NotNil(t, cfg.ScanID)
	assert.Equal(t, scan.ID, *cfg.ScanID)
	assert.Equal(t, 250*time.Millisecond, cfg.ScanDelay)

	args := scanArgs(t, buildScanOptions(cfg))
	for _, want := range []string{
		"-sS", "-T4", "-O", "-sV", "-sC",
		"--script=banner,http-title", "--max-retries", "--max-rate", "--scan-delay",
	} {
		assert.True(t, hasArg(args, want), "expected %s in args=%v", want, args)
	}
	assert.True(t, hasArg(args, "22,80"), "ports should be passed; args=%v", args)
}

func TestConfigFromScan_NoRunOptions(t *testing.T) {
	scan := &db.Scan{ID: uuid.New(), Targets: []string{"10.0.0.1"}, Ports: "80"}

	cfg := ConfigFromScan(scan, "")
	assert.Equal(t, scanTypeConnect, cfg.ScanType, "empty scan type and fallback default to connect")
	assert.False(t, cfg.OSDetection)

	args := scanArgs(t, buildScanOptions(cfg))
	for _, unwanted := range []string{"-sV", "-sC", "--script", "--max-retries", "--max-rate", "--scan-delay"} {
		assert.False(t, hasArg(args, unwanted), "unexpected %s in args=%v", unwanted, args)
	}
}

func TestConfigFromScan_FallbackScanType(t *testing.T) {
	scan := &db.Scan{ID: uuid.New(), Targets: []string{"10.0.0.1"}, Ports: "80"}
	assert.Equal(t, "syn", ConfigFromScan(scan, "syn").ScanType)
}

func TestConfigFromScan_ScriptsGetScriptedTimeout(t *testing.T) {
	plain := &db.Scan{ID: uuid.New(), Targets: []string{"10.0.0.1"}, ScanType: "connect", Ports: "80"}
	scripted := &db.Scan{
		ID: uuid.New(), Targets: []string{"10.0.0.1"}, ScanType: "connect", Ports: "80",
		RunOptions: &db.ScanRunOptions{Scripts: []string{"banner"}},
	}
	assert.Greater(t, ConfigFromScan(scripted, "").TimeoutSec, ConfigFromScan(plain, "").TimeoutSec)
}

func TestConfigFromScan_ZeroMaxRetriesIsPassed(t *testing.T) {
	zero := 0
	scan := &db.Scan{
		ID: uuid.New(), Targets: []string{"10.0.0.1"}, ScanType: "connect", Ports: "80",
		RunOptions: &db.ScanRunOptions{MaxRetries: &zero},
	}
	args := scanArgs(t, buildScanOptions(ConfigFromScan(scan, "")))
	assert.True(t, hasArg(args, "--max-retries"), "an explicit 0 retries must reach nmap; args=%v", args)
}

func TestBuildScanOptions_AggressiveSkipsRedundantServiceAndScriptFlags(t *testing.T) {
	cfg := &ScanConfig{
		Targets: []string{"10.0.0.1"}, Ports: "80", ScanType: scanTypeAggressive,
		ServiceDetection: true, DefaultScripts: true,
	}
	args := scanArgs(t, buildScanOptions(cfg))
	assert.False(t, hasArg(args, "-sC"), "-A already runs the default scripts; args=%v", args)
}

func TestBuildScanOptions_EmptyPortsUsesNmapDefault(t *testing.T) {
	cfg := &ScanConfig{Targets: []string{"10.0.0.1"}, ScanType: scanTypeConnect}
	require.NoError(t, cfg.Validate())
	args := scanArgs(t, buildScanOptions(cfg))
	assert.False(t, hasArg(args, "-p"), "no -p flag when ports are empty; args=%v", args)
}

func TestConfigFromScan_SlowTimingGetsPacedTimeout(t *testing.T) {
	scanWith := func(opts *db.ScanRunOptions, ports string) *db.Scan {
		return &db.Scan{
			ID: uuid.New(), Targets: []string{"10.0.0.1"}, ScanType: "connect", Ports: ports,
			RunOptions: opts,
		}
	}
	normal := ConfigFromScan(scanWith(&db.ScanRunOptions{Timing: "normal"}, "22,80,443,8080,8443,9000"), "")
	sneaky := ConfigFromScan(scanWith(&db.ScanRunOptions{Timing: "sneaky"}, "22,80,443,8080,8443,9000"), "")

	assert.Equal(t, minTimeoutSeconds, normal.TimeoutSec, "normal timing keeps the base timeout")
	// 6 ports × 15 s between probes on top of the 60 s base.
	assert.Equal(t, minTimeoutSeconds+6*15, sneaky.TimeoutSec)

	delayed := ConfigFromScan(scanWith(&db.ScanRunOptions{ScanDelay: "2s"}, ""), "")
	assert.Equal(t, 1000+nmapDefaultPortCount*2, delayed.TimeoutSec,
		"a scan delay over nmap's default 1000 ports needs about 2000 s more than the base")

	paranoid := ConfigFromScan(scanWith(&db.ScanRunOptions{Timing: "paranoid"}, "1-1000"), "")
	assert.Equal(t, maxPacedTimeoutSeconds, paranoid.TimeoutSec, "paced timeouts are capped")
}

func TestConfigFromScan_ScanDelayBelowTimingDelayUsesTiming(t *testing.T) {
	scan := &db.Scan{
		ID: uuid.New(), Targets: []string{"10.0.0.1", "10.0.0.2"}, ScanType: "connect", Ports: "22",
		RunOptions: &db.ScanRunOptions{Timing: "sneaky", ScanDelay: "1s"},
	}
	// 2 targets × 1 port × 15 s (sneaky wins over the 1 s delay).
	assert.Equal(t, minTimeoutSeconds+30, ConfigFromScan(scan, "").TimeoutSec)
}
