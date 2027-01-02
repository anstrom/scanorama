//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

// scanRowsFixture creates scans the way the services do.
type scanRowsFixture struct {
	*retentionFixture
	scans *ScanRepository
	runs  *SmartRunRepository
}

func newScanRowsFixture(t *testing.T) *scanRowsFixture {
	f := newMigratedRetentionFixture(t)
	return &scanRowsFixture{f, NewScanRepository(f.db), NewSmartRunRepository(f.db)}
}

func (f *scanRowsFixture) step(
	ctx context.Context, host uuid.UUID, ip, stage string, change func(*CreateScanInput),
) uuid.UUID {
	f.t.Helper()
	input := CreateScanInput{
		Name: "Smart Scan: " + ip + " [" + stage + "]", Smart: StageKey{Address: ip, Stage: stage},
		Targets: []string{ip}, TargetHostIDs: map[string]uuid.UUID{ip: host}, ScanType: "connect", Ports: "22",
		Source: new(ScanSourceAPI),
	}
	if change != nil {
		change(&input)
	}
	scan, err := f.scans.CreateScan(ctx, input)
	require.NoError(f.t, err)
	return scan.ID
}

func (f *scanRowsFixture) end(scan uuid.UUID, status string) {
	f.t.Helper()
	f.exec(`UPDATE scan_jobs SET status=$2, started_at=COALESCE(started_at, created_at),
		completed_at=created_at + INTERVAL '1 minute' WHERE id=$1`, scan, status)
}

func (f *scanRowsFixture) run(ctx context.Context, host uuid.UUID, ip, report string) uuid.UUID {
	f.t.Helper()
	run := SmartRun{ID: uuid.New(), HostID: host, Address: ip, Report: []byte(report)}
	require.NoError(f.t, f.runs.Start(ctx, &run))
	return run.ID
}

func (f *scanRowsFixture) rows(filters ScanRowFilters) []*ScanRow {
	f.t.Helper()
	rows, total, err := f.scans.ListScanRows(f.ctx, &filters, 0, 100)
	require.NoError(f.t, err)
	require.Equal(f.t, len(rows), int(total))
	return rows
}

func TestScanRowsCombineARun(t *testing.T) {
	f := newScanRowsFixture(t)
	const ip = "192.0.2.10"
	host := f.host(ip)
	ctx := WithStarter(f.ctx, &Starter{Kind: StarterUser, ID: "one", Name: "Example User"})
	run := f.run(ctx, host, ip, `{"stages":[{"state":"done"},{"state":"running"},{"state":"waiting"}]}`)
	ofRun := func(in *CreateScanInput) { in.RunOptions = &ScanRunOptions{SmartRunID: &run} }
	first := f.step(ctx, host, ip, StagePorts, ofRun)
	f.end(first, ScanJobStatusCompleted)
	second := f.step(ctx, host, ip, StageOS, ofRun)
	f.port(first, host, 22, "open", "1")
	f.port(first, host, 23, "closed", "")
	f.port(second, host, 22, "open", "1")
	f.port(second, host, 80, "open", "1")

	rows := f.rows(ScanRowFilters{})
	require.Len(t, rows, 1)
	row := rows[0]
	assert.Equal(t, run, row.ID)
	assert.Equal(t, &host, row.HostID)
	assert.Equal(t, []string{ip}, row.Targets)
	assert.Equal(t, ScanJobStatusRunning, row.Status)
	assert.Equal(t, &SmartScanRow{Run: true, LastScanID: &second, Step: 2, Steps: 3}, row.Smart)
	assert.Equal(t, 2, *row.OpenPorts, "a port two steps found counts once")
	assert.Equal(t, "Example User", row.StartedBy.Name)
	assert.Nil(t, row.DurationMs)
	job, err := NewScanJobRepository(f.db).GetByID(f.ctx, first)
	require.NoError(t, err)
	assert.Equal(t, row.StartedBy, job.StartedBy)
	assert.Equal(t, &run, job.SmartScanID)

	f.end(second, ScanJobStatusFailed)
	for state, want := range map[string]string{
		RunDone: ScanJobStatusCompleted, RunFailed: ScanJobStatusFailed,
		RunStopped: ScanJobStatusFailed, RunInterrupted: ScanJobStatusFailed,
	} {
		f.exec("UPDATE smart_scans SET state='running', finished_at=NULL")
		f.exec("UPDATE smart_scan_runs SET state='running'")
		require.NoError(t, f.runs.Save(f.ctx, run, state, []byte(`{}`), false))
		row := f.rows(ScanRowFilters{})[0]
		assert.Equal(t, want, row.Status, state)
		assert.Equal(t, state == RunStopped, row.Stopped(), state)
		assert.NotNil(t, row.DurationMs)
	}

	// The list keeps the Smart Scan and its scans when its run is dropped or its host deleted.
	f.exec("DELETE FROM smart_scan_runs")
	rows = f.rows(ScanRowFilters{})
	require.Len(t, rows, 1)
	assert.Equal(t, &SmartScanRow{LastScanID: &second}, rows[0].Smart, "there is no report to open")
	f.exec("DELETE FROM hosts")
	rows = f.rows(ScanRowFilters{})
	require.Len(t, rows, 1)
	assert.Nil(t, rows[0].HostID)
	assert.Equal(t, 2, f.count("SELECT COUNT(*) FROM scan_jobs WHERE smart_scan_id=$1", run))
}

