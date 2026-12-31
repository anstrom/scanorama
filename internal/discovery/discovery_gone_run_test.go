package discovery

import (
	"context"
	"fmt"
	"net"
	"syscall"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Ullaakut/nmap/v4"

	"github.com/anstrom/scanorama/internal/nmapexec"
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
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT id, mac_address::text, is_vip FROM hosts`).
		WithArgs(ip).
		WillReturnRows(sqlmock.NewRows([]string{"id", "mac_address", "is_vip"}).AddRow(uuid.New(), nil, false))
	mock.ExpectExec(`UPDATE hosts SET`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO host_ip_history`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
}

// A discovery started through the API runs ScanNetwork. The up hosts of the
// network it did not find must go gone, keyed to the API's job ID, exactly as
// in a scheduled run (#1375).
func TestScanNetwork_MarksMissingHostsGone(t *testing.T) {
	oneHostUpNmap(t, "10.0.1.1")
	database, mock := newMockDB(t)
	expectRunStart(mock)
	engine := &Engine{db: database, exclusions: staticExclusions(), rawSockets: rawSockets(true)}
	runID := uuid.New()

	expectKnownHostSeen(mock, "10.0.1.1")
	mock.ExpectExec(`WITH updated AS`).
		WithArgs(db.HostStatusUp, db.HostStatusGone, "10.0.1.0/29",
			pq.Array([]string{"10.0.1.1"}), runID, pq.Array([]string{}), 1).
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
	expectRunStart(mock)
	engine := &Engine{db: database, exclusions: staticExclusions(), rawSockets: rawSockets(true)}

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
	expectRunStart(mock)
	engine := &Engine{db: database, exclusions: staticExclusions(), rawSockets: rawSockets(true)}
	job := &db.DiscoveryJob{
		ID:      uuid.New(),
		Network: db.NetworkAddr{IPNet: mustParseCIDR("10.0.1.0/29")},
		Method:  methodPing,
		Status:  db.DiscoveryJobStatusRunning,
	}

	expectKnownHostSeen(mock, "10.0.1.1")
	mock.ExpectExec(`WITH updated AS`).
		WithArgs(db.HostStatusUp, db.HostStatusGone, "10.0.1.0/29",
			pq.Array([]string{"10.0.1.1"}), job.ID, pq.Array([]string{}), 1).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(discoverJobInsert).WillReturnResult(sqlmock.NewResult(1, 1))

	engine.runDiscovery(engine.runs.start(context.Background(), job.ID), job, &Config{Method: methodPing})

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
		{"failed sweep", context.Background(), methodTCP, sweep{hosts: []Result{}}, true},
		{"silent sweep", context.Background(), methodTCP, sweep{hosts: []Result{}, silent: true}, false},
		{"stopped silent sweep", stopped, methodTCP, sweep{hosts: []Result{}, silent: true}, true},
		{
			"silent sweep of part of the network", context.Background(), methodTCP,
			sweep{hosts: []Result{}, silent: true, truncated: true}, true,
		},
		{
			"unprivileged silent ping", context.Background(), methodPing,
			sweep{hosts: []Result{}, silent: true, unprivileged: true}, true,
		},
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
	expectRunStart(mock)
	engine := &Engine{db: database, exclusions: staticExclusions(), rawSockets: rawSockets(true)}
	expectKnownHostSeen(mock, "10.0.1.1")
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
	expectRunStart(mock)
	engine := &Engine{db: database, exclusions: staticExclusions(), rawSockets: rawSockets(false)}
	expectKnownHostSeen(mock, "10.0.1.1")
	mock.ExpectExec(`WITH updated AS`).WillReturnResult(sqlmock.NewResult(0, 0))

	_, err := engine.ScanNetwork(context.Background(),
		&Config{Network: "10.0.1.0/29", Method: methodPing}, uuid.New())

	require.NoError(t, err)
	assertGonePassSkipped(t, mock)
}

// silentNmap installs a fake nmap that finishes normally, reports targets
// addresses probed and down, and prints warning to stderr.
func silentNmap(t *testing.T, targets int, warning string) {
	t.Helper()
	writeFakeNmap(t, fmt.Sprintf(`printf '%%s' '%s' >&2; printf '%%s' '<?xml version="1.0"?><nmaprun><runstats>`+
		`<finished exit="success"/><hosts up="0" down="%d" total="%d"/></runstats></nmaprun>'`,
		warning, targets, targets))
}

