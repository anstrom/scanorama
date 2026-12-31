package discovery

import (
	"context"
	stderrors "errors"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/nmapexec"
)

// silentSweepXML is the report of a sweep of 10.0.5.0/29 that nobody
// answered. Storing it writes the job and no host.
const silentSweepXML = `<?xml version="1.0"?><nmaprun scanner="nmap" version="7.95">` +
	`<runstats><finished exit="success"/><hosts up="0" down="6" total="6"/></runstats></nmaprun>`

const (
	networkFlagsQuery = `SELECT is_active, scan_enabled FROM networks`
	jobSelect         = `FROM discovery_jobs\s+WHERE id = \$1`
)

var storedJobColumns = []string{
	"id", "network_id", "network", "method", "started_at", "completed_at",
	"hosts_discovered", "hosts_responsive", "status", "created_at", "updated_at", "error_message", "unprivileged",
	"remote",
}

func silentImport() ImportInput {
	// A sweep that began just now: one without a start time is refused.
	report := strings.Replace(silentSweepXML, `<nmaprun`,
		`<nmaprun start="`+strconv.FormatInt(time.Now().Unix(), 10)+`"`, 1)
	return ImportInput{Network: "10.0.5.0/29", Method: methodARP, Report: []byte(report)}
}

// expectUnregisteredNetwork expects the lookup of the swept network, which
// is no registered one.
func expectUnregisteredNetwork(mock sqlmock.Sqlmock) {
	mock.ExpectQuery(networkFlagsQuery).WithArgs("10.0.5.0/29").
		WillReturnRows(sqlmock.NewRows([]string{"is_active", "scan_enabled"}))
}

// expectJobSave expects the save of the import's job with the given status.
func expectJobSave(mock sqlmock.Sqlmock, status string) *sqlmock.ExpectedExec {
	return mock.ExpectExec(discoverJobInsert).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), "10.0.5.0/29", methodARP, status, sqlmock.AnyArg(),
			sqlmock.AnyArg(), 0, 0, sqlmock.AnyArg(), false, true)
}

// importEngine is an engine that imports into a mock database, with an
// observer that records what it is told.
func importEngine(t *testing.T) (*Engine, sqlmock.Sqlmock, *recordingObserver) {
	t.Helper()
	database, mock := newMockDB(t)
	observer := newRecordingObserver()
	return &Engine{db: database, exclusions: staticExclusions(), observer: observer}, mock, observer
}

func TestImportReport_StoresTheJobAndTellsTheObserver(t *testing.T) {
	engine, mock, observer := importEngine(t)
	expectUnregisteredNetwork(mock)
	expectJobSave(mock, db.DiscoveryJobStatusRunning).WillReturnResult(sqlmock.NewResult(1, 1))
	expectRunStart(mock)
	expectJobSave(mock, db.DiscoveryJobStatusCompleted).WillReturnResult(sqlmock.NewResult(1, 1))
	now := time.Now()
	mock.ExpectQuery(jobSelect).WillReturnRows(sqlmock.NewRows(storedJobColumns).AddRow(
		uuid.New(), nil, "10.0.5.0/29", methodARP, now, now, 0, 0, db.DiscoveryJobStatusCompleted, now, now, nil,
		false, true))

	job, err := engine.ImportReport(context.Background(), silentImport())

	require.NoError(t, err)
	assert.Equal(t, db.DiscoveryJobStatusCompleted, job.Status)
	assert.True(t, job.Remote)
	require.Len(t, observer.started, 1)
	assert.Equal(t, db.DiscoveryJobStatusRunning, observer.started[0].Status)
	finished := observer.waitFinished(t)
	require.NoError(t, finished.err)
	assert.Equal(t, db.DiscoveryJobStatusCompleted, finished.job.Status)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRecordResults_FailedHostLookupSkipsGonePass(t *testing.T) {
	engine, mock, _ := importEngine(t)
	mock.ExpectQuery(`SELECT host\(ip_address\) FROM hosts`).WillReturnError(stderrors.New("private database detail"))
	mock.ExpectExec(`WITH updated AS`).WillReturnResult(sqlmock.NewResult(0, 1))
	found := sweep{
		hosts:  []Result{{IPAddress: net.ParseIP("192.0.2.1")}},
		remote: true, started: time.Now().Add(-time.Minute),
	}

	_, err := engine.recordResults(t.Context(), mustParseCIDR("192.0.2.0/29"), methodARP, found, uuid.New())

	require.ErrorIs(t, err, ErrImportHostLookup)
	assert.NotContains(t, err.Error(), "private database detail")
	assertGonePassSkipped(t, mock)
}

// A failed host write cannot count as either a save or a newer-state skip.
func TestStoreImport_FailedWriteCountsOnlySavedHosts(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		replay, outcomeFailed bool
	}{
		{name: "host write"},
		{name: "displaced sighting", replay: true},
		{name: "host write and job outcome", outcomeFailed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkFailedImportWrite(t, tc.replay, tc.outcomeFailed)
		})
	}
}