func TestScanRowsTellWhichReportsAreStored(t *testing.T) {
	f := newScanRowsFixture(t)
	const ip = "192.0.2.13"
	host, other := f.host(ip), f.host("192.0.2.14")
	runs := make([]uuid.UUID, 0, smartRunHistoryLimit+1)
	for range smartRunHistoryLimit + 1 {
		run := f.run(f.ctx, host, ip, `{}`)
		require.NoError(t, f.runs.Save(f.ctx, run, RunDone, []byte(`{"reason":"`+run.String()+`"}`), false))
		runs = append(runs, run)
	}
	stored := map[uuid.UUID]bool{}
	for _, row := range f.rows(ScanRowFilters{}) {
		stored[row.ID] = row.Smart.Run
	}
	require.Len(t, stored, len(runs))
	for i, run := range runs {
		got, err := f.runs.Get(f.ctx, host, run)
		if i == 0 {
			assert.False(t, stored[run], "the oldest report was dropped")
			assert.True(t, apierrors.IsNotFound(err))
			continue
		}
		require.NoError(t, err)
		assert.True(t, stored[run])
		assert.Equal(t, run, got.ID)
		assert.Contains(t, string(got.Report), run.String())
	}
	_, err := f.runs.Get(f.ctx, other, runs[1])
	assert.True(t, apierrors.IsNotFound(err), "the run belongs to another host")
}

// A run is done once its checks are through. The list does not say so of one
// that ended before, nor that a host that did not reply has no open ports.
func TestScanRowsSayHowARunEnded(t *testing.T) {
	f := newScanRowsFixture(t)
	const ip, reason = "192.0.2.15", "The host no longer holds the address."
	host := f.host(ip)
	end := func(report string, silent bool) *ScanRow {
		run := f.run(f.ctx, host, ip, `{}`)
		require.NoError(t, f.runs.Save(f.ctx, run, RunDone, []byte(report), silent))
		stored, err := f.runs.Get(f.ctx, host, run)
		require.NoError(t, err)
		assert.Equal(t, RunDone, stored.State, "the run keeps its own state")
		for _, row := range f.rows(ScanRowFilters{}) {
			if row.ID == run {
				return row
			}
		}
		t.Fatal("the run has no row")
		return nil
	}
	blocked := end(`{"end_reason":"`+reason+`"}`, false)
	assert.Equal(t, ScanJobStatusFailed, blocked.Status)
	assert.Equal(t, reason, *blocked.ErrorMessage)
	assert.False(t, blocked.Stopped())
	assert.Len(t, f.rows(ScanRowFilters{ScanFilters: ScanFilters{Status: ScanJobStatusFailed}}), 1)

	silent := end(`{}`, true)
	assert.Equal(t, ScanJobStatusCompleted, silent.Status)
	assert.Equal(t, 0, *silent.HostsUp)
	// One failed check does not make a run fail that got through the others.
	done := end(`{"stages":[{"state":"failed"},{"state":"done"}]}`, false)
	assert.Equal(t, ScanJobStatusCompleted, done.Status)
	assert.Nil(t, done.ErrorMessage)
	assert.Nil(t, done.HostsUp)
}

