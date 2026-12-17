package discovery

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

// oneHostUpNmap installs a fake nmap that reports ip up.
func oneHostUpNmap(t *testing.T, ip string) {
	t.Helper()
	xml := `<?xml version="1.0"?><nmaprun>` +
		`<host><status state="up"/><address addr="` + ip + `" addrtype="ipv4"/></host></nmaprun>`
	writeFakeNmap(t, "printf '%s' '"+xml+"'")
}

// expectKnownHostSeen expects the lookup and update of an existing host.
func expectKnownHostSeen(mock sqlmock.Sqlmock, ip string) {
	mock.ExpectQuery(`SELECT id FROM hosts WHERE ip_address = \$1`).
		WithArgs(ip).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(uuid.NewString()))
	mock.ExpectExec(`UPDATE hosts SET`).WillReturnResult(sqlmock.NewResult(0, 1))
}

// A discovery started through the API runs ScanNetwork. The up hosts of the
// network it did not find must go gone, keyed to the API's job ID, exactly as
// in a scheduled run (#1375).
func TestScanNetwork_MarksMissingHostsGone(t *testing.T) {
	oneHostUpNmap(t, "10.0.1.1")
	database, mock := newMockDB(t)
	engine := &Engine{db: database, exclusions: staticExclusions()}
	runID := uuid.New()

	expectKnownHostSeen(mock, "10.0.1.1")
	mock.ExpectExec(`WITH updated AS`).
		WithArgs(db.HostStatusUp, db.HostStatusGone, "10.0.1.0/29",
			pq.Array([]string{"10.0.1.1"}), runID, pq.Array([]string{})).
		WillReturnResult(sqlmock.NewResult(0, 2))

	found, err := engine.ScanNetwork(context.Background(),
		&Config{Network: "10.0.1.0/29", Method: methodPing}, runID)

	require.NoError(t, err)
	assert.Equal(t, 1, found.HostsFound)
	require.NoError(t, mock.ExpectationsWereMet())
}

// A failed gone pass is logged; the hosts the run found still count.
func TestScanNetwork_GonePassFailureKeepsResult(t *testing.T) {
	oneHostUpNmap(t, "10.0.1.1")
	database, mock := newMockDB(t)
	engine := &Engine{db: database, exclusions: staticExclusions()}

	expectKnownHostSeen(mock, "10.0.1.1")
	mock.ExpectExec(`WITH updated AS`).WillReturnError(assert.AnError)

	found, err := engine.ScanNetwork(context.Background(),
		&Config{Network: "10.0.1.0/29", Method: methodPing}, uuid.New())

	require.NoError(t, err)
	assert.Equal(t, 1, found.HostsFound)
	require.NoError(t, mock.ExpectationsWereMet())
}

// Discover's background run and ScanNetwork share the gone pass: a scheduled
// run that found one host marks the rest gone under its own job ID.
func TestRunDiscovery_MarksMissingHostsGone(t *testing.T) {
	oneHostUpNmap(t, "10.0.1.1")
	database, mock := newMockDB(t)
	engine := &Engine{db: database, exclusions: staticExclusions()}
	job := &db.DiscoveryJob{
		ID:      uuid.New(),
		Network: db.NetworkAddr{IPNet: mustParseCIDR("10.0.1.0/29")},
		Method:  methodPing,
		Status:  db.DiscoveryJobStatusRunning,
	}

	expectKnownHostSeen(mock, "10.0.1.1")
	mock.ExpectExec(`WITH updated AS`).
		WithArgs(db.HostStatusUp, db.HostStatusGone, "10.0.1.0/29",
			pq.Array([]string{"10.0.1.1"}), job.ID, pq.Array([]string{})).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(discoverJobInsert).WillReturnResult(sqlmock.NewResult(1, 1))

	engine.runDiscovery(context.Background(), job, &Config{Method: methodPing})

	assert.Equal(t, db.DiscoveryJobStatusCompleted, job.Status)
	assert.Equal(t, 1, job.HostsDiscovered)
	require.NoError(t, mock.ExpectationsWereMet())
}
