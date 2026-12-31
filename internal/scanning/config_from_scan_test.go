package scanning

import (
	"slices"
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

func TestConfigFromScan_HostTimeout(t *testing.T) {
	for _, tt := range []struct {
		name, timing string
		limit        time.Duration
		want         string
	}{
		{"profile", "normal", 90500 * time.Millisecond, "90500ms"},
		{"unset uses scan deadline", "normal", 0, "15m"},
		{"shorter scan deadline", "insane", 30 * time.Minute, "5m"},
		{"older profile above limit", "paranoid", time.Hour, "30m"},
		{"older profile below resolution", "normal", time.Microsecond, "1ms"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := ConfigFromScan(&db.Scan{
				Targets: []string{"192.0.2.1"}, Ports: "80",
				RunOptions: &db.ScanRunOptions{Timing: tt.timing, HostTimeout: tt.limit},
			}, "")
			args := scanArgs(t, buildScanOptions(cfg))
			i := slices.Index(args, "--host-timeout")
			require.NotEqual(t, -1, i)
			require.Greater(t, len(args), i+1)
			assert.Equal(t, tt.want, args[i+1])
			assert.NotContains(t, args[i+1:], "--host-timeout")
		})
	}
}

func TestConfigFromScan_NoRunOptions(t *testing.T) {
	scan := &db.Scan{ID: uuid.New(), Targets: []string{"10.0.0.1"}, Ports: "80"}

	cfg := ConfigFromScan(scan, "")
	assert.Equal(t, scanTypeConnect, cfg.ScanType, "empty scan type and fallback default to connect")
	assert.False(t, cfg.OSDetection)
	assert.Equal(t, minTimeoutSeconds, cfg.TimeoutSec)

	args := scanArgs(t, buildScanOptions(cfg))
	for _, unwanted := range []string{"-sV", "-sC", "--script", "--max-retries", "--max-rate", "--scan-delay"} {
		assert.False(t, hasArg(args, unwanted), "unexpected %s in args=%v", unwanted, args)
	}
}

func TestConfigFromScan_IdentityProbeWithoutTCPResults(t *testing.T) {
	scan := &db.Scan{
		Targets: []string{"192.0.2.20"}, Ports: "22,80,443",
		RunOptions: &db.ScanRunOptions{ProbeIdentitySNMP: true},
	}
	cfg := ConfigFromScan(scan, "connect")
	assert.False(t, cfg.UDPScan, "identity SNMP does not require a privileged nmap run")
	assert.Equal(t, minTimeoutSeconds, cfg.TimeoutSec)
	assert.Equal(t, []snmpProbeTarget{{address: scan.Targets[0]}}, snmpProbeTargets(nil, cfg))
	cfg.Targets = nil
	assert.Empty(t, snmpProbeTargets(nil, cfg), "an excluded target is not probed")
}

func TestConfigFromScan_FallbackScanType(t *testing.T) {
	scan := &db.Scan{ID: uuid.New(), Targets: []string{"10.0.0.1"}, Ports: "80"}
	assert.Equal(t, "syn", ConfigFromScan(scan, "syn").ScanType)
}

