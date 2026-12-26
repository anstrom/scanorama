package services

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
)

// quickProfile is a profile with every setting CreateScan copies.
func quickProfile() *db.ScanProfile {
	return &db.ScanProfile{
		ID:       "quick",
		Name:     "Quick scan",
		ScanType: "syn",
		Ports:    "22,80,443",
		Timing:   "aggressive",
		Scripts:  []string{"banner"},
		Options: db.JSONB(`{"os_detection": true, "service_detection": true, "script_scan": false,
			"max_retries": 2, "max_rate_pps": 0, "scan_delay": 250000000, "udp_scan": false}`),
	}
}

// createWithProfile runs CreateScan against profile and returns the input the
// repository received.
func createWithProfile(t *testing.T, profile *db.ScanProfile, input db.CreateScanInput) db.CreateScanInput {
	t.Helper()
	var got db.CreateScanInput
	mock := &mockScanRepo{
		getProfile: func(_ context.Context, id string) (*db.ScanProfile, error) {
			assert.Equal(t, profile.ID, id)
			return profile, nil
		},
		createScan: func(_ context.Context, in db.CreateScanInput) (*db.Scan, error) {
			got = in
			return &db.Scan{}, nil
		},
	}
	input.ProfileID = &profile.ID
	_, err := newTestScanService(mock).CreateScan(context.Background(), input)
	require.NoError(t, err)
	return got
}

func TestScanService_CreateScan_ProfileOnly(t *testing.T) {
	got := createWithProfile(t, quickProfile(), db.CreateScanInput{
		Name: "S", Targets: []string{"10.0.0.1"},
	})

	assert.Equal(t, "syn", got.ScanType)
	assert.Equal(t, "22,80,443", got.Ports)
	assert.True(t, got.OSDetection, "OS detection defaults to the profile's option")
	require.NotNil(t, got.RunOptions)
	assert.Equal(t, "aggressive", got.RunOptions.Timing)
	assert.Equal(t, []string{"banner"}, got.RunOptions.Scripts)
	assert.True(t, got.RunOptions.ServiceDetection)
	assert.False(t, got.RunOptions.DefaultScripts)
	assert.False(t, got.RunOptions.UDPScan)
	require.NotNil(t, got.RunOptions.MaxRetries)
	assert.Equal(t, 2, *got.RunOptions.MaxRetries)
	assert.Zero(t, got.RunOptions.MaxRatePPS, "a stored 0 rate means no cap")
	assert.Equal(t, "250ms", got.RunOptions.ScanDelay)
}

func TestScanService_CreateScan_ProfileWithOverrides(t *testing.T) {
	got := createWithProfile(t, quickProfile(), db.CreateScanInput{
		Name: "S", Targets: []string{"10.0.0.1"},
		ScanType: "connect", Ports: "8080", OSDetection: false, OSDetectionSet: true,
	})

	assert.Equal(t, "connect", got.ScanType)
	assert.Equal(t, "8080", got.Ports)
	assert.False(t, got.OSDetection, "an explicit false must override the profile")
	require.NotNil(t, got.RunOptions, "overrides keep the profile's timing and scripts")
	assert.Equal(t, "aggressive", got.RunOptions.Timing)
}

func TestScanService_CreateScan_ProfileWithoutPortsUsesNmapDefault(t *testing.T) {
	profile := &db.ScanProfile{ID: "bare", ScanType: "connect"}
	got := createWithProfile(t, profile, db.CreateScanInput{Name: "S", Targets: []string{"10.0.0.1"}})

	assert.Empty(t, got.Ports, "no ports means nmap's default top 1000, never 1-65535")
	assert.Nil(t, got.RunOptions, "a profile with no tuning attaches no run options")
}

func TestScanService_CreateScan_ProfileWithoutScanTypeUsesConnect(t *testing.T) {
	profile := &db.ScanProfile{ID: "typeless", Ports: "80"}
	got := createWithProfile(t, profile, db.CreateScanInput{Name: "S", Targets: []string{"10.0.0.1"}})
	assert.Equal(t, "connect", got.ScanType)
}