func checkFailedImportWrite(t *testing.T, replay, outcomeFailed bool) {
	t.Helper()
	engine, mock, observer := importEngine(t)
	job := &db.DiscoveryJob{
		ID: uuid.New(), Network: db.NetworkAddr{IPNet: mustParseCIDR("192.0.2.0/24")}, Method: methodARP,
		Status: db.DiscoveryJobStatusRunning, Remote: true,
	}
	expectRunStart(mock)
	mock.ExpectQuery(`SELECT host\(ip_address\) FROM hosts`).WillReturnRows(sqlmock.NewRows([]string{"host"}))
	writeErr := stderrors.New("private database detail")
	found := sweep{remote: true, truncated: true, started: time.Now()}
	if replay {
		found.hosts = expectDisplacedReplacement(mock, writeErr)
	} else {
		expectKnownHostSeen(mock, "192.0.2.1")
		mock.ExpectBegin().WillReturnError(writeErr)
		found.hosts = []Result{{IPAddress: net.ParseIP("192.0.2.1")}, {IPAddress: net.ParseIP("192.0.2.2")}}
	}
	const reason = "could not save all reported hosts"
	outcome := mock.ExpectExec(discoverJobInsert).
		WithArgs(job.ID, nil, job.Network.String(), methodARP, db.DiscoveryJobStatusFailed, sqlmock.AnyArg(),
			sqlmock.AnyArg(), 1, 2, reason, false, true)
	outcomeErr := stderrors.New("private outcome detail")
	if outcomeFailed {
		outcome.WillReturnError(outcomeErr)
	} else {
		outcome.WillReturnResult(sqlmock.NewResult(1, 1))
	}

	_, err := engine.storeImport(t.Context(), job, found.started, found)

	require.ErrorContains(t, err, reason)
	if outcomeFailed {
		assert.ErrorIs(t, err, outcomeErr)
	}
	assert.NotContains(t, err.Error(), "private")
	finished := observer.waitFinished(t)
	require.ErrorContains(t, finished.err, reason)
	assert.NotContains(t, finished.err.Error(), "private")
	assert.Equal(t, db.DiscoveryJobStatusFailed, finished.job.Status)
	assert.Equal(t, 1, finished.job.HostsDiscovered)
	assert.Equal(t, 2, finished.job.HostsResponsive)
	require.NoError(t, mock.ExpectationsWereMet())
}

