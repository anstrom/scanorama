//go:build integration

package scanning

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Ullaakut/nmap/v4"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/nmapexec"
)

func TestBulkTCPRecheck(t *testing.T) {
	for _, tc := range []struct {
		name, stage, answer string
		ordinary, cancelled bool
	}{
		{name: "rate limited SSH", stage: db.StageSample, answer: "open"},
		{name: "removed high port", stage: db.StageFullTCP, answer: "closed"},
		{name: "filtered", stage: db.StageSample, answer: "filtered"},
		{name: "scanner failed", stage: db.StageSample, answer: "error"},
		{name: "no conflicting result", stage: db.StageSample, ordinary: true},
		{name: "cancelled during cooldown", stage: db.StageSample, cancelled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertBulkTCPRecheck(t, tc.stage, tc.answer, tc.ordinary, tc.cancelled)
		})
	}
}

func assertBulkTCPRecheck(t *testing.T, stage, answer string, ordinary, cancelled bool) {
	t.Helper()
	database, host, scan := bulkTCPRecheckFixture(t, stage)
	cfg := ConfigFromScan(scan, "connect")
	cfg.Source = db.ScanSourceRemote // Keep unrelated enrichment offline in this test.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	waits := 0
	cfg.waitForTCPRecheck = func(ctx context.Context, delay time.Duration) error {
		waits++
		assert.Greater(t, delay, 30*time.Second)
		if cancelled {
			cancel()
		}
		return ctx.Err()
	}
	port := 22
	if stage == db.StageFullTCP {
		port = 8443
	}
	var recheckedAt time.Time
	runs := 0
	nmapexec.SetForTest(t, func(_ context.Context, _ string, opts ...nmap.Option) (*nmapexec.Report, []string, error) {
		runs++
		if runs == 1 {
			if ordinary {
				return recheckReport(`<port protocol="tcp" portid="81"><state state="closed"/></port>`)
			}
			if answer == "open" {
				return recheckReport(`<port protocol="tcp" portid="22"><state state="closed"/></port>
					<extraports state="closed" count="99"/>`)
			}
			folded := fmt.Sprint(port)
			if stage == db.StageFullTCP {
				folded = "22,8443"
			}
			return recheckReport(fmt.Sprintf(`<extraports state="closed" count="100">
				<extrareasons reason="conn-refused" proto="tcp" ports=%q/></extraports>`, folded))
		}
		return stubTCPRecheck(t, port, answer, &recheckedAt, opts)
	})

	_, err := RunScanWithContext(ctx, cfg, database)
	wantRuns, wantWaits := 2, 1
	switch {
	case cancelled:
		require.ErrorIs(t, err, context.Canceled)
		wantRuns = 1
	case ordinary:
		require.NoError(t, err)
		wantRuns, wantWaits = 1, 0
	default:
		require.NoError(t, err)
	}
	assert.Equal(t, wantRuns, runs)
	assert.Equal(t, wantWaits, waits)
	assertTCPRecheckStorage(t, database, host, scan.ID, port, answer, ordinary, cancelled, recheckedAt)
}

const recheckAddress = "192.0.2.82"

func bulkTCPRecheckFixture(t *testing.T, stage string) (*db.DB, uuid.UUID, *db.Scan) {
	t.Helper()
	database := setupTestDB(t)
	ctx := t.Context()
	host, prior := uuid.New(), uuid.New()
	_, err := database.ExecContext(ctx,
		`INSERT INTO hosts(id,ip_address,status) VALUES ($1,$2,'up')`, host, recheckAddress)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `INSERT INTO scan_jobs(id,status,started_at,completed_at)
		VALUES ($1,'completed',now(),now())`, prior)
	require.NoError(t, err)
	hosts := db.NewHostRepository(database)
	snapshot, err := hosts.ScanSnapshot(ctx)
	require.NoError(t, err)
	read := db.EvidenceRead{Snapshot: snapshot, ObservedAt: time.Now().Add(-time.Minute)}
	held, err := db.NewPortScanRepository(database).CreateBatch(ctx, host, recheckAddress, read, []*db.PortScan{
		{JobID: prior, Port: 22, Protocol: "tcp", State: "open",
			ServiceName: new("ssh"), ServiceProduct: new("OpenSSH")},
		{JobID: prior, Port: 8443, Protocol: "tcp", State: "open",
			ServiceName: new("https"), ServiceProduct: new("nginx")},
	})
	require.NoError(t, err)
	require.True(t, held)
	var period int64
	require.NoError(t, database.GetContext(ctx, &period, `SELECT address_period($1::inet)`, recheckAddress))
	scans := db.NewScanRepository(database)
	scan, err := scans.CreateScan(ctx, db.CreateScanInput{
		Name: "bulk TCP test", Targets: []string{recheckAddress}, ScanType: "connect", Ports: "1-8443",
		Smart:         db.StageKey{Stage: stage, Address: recheckAddress, Period: period},
		TargetHostIDs: map[string]uuid.UUID{recheckAddress: host},
		RunOptions:    &db.ScanRunOptions{MaxRatePPS: 2, ScanDelay: "600ms"},
	})
	require.NoError(t, err)
	require.NoError(t, scans.StartScan(ctx, scan.ID))
	scan, err = scans.GetScan(ctx, scan.ID)
	require.NoError(t, err)
	return database, host, scan
}

