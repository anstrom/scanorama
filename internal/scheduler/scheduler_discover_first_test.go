package scheduler

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/discovery"
)

const discoveryTargetQuery = `SELECT cidr::text, discovery_method, is_active FROM networks WHERE id = \$1`

// fakeDiscoverer records the discovery a scan job starts and waits for.
type fakeDiscoverer struct {
	calls       []string
	cfg         *discovery.Config
	waitedFor   uuid.UUID
	timeout     time.Duration
	jobID       uuid.UUID
	discoverErr error
	// discoverPanics makes Discover panic, as a broken engine would.
	discoverPanics bool
	waitErr        error
	waitCtx        context.Context
}

func (f *fakeDiscoverer) Discover(_ context.Context, cfg *discovery.Config) (*db.DiscoveryJob, error) {
	f.calls = append(f.calls, "discover")
	f.cfg = cfg
	if f.discoverPanics {
		panic("discover panicked")
	}
	if f.discoverErr != nil {
		return nil, f.discoverErr
	}
	return &db.DiscoveryJob{ID: f.jobID}, nil
}

func (f *fakeDiscoverer) WaitForCompletion(ctx context.Context, id uuid.UUID, timeout time.Duration) error {
	f.calls = append(f.calls, "wait")
	f.waitedFor = id
	f.timeout = timeout
	f.waitCtx = ctx
	return f.waitErr
}

// discoverFirstMock expects a discover-first scan run: the scan network, the
// discovery target, then the hosts query (stopped with an error, which ends
// the run after host selection) and the last_run update. sqlmock matches in
// order, so discovery is looked up before any hosts are selected.
func discoverFirstMock(t *testing.T, networkID string, discoveryActive bool) (*db.DB, sqlmock.Sqlmock) {
	t.Helper()
	database, mock := newMockDB(t)
	mock.ExpectQuery(scanNetworkQuery).WithArgs(networkID).
		WillReturnRows(sqlmock.NewRows([]string{"cidr", "allowed"}).AddRow("10.20.0.0/24", true))
	mock.ExpectQuery(discoveryTargetQuery).WithArgs(networkID).
		WillReturnRows(sqlmock.NewRows([]string{"cidr", "discovery_method", "is_active"}).
			AddRow("10.20.0.0/24", "arp", discoveryActive))
	mock.ExpectQuery("SELECT").WillReturnError(errors.New("stop after selecting hosts"))
	expectRunRecorded(mock, db.ScheduledRunFailed).
		WillReturnResult(sqlmock.NewResult(0, 1))
	return database, mock
}

func TestExecuteScanJob_DiscoverFirst_DiscoversBeforeSelectingHosts(t *testing.T) {
	networkID := uuid.New().String()
	database, mock := discoverFirstMock(t, networkID, true)
	fake := &fakeDiscoverer{jobID: uuid.New()}

	s, jobID := schedulerWithJob(t, true)
	s.db = database
	s.discovery = fake

	s.executeScanJob(jobID, &ScanJobConfig{NetworkID: networkID, DiscoverFirst: true})

	assert.Equal(t, []string{"discover", "wait"}, fake.calls, "discovery must finish before the scan")
	require.NotNil(t, fake.cfg)
	assert.Equal(t, "10.20.0.0/24", fake.cfg.Network)
	assert.Equal(t, "arp", fake.cfg.Method, "the network's own discovery method")
	require.NotNil(t, fake.cfg.NetworkID)
	assert.Equal(t, networkID, fake.cfg.NetworkID.String(), "the discovery job records the scheduled network")
	assert.Equal(t, fake.jobID, fake.waitedFor)
	assert.Equal(t, discoverFirstTimeout, fake.timeout)
	assert.NoError(t, mock.ExpectationsWereMet(), "hosts are selected after the discovery")

	// The wait uses the scheduler's context, so stopping the scheduler ends it.
	require.NotNil(t, fake.waitCtx)
	s.cancel()
	assert.Error(t, fake.waitCtx.Err())
}

// A discovery that fails to start or does not finish is logged; the scan
// still runs on the hosts already known.
func TestExecuteScanJob_DiscoverFirst_FailureStillScans(t *testing.T) {
	cases := map[string]*fakeDiscoverer{
		"discovery fails to start": {discoverErr: errors.New("nmap missing")},
		"already running":          {discoverErr: db.ErrDiscoveryAlreadyRunning},
		"discovery times out":      {jobID: uuid.New(), waitErr: errors.New("did not complete")},
	}
	for name, fake := range cases {
		t.Run(name, func(t *testing.T) {
			networkID := uuid.New().String()
			database, mock := discoverFirstMock(t, networkID, true)

			s, jobID := schedulerWithJob(t, true)
			s.db = database
			s.discovery = fake

			s.executeScanJob(jobID, &ScanJobConfig{NetworkID: networkID, DiscoverFirst: true})

			assert.Equal(t, "discover", fake.calls[0])
			assert.NoError(t, mock.ExpectationsWereMet(), "the scan's host selection must still run")
		})
	}
}

// A network with discovery switched off is not discovered, but its scan runs.
func TestExecuteScanJob_DiscoverFirst_SkipsNetworkWithDiscoveryDisabled(t *testing.T) {
	networkID := uuid.New().String()
	database, mock := discoverFirstMock(t, networkID, false)
	fake := &fakeDiscoverer{}

	s, jobID := schedulerWithJob(t, true)
	s.db = database
	s.discovery = fake

	s.executeScanJob(jobID, &ScanJobConfig{NetworkID: networkID, DiscoverFirst: true})

	assert.Empty(t, fake.calls)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestExecuteScanJob_DiscoverFirst_OffByDefault(t *testing.T) {
	database, mock := newMockDB(t)
	networkID := uuid.New().String()
	mock.ExpectQuery(scanNetworkQuery).WithArgs(networkID).
		WillReturnRows(sqlmock.NewRows([]string{"cidr", "allowed"}).AddRow("10.20.0.0/24", true))
	mock.ExpectQuery("SELECT").WillReturnError(errors.New("stop after selecting hosts"))
	expectRunRecorded(mock, db.ScheduledRunFailed).
		WillReturnResult(sqlmock.NewResult(0, 1))
	fake := &fakeDiscoverer{}

	s, jobID := schedulerWithJob(t, true)
	s.db = database
	s.discovery = fake

	s.executeScanJob(jobID, &ScanJobConfig{NetworkID: networkID})

	assert.Empty(t, fake.calls, "no discovery unless the schedule asks for it")
	assert.NoError(t, mock.ExpectationsWereMet(), "no discovery target lookup either")
}
