package services

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/profiles"
	"github.com/anstrom/scanorama/internal/scanning"
)

const tunedProfileOptions = `{"os_detection": true, "service_detection": true, "max_retries": 2}`

func TestProfileScanConfig_PreservesTimeoutFloorWithoutRunOptions(t *testing.T) {
	profile := &db.ScanProfile{ID: "plain", Ports: "22,80", ScanType: "connect"}
	cfg := ProfileScanConfig(profile, "192.0.2.10")
	stored := scanning.ConfigFromScan(&db.Scan{
		Targets: []string{"192.0.2.10"}, Ports: profile.Ports, ScanType: profile.ScanType, ProfileID: &profile.ID,
	}, "")
	assert.Equal(t, 900, cfg.TimeoutSec)
	assert.Equal(t, cfg.TimeoutSec, stored.TimeoutSec)
}

func TestProfileScanConfig_HostTimeoutAlone(t *testing.T) {
	profile := &db.ScanProfile{ID: "custom", ScanType: "connect"}
	plain := ProfileScanConfig(profile, "192.0.2.1")
	profile.Options = db.JSONB(`{"host_timeout":"1m30s"}`)
	cfg := ProfileScanConfig(profile, "192.0.2.1")
	assert.Equal(t, 90*time.Second, cfg.HostTimeout)
	assert.Equal(t, plain.TimeoutSec, cfg.TimeoutSec, "the per-host limit must not shorten the whole scan")
}

func TestProfileScanConfig_AppliesEveryProfileField(t *testing.T) {
	cfg := ProfileScanConfig(&db.ScanProfile{
		Ports: "22,80", ScanType: "syn", Timing: "polite",
		Scripts: pq.StringArray{"http-title"}, Options: db.JSONB(tunedProfileOptions),
	}, "10.0.0.5")

	assert.Equal(t, []string{"10.0.0.5"}, cfg.Targets)
	assert.Equal(t, "22,80", cfg.Ports)
	assert.Equal(t, "syn", cfg.ScanType)
	assert.Equal(t, "polite", cfg.Timing)
	assert.Equal(t, []string{"http-title"}, cfg.Scripts)
	assert.True(t, cfg.OSDetection)
	assert.True(t, cfg.ServiceDetection)
	require.NotNil(t, cfg.MaxRetries)
	assert.Equal(t, 2, *cfg.MaxRetries)
	assert.Positive(t, cfg.TimeoutSec)
	assert.Nil(t, cfg.ScanID, "the caller decides which job row the scan is stored under")
}

func TestStageWithProfile_AppliesProfileRunOptions(t *testing.T) {
	cases := []struct {
		stage, options   string
		serviceDetection bool
	}{
		{stagePortExpansion, `{}`, false},
		{stagePortExpansion, tunedProfileOptions, true},
		{stageServiceScan, `{}`, true},
	}
	for _, tc := range cases {
		t.Run(tc.stage+tc.options, func(t *testing.T) {
			database, mock := newSmartScanMockDB(t)
			mock.ExpectQuery(`FROM scan_profiles`).
				WillReturnRows(sqlmock.NewRows(profileCols).AddRow(
					"custom", "Custom", "", pq.StringArray{}, pq.StringArray{},
					"22", "syn", "polite", pq.StringArray{"banner"},
					[]byte(tc.options), 10, false, time.Now(), time.Now(),
				))
			svc := newTestService(true, true)
			svc.profileManager = profiles.NewManager(database)

			stage := svc.stageWithProfile(context.Background(), knownHost("10.0.9.5"), tc.stage)

			require.NotNil(t, stage.runOptions)
			assert.Equal(t, "polite", stage.runOptions.Timing)
			assert.Equal(t, []string{"banner"}, stage.runOptions.Scripts)
			assert.Equal(t, tc.serviceDetection, stage.runOptions.ServiceDetection)
			assert.False(t, stage.OSDetection, "the OS scan is a stage of its own")
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

// A profile can't bring the OS scan forward, or to a device that needs none.
func TestStageWithProfile_NeverDetectsTheOS(t *testing.T) {
	for _, tc := range []struct{ scanType, options, want string }{
		{"aggressive", `{}`, "comprehensive"},
		{"aggressive", `{"os_detection": true}`, "comprehensive"},
		{"comprehensive", `{}`, "comprehensive"},
		{"syn", `{"os_detection": true}`, "syn"},
	} {
		for _, name := range []string{stagePortExpansion, stageServiceScan} {
			t.Run(name+tc.scanType+tc.options, func(t *testing.T) {
				database, mock := newSmartScanMockDB(t)
				mock.ExpectQuery(`FROM scan_profiles`).
					WillReturnRows(sqlmock.NewRows(profileCols).AddRow(
						"custom", "Custom", "", pq.StringArray{}, pq.StringArray{},
						"22", tc.scanType, "", pq.StringArray{},
						[]byte(tc.options), 10, false, time.Now(), time.Now(),
					))
				svc := newTestService(true, true)
				svc.profileManager = profiles.NewManager(database)

				stage := svc.stageWithProfile(t.Context(), knownHost("10.0.9.5"), name)

				assert.Equal(t, "custom", *stage.ProfileID)
				assert.Equal(t, tc.want, stage.ScanType)
				assert.False(t, stage.OSDetection)
			})
		}
	}
}

// The service scan stage exists to identify services, also with no profile.
func TestStageWithProfile_ServiceScanFallbackDetectsServices(t *testing.T) {
	svc := newTestService(true, true)
	host := knownHost("10.0.9.6")
	host.ID = uuid.New()

	stage := svc.stageWithProfile(context.Background(), host, stageServiceScan)

	require.NotNil(t, stage.runOptions)
	assert.True(t, stage.runOptions.ServiceDetection)
	assert.Nil(t, svc.stageWithProfile(context.Background(), host, stagePortExpansion).runOptions)
}
