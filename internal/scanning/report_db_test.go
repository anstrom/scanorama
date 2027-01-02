//go:build integration

package scanning

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
)

func remoteScanConfig() *ScanConfig {
	return &ScanConfig{
		Targets:  []string{"10.48.60.1", "10.48.60.2"},
		Ports:    "22,80",
		ScanType: scanTypeSYN,
		Source:   db.ScanSourceRemote,
		Name:     "Remote scan from laptop",
	}
}

// scanSnapshot is the snapshot a scanner gets from the server before it runs
// nmap, and hands back with its report.
func scanSnapshot(t *testing.T, database *db.DB) string {
	t.Helper()
	snapshot, err := db.NewHostRepository(database).ScanSnapshot(context.Background())
	require.NoError(t, err)
	return snapshot
}

// deleteImportedJob removes the job of imported after the test.
func deleteImportedJob(t *testing.T, database *db.DB, imported *Import) {
	t.Helper()
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(), `DELETE FROM scan_jobs WHERE id = $1`, imported.JobID)
	})
}

// An imported report is stored like a scan run here: a completed job that
// keeps the scanner's name, targets and source, the host that answered, and
// its ports.
func TestPrepareImport_StoresTheReportAsACompletedRemoteScan(t *testing.T) {
	database := setupTestDB(t)
	if database == nil {
		return
	}
	ctx := context.Background()

	imported, err := PrepareImport(ctx, database, remoteScanConfig(), []byte(reportXML), scanSnapshot(t, database))
	require.NoError(t, err)
	deleteImportedJob(t, database, imported)

	var status string
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT status FROM scan_jobs WHERE id = $1`, imported.JobID).Scan(&status))
	assert.Equal(t, db.ScanJobStatusRunning, status, "the job runs until its results are stored")

	require.NoError(t, imported.Store(ctx))

	scan, err := db.NewScanRepository(database).GetScan(ctx, imported.JobID)
	require.NoError(t, err)
	assert.Equal(t, "completed", scan.Status)
	assert.Equal(t, "Remote scan from laptop", scan.Name)
	assert.Equal(t, []string{"10.48.60.1", "10.48.60.2"}, scan.Targets)
	assert.Equal(t, "22,80", scan.Ports)
	require.NotNil(t, scan.Source)
	assert.Equal(t, db.ScanSourceRemote, *scan.Source)
	require.NotNil(t, scan.StartedAt)
	assert.True(t, scan.StartedAt.Equal(reportStart), "started when nmap did: %s", scan.StartedAt)
	require.NotNil(t, scan.CompletedAt)
	ended := reportStart.Add(12500 * time.Millisecond)
	assert.True(t, scan.CompletedAt.Equal(ended), "completed when nmap was, not at the import: %s", scan.CompletedAt)

	var hostStatus string
	var openPorts int
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT status FROM hosts WHERE ip_address = '10.48.60.1'`).Scan(&hostStatus))
	assert.Equal(t, db.HostStatusUp, hostStatus)
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM port_scans WHERE job_id = $1 AND port = 22 AND state = 'open'`,
		imported.JobID).Scan(&openPorts))
	assert.Equal(t, 1, openPorts)

	var downHosts int
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM hosts WHERE ip_address = '10.48.60.2'`).Scan(&downHosts))
	assert.Zero(t, downHosts, "an address that did not answer gets no host")
}