func TestConfigFromScan_ScriptsGetScriptedTimeout(t *testing.T) {
	plain := &db.Scan{ID: uuid.New(), Targets: []string{"10.0.0.1"}, ScanType: "connect", Ports: "1-500",
		RunOptions: &db.ScanRunOptions{Timing: "insane"}}
	scripted := &db.Scan{
		ID: uuid.New(), Targets: plain.Targets, ScanType: plain.ScanType, Ports: plain.Ports,
		RunOptions: &db.ScanRunOptions{Timing: "insane", Scripts: []string{"banner"}},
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

	assert.Equal(t, 900, normal.TimeoutSec, "normal profiles keep their 15-minute floor")
	// 6 ports × 11 attempts × 15 s between probes on top of the 60 s base.
	assert.Equal(t, minTimeoutSeconds+6*11*15, sneaky.TimeoutSec)

	delayed := ConfigFromScan(scanWith(&db.ScanRunOptions{ScanDelay: "2s"}, ""), "")
	assert.Equal(t, 1000+nmapDefaultPortCount*11*2, delayed.TimeoutSec,
		"the scan delay applies to every attempted probe on nmap's default set of 1000 ports")

	paranoid := ConfigFromScan(scanWith(&db.ScanRunOptions{Timing: "paranoid"}, "1-1000"), "")
	assert.Equal(t, maxPacedTimeoutSeconds, paranoid.TimeoutSec, "paced timeouts are capped")
}

func TestConfigFromScan_ScanDelayBelowTimingDelayUsesTiming(t *testing.T) {
	scan := &db.Scan{
		ID: uuid.New(), Targets: []string{"10.0.0.1", "10.0.0.2"}, ScanType: "connect", Ports: "22-31",
		RunOptions: &db.ScanRunOptions{Timing: "sneaky", ScanDelay: "1s"},
	}
	// 2 targets × 10 ports × 11 attempts × 15 s (the timing wins over the 1 s delay).
	assert.Equal(t, minTimeoutSeconds+3300, ConfigFromScan(scan, "").TimeoutSec)
}

func TestConfigFromScan_PoliteServiceDetectionBudgetsRetransmissions(t *testing.T) {
	scan := &db.Scan{
		Targets: []string{"192.0.2.10"}, Ports: "T:1-70,U:1-9", ScanType: "connect",
		RunOptions: &db.ScanRunOptions{Timing: "polite", ServiceDetection: true, Scripts: []string{"http-title"}},
	}
	assert.GreaterOrEqual(t, ConfigFromScan(scan, "").TimeoutSec, 1800)
}

func TestConfigFromScan_PacedBudgetUsesProfileRetryLimit(t *testing.T) {
	zero := 0
	scan := &db.Scan{
		Targets: []string{"192.0.2.10"}, Ports: "1-1000", ScanType: "connect",
		RunOptions: &db.ScanRunOptions{Timing: "aggressive", ScanDelay: "1s"},
	}
	assert.Equal(t, 8000, ConfigFromScan(scan, "").TimeoutSec, "T4 has six retries by default")
	scan.RunOptions.MaxRetries = &zero
	assert.Equal(t, 2000, ConfigFromScan(scan, "").TimeoutSec, "explicit zero budgets only the initial probe")
}

// A port list stored with an empty entry, from before the API refused one,
// must still run: nmap rejects "-p 22,,80".
func TestBuildScanOptions_StoredEmptyPortEntries(t *testing.T) {
	tests := []struct{ name, scanType, stored, want string }{
		{"doubled comma", scanTypeConnect, "22,,80", "22,80"},
		{"leading comma", scanTypeConnect, ",22", "22"},
		{"two trailing commas", scanTypeConnect, "22,,", "22"},
		{"blank entry", scanTypeConnect, "22, ,80", "22,80"},
		{"space after the trailing comma", scanTypeConnect, "22, ", "22"},
		{"UDP list", scanTypeSYN, "T:22,,U:53", "T:22,U:53"},
		{"space before a protocol prefix", scanTypeSYN, "T:22, U:53", "T:22,U:53"},
		// nmap must refuse these: without -p it would scan its default ports.
		{"no entry at all", scanTypeConnect, ",,", ",,"},
		{"only a TCP prefix", scanTypeConnect, "T:,,", "T:"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := ConfigFromScan(&db.Scan{
				Targets: []string{"10.0.0.1"}, Ports: tt.stored, ScanType: tt.scanType,
			}, "")
			require.NoError(t, cfg.Validate())

			args := scanArgs(t, buildScanOptions(cfg))

			i := slices.Index(args, "-p")
			require.GreaterOrEqual(t, i, 0, "args=%v", args)
			assert.Equal(t, tt.want, args[i+1])
			assert.Equal(t, tt.want, cfg.Ports, "the stored job records the list that ran")
		})
	}
}

func TestBuildScanOptions_FractionalMilliseconds(t *testing.T) {
	for _, tc := range []struct {
		name  string
		delay time.Duration
		want  string
	}{
		{"fractional", 2*time.Millisecond + time.Microsecond, "2ms"},
		{"below resolution", time.Microsecond, "0s"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &ScanConfig{
				Targets: []string{"192.0.2.1"}, Ports: "80", ScanType: scanTypeConnect,
				HostTimeout: time.Microsecond, ScanDelay: tc.delay,
			}
			args := scanArgs(t, buildScanOptions(cfg))
			require.Subset(t, args, []string{"--host-timeout", "--scan-delay"})
			require.Equal(t, "1ms", args[slices.Index(args, "--host-timeout")+1])
			require.Equal(t, tc.want, args[slices.Index(args, "--scan-delay")+1])
		})
	}
}