// The request ends when its client hangs up. A job that is saved by then is
// still stored and ended: left running, it would block the network.
func TestImportReport_FinishesAfterTheClientHangsUp(t *testing.T) {
	database, mock := newMockDB(t)
	ctx, hangUp := context.WithCancel(context.Background())
	engine := &Engine{db: database, exclusions: func(context.Context, []string) (db.ExclusionList, error) {
		return nil, nil
	}}
	expectUnregisteredNetwork(mock)
	expectJobSave(mock, db.DiscoveryJobStatusRunning).WillReturnResult(sqlmock.NewResult(1, 1))
	expectRunStart(mock)
	// The client is gone from here on (hangUpOnStart).
	expectJobSave(mock, db.DiscoveryJobStatusCompleted).WillReturnResult(sqlmock.NewResult(1, 1))
	now := time.Now()
	mock.ExpectQuery(jobSelect).WillReturnRows(sqlmock.NewRows(storedJobColumns).AddRow(
		uuid.New(), nil, "10.0.5.0/29", methodARP, now, now, 0, 0, db.DiscoveryJobStatusCompleted, now, now, nil,
		false, true))
	engine.observer = hangUpOnStart{hangUp}

	job, err := engine.ImportReport(ctx, silentImport())

	require.NoError(t, err)
	require.Error(t, ctx.Err(), "the client hung up during the import")
	assert.Equal(t, db.DiscoveryJobStatusCompleted, job.Status)
	require.NoError(t, mock.ExpectationsWereMet())
}

// hangUpOnStart ends the request's context when the store begins.
type hangUpOnStart struct{ hangUp context.CancelFunc }

func (o hangUpOnStart) DiscoveryStarted(*db.DiscoveryJob)         { o.hangUp() }
func (o hangUpOnStart) DiscoveryFinished(*db.DiscoveryJob, error) {}

func TestImportReport_RefusesANetworkWithDiscoveryDisabled(t *testing.T) {
	engine, mock, observer := importEngine(t)
	mock.ExpectQuery(networkFlagsQuery).WithArgs("10.0.5.0/29").
		WillReturnRows(sqlmock.NewRows([]string{"is_active", "scan_enabled"}).AddRow(false, true))

	job, err := engine.ImportReport(context.Background(), silentImport())

	require.ErrorIs(t, err, ErrNetworkDiscoveryDisabled)
	assert.Nil(t, job)
	assert.Empty(t, observer.started)
	require.NoError(t, mock.ExpectationsWereMet(), "nothing is written")
}

func TestImportReport_ImportsNothingWhenTheNetworkCannotBeLookedUp(t *testing.T) {
	engine, mock, _ := importEngine(t)
	lookupErr := stderrors.New("connection reset")
	mock.ExpectQuery(networkFlagsQuery).WillReturnError(lookupErr)

	_, err := engine.ImportReport(context.Background(), silentImport())

	require.ErrorIs(t, err, lookupErr)
	require.NoError(t, mock.ExpectationsWereMet())
}

// A job stopped or deleted between its save and its store is left as it is:
// saving it again would undo the stop or bring the deleted job back.
func TestImportReport_LeavesAJobThatEndedBeforeItsStore(t *testing.T) {
	engine, mock, observer := importEngine(t)
	expectUnregisteredNetwork(mock)
	expectJobSave(mock, db.DiscoveryJobStatusRunning).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec(`UPDATE discovery_jobs SET started_at`).WillReturnResult(sqlmock.NewResult(0, 0))

	job, err := engine.ImportReport(context.Background(), silentImport())

	require.ErrorIs(t, err, ErrJobNotRunning)
	assert.Nil(t, job)
	assert.Empty(t, observer.started)
	require.NoError(t, mock.ExpectationsWereMet(), "the job is not saved again")
}

func TestImportReport_FailsTheJobWhenItsStartCannotBeRecorded(t *testing.T) {
	engine, mock, observer := importEngine(t)
	stampErr := stderrors.New("deadlock detected")
	expectUnregisteredNetwork(mock)
	expectJobSave(mock, db.DiscoveryJobStatusRunning).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec(`UPDATE discovery_jobs SET started_at`).WillReturnError(stampErr)
	expectJobSave(mock, db.DiscoveryJobStatusFailed).WillReturnResult(sqlmock.NewResult(1, 1))

	job, err := engine.ImportReport(context.Background(), silentImport())

	require.ErrorIs(t, err, stampErr)
	assert.Nil(t, job)
	assert.Empty(t, observer.started, "a store that never began is not announced")
	require.NoError(t, mock.ExpectationsWereMet(), "the job does not stay running")
}