// A host an exclusion covers must not enter the inventory through an import.
func TestPrepareImport_DropsHostsAnExclusionCovers(t *testing.T) {
	database := setupTestDB(t)
	if database == nil {
		return
	}
	ctx := context.Background()
	networks := db.NewNetworkRepository(database)
	exclusion, err := networks.InsertExclusion(ctx, nil, "10.48.60.1/32", "remote import test")
	require.NoError(t, err)
	t.Cleanup(func() { _ = networks.DeleteExclusion(context.Background(), exclusion.ID) })

	imported, err := PrepareImport(ctx, database, remoteScanConfig(), []byte(reportXML), scanSnapshot(t, database))
	require.NoError(t, err)
	deleteImportedJob(t, database, imported)
	require.NoError(t, imported.Store(ctx))

	var hosts int
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM hosts WHERE ip_address = '10.48.60.1'`).Scan(&hosts))
	assert.Zero(t, hosts)
}

// importedNetwork returns the network the job of imported is linked to.
func importedNetwork(t *testing.T, database *db.DB, imported *Import) *uuid.UUID {
	t.Helper()
	var networkID *uuid.UUID
	require.NoError(t, database.QueryRowContext(context.Background(),
		`SELECT network_id FROM scan_jobs WHERE id = $1`, imported.JobID).Scan(&networkID))
	return networkID
}

// An imported scan is linked to the registered network of its first target.
// The scanner resolved a host name, or expanded an nmap range, in its own
// network segment: the server takes such a scan without asking its own DNS,
// and links it to the network of the first host nmap reported.
func TestPrepareImport_LinksTheScanToItsNetwork(t *testing.T) {
	database := setupTestDB(t)
	if database == nil {
		return
	}
	ctx := context.Background()
	network := uuid.New()
	_, err := database.ExecContext(ctx, `
		INSERT INTO networks (id, name, cidr, scan_ports, scan_type,
		                     is_active, scan_enabled, discovery_method)
		VALUES ($1, 'remote segment', '10.48.60.0/24', '22,80', 'connect', true, true, 'tcp')
	`, network)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(), `DELETE FROM networks WHERE id = $1`, network)
	})

	for name, targets := range map[string][]string{
		"addresses":     {"10.48.60.1", "10.48.60.2"},
		"a CIDR":        {"10.48.60.0/30"},
		"a host name":   {"printer.remote-segment.invalid"},
		"an nmap range": {"10.48.60.1-2"},
	} {
		t.Run(name, func(t *testing.T) {
			config := remoteScanConfig()
			config.Targets = targets

			imported, err := PrepareImport(ctx, database, config, []byte(reportXML), scanSnapshot(t, database))

			require.NoError(t, err)
			deleteImportedJob(t, database, imported)
			linked := importedNetwork(t, database, imported)
			require.NotNil(t, linked)
			assert.Equal(t, network, *linked)
		})
	}
}

func TestPrepareImportRejectsAllExcluded(t *testing.T) {
	database := setupTestDB(t)
	ctx := t.Context()
	networks := db.NewNetworkRepository(database)
	_, err := networks.InsertExclusion(ctx, nil, "192.0.2.1/32", "remote import test")
	require.NoError(t, err)
	cfg := remoteScanConfig()
	cfg.Targets = []string{"192.0.2.1"}
	report := `<nmaprun><host><status state="up"/><address addr="192.0.2.1" addrtype="ipv4"/></host>` +
		`<runstats><hosts up="1" total="1"/></runstats></nmaprun>`
	_, err = PrepareImport(ctx, database, cfg, []byte(report), scanSnapshot(t, database))
	require.ErrorContains(t, err, "every scan target is excluded")
	_, count, err := db.NewScanRepository(database).ListScans(ctx, db.ScanFilters{Search: cfg.Name}, 0, 1)
	require.NoError(t, err)
	require.Zero(t, count)
}

func TestPrepareImport_LinksNoNetworkWhenNoneContainsTheScan(t *testing.T) {
	database := setupTestDB(t)
	if database == nil {
		return
	}
	ctx := context.Background()
	if wider, err := findContainingNetwork(ctx, database, "10.48.60.1/32"); err != nil || wider != uuid.Nil {
		t.Skipf("the test database has a network containing 10.48.60.1 (%s, %v)", wider, err)
	}
	config := remoteScanConfig()
	config.Targets = []string{"printer.remote-segment.invalid"}

	imported, err := PrepareImport(ctx, database, config, []byte(reportXML), scanSnapshot(t, database))

	require.NoError(t, err)
	deleteImportedJob(t, database, imported)
	assert.Nil(t, importedNetwork(t, database, imported))
}

func TestPrepareImport_RejectsAReportOfOtherAddressesWithoutCreatingAJob(t *testing.T) {
	database := setupTestDB(t)
	if database == nil {
		return
	}
	ctx := context.Background()
	config := remoteScanConfig()
	config.Name = "Remote scan with another scan's report"
	config.Targets = []string{"10.48.61.0/24"}

	_, err := PrepareImport(ctx, database, config, []byte(reportXML), scanSnapshot(t, database))

	require.Error(t, err)
	assert.True(t, errors.IsCode(err, errors.CodeValidation), "got %v", err)
	var jobs int
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM scan_jobs WHERE execution_details->>'name' = $1`, config.Name).Scan(&jobs))
	assert.Zero(t, jobs)
}