// Stored targets are whatever a client once sent.
func TestScanRowsReadOddTargets(t *testing.T) {
	f := newScanRowsFixture(t)
	v4, v6, short := f.host("192.0.2.16"), f.host("2001:db8::16"), f.host("2001:db8:1:2:3:4:5:6")
	hosts := map[string]*uuid.UUID{
		"192.0.2.16": &v4, "2001:db8::16": &v6, "2001:DB8:0:0::16": &v6, "2001:db8:1:2:3:4:5:6": &short,
		"300.1.1.1": nil, "192.0.2.016": nil, "192.0.2": nil, "1.2.3.4.5": nil, "": nil, "unit.example.test": nil,
		":": nil, ":::": nil, "::": nil, "1::2::3": nil, "2001:db8:::16": nil, "2001:db8::12345": nil,
		"1:2:3:4:5:6:7": nil, "1:2:3:4:5:6:7:8:9": nil, "1:2:3:4::5:6:7:8": nil, "::1:2:3:4:5:6:7:8": nil,
		"1:2:3:4:5:6:7:8::": nil, "g::1": nil, "fe80::1%eth0": nil, "::ffff:300.1.1.1": nil, "[2001:db8::16]:80": nil,
		"2001:db8::16:": nil, "host:80": nil, "null": nil,
	}
	several := []string{"2001:db8::1,2001:db8::2", "192.0.2.1,192.0.2.16", "192.0.2.1 192.0.2.2", "2001:db8::16 ",
		"2001:db8::1-5", "192.0.2.1-9", "192.0.2.*", "192.0.2.0/24", "2001:db8::/32", "192.0.2.1\n192.0.2.2"}
	insert := func(target string) {
		f.exec(`INSERT INTO scan_jobs (status, execution_details)
			VALUES ('pending', jsonb_build_object('scan_targets', jsonb_build_array($1::text)))`, target)
	}
	for target := range hosts {
		insert(target)
	}
	for _, target := range several {
		insert(target)
	}
	got := map[string]*uuid.UUID{}
	for _, row := range f.rows(ScanRowFilters{}) {
		got[row.Targets[0]] = row.HostID
	}
	for target, want := range hosts {
		assert.Equal(t, want, got[target], target)
	}
	for _, target := range several {
		assert.Nil(t, got[target], target)
	}
	assert.Len(t, f.rows(ScanRowFilters{Kind: ScanKindDevice}), len(hosts))
	assert.Len(t, f.rows(ScanRowFilters{Kind: ScanKindNetwork}), len(several))
	named := f.rows(ScanRowFilters{ScanFilters: ScanFilters{Search: "lamp"}, HostIDs: []uuid.UUID{v6}})
	assert.Len(t, named, 2, "both notations of the address")

	// Whatever the pattern accepts, PostgreSQL can cast.
	assert.Positive(t, f.count(`SELECT COUNT(CASE WHEN a ~ `+certainAddress+` THEN a::inet END) FROM (
		SELECT (SELECT string_agg(substr('0123456789abcdefF.::::', (random()*21)::int + 1, 1), '')
			FROM generate_series(1, 2 + g % 14) i) AS a FROM generate_series(1, 20000) g) random_text`))
}

