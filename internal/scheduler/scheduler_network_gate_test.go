package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/services"
)

const (
	scanNetworkQuery = `SELECT cidr::text, is_active AND scan_enabled FROM networks WHERE id = \$1`
	cidrFlagsQuery   = `SELECT is_active, scan_enabled FROM networks WHERE cidr = network\(\$1::inet\)`
)

func flagRows(isActive, scanEnabled bool) *sqlmock.Rows {
	return sqlmock.NewRows([]string{"is_active", "scan_enabled"}).AddRow(isActive, scanEnabled)
}

// lazyFlagRows builds fresh rows per use: sqlmock rows are consumed once read.
func lazyFlagRows(isActive, scanEnabled bool) func() *sqlmock.Rows {
	return func() *sqlmock.Rows { return flagRows(isActive, scanEnabled) }
}

// A scheduled scan job on a network that is disabled, or has scanning
// disabled, must stop before resolving any hosts.
func TestExecuteScanJob_SkipsNetworkWithScanningDisabled(t *testing.T) {
	database, mock := newMockDB(t)
	networkID := uuid.New().String()

	mock.ExpectQuery(scanNetworkQuery).WithArgs(networkID).
		WillReturnRows(sqlmock.NewRows([]string{"cidr", "allowed"}).AddRow("10.20.0.0/24", false))
	expectRunRecorded(mock, db.ScheduledRunSkipped).
		WillReturnResult(sqlmock.NewResult(0, 1))

	s, jobID := schedulerWithJob(t, true)
	s.db = database
	cfg := &ScanJobConfig{NetworkID: networkID}

	s.executeScanJob(jobID, cfg)

	assert.Empty(t, cfg.Networks, "a skipped job must not resolve the network's hosts")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// The same job on an enabled network goes on to resolve the network's hosts,
// without writing the resolved CIDR back into the shared job config.
func TestExecuteScanJob_ScansEnabledNetwork(t *testing.T) {
	database, mock := newMockDB(t)
	networkID := uuid.New().String()

	mock.ExpectQuery(scanNetworkQuery).WithArgs(networkID).
		WillReturnRows(sqlmock.NewRows([]string{"cidr", "allowed"}).AddRow("10.20.0.0/24", true))
	mock.ExpectQuery("SELECT").WillReturnError(errors.New("stop after resolving hosts"))
	expectRunRecorded(mock, db.ScheduledRunFailed).
		WillReturnResult(sqlmock.NewResult(0, 1))

	s, jobID := schedulerWithJob(t, true)
	s.db = database
	cfg := &ScanJobConfig{NetworkID: networkID}

	s.executeScanJob(jobID, cfg)

	assert.Empty(t, cfg.Networks, "the cron entry's config must not be mutated")
	assert.NoError(t, mock.ExpectationsWereMet(), "the hosts query must run for an enabled network")
}

// The cron entry passes the same config on every tick: a network disabled
// after the first run must still be looked up, and skipped, on the next one.
func TestExecuteScanJob_RechecksNetworkEveryRun(t *testing.T) {
	database, mock := newMockDB(t)
	networkID := uuid.New().String()
	expectUpdate := func(status string) {
		expectRunRecorded(mock, status).WillReturnResult(sqlmock.NewResult(0, 1))
	}

	// Run 1: enabled.
	mock.ExpectQuery(scanNetworkQuery).WithArgs(networkID).
		WillReturnRows(sqlmock.NewRows([]string{"cidr", "allowed"}).AddRow("10.20.0.0/24", true))
	mock.ExpectQuery("SELECT").WillReturnError(errors.New("stop after resolving hosts"))
	expectUpdate(db.ScheduledRunFailed)
	// Run 2: the network has been disabled since.
	mock.ExpectQuery(scanNetworkQuery).WithArgs(networkID).
		WillReturnRows(sqlmock.NewRows([]string{"cidr", "allowed"}).AddRow("10.20.0.0/24", false))
	expectUpdate(db.ScheduledRunSkipped)

	s, jobID := schedulerWithJob(t, true)
	s.db = database
	cfg := &ScanJobConfig{NetworkID: networkID}

	s.executeScanJob(jobID, cfg)
	s.executeScanJob(jobID, cfg)

	assert.NoError(t, mock.ExpectationsWereMet(), "the second run must look the network up again")
}

// A scheduled discovery job that carries a raw CIDR matching a registered
// network with discovery disabled must not run, and is recorded as skipped.
func TestExecuteDiscoveryJob_SkipsRegisteredCIDRWithDiscoveryDisabled(t *testing.T) {
	database, mock := newMockDB(t)
	mock.ExpectQuery(cidrFlagsQuery).WithArgs("10.0.0.0/8").WillReturnRows(flagRows(false, false))
	expectRunRecorded(mock, db.ScheduledRunSkipped).WillReturnResult(sqlmock.NewResult(0, 1))

	fake := &fakeDiscoverer{}
	s, jobID := schedulerWithJob(t, true)
	s.db = database
	s.discovery = fake

	s.executeDiscoveryJob(jobID, DiscoveryJobConfig{Network: "10.0.0.0/8", Method: "tcp"})

	assert.Empty(t, fake.calls, "discovery must not run for a registered network with discovery disabled")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestExecuteSmartScanJob_SkipsNetworkWithScanningDisabled(t *testing.T) {
	database, mock := newMockDB(t)
	mock.ExpectQuery(cidrFlagsQuery).WithArgs("10.30.0.0/24").WillReturnRows(flagRows(true, false))

	called := false
	batcher := &mockSmartScanBatcher{
		queueBatchFn: func(context.Context, services.BatchFilter) (*services.BatchResult, error) {
			called = true
			return &services.BatchResult{}, nil
		},
	}
	s, jobID := schedulerWithJob(t, true)
	s.db = database
	s.smartScan = batcher

	s.executeSmartScanJob(jobID, SmartScanJobConfig{NetworkCIDR: "10.30.0.0/24"})

	assert.False(t, called, "no batch may be queued for a network with scanning disabled")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestCIDRScanAndDiscoveryAllowed(t *testing.T) {
	tests := []struct {
		name          string
		rows          func() *sqlmock.Rows
		err           error
		wantScan      bool
		wantDiscovery bool
		wantErr       bool
	}{
		{name: "unregistered cidr is allowed", err: sql.ErrNoRows, wantScan: true, wantDiscovery: true},
		{name: "enabled network", rows: lazyFlagRows(true, true), wantScan: true, wantDiscovery: true},
		{name: "scanning disabled", rows: lazyFlagRows(true, false), wantScan: false, wantDiscovery: true},
		{name: "inactive network", rows: lazyFlagRows(false, true), wantScan: false, wantDiscovery: false},
		{name: "db error", err: errors.New("connection refused"), wantErr: true},
	}
	for _, tc := range tests {
		for _, kind := range []string{"scan", "discovery"} {
			t.Run(tc.name+"/"+kind, func(t *testing.T) {
				database, mock := newMockDB(t)
				exp := mock.ExpectQuery(cidrFlagsQuery).WithArgs("10.40.0.0/24")
				if tc.err != nil {
					exp.WillReturnError(tc.err)
				} else {
					exp.WillReturnRows(tc.rows())
				}
				s := &Scheduler{db: database}

				check, want := s.cidrScanAllowed, tc.wantScan
				if kind == "discovery" {
					check, want = s.cidrDiscoveryAllowed, tc.wantDiscovery
				}
				got, err := check(context.Background(), "10.40.0.0/24")
				if tc.wantErr {
					require.Error(t, err)
				} else {
					require.NoError(t, err)
					assert.Equal(t, want, got)
				}
				assert.NoError(t, mock.ExpectationsWereMet())
			})
		}
	}
}

func TestResolveDiscoveryTargetCIDRMethod(t *testing.T) {
	const cidr = "192.0.2.0/24"
	database, mock := newMockDB(t)
	s, _ := schedulerWithJob(t, true)
	s.db = database
	for _, method := range []string{"", "tcp", "tcp_connect", "bogus"} {
		mock.ExpectQuery(cidrFlagsQuery).WithArgs(cidr).WillReturnRows(flagRows(true, true))
		_, got, err := s.resolveDiscoveryTarget("job", DiscoveryJobConfig{Network: cidr, Method: method})
		if method == "bogus" || method == "tcp_connect" {
			require.ErrorContains(t, err, "invalid discovery method")
			continue
		}
		require.NoError(t, err)
		assert.Equal(t, db.DiscoveryMethodTCP, got)
	}
	err := s.AddDiscoveryJob(t.Context(), "job", "0 * * * *", DiscoveryJobConfig{Network: cidr, Method: "bogus"})
	require.ErrorContains(t, err, "invalid discovery method")
	require.NoError(t, mock.ExpectationsWereMet())
}

// A discovery schedule targets a registered network by id. Its own method
// must win over the network's; without one the network's is used.
func TestResolveDiscoveryTarget_JobMethodOverridesNetworkMethod(t *testing.T) {
	networkID := uuid.New().String()
	const targetQuery = `SELECT cidr::text, discovery_method, is_active FROM networks WHERE id = \$1`
	rows := func() *sqlmock.Rows {
		return sqlmock.NewRows([]string{"cidr", "discovery_method", "is_active"}).AddRow("10.20.0.0/24", "tcp", true)
	}

	database, mock := newMockDB(t)
	mock.ExpectQuery(targetQuery).WithArgs(networkID).WillReturnRows(rows())
	mock.ExpectQuery(targetQuery).WithArgs(networkID).WillReturnRows(rows())
	s, _ := schedulerWithJob(t, true)
	s.db = database

	cidr, method, err := s.resolveDiscoveryTarget("job", DiscoveryJobConfig{NetworkID: networkID, Method: "arp"})
	require.NoError(t, err)
	assert.Equal(t, "10.20.0.0/24", cidr)
	assert.Equal(t, "arp", method)

	_, method, err = s.resolveDiscoveryTarget("job", DiscoveryJobConfig{NetworkID: networkID})
	require.NoError(t, err)
	assert.Equal(t, "tcp", method, "no method on the job means the network's")
	assert.NoError(t, mock.ExpectationsWereMet())
}
