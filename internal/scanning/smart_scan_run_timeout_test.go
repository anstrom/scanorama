//go:build integration

package scanning

import (
	"context"
	"errors"
	"testing"

	"github.com/Ullaakut/nmap/v4"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/nmapexec"
)

func TestSmartRunRecordsThatItsScanRanOutOfTime(t *testing.T) {
	database := setupTestDB(t)
	ctx := t.Context()
	const address = "192.0.2.148"
	host := uuid.New()
	_, err := database.ExecContext(ctx, "INSERT INTO hosts (id,ip_address,status) VALUES ($1,$2,'up')", host, address)
	require.NoError(t, err)
	run := db.SmartRun{ID: uuid.New(), HostID: host, Address: address, Report: []byte("{}")}
	runs := db.NewSmartRunRepository(database)
	require.NoError(t, runs.Start(ctx, &run))

	scans := db.NewScanRepository(database)
	for _, tc := range []struct {
		name, stage string
		fail        func(context.Context) error
		want        string
	}{
		{"timeout", db.StagePorts, func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		}, "true"},
		{"other failure", db.StageOS, func(context.Context) error { return errors.New("scanner broke") }, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nmapexec.SetForTest(t,
				func(ctx context.Context, _ string, _ ...nmap.Option) (*nmapexec.Report, []string, error) {
					return nil, nil, tc.fail(ctx)
				})
			created, err := scans.CreateScan(ctx, db.CreateScanInput{
				Name: "fixture", Targets: []string{address}, ScanType: "connect", Ports: "22",
				Smart:      db.StageKey{Address: address, Stage: tc.stage},
				RunOptions: &db.ScanRunOptions{SmartRunID: &run.ID, SmartRunStage: tc.stage},
			})
			require.NoError(t, err)
			scan, err := scans.GetScan(ctx, created.ID)
			require.NoError(t, err)
			cfg := ConfigFromScan(scan, "connect")
			cfg.TimeoutSec = 1
			_, err = RunScanWithContext(ctx, cfg, database)
			require.Error(t, err)
			checks, err := runs.CheckOutcomes(ctx, scan.ID)
			require.NoError(t, err)
			assert.Equal(t, tc.want, checks[RunCheckTimedOut])
		})
	}
}