func TestPrepareImport_RejectsABadReportWithoutCreatingAJob(t *testing.T) {
	database := setupTestDB(t)
	if database == nil {
		return
	}
	ctx := context.Background()
	config := remoteScanConfig()
	config.Name = "Remote scan with a bad report"

	_, err := PrepareImport(ctx, database, config, []byte("not xml"), scanSnapshot(t, database))

	require.Error(t, err)
	var jobs int
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM scan_jobs WHERE execution_details->>'name' = $1`, config.Name).Scan(&jobs))
	assert.Zero(t, jobs)
}

// A report from before an address changed hands leaves both hosts as they
// are: the one that was scanned no longer has the address, and the one that
// has it was never scanned. The scanner took the snapshot before it ran
// nmap, so this holds however late the report arrives, also for a report
// that was saved and sent days later (#2006).
func TestPrepareImport_LeavesHostsWhoseAddressChangedHandsSinceTheSnapshot(t *testing.T) {
	const ip = "10.48.60.1"
	for _, tc := range []struct {
		name    string
		returns bool
	}{
		{"another host took the address", false},
		{"the scanned host took the address back", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			database := setupTestDB(t)
			if database == nil {
				return
			}
			ctx := context.Background()
			exec := func(query string, args ...any) {
				t.Helper()
				_, err := database.ExecContext(ctx, query, args...)
				require.NoError(t, err)
			}
			const insert = `INSERT INTO hosts(id,ip_address,status,hostname,timeout_count,last_seen)
				VALUES ($1,$2,'down','unchanged',3,'2020-01-01')`
			scanned, taker := uuid.New(), uuid.New()
			exec(insert, scanned, ip)

			// The scanner asks, runs nmap, and its report arrives after the takeover.
			snapshot := scanSnapshot(t, database)
			exec("UPDATE hosts SET ip_vacated=true WHERE id=$1", scanned)
			exec(insert, taker, ip)
			if tc.returns {
				exec("UPDATE hosts SET ip_vacated=true WHERE id=$1", taker)
				exec("UPDATE hosts SET ip_vacated=false WHERE id=$1", scanned)
			}

			imported, err := PrepareImport(ctx, database, remoteScanConfig(), []byte(reportXML), snapshot)
			require.NoError(t, err)
			deleteImportedJob(t, database, imported)
			followUp, err := imported.store(ctx)
			require.NoError(t, err)
			followUp()

			var untouched int
			require.NoError(t, database.GetContext(ctx, &untouched, `SELECT count(*) FROM hosts
				WHERE ip_address=$1 AND hostname='unchanged' AND status='down' AND timeout_count=3
				AND last_seen='2020-01-01' AND last_observed_at IS NULL AND mac_address IS NULL
				AND NOT EXISTS (SELECT 1 FROM port_scans WHERE job_id=$2)
				AND NOT EXISTS (SELECT 1 FROM port_scans WHERE host_id=hosts.id)`, ip, imported.JobID))
			assert.Equal(t, 2, untouched, "neither the scanned host nor the one that has the address is changed")

			// The same report with a snapshot from after the change is stored.
			again, err := PrepareImport(ctx, database, remoteScanConfig(), []byte(reportXML), scanSnapshot(t, database))
			require.NoError(t, err)
			deleteImportedJob(t, database, again)
			require.NoError(t, again.Store(ctx))
			owner := taker
			if tc.returns {
				owner = scanned
			}
			var status string
			require.NoError(t, database.GetContext(ctx, &status,
				`SELECT status FROM hosts WHERE id=$1 AND NOT ip_vacated`, owner))
			assert.Equal(t, db.HostStatusUp, status, "the address's owner at the time of the scan is updated")
		})
	}
}

// Without the snapshot the server gave before the scan nothing tells which
// addresses have changed hands since, so the report is refused.
func TestPrepareImport_RejectsASnapshotThisServerDidNotGiveWithoutCreatingAJob(t *testing.T) {
	database := setupTestDB(t)
	if database == nil {
		return
	}
	ctx := context.Background()
	for name, snapshot := range map[string]string{
		"none":                  "",
		"not a snapshot":        "2026-01-01T00:00:00Z",
		"ahead of the database": "9000000000000000:9000000000000000:",
	} {
		t.Run(name, func(t *testing.T) {
			config := remoteScanConfig()
			config.Name = "Remote scan with snapshot: " + name

			_, err := PrepareImport(ctx, database, config, []byte(reportXML), snapshot)

			require.Error(t, err)
			assert.True(t, errors.IsCode(err, errors.CodeValidation), "got %v", err)
			var jobs int
			require.NoError(t, database.QueryRowContext(ctx,
				`SELECT COUNT(*) FROM scan_jobs WHERE execution_details->>'name' = $1`, config.Name).Scan(&jobs))
			assert.Zero(t, jobs)
		})
	}
}

// loopbackReportXML describes a local listener. Use a service with a passive
// banner grab so the positive control can run under the race detector.
const loopbackReportXML = `<?xml version="1.0"?>
<nmaprun scanner="nmap" args="nmap -sT -Pn 127.0.0.1" start="1767225600" version="7.95">
<host starttime="1767225600" endtime="1767225603"><status state="up" reason="user-set" reason_ttl="0"/>
<address addr="127.0.0.1" addrtype="ipv4"/><ports>
<port protocol="tcp" portid="%d"><state state="open" reason="syn-ack" reason_ttl="0"/>
<service name="smtp" method="probed"/></port>
</ports></host>
<runstats><finished time="1767225612" elapsed="12.50" exit="success"/>
<hosts up="1" down="0" total="1"/></runstats></nmaprun>`

// After an import this server connects to no port of the reported hosts and
// queues no scan of them. Where the scanner's address range is also in use
// near the server, the same address is another device: a probe would reach a
// device nobody asked about and store its answers on the scanned host.
func TestImport_FollowUpReachesNoHost(t *testing.T) {
	database := setupTestDB(t)
	if database == nil {
		return
	}
	ctx := context.Background()
	const ip = "127.0.0.1"

	listener, err := net.Listen("tcp", net.JoinHostPort(ip, "0"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	var connections atomic.Int32
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			connections.Add(1)
			_ = conn.Close()
		}
	}()
	// Follow-ups of earlier tests' scans may still be running and call the
	// hook too, for hosts of their own.
	hooked := make(chan uuid.UUID, 64)
	SetPostScanHook(func(_ *db.DB, hostIDs []uuid.UUID, _ *uuid.UUID) {
		for _, id := range hostIDs {
			select {
			case hooked <- id:
			default:
			}
		}
	})
	t.Cleanup(func() { SetPostScanHook(nil) })

	port := listener.Addr().(*net.TCPAddr).Port
	config := &ScanConfig{
		Targets:  []string{ip},
		Ports:    strconv.Itoa(port),
		ScanType: scanTypeConnect,
		Name:     "Remote scan of an address this server also has",
		// The caller does not decide whether an import is followed up.
		Source: db.ScanSourceAPI,
	}
	report := fmt.Sprintf(loopbackReportXML, port)
	imported, err := PrepareImport(ctx, database, config, []byte(report), scanSnapshot(t, database))
	require.NoError(t, err)
	deleteImportedJob(t, database, imported)
	followUp, err := imported.store(ctx)
	require.NoError(t, err)
	followUp()

	scan, err := db.NewScanRepository(database).GetScan(ctx, imported.JobID)
	require.NoError(t, err)
	require.NotNil(t, scan.Source)
	assert.Equal(t, db.ScanSourceRemote, *scan.Source, "an import is a remote scan whatever its caller says")
	var openPorts int
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM port_scans WHERE job_id = $1 AND port = $2 AND state = 'open'`,
		imported.JobID, port).Scan(&openPorts))
	require.Equal(t, 1, openPorts, "the report itself is stored")

	assert.Zero(t, connections.Load(), "the server connected to a port of an imported host")
	var hostID uuid.UUID
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT id FROM hosts WHERE ip_address = $1::inet`, ip).Scan(&hostID))
	for drained := false; !drained; {
		select {
		case id := <-hooked:
			assert.NotEqual(t, hostID, id, "the server queued a follow-up scan of an imported host")
		default:
			drained = true
		}
	}

	// The same results from a scan run here are probed: the listener does
	// tell when the server connects.
	runBannerEnrichment(t.Context(), database, imported.result.Hosts)
	require.Eventually(t, func() bool { return connections.Load() > 0 }, 10*time.Second, 50*time.Millisecond,
		"banner grabbing of the same results did not connect, so the check above proves nothing")
}

// The scanner reports the MAC that answered. One that contradicts the MAC
// stored for the host at that address means the scanner reached another
// device, in a segment that uses the same addresses: the host known here is
// left as it is. The same MAC is the same host.
func TestPrepareImport_LeavesAHostWhoseMACTheReportContradicts(t *testing.T) {
	const ip = "10.48.60.1"
	for _, tc := range []struct {
		name, storedMAC string
		stored          bool
	}{
		{"another MAC", "02:00:00:00:60:01", false},
		{"the MAC the scanner saw", "aa:bb:cc:00:11:22", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			database := setupTestDB(t)
			if database == nil {
				return
			}
			ctx := context.Background()
			id := uuid.New()
			_, err := database.ExecContext(ctx, `INSERT INTO hosts(id,ip_address,status,hostname,mac_address,last_seen)
				VALUES ($1,$2,'down','unchanged',$3,'2020-01-01')`, id, ip, tc.storedMAC)
			require.NoError(t, err)

			imported, err := PrepareImport(ctx, database, remoteScanConfig(), []byte(reportXML),
				scanSnapshot(t, database))
			require.NoError(t, err)
			deleteImportedJob(t, database, imported)
			followUp, err := imported.store(ctx)
			require.NoError(t, err, "a host left alone does not fail the import")
			followUp()

			var status string
			var lastSeenUnchanged bool
			var ports int
			require.NoError(t, database.QueryRowContext(ctx, `SELECT status, last_seen = '2020-01-01',
				(SELECT COUNT(*) FROM port_scans WHERE host_id = hosts.id)
				FROM hosts WHERE id = $1`, id).Scan(&status, &lastSeenUnchanged, &ports))
			if tc.stored {
				assert.Equal(t, db.HostStatusUp, status)
				assert.Positive(t, ports)
				return
			}
			assert.Equal(t, db.HostStatusDown, status)
			assert.True(t, lastSeenUnchanged)
			assert.Zero(t, ports, "the other device's ports are not stored on this host")
		})
	}
}

// A report can be stored long after its scan (reportXML ran on 2026-01-01).
// What the server has learned of a host since then stays, and a host the
// report does update was last seen when the scan saw it, not at the import. The
// report's ports are stored either way, and the state found last counts.
func TestPrepareImport_LeavesWhatTheServerLearnedAfterTheScan(t *testing.T) {
	report := []byte(strings.Replace(reportXML, "</ports>", `</ports><os><osmatch name="Linux 5.3" accuracy="98">