func TestStepsJoinASmartScanOfTheSameHostAndAddress(t *testing.T) {
	f := newScanRowsFixture(t)
	const ip, moved = "192.0.2.17", "192.0.2.18"
	host, other := f.host(ip), f.host("192.0.2.19")
	group := uuid.New()
	smartScan := func(host uuid.UUID, ip string, period int64) uuid.UUID {
		id := f.step(f.ctx, host, ip, StagePorts, func(in *CreateScanInput) {
			in.SmartScanID, in.Smart.Period = &group, period
		})
		job, err := NewScanJobRepository(f.db).GetByID(f.ctx, id)
		require.NoError(t, err)
		return *job.SmartScanID
	}
	assert.Equal(t, group, smartScan(host, ip, 1))
	assert.Equal(t, group, smartScan(host, ip, 1))
	assert.NotEqual(t, group, smartScan(host, moved, 1), "another address")
	assert.NotEqual(t, group, smartScan(host, ip, 2), "another address period")
	assert.NotEqual(t, group, smartScan(other, ip, 1), "another host")
}

func TestScanRowsEndARunWhoseHostIsGone(t *testing.T) {
	f := newScanRowsFixture(t)
	host := f.host("192.0.2.11")
	run := f.run(f.ctx, host, "192.0.2.11", `{}`)
	f.exec("DELETE FROM hosts")
	require.Error(t, f.runs.Save(f.ctx, run, RunStopped, []byte(`{}`), false))
	assert.True(t, f.rows(ScanRowFilters{})[0].Stopped())

	other := f.host("192.0.2.12")
	f.run(f.ctx, other, "192.0.2.12", `{}`)
	require.NoError(t, f.runs.Interrupt(f.ctx))
	assert.Empty(t, f.rows(ScanRowFilters{ScanFilters: ScanFilters{Status: ScanJobStatusRunning}}))
}

func TestScanRowsCombineFollowUps(t *testing.T) {
	f := newScanRowsFixture(t)
	const ip = "192.0.2.20"
	host := f.host(ip)
	first := f.step(f.ctx, host, ip, StagePorts, nil)
	rows := f.rows(ScanRowFilters{})
	require.Len(t, rows, 1)
	assert.Nil(t, rows[0].Smart, "a single step is an ordinary scan")
	assert.Equal(t, first, rows[0].ID)
	assert.Equal(t, StagePorts, rows[0].Stage)
	assert.Equal(t, &host, rows[0].HostID)

	f.end(first, ScanJobStatusCompleted)
	follow := func(scan uuid.UUID, period int64) func(*CreateScanInput) {
		return func(in *CreateScanInput) {
			in.FollowsScan, in.Source, in.Smart.Period = &scan, new(ScanSourceAuto), period
		}
	}
	second := f.step(f.ctx, host, ip, StageOS, follow(first, 0))
	rows = f.rows(ScanRowFilters{})
	require.Len(t, rows, 1)
	assert.Equal(t, ScanJobStatusRunning, rows[0].Status, "a waiting step keeps it under way")
	assert.Equal(t, &SmartScanRow{LastScanID: &second}, rows[0].Smart)
	assert.Equal(t, ScanSourceAPI, *rows[0].Source)
	assert.Nil(t, rows[0].StartedBy, "nothing is known about who started it")
	assert.Nil(t, rows[0].OpenPorts)

	f.end(second, ScanJobStatusFailed)
	assert.Equal(t, ScanJobStatusFailed, f.rows(ScanRowFilters{})[0].Status, "the last step decides")
	assert.Len(t, f.rows(ScanRowFilters{ScanFilters: ScanFilters{HideAutomatic: true}}), 1)

	// Another address period, or a scan that is no Smart Scan, starts a new one.
	f.step(f.ctx, host, ip, StageServices, follow(second, 1))
	plain := f.job(ScanJobStatusCompleted, 1, "plain")
	f.step(f.ctx, host, ip, StageServices, follow(plain, 0))
	assert.Len(t, f.rows(ScanRowFilters{Kind: ScanKindSmart}), 3)
	assert.Len(t, f.rows(ScanRowFilters{ScanFilters: ScanFilters{HideAutomatic: true}}), 2)
	automatic := f.rows(ScanRowFilters{ScanFilters: ScanFilters{Source: ScanSourceAuto}})
	require.Len(t, automatic, 2)
	assert.Equal(t, StarterFollowUp, automatic[0].StartedBy.Kind)
}