func TestScanService_CreateScan_ProfileOverrideIsValidated(t *testing.T) {
	profileID := "quick"
	mock := &mockScanRepo{
		getProfile: func(context.Context, string) (*db.ScanProfile, error) { return quickProfile(), nil },
	}
	_, err := newTestScanService(mock).CreateScan(context.Background(), db.CreateScanInput{
		Name: "S", Targets: []string{"10.0.0.1"}, Ports: "99999", ProfileID: &profileID,
	})
	require.Error(t, err)
	assert.True(t, errors.IsCode(err, errors.CodeValidation))
}

func TestScanService_CreateScan_NoProfileNoPorts(t *testing.T) {
	_, err := newTestScanService(&mockScanRepo{}).CreateScan(context.Background(), db.CreateScanInput{
		Name: "S", Targets: []string{"10.0.0.1"}, ScanType: "connect",
	})
	require.Error(t, err)
	assert.True(t, errors.IsCode(err, errors.CodeValidation))
	assert.Contains(t, err.Error(), "ports is required")
}

func TestOptionDuration(t *testing.T) {
	assert.Equal(t, "1s", OptionDuration(float64(1e9)).String())
	assert.Equal(t, "2s", OptionDuration("2s").String())
	assert.Zero(t, OptionDuration("nope"))
	assert.Zero(t, OptionDuration(true))
}

func TestParseProfileOptions_Malformed(t *testing.T) {
	assert.Empty(t, parseProfileOptions(db.JSONB(`not json`)))
	assert.Empty(t, parseProfileOptions(nil))
}

func TestScanService_CreateScan_ProfileOSDetectionFallsBackToScanType(t *testing.T) {
	profile := &db.ScanProfile{ID: "deep", ScanType: "comprehensive", Ports: "80"}
	got := createWithProfile(t, profile, db.CreateScanInput{Name: "S", Targets: []string{"10.0.0.1"}})
	assert.True(t, got.OSDetection, "comprehensive profiles without the option detect OS, as the profile API reports")

	profile = &db.ScanProfile{ID: "plain", ScanType: "syn", Ports: "80"}
	got = createWithProfile(t, profile, db.CreateScanInput{Name: "S", Targets: []string{"10.0.0.1"}})
	assert.False(t, got.OSDetection)
}

func TestScanService_CreateScan_ProfileUDPScan(t *testing.T) {
	profile := quickProfile()
	profile.Options = db.JSONB(`{"udp_scan": true}`)
	got := createWithProfile(t, profile, db.CreateScanInput{
		Name: "S", Targets: []string{"10.0.0.1"},
	})
	require.NotNil(t, got.RunOptions)
	assert.True(t, got.RunOptions.UDPScan)
}

// A profile saved before the API refused empty port entries must still give a
// scan that runs: the entries are dropped from the ports the scan takes over.
func TestScanService_CreateScan_ProfileWithStoredEmptyPortEntry(t *testing.T) {
	profile := &db.ScanProfile{ID: "old", ScanType: "connect", Ports: "22,,80,"}
	got := createWithProfile(t, profile, db.CreateScanInput{Name: "S", Targets: []string{"10.0.0.1"}})

	assert.Equal(t, "22,80", got.Ports)
	assert.Equal(t, "22,80", ProfileScanConfig(profile, "10.0.0.1").Ports, "scheduled scans too")
}

// A stored list without any entry must not turn into nmap's default ports.
func TestScanService_CreateScan_ProfileWithOnlyCommasIsRefused(t *testing.T) {
	profileID := "old"
	mock := &mockScanRepo{
		getProfile: func(context.Context, string) (*db.ScanProfile, error) {
			return &db.ScanProfile{ID: profileID, ScanType: "connect", Ports: ",,"}, nil
		},
	}
	_, err := newTestScanService(mock).CreateScan(context.Background(), db.CreateScanInput{
		Name: "S", Targets: []string{"10.0.0.1"}, ProfileID: &profileID,
	})
	require.Error(t, err)
	assert.True(t, errors.IsCode(err, errors.CodeValidation))
}