func recheckReport(ports string) (*nmapexec.Report, []string, error) {
	end := time.Now().Unix()
	raw := fmt.Sprintf(`<nmaprun><host starttime="%d" endtime="%d"><status state="up" reason="user-set"/>
		<address addr="%s" addrtype="ipv4"/><ports>%s</ports></host>
		<runstats><hosts up="1" down="0" total="1"/></runstats></nmaprun>`, end-2, end, recheckAddress, ports)
	report, err := nmapexec.Parse([]byte(raw))
	return report, nil, err
}

func stubTCPRecheck(
	t *testing.T, port int, answer string, at *time.Time, opts []nmap.Option,
) (*nmapexec.Report, []string, error) {
	t.Helper()
	scanner, err := nmap.NewScanner(append(opts, nmap.WithBinaryPath("/unused"))...)
	require.NoError(t, err)
	args := scanner.Args()
	assert.Contains(t, args, "-sT")
	assert.Contains(t, args, "-T2")
	assert.Contains(t, args, "--max-rate")
	assert.Contains(t, args, "2")
	assert.Contains(t, args, "600ms")
	ports := fmt.Sprint(port)
	if port == 8443 {
		ports = "22,8443"
	}
	assert.Contains(t, args, ports)
	assert.NotContains(t, args, "-sV")
	*at = time.Now().Truncate(time.Second)
	if answer == "error" {
		return nil, nil, errors.New("scanner failed")
	}
	body := fmt.Sprintf(`<port protocol="tcp" portid="%d"><state state=%q/></port>`, port, answer)
	if port == 8443 {
		body += `<port protocol="tcp" portid="22"><state state="open"/></port>`
	}
	return recheckReport(body)
}

func assertTCPRecheckStorage(t *testing.T, database *db.DB, host, job uuid.UUID, port int, answer string,
	ordinary, cancelled bool, recheckedAt time.Time,
) {
	t.Helper()
	ctx := t.Context()
	state := "open"
	if answer == "closed" {
		state = "closed"
	}
	var current string
	require.NoError(t, database.GetContext(ctx, &current,
		`SELECT state FROM current_ports WHERE host_id=$1 AND port=$2 AND transport='tcp'`, host, port))
	assert.Equal(t, state, current)
	if state == "open" {
		services, err := db.NewSmartRunRepository(database).ConfirmedServices(ctx, host)
		require.NoError(t, err)
		require.Len(t, services, 2)
		assert.Equal(t, "ssh", services[0].Service)
	}
	var results int
	require.NoError(t, database.GetContext(ctx, &results,
		`SELECT count(*) FROM port_scans WHERE job_id=$1 AND port=$2`, job, port))
	if answer == "open" || answer == "closed" {
		var seen time.Time
		require.NoError(t, database.GetContext(ctx, &seen,
			`SELECT scanned_at FROM port_scans WHERE job_id=$1 AND port=$2 AND state=$3`, job, port, answer))
		assert.False(t, seen.Before(recheckedAt))
		assert.Equal(t, 1, results)
	} else {
		assert.Zero(t, results)
	}
	if !cancelled {
		require.NoError(t, db.NewScanRepository(database).CompleteScan(ctx, job))
		timing, err := db.NewSmartScanRepository(database).HostFullTCPTiming(ctx, host)
		require.NoError(t, err)
		assert.True(t, timing.HasTiming)
		assert.Equal(t, 2000, timing.DurationMs)
		wantCount := 100
		if ordinary {
			wantCount = 1
		}
		assert.Equal(t, wantCount, timing.PortCount)
		assert.Equal(t, float64(2000)/float64(wantCount), timing.MsPerPort)
		if ordinary {
			var state string
			require.NoError(t, database.GetContext(ctx, &state,
				`SELECT state FROM port_scans WHERE job_id=$1 AND port=81`, job))
			assert.Equal(t, "closed", state)
		}
	}
}

func TestBulkTCPRecheckStopsAtJobDeadlineOrNewExclusion(t *testing.T) {
	for _, reason := range []string{"deadline", "exclusion", "address period changed"} {
		t.Run(reason, func(t *testing.T) {
			database, host, scan := bulkTCPRecheckFixture(t, db.StageSample)
			cfg := ConfigFromScan(scan, "connect")
			cfg.Source = db.ScanSourceRemote
			if reason == "deadline" {
				cfg.TimeoutSec = 1
			}
			cfg.waitForTCPRecheck = func(ctx context.Context, delay time.Duration) error {
				switch reason {
				case "deadline":
					return waitForTCPRecheck(ctx, delay)
				case "exclusion":
					_, err := database.ExecContext(ctx,
						`INSERT INTO network_exclusions(excluded_cidr) VALUES ($1::inet::cidr)`, recheckAddress)
					require.NoError(t, err)
				case "address period changed":
					for _, vacated := range []bool{true, false} {
						_, err := database.ExecContext(ctx, `UPDATE hosts SET ip_vacated=$2 WHERE id=$1`, host, vacated)
						require.NoError(t, err)
					}
				}
				return nil
			}
			runs := 0
			nmapexec.SetForTest(t,
				func(_ context.Context, _ string, _ ...nmap.Option) (*nmapexec.Report, []string, error) {
					runs++
					return recheckReport(`<port protocol="tcp" portid="22"><state state="closed"/></port>`)
				})
			_, err := RunScanWithContext(t.Context(), cfg, database)
			require.NoError(t, err)
			assert.Equal(t, 1, runs)
			var closures int
			require.NoError(t, database.GetContext(t.Context(), &closures,
				`SELECT count(*) FROM port_scans WHERE job_id=$1 AND state='closed'`, scan.ID))
			assert.Zero(t, closures)
		})
	}
}
