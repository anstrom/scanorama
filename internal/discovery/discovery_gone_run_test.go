package discovery

import (
	"context"
	"database/sql"
	"net"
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

func expectLocalRun(mock sqlmock.Sqlmock) {
	mock.ExpectBegin()
	mock.ExpectExec("SELECT id FROM networks").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("SELECT network_id,network::text").WillReturnError(sql.ErrNoRows)
}

func expectLocalHistory(mock sqlmock.Sqlmock) {
	mock.ExpectQuery("SELECT EXISTS .* FROM hosts WHERE ip_address").
		WillReturnRows(sqlmock.NewRows([]string{"replaced", "review", "same_response"}).AddRow(false, false, nil))
}

func expectKnownHostSeen(mock sqlmock.Sqlmock) {
	const ip = "10.0.1.1"
	expectLocalRun(mock)
	mock.ExpectQuery("INSERT INTO hosts").WillReturnError(sql.ErrNoRows)
	id := uuid.NewString()
	mock.ExpectQuery("SELECT id, device_id, NULLIF").WithArgs(ip).
		WillReturnRows(sqlmock.NewRows([]string{"id", "device", "prior", "mac", "vendor"}).
			AddRow(id, nil, nil, "", ""))
	expectLocalHistory(mock)
	mock.ExpectQuery("UPDATE hosts SET").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(id))
	mock.ExpectExec("INSERT INTO host_observations").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
}

// A discovery started through the API runs ScanNetwork. The up hosts of the
// network it did not find must go gone, keyed to the API's job ID, exactly as
// in a scheduled run (#1375).
func TestScanNetwork_MarksMissingHostsGone(t *testing.T) {
	oneHostUpNmap(t, "10.0.1.1")
	database, mock := newMockDB(t)
	engine := &Engine{db: database, exclusions: staticExclusions(), rawSockets: rawSockets(true)}
	runID := uuid.New()

	expectKnownHostSeen(mock)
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
	engine := &Engine{db: database, exclusions: staticExclusions(), rawSockets: rawSockets(true)}

	expectKnownHostSeen(mock)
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
	engine := &Engine{db: database, exclusions: staticExclusions(), rawSockets: rawSockets(true)}
	job := &db.DiscoveryJob{
		ID:      uuid.New(),
		Network: db.NetworkAddr{IPNet: mustParseCIDR("10.0.1.0/29")},
		Method:  methodPing,
		Status:  db.DiscoveryJobStatusRunning,
	}

	expectKnownHostSeen(mock)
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

func TestGoneSkipReason(t *testing.T) {
	answered := []Result{{Status: "up"}}
	stopped, stop := context.WithCancel(context.Background())
	stop()
	tests := []struct {
		name   string
		ctx    context.Context
		method string
		result sweep
		skip   bool
	}{
		{"privileged ping sweep", context.Background(), methodPing, sweep{hosts: answered}, false},
		{"unprivileged tcp sweep", context.Background(), methodTCP, sweep{hosts: answered, unprivileged: true}, false},
		{"stopped run", stopped, methodPing, sweep{hosts: answered}, true},
		{"dns sweep", context.Background(), methodDNS, sweep{hosts: answered}, true},
		{"truncated sweep", context.Background(), methodTCP, sweep{hosts: answered, truncated: true}, true},
		{"unprivileged ping", context.Background(), methodPing, sweep{hosts: answered, unprivileged: true}, true},
		{"unprivileged icmp", context.Background(), methodICMP, sweep{hosts: answered, unprivileged: true}, true},
		{"unprivileged arp", context.Background(), methodARP, sweep{hosts: answered, unprivileged: true}, true},
		{"nothing answered", context.Background(), methodTCP, sweep{hosts: []Result{}}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.skip, goneSkipReason(tt.ctx, tt.method, tt.result) != "")
		})
	}
}

// assertGonePassSkipped checks that the expected gone pass, set up last, was
// never run: every earlier expectation was met and only it is left.
func assertGonePassSkipped(t *testing.T, mock sqlmock.Sqlmock) {
	t.Helper()
	err := mock.ExpectationsWereMet()
	require.Error(t, err, "the gone pass must not run")
	assert.Contains(t, err.Error(), "WITH updated AS")
}

