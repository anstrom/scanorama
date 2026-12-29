package scheduler

import (
	"context"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

const applicableExclusionsQuery = `SELECT DISTINCT e.excluded_cidr::text\s+FROM network_exclusions e`

func TestDropExcludedHosts(t *testing.T) {
	database, mock := newMockDB(t)
	s := &Scheduler{db: database}
	kept, excluded := hostWithIP("10.0.1.5"), hostWithIP("10.0.1.250")

	mock.ExpectQuery(applicableExclusionsQuery).
		WithArgs(pq.Array([]string{"10.0.1.5/32", "10.0.1.250/32"}), false).
		WillReturnRows(sqlmock.NewRows([]string{"excluded_cidr"}).AddRow("10.0.1.248/29"))

	got, err := s.dropExcludedHosts(context.Background(), "nightly", []*db.Host{kept, excluded})
	require.NoError(t, err)
	assert.Equal(t, []*db.Host{kept}, got)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDropExcludedHosts_LookupFails(t *testing.T) {
	database, mock := newMockDB(t)
	s := &Scheduler{db: database}
	lookupErr := errors.New("connection reset")
	mock.ExpectQuery(applicableExclusionsQuery).WillReturnError(lookupErr)

	_, err := s.dropExcludedHosts(context.Background(), "nightly", []*db.Host{hostWithIP("10.0.1.5")})
	require.ErrorIs(t, err, lookupErr)
}

// errorNaming matches the error stored for a run when it contains the text.
type errorNaming string

func (e errorNaming) Match(v driver.Value) bool {
	stored, ok := v.(string)
	return ok && strings.Contains(stored, string(e))
}

// TestExecuteScanJob_ExclusionLookupFails covers a run whose exclusions cannot
// be read before any host is scanned (#1899): the schedule stores the run as
// failed with the reason, which the Schedules page shows. sqlmock fails on any
// other statement, such as a scan record per host.
func TestExecuteScanJob_ExclusionLookupFails(t *testing.T) {
	database, mock := newMockDB(t)
	now := time.Now()
	mock.ExpectQuery("SELECT (.+) FROM hosts").WillReturnRows(sqlmock.NewRows([]string{
		"id", "ip_address", "hostname", "mac_address", "vendor",
		"os_family", "os_name", "os_version", "os_confidence",
		"os_detected_at", "os_method", "os_details", "discovery_method",
		"response_time_ms", "discovery_count", "ignore_scanning",
		"first_seen", "last_seen", "status",
	}).AddRow(uuid.New(), "192.0.2.5", nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, 1, false,
		now, now, db.HostStatusUp))
	expectOSProjection(mock)
	mock.ExpectQuery(applicableExclusionsQuery).WillReturnError(errors.New("connection reset"))
	mock.ExpectExec("UPDATE scheduled_jobs SET last_run").WithArgs(
		sqlmock.AnyArg(), sqlmock.AnyArg(), db.ScheduledRunFailed, sqlmock.AnyArg(),
		errorNaming("load network exclusions: "), sqlmock.AnyArg(),
	).WillReturnResult(sqlmock.NewResult(0, 1))
	s, jobID := schedulerWithJob(t, true)
	s.db = database

	s.executeScanJob(jobID, &ScanJobConfig{})

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDropExcludedHosts_NoDatabase(t *testing.T) {
	hosts := []*db.Host{hostWithIP("10.0.1.5")}
	got, err := (&Scheduler{}).dropExcludedHosts(context.Background(), "nightly", hosts)
	require.NoError(t, err)
	assert.Equal(t, hosts, got)
}