<osclass type="general purpose" vendor="Linux" osfamily="Linux" osgen="5.X" accuracy="98"/></osmatch></os>`, 1))
	const upIP, downIP = "10.48.60.1", "10.48.60.2" // the report's up and down host
	for _, tc := range []struct {
		name       string
		ip, status string
		changes    string // SET clause: what is known of the host
		stored     bool
		port22     string // the state that counts after the import
	}{
		{"up, last known before the scan", upIP, db.HostStatusDown,
			`status_changed_at = '2025-06-01', last_seen = '2025-06-01'`, true, "open"},
		{"up, found down after the scan", upIP, db.HostStatusDown,
			`status_changed_at = '2026-06-01', last_seen = '2025-06-01'`, false, "open"},
		{"up, ports scanned after the scan", upIP, db.HostStatusUp,
			`last_port_scan_at = '2026-06-01', last_port_scan_ports = 2, last_seen = '2026-06-01'`, false, "closed"},
		{"down, last seen before the scan", downIP, db.HostStatusUp, `last_seen = '2025-06-01'`, true, ""},
		{"down, seen after the scan", downIP, db.HostStatusUp, `last_seen = '2026-06-01'`, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			database := setupTestDB(t)
			if database == nil {
				return
			}
			ctx := context.Background()
			id := uuid.New()
			_, err := database.ExecContext(ctx,
				`INSERT INTO hosts(id,ip_address,status,hostname,mac_address) VALUES ($1,$2,$3,'unchanged',$4)`,
				id, tc.ip, tc.status, reportMAC)
			require.NoError(t, err)
			_, err = database.ExecContext(ctx, `UPDATE hosts SET `+tc.changes+` WHERE id = $1`, id)
			require.NoError(t, err)
			if tc.port22 == "closed" {
				_, err = database.ExecContext(ctx, `INSERT INTO address_ports
					(ip_address, port, transport, period, state, observed_at, report_id, closed_at)
					VALUES ($1, 22, 'tcp', address_period($1), 'closed', '2026-06-01', gen_random_uuid(), '2026-06-01'),
						($1, 80, 'tcp', address_period($1), 'open', '2025-06-01', gen_random_uuid(), NULL)`, tc.ip)
				require.NoError(t, err)
			}
			// Ports can change computed fields. A matching adapter has its own sighting time.
			row := func() (text string) {
				require.NoError(t, database.QueryRowContext(ctx, `
					SELECT (to_jsonb(h)
					- 'device_type' - 'device_type_source' - 'device_type_confidence' - 'device_type_evidence')::text
					FROM hosts h WHERE id = $1`, id).Scan(&text))
				return text
			}
			before := row()

			imported, err := PrepareImport(ctx, database, remoteScanConfig(), report, scanSnapshot(t, database))
			require.NoError(t, err)
			deleteImportedJob(t, database, imported)
			followUp, err := imported.store(ctx)
			require.NoError(t, err, "a host left alone does not fail the import")
			followUp()

			var status string
			var lastSeen time.Time
			var ports int
			require.NoError(t, database.QueryRowContext(ctx, `SELECT status, last_seen,
				(SELECT COUNT(*) FROM port_scans WHERE host_id = hosts.id)
				FROM hosts WHERE id = $1`, id).Scan(&status, &lastSeen, &ports))
			if !tc.stored {
				assert.JSONEq(t, before, row(), "the host is left as it was")
			}
			if tc.ip == downIP {
				assert.Equal(t, tc.stored, status == db.HostStatusDown)
				return
			}
			assert.Equal(t, 2, ports, "the report's ports are stored")
			var state22, state80 string
			require.NoError(t, database.QueryRowContext(ctx, `SELECT
				(SELECT state FROM current_ports WHERE host_id = $1 AND port = 22),
				(SELECT state FROM current_ports WHERE host_id = $1 AND port = 80)`, id).Scan(&state22, &state80))
			assert.Equal(t, tc.port22, state22)
			assert.Equal(t, "closed", state80)
			if !tc.stored {
				return
			}
			assert.Equal(t, db.HostStatusUp, status)
			assert.Contains(t, row(), `"os_name": "Linux 5.3"`)
			sawHost := reportStart.Add(3 * time.Second) // the host's endtime in the report
			assert.True(t, lastSeen.Equal(sawHost), "last seen when the scan saw the host, got %s", lastSeen)
		})
	}
}

// The ports of a late report are stored only when it is certain whose they are. Here the
// report names the MAC of the host, or neither is known.
func TestPrepareImport_DropsALateReportOfAnUncertainOwner(t *testing.T) {
	const ip = "10.48.60.1"
	nobody := strings.Replace(reportXML, `<address addr="`+reportMAC+`" addrtype="mac"/>`, "", 1)
	require.NotEqual(t, reportXML, nobody)
	for name, tc := range map[string]struct{ report, change string }{
		"another device at the address": {reportXML,
			`UPDATE hosts SET mac_address = '02:00:00:00:60:01' WHERE id = $1`},
		"a pending MAC conflict": {nobody, `WITH unknown AS (UPDATE hosts SET mac_address = NULL WHERE id = $1)
			INSERT INTO host_mac_conflicts(host_id, reported_mac) VALUES ($1, '02:00:00:00:60:01')`},
		"the address changed hands since": {reportXML, `UPDATE hosts SET ip_vacated = NOT ip_vacated WHERE id = $1`},
	} {
		change := tc.change
		t.Run(name, func(t *testing.T) {
			database := setupTestDB(t)
			if database == nil {
				return
			}
			ctx := context.Background()
			id := uuid.New()
			_, err := database.ExecContext(ctx,
				`INSERT INTO hosts(id, ip_address, status, last_port_scan_at, mac_address)
				VALUES ($1, $2, 'up', '2026-06-01', $3)`, id, ip, reportMAC)
			require.NoError(t, err)
			snapshot := scanSnapshot(t, database)
			_, err = database.ExecContext(ctx, change, id)
			require.NoError(t, err)
			if strings.Contains(change, "ip_vacated") {
				_, err = database.ExecContext(ctx, change, id)
				require.NoError(t, err)
			}

			imported, err := PrepareImport(ctx, database, remoteScanConfig(), []byte(tc.report), snapshot)
			require.NoError(t, err)
			deleteImportedJob(t, database, imported)
			followUp, err := imported.store(ctx)
			require.NoError(t, err)
			followUp()

			var ports int
			require.NoError(t, database.QueryRowContext(ctx,
				`SELECT COUNT(*) FROM port_scans WHERE host_id = $1`, id).Scan(&ports))
			assert.Zero(t, ports)
			assert.True(t, evidenceOf(t, database, id).Adapter.ObservedAt.IsZero())
		})
	}
}

func TestImportRecordsCoverageForSummarizedPorts(t *testing.T) {
	database := setupTestDB(t)
	for _, tc := range []struct {
		name, ip, hostAttr string
		want               bool
	}{
		{name: "finished", ip: "192.0.2.231", want: true},
		{name: "timed out", ip: "192.0.2.232", hostAttr: ` timedout="true"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkImportedCoverage(t, database, tc.ip, tc.hostAttr, tc.want)
		})
	}
}