func TestScanRowsFilterAndPage(t *testing.T) {
	f := newScanRowsFixture(t)
	create := func(name string, targets ...string) uuid.UUID {
		scan, err := f.scans.CreateScan(f.ctx, CreateScanInput{
			Name: name, Targets: targets, ScanType: "connect", Ports: "22", Source: new(ScanSourceAPI)})
		require.NoError(t, err)
		return scan.ID
	}
	host := f.host("192.0.2.30")
	device := create("evening", "192.0.2.30")
	network := create("office", "192.0.2.0/24")
	several := create("range", "192.0.2.1-9")
	named := create("named", "unit.example.test")
	group := uuid.New()
	for _, stage := range []string{StagePorts, StageOS} {
		f.end(f.step(f.ctx, host, "192.0.2.30", stage, func(in *CreateScanInput) { in.SmartScanID = &group }),
			ScanJobStatusCompleted)
	}

	ids := func(filters ScanRowFilters) []uuid.UUID {
		rows := f.rows(filters)
		out := make([]uuid.UUID, 0, len(rows))
		for _, row := range rows {
			out = append(out, row.ID)
		}
		return out
	}
	assert.ElementsMatch(t, []uuid.UUID{group}, ids(ScanRowFilters{Kind: ScanKindSmart}))
	assert.ElementsMatch(t, []uuid.UUID{device, named}, ids(ScanRowFilters{Kind: ScanKindDevice}))
	assert.ElementsMatch(t, []uuid.UUID{network, several}, ids(ScanRowFilters{Kind: ScanKindNetwork}))
	assert.Equal(t, []uuid.UUID{group}, ids(ScanRowFilters{ScanFilters: ScanFilters{Status: ScanJobStatusCompleted}}))
	assert.Equal(t, []uuid.UUID{group}, ids(ScanRowFilters{ScanFilters: ScanFilters{Search: "smart"}}))
	assert.ElementsMatch(t, []uuid.UUID{group, device}, ids(ScanRowFilters{
		ScanFilters: ScanFilters{Search: "lamp"}, HostIDs: []uuid.UUID{host}}))
	assert.Len(t, ids(ScanRowFilters{ScanFilters: ScanFilters{ScanType: "connect"}}), 5)
	assert.Empty(t, ids(ScanRowFilters{ScanFilters: ScanFilters{ScanType: "udp"}}))

	// Pages count rows, not scans, and never repeat one.
	seen := make(map[uuid.UUID]bool)
	for offset := 0; offset < 5; offset += 2 {
		rows, total, err := f.scans.ListScanRows(f.ctx, &ScanRowFilters{}, offset, 2)
		require.NoError(t, err)
		assert.EqualValues(t, 5, total)
		for _, row := range rows {
			assert.False(t, seen[row.ID])
			seen[row.ID] = true
		}
	}
	assert.Len(t, seen, 5)
	// A page past the end is empty, but still gives the count.
	past, total, err := f.scans.ListScanRows(f.ctx, &ScanRowFilters{}, 10, 2)
	require.NoError(t, err)
	assert.Empty(t, past)
	assert.EqualValues(t, 5, total)
	for column := range validScanSortColumns {
		f.rows(ScanRowFilters{ScanFilters: ScanFilters{SortBy: column, SortOrder: "desc"}})
	}

	// The export lists the steps of the rows that match.
	scans, total, err := f.scans.ListScanRowSteps(f.ctx, &ScanRowFilters{Kind: ScanKindSmart}, 0, 10)
	require.NoError(t, err)
	assert.EqualValues(t, 2, total)
	assert.Len(t, scans, 2)
	scans, _, err = f.scans.ListScanRowSteps(f.ctx, &ScanRowFilters{}, 0, 10)
	require.NoError(t, err)
	assert.Len(t, scans, 6)
}