// A /28 probed only up to MaxHosts leaves the rest of the network unprobed,
// so nobody there may go gone.
func TestScanNetwork_TruncatedSweepSkipsGonePass(t *testing.T) {
	argsFile := argRecordingNmapUp(t, "10.0.1.1")
	database, mock := newMockDB(t)
	engine := &Engine{db: database, exclusions: staticExclusions(), rawSockets: rawSockets(true)}
	expectKnownHostSeen(mock)
	mock.ExpectExec(`WITH updated AS`).WillReturnResult(sqlmock.NewResult(0, 0))

	found, err := engine.ScanNetwork(context.Background(),
		&Config{Network: "10.0.1.0/28", Method: methodTCP, MaxHosts: 4}, uuid.New())

	require.NoError(t, err)
	assert.Equal(t, 1, found.HostsFound)
	assertGonePassSkipped(t, mock)
	args := readArgs(t, argsFile)
	assert.Contains(t, args, "10.0.1.4")
	assert.NotContains(t, args, "10.0.1.5", "only MaxHosts targets are probed")
}

// Without raw sockets a ping sweep sends TCP connect probes, which hosts
// found by ICMP or ARP may not answer.
func TestScanNetwork_UnprivilegedPingSkipsGonePass(t *testing.T) {
	argRecordingNmapUp(t, "10.0.1.1")
	database, mock := newMockDB(t)
	engine := &Engine{db: database, exclusions: staticExclusions(), rawSockets: rawSockets(false)}
	expectKnownHostSeen(mock)
	mock.ExpectExec(`WITH updated AS`).WillReturnResult(sqlmock.NewResult(0, 0))

	_, err := engine.ScanNetwork(context.Background(),
		&Config{Network: "10.0.1.0/29", Method: methodPing}, uuid.New())

	require.NoError(t, err)
	assertGonePassSkipped(t, mock)
}

func TestScanNetwork_NoHostAnsweredSkipsGonePass(t *testing.T) {
	argRecordingNmap(t)
	database, mock := newMockDB(t)
	engine := &Engine{db: database, exclusions: staticExclusions(), rawSockets: rawSockets(true)}
	mock.ExpectExec(`WITH updated AS`).WillReturnResult(sqlmock.NewResult(0, 0))

	found, err := engine.ScanNetwork(context.Background(),
		&Config{Network: "10.0.1.0/29", Method: methodTCP}, uuid.New())

	require.NoError(t, err)
	assert.Equal(t, 0, found.HostsFound)
	assertGonePassSkipped(t, mock)
}

func TestScanNetwork_FailedSweepSkipsGonePass(t *testing.T) {
	writeFakeNmap(t, `echo "Failed to resolve given hostname/IP" >&2; exit 1`)
	database, mock := newMockDB(t)
	engine := &Engine{db: database, exclusions: staticExclusions(), rawSockets: rawSockets(true)}
	mock.ExpectExec(`WITH updated AS`).WillReturnResult(sqlmock.NewResult(0, 0))

	_, err := engine.ScanNetwork(context.Background(),
		&Config{Network: "10.0.1.0/29", Method: methodTCP}, uuid.New())

	require.Error(t, err)
	assertGonePassSkipped(t, mock)
}

func TestScanNetwork_StoppedRunSkipsGonePass(t *testing.T) {
	argRecordingNmapUp(t, "10.0.1.1")
	database, mock := newMockDB(t)
	engine := &Engine{db: database, exclusions: staticExclusions(), rawSockets: rawSockets(true)}
	mock.ExpectExec(`WITH updated AS`).WillReturnResult(sqlmock.NewResult(0, 0))
	ctx, stop := context.WithCancel(context.Background())
	stop()

	_, _ = engine.ScanNetwork(ctx, &Config{Network: "10.0.1.0/29", Method: methodTCP}, uuid.New())

	assertGonePassSkipped(t, mock)
}

// A DNS sweep only finds hosts with PTR records, so it never marks hosts gone.
func TestRecordResults_DNSSweepSkipsGonePass(t *testing.T) {
	database, mock := newMockDB(t)
	engine := &Engine{db: database}
	mock.ExpectQuery("SELECT id FROM hosts").WithArgs("10.0.1.2").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(uuid.NewString()))
	mock.ExpectExec("UPDATE hosts SET").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`WITH updated AS`).WillReturnResult(sqlmock.NewResult(0, 0))
	found := sweep{hosts: []Result{{IPAddress: net.ParseIP("10.0.1.2"), Status: "up", Method: methodDNS}}}

	engine.recordResults(context.Background(), mustParseCIDR("10.0.1.0/29"), methodDNS, found, uuid.New())

	assertGonePassSkipped(t, mock)
}