// A sweep that probed the whole network and found nobody counts as a miss for
// every host of it, but one such sweep is not enough to mark them gone (#1768).
func TestScanNetwork_SilentSweepNeedsConsecutiveMisses(t *testing.T) {
	silentNmap(t, 6, "")
	database, mock := newMockDB(t)
	expectRunStart(mock)
	engine := &Engine{db: database, exclusions: staticExclusions(), rawSockets: rawSockets(true)}
	runID := uuid.New()
	mock.ExpectExec(`WITH updated AS`).
		WithArgs(db.HostStatusUp, db.HostStatusGone, "10.0.1.0/29",
			pq.Array([]string{}), runID, pq.Array([]string{}), silentSweepsBeforeGone).
		WillReturnResult(sqlmock.NewResult(0, 0))

	found, err := engine.ScanNetwork(context.Background(),
		&Config{Network: "10.0.1.0/29", Method: methodPing}, runID)

	require.NoError(t, err)
	assert.Equal(t, 0, found.HostsFound)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestScanNetwork_UnsentProbesSkipGonePass(t *testing.T) {
	silentNmap(t, 6, "sendto in send_ip_packet_sd: sendto(4, packet, 28, 0, 10.0.1.1, 16) => Network is unreachable")
	database, mock := newMockDB(t)
	expectRunStart(mock)
	engine := &Engine{db: database, exclusions: staticExclusions(), rawSockets: rawSockets(true)}
	mock.ExpectExec(`WITH updated AS`).WillReturnResult(sqlmock.NewResult(0, 0))

	_, err := engine.ScanNetwork(context.Background(),
		&Config{Network: "10.0.1.0/29", Method: methodPing}, uuid.New())

	require.NoError(t, err)
	assertGonePassSkipped(t, mock)
}

// Without raw sockets nmap reports a target it has no route to as probed and
// down, so the route decides whether a silent sweep counts.
func TestScanNetwork_UnprivilegedSilentSweepNeedsRoute(t *testing.T) {
	silentSweep := func(t *testing.T, routeErr error) sqlmock.Sqlmock {
		t.Helper()
		silentNmap(t, 6, "")
		database, mock := newMockDB(t)
		expectRunStart(mock)
		engine := &Engine{
			db: database, exclusions: staticExclusions(), rawSockets: rawSockets(false),
			route: func(_ context.Context, ip string) error {
				assert.Equal(t, "10.0.1.1", ip)
				return routeErr
			},
		}
		mock.ExpectExec(`WITH updated AS`).
			WithArgs(db.HostStatusUp, db.HostStatusGone, "10.0.1.0/29", pq.Array([]string{}),
				sqlmock.AnyArg(), pq.Array([]string{}), silentSweepsBeforeGone).
			WillReturnResult(sqlmock.NewResult(0, 0))
		_, err := engine.ScanNetwork(context.Background(),
			&Config{Network: "10.0.1.0/29", Method: methodTCP}, uuid.New())
		require.NoError(t, err)
		return mock
	}

	t.Run("route", func(t *testing.T) {
		require.NoError(t, silentSweep(t, nil).ExpectationsWereMet(), "the sweep counts as a miss")
	})
	t.Run("no route", func(t *testing.T) {
		assertGonePassSkipped(t, silentSweep(t, syscall.ENETUNREACH))
	})
}

func TestCheckRoute(t *testing.T) {
	engine := &Engine{}
	require.NoError(t, engine.checkRoute(context.Background(), "127.0.0.1"))
	stopped, stop := context.WithCancel(context.Background())
	stop()
	require.ErrorIs(t, engine.checkRoute(stopped, "127.0.0.1"), context.Canceled)
}

func TestProbedInSilence(t *testing.T) {
	run := func(exit string, up, down, total int) *nmapexec.Report {
		return &nmapexec.Report{Run: nmap.Run{Stats: nmap.Stats{
			Finished: nmap.Finished{Exit: exit}, Hosts: nmap.HostStats{Up: up, Down: down, Total: total},
		}}}
	}
	tests := []struct {
		name     string
		run      *nmapexec.Report
		warnings []string
		want     bool
	}{
		{"every target down", run("success", 0, 6, 6), nil, true},
		{"unrelated warning", run("success", 0, 6, 6), []string{"RTTVAR has grown to over 2.3 seconds"}, true},
		{"no result", nil, nil, false},
		{"no statistics", &nmapexec.Report{}, nil, false},
		{"nmap reported an error", run("error", 0, 6, 6), nil, false},
		{"a host is up", run("success", 1, 5, 6), nil, false},
		{"targets without a route", run("success", 0, 2, 2), nil, false},
		{"probes not sent", run("success", 0, 6, 6), []string{"sendto(4) => No route to host"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, probedInSilence(tt.run, tt.warnings, 6))
		})
	}
}

// Without run statistics nothing shows that nmap probed the network.
func TestScanNetwork_NoStatisticsFails(t *testing.T) {
	writeFakeNmap(t, `echo "<nmaprun></nmaprun>"`)
	database, mock := newMockDB(t)
	expectRunStart(mock)
	engine := &Engine{db: database, exclusions: staticExclusions(), rawSockets: rawSockets(true)}
	found, err := engine.ScanNetwork(context.Background(),
		&Config{Network: "10.0.1.0/29", Method: methodTCP}, uuid.New())

	require.ErrorIs(t, err, nmapexec.ErrNoTargets)
	assert.Equal(t, 0, found.HostsFound)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestScanNetwork_FailedSweepSkipsGonePass(t *testing.T) {
	writeFakeNmap(t, `echo "Failed to resolve given hostname/IP" >&2; exit 1`)
	database, mock := newMockDB(t)
	expectRunStart(mock)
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
	expectKnownHostSeen(mock, "10.0.1.2")
	mock.ExpectExec(`WITH updated AS`).WillReturnResult(sqlmock.NewResult(0, 0))
	found := sweep{hosts: []Result{{IPAddress: net.ParseIP("10.0.1.2"), Status: "up", Method: methodDNS}}}

	engine.recordResults(context.Background(), mustParseCIDR("10.0.1.0/29"), methodDNS, found, uuid.New())

	assertGonePassSkipped(t, mock)
}