func TestScanRowsNameTheHostOfTheTime(t *testing.T) {
	f := newScanRowsFixture(t)
	const ip = "192.0.2.40"
	host := f.host(ip)
	scan, err := f.scans.CreateScan(f.ctx, CreateScanInput{
		Name: "one", Targets: []string{ip}, ScanType: "connect", Ports: "22"})
	require.NoError(t, err)
	assert.Equal(t, &host, f.rows(ScanRowFilters{})[0].HostID, "the holder since before the scan")

	// The address moves on. The scan does not take the new holder's name.
	f.exec("UPDATE hosts SET ip_vacated=true WHERE id=$1", host)
	f.host(ip)
	assert.Nil(t, f.rows(ScanRowFilters{})[0].HostID)
	f.port(scan.ID, host, 22, "open", "1")
	assert.Equal(t, &host, f.rows(ScanRowFilters{})[0].HostID, "its results say whose scan it was")
}

func TestSmartScanGoesWithItsLastScan(t *testing.T) {
	f := newScanRowsFixture(t)
	const ip = "192.0.2.50"
	host := f.host(ip)
	group := uuid.New()
	in := func(input *CreateScanInput) { input.SmartScanID = &group }
	first, second := f.step(f.ctx, host, ip, StagePorts, in), f.step(f.ctx, host, ip, StageOS, in)
	require.NoError(t, f.scans.DeleteScan(f.ctx, first))
	assert.Equal(t, 1, f.count("SELECT COUNT(*) FROM smart_scans"))
	require.NoError(t, f.scans.DeleteScan(f.ctx, second))
	assert.Zero(t, f.count("SELECT COUNT(*) FROM smart_scans"))

	old := f.step(f.ctx, host, ip, StagePorts, in)
	f.exec("DELETE FROM scan_jobs WHERE id=$1", old)
	f.exec("UPDATE smart_scans SET created_at=NOW() - INTERVAL '2 days'")
	_, _, err := f.repo.DeleteEmptiedJobs(f.ctx, RetentionLimits{MaxAgeDays: 1})
	require.NoError(t, err)
	assert.Zero(t, f.count("SELECT COUNT(*) FROM smart_scans"))
}

func TestMigration029_LinksRecordedStepsOnly(t *testing.T) {
	database := baselineDatabase(t)
	ctx := t.Context()
	require.NoError(t, migratorBefore(t, database, "029_").Up(ctx))
	f := &retentionFixture{t: t, ctx: ctx, db: database}
	host := f.host("192.0.2.60")
	linked := f.job(ScanJobStatusCompleted, 2, "Smart Scan: 192.0.2.60 [ports]")
	older := f.job(ScanJobStatusCompleted, 2, "Smart Scan: 192.0.2.60 [os_detection]")
	run := uuid.New()
	f.exec(`INSERT INTO smart_scan_runs (id,host_id,address,address_period,state,finished_at,report)
		VALUES ($1,$2,'192.0.2.60',0,'stopped',NOW(),'{}')`, run, host)
	f.exec(`INSERT INTO smart_scan_run_steps (run_id,stage,variant,scan_id,outcome)
		VALUES ($1,'port_expansion','',$2,'done')`, run, linked)
	blocked := uuid.New()
	f.exec(`INSERT INTO smart_scan_runs (id,host_id,address,address_period,state,finished_at,report)
		VALUES ($1,$2,'192.0.2.60',0,'done',NOW(),'{"end_reason":"The address moved."}')`, blocked, host)
	require.NoError(t, NewMigrator(database.DB).Up(ctx))

	rows, total, err := NewScanRepository(database).ListScanRows(ctx, &ScanRowFilters{}, 0, 10)
	require.NoError(t, err)
	assert.EqualValues(t, 3, total)
	byID := map[uuid.UUID]*ScanRow{rows[0].ID: rows[0], rows[1].ID: rows[1], rows[2].ID: rows[2]}
	require.Contains(t, byID, blocked)
	assert.Equal(t, ScanJobStatusFailed, byID[blocked].Status)
	assert.Equal(t, "The address moved.", *byID[blocked].ErrorMessage)
	require.Contains(t, byID, run)
	assert.True(t, byID[run].Stopped())
	assert.Nil(t, byID[run].StartedBy)
	assert.Contains(t, byID, older)
}