func checkImportedCoverage(t *testing.T, database *db.DB, ip, hostAttr string, want bool) {
	t.Helper()
	ctx := t.Context()
	t.Cleanup(func() { _, _ = database.ExecContext(context.Background(), "DELETE FROM hosts WHERE ip_address=$1", ip) })
	config := remoteScanConfig()
	config.Targets, config.Ports = []string{ip}, "1-1000"
	start := time.Now().Add(-time.Minute).Unix()
	report := fmt.Sprintf(`<nmaprun scanner="nmap" start="%[1]d">
		<host starttime="%[1]d" endtime="%[2]d"%[4]s><status state="up" reason="arp-response"/>
		<address addr="%[3]s" addrtype="ipv4"/><ports><extraports state="closed" count="1000"/></ports></host>
		<runstats><finished time="%[2]d" elapsed="1" exit="success"/>
		<hosts up="1" down="0" total="1"/></runstats></nmaprun>`, start, start+1, ip, hostAttr)
	imported, err := PrepareImport(ctx, database, config, []byte(report), scanSnapshot(t, database))
	require.NoError(t, err)
	deleteImportedJob(t, database, imported)
	_, err = imported.store(ctx)
	require.NoError(t, err)
	var rows int
	require.NoError(t, database.QueryRowContext(ctx,
		"SELECT count(*) FROM port_scans WHERE job_id=$1", imported.JobID).Scan(&rows))
	assert.Zero(t, rows)
	var recorded bool
	require.NoError(t, database.QueryRowContext(ctx, `SELECT
		((regular_port_scan).period = address_period(ip_address) AND regular_port_scan_no_open) IS TRUE
		FROM hosts WHERE ip_address=$1`, ip).Scan(&recorded))
	assert.Equal(t, want, recorded)
}