// A store that runs out of time ends its job as failed, with time of its
// own: a job left running blocks the network until the server restarts.
func TestStoreImport_OutOfTimeFailsTheJob(t *testing.T) {
	database, mock := newMockDB(t)
	ctx, outOfTime := context.WithCancel(context.Background())
	observer := newRecordingObserver()
	engine := &Engine{db: database, observer: cancelOnStart{observer, outOfTime}}
	expectRunStart(mock)
	expectJobSave(mock, db.DiscoveryJobStatusFailed).WillReturnResult(sqlmock.NewResult(1, 1))
	job := &db.DiscoveryJob{
		ID: uuid.New(), Network: db.NetworkAddr{IPNet: mustParseCIDR("10.0.5.0/29")}, Method: methodARP,
		Status: db.DiscoveryJobStatusRunning, Remote: true,
	}

	stored, err := engine.storeImport(ctx, job, time.Now(), sweep{})

	require.ErrorIs(t, err, context.Canceled)
	require.ErrorContains(t, err, "its results are partly stored")
	assert.Nil(t, stored)
	finished := observer.waitFinished(t)
	require.Error(t, finished.err)
	assert.Equal(t, db.DiscoveryJobStatusFailed, finished.job.Status)
	require.NotNil(t, finished.job.ErrorMessage)
	assert.Contains(t, *finished.job.ErrorMessage, "storing the sweep took longer than")
	require.NoError(t, mock.ExpectationsWereMet(), "the failed job is saved although the store's time is up")
}

// cancelOnStart ends the store's context when the store begins.
type cancelOnStart struct {
	*recordingObserver
	cancel context.CancelFunc
}

func (o cancelOnStart) DiscoveryStarted(job *db.DiscoveryJob) {
	o.recordingObserver.DiscoveryStarted(job)
	o.cancel()
}

// The job is not reported stored when its outcome could not be saved.
func TestImportReport_ReportsAnOutcomeThatCouldNotBeSaved(t *testing.T) {
	engine, mock, observer := importEngine(t)
	saveErr := stderrors.New("connection reset")
	expectUnregisteredNetwork(mock)
	expectJobSave(mock, db.DiscoveryJobStatusRunning).WillReturnResult(sqlmock.NewResult(1, 1))
	expectRunStart(mock)
	expectJobSave(mock, db.DiscoveryJobStatusCompleted).WillReturnError(saveErr)

	job, err := engine.ImportReport(context.Background(), silentImport())

	require.ErrorIs(t, err, saveErr)
	assert.Nil(t, job)
	require.Error(t, observer.waitFinished(t).err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestImportIsPartial(t *testing.T) {
	reportOf := func(total int) *nmapexec.Report {
		run := &nmapexec.Report{}
		run.Stats.Hosts.Total = total
		return run
	}
	tests := []struct {
		name     string
		network  string
		excluded db.ExclusionList
		probed   int
		declared bool
		want     bool
	}{
		{name: "every address was probed", network: "10.0.5.0/29", probed: 6},
		{name: "the sender says it is partial", network: "10.0.5.0/29", probed: 6, declared: true, want: true},
		{name: "fewer addresses than the network has", network: "10.0.5.0/29", probed: 5, want: true},
		{name: "a report without a host count", network: "10.0.5.0/29", want: true},
		{
			name: "every address that is not excluded", network: "10.0.5.0/29",
			excluded: db.ParseExclusionList([]string{"10.0.5.1/32", "10.0.5.2/32"}), probed: 4,
		},
		{
			name: "an exclusion the sender skipped is gone", network: "10.0.5.0/29", probed: 4, want: true,
		},
		{name: "more addresses than one sweep probes", network: "10.0.0.0/16", probed: 65534, want: true},
		{name: "a single address", network: "10.0.5.1/32", probed: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			partial, err := (&Engine{}).importIsPartial(
				mustParseCIDR(tt.network), tt.excluded, reportOf(tt.probed), tt.declared)

			require.NoError(t, err)
			assert.Equal(t, tt.want, partial)
		})
	}
}
