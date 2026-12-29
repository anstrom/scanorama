//go:build integration

package scanning

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

// webReport is a report of one host, whose <nmaprun> has the given attributes.
func webReport(ip, run, ports string) []byte { return deviceReport(ip, "", run, ports) }

// deviceReport is webReport of the device with a MAC.
func deviceReport(ip, mac, run, ports string) []byte {
	if mac != "" {
		mac = `<address addr="` + mac + `" addrtype="mac"/>`
	}
	return []byte(fmt.Sprintf(`<nmaprun scanner="nmap" %s><host><status state="up" reason="arp-response"/>
<address addr="%s" addrtype="ipv4"/>%s<ports>%s</ports></host>
<runstats><finished elapsed="5"/><hosts up="1" down="0" total="1"/></runstats></nmaprun>`, run, ip, mac, ports))
}

// importReport stores a report as one of a scan that began now.
func importReport(t *testing.T, database *db.DB, ip string, report []byte) {
	t.Helper()
	config := remoteScanConfig()
	config.Targets = []string{ip}
	imported, err := PrepareImport(t.Context(), database, config, report, scanSnapshot(t, database))
	require.NoError(t, err)
	followUp, err := imported.store(t.Context())
	require.NoError(t, err)
	followUp()
}

func hostAt(t *testing.T, database *db.DB, ip string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	require.NoError(t, database.GetContext(t.Context(), &id,
		`SELECT id FROM hosts WHERE ip_address = $1::inet AND NOT ip_vacated`, ip))
	return id
}

func evidenceOf(t *testing.T, database *db.DB, id uuid.UUID) *db.HostEvidence {
	t.Helper()
	all, err := db.NewHostRepository(database).HostEvidence(t.Context(), []uuid.UUID{id}, time.Now())
	require.NoError(t, err)
	require.Contains(t, all, id)
	return all[id]
}

// A report that does not tell when nmap ran is stored, but is no evidence: the
// time of the import is not the time of the scan (#2156).
func TestImportedReportOfUnknownTime(t *testing.T) {
	database := setupTestDB(t)
	const ports = `<port protocol="tcp" portid="80"><state state="open" reason="syn-ack"/><service name="http"/>
<script id="http-title" output="Printer"/></port>`
	for i, tc := range []struct {
		name  string
		run   string
		known bool
	}{
		{"now", fmt.Sprintf(`start="%d"`, time.Now().Add(-time.Minute).Unix()), true},
		{"a clock slightly ahead", fmt.Sprintf(`start="%d"`, time.Now().Add(time.Minute).Unix()), true},
		{"no time", ``, false},
		{"far in the future", fmt.Sprintf(`start="%d"`, time.Now().AddDate(10, 0, 0).Unix()), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ip := fmt.Sprintf("192.0.2.%d", 70+i)
			importReport(t, database, ip, webReport(ip, tc.run, ports))
			id := hostAt(t, database, ip)
			var stored int
			require.NoError(t, database.GetContext(t.Context(), &stored,
				`SELECT COUNT(*) FROM port_scans WHERE host_id = $1 AND state = 'open'`, id))
			assert.Equal(t, 1, stored, "stays available for inspection")
			evidence := evidenceOf(t, database, id)
			assert.Equal(t, tc.known, len(evidence.HTTPTitles) > 0, "title")
			assert.Equal(t, tc.known, len(evidence.OpenPorts) > 0, "open port")
		})
	}
}

// nmap can report a port as filtered, and in a later scan only as part of a closed
// range. That closes the port for what was read from it before (#2156).
func TestSummarizedClosureAfterAFilteredResult(t *testing.T) {
	database := setupTestDB(t)
	const ip = "192.0.2.80"
	start := time.Now().Add(-time.Hour)
	report := func(ports string) {
		t.Helper()
		start = start.Add(time.Minute)
		importReport(t, database, ip, webReport(ip, fmt.Sprintf(`start="%d"`, start.Unix()), ports))
	}
	port := func(number int, state, title string) string {
		return fmt.Sprintf(`<port protocol="tcp" portid="%d"><state state=%q reason="x"/>%s</port>`,
			number, state, title)
	}
	const title = `<script id="http-title" output="Printer"/>`
	report(port(80, "open", title) + port(8080, "open", title) + port(9100, "open", ""))
	id := hostAt(t, database, ip)
	require.Len(t, evidenceOf(t, database, id).Reads, 2)
	report(port(80, "filtered", "") + port(8080, "filtered", "") + port(9100, "filtered", ""))
	require.Len(t, evidenceOf(t, database, id).Reads, 2, "a filtered port is not closed")
	report(`<extraports state="closed" count="65534"><extrareasons reason="reset" count="65534" proto="tcp"
ports="1-8079,8081-65535"/></extraports>`)
	evidence := evidenceOf(t, database, id)
	require.Len(t, evidence.Reads, 1)
	assert.Equal(t, 8080, evidence.Reads[0].Port, "not in the closed range")
	closed := make([]string, 0, len(evidence.ClosedPorts))
	for _, p := range evidence.ClosedPorts {
		closed = append(closed, fmt.Sprint(p.Number))
	}
	assert.Equal(t, "80 9100", strings.Join(closed, " "))
}

// The results of a scan are those of the device that answered it (#2156).
func TestStoreHostResults_AnotherDeviceAnswered(t *testing.T) {
	database := setupTestDB(t)
	const ip = "192.0.2.81"
	id, host := scriptHost(t, database, ip, time.Now(), Port{Number: 80, Protocol: "tcp", State: "open"})
	_, err := database.ExecContext(t.Context(),
		`UPDATE hosts SET mac_address = $2 WHERE id = $1`, id, deviceA)
	require.NoError(t, err)
	host.ownershipSnapshot = scanSnapshot(t, database)
	host.MACAddress = deviceB
	host.OSName, host.OSFamily = "Linux 6.1", "Linux"
	jobID := uuid.New()
	createScanJobForTest(t, t.Context(), database, jobID, ip+"/32")
	hosts := []Host{*host}
	markAnswerTimes(hosts, time.Now().Add(-time.Second), time.Now())
	stored, observations, err := storeHostResults(t.Context(), database, jobID, hosts)
	require.NoError(t, err)
	assert.Empty(t, stored, "not followed up")
	assert.Empty(t, observations)
	assert.Empty(t, evidenceOf(t, database, id).OpenPorts)
	assert.Empty(t, evidenceOf(t, database, id).OSName)
}

const (
	deviceA = "02:00:00:00:00:0a"
	deviceB = "02:00:00:00:00:0b"
)

func openPort(port int) string {
	return fmt.Sprintf(`<port protocol="tcp" portid="%d"><state state="open" reason="syn-ack"/></port>`, port)
}

func openPortsOf(t *testing.T, database *db.DB, id uuid.UUID) []int {
	t.Helper()
	open := evidenceOf(t, database, id).OpenPorts
	ports := make([]int, 0, len(open))
	for _, p := range open {
		ports = append(ports, p.Number)
	}
	return ports
}

// A report without a usable time says nothing about when the ports were scanned, so
// it does not hold back a later one that has a time (#2156).
func TestImportedReportOfUnknownTimeIsNoPortScan(t *testing.T) {
	database := setupTestDB(t)
	for i, run := range []string{``, fmt.Sprintf(`start="%d"`, time.Now().AddDate(10, 0, 0).Unix())} {
		ip := fmt.Sprintf("192.0.2.%d", 85+i)
		importReport(t, database, ip, webReport(ip, run, openPort(80)))
		id := hostAt(t, database, ip)
		host, err := db.NewHostRepository(database).GetHost(t.Context(), id)
		require.NoError(t, err)
		assert.Nil(t, host.LastPortScanAt, "start: %q", run)
		assert.WithinDuration(t, time.Now(), host.LastSeen, time.Minute)
		importReport(t, database, ip, webReport(ip, fmt.Sprintf(`start="%d"`, time.Now().Add(-time.Hour).Unix()),
			openPort(443)))
		assert.Equal(t, []int{443}, openPortsOf(t, database, id), "start: %q", run)
	}
}

// An IPv4 address is one address, however the report writes it (#2156).
func TestImportedReportWithAMappedAddress(t *testing.T) {
	database := setupTestDB(t)
	const ip = "192.0.2.87"
	report := webReport("::ffff:"+ip, fmt.Sprintf(`start="%d"`, time.Now().Unix()),
		`<port protocol="tcp" portid="80"><state state="open" reason="syn-ack"/>
<script id="http-title" output="Printer"/></port>`)
	importReport(t, database, ip, report)
	evidence := evidenceOf(t, database, hostAt(t, database, ip))
	assert.Len(t, evidence.OpenPorts, 1)
	assert.Equal(t, []string{"Printer"}, evidence.HTTPTitles)
}

// Two devices that answered at one address never both count for its host, also when
// it had no MAC (#2156).
func TestTwoDevicesAtAHostWithoutMAC(t *testing.T) {
	database := setupTestDB(t)
	run := func() string { return fmt.Sprintf(`start="%d"`, time.Now().Unix()) }

	t.Run("two reports", func(t *testing.T) {
		const ip = "192.0.2.82"
		importReport(t, database, ip, deviceReport(ip, deviceA, run(), openPort(8060)))
		importReport(t, database, ip, deviceReport(ip, deviceB, run(), openPort(9100)))
		assert.Equal(t, []int{8060}, openPortsOf(t, database, hostAt(t, database, ip)))
	})
	t.Run("a report and discovery", func(t *testing.T) {
		const ip = "192.0.2.83"
		importReport(t, database, ip, deviceReport(ip, deviceA, run(), openPort(8060)))
		outcome, err := db.NewDiscoveryRepository(database).RecordDiscoveredHost(t.Context(), &db.DiscoveredHost{
			IPAddress: ip, Status: db.HostStatusUp, Method: "arp", MACAddress: deviceB}, "", nil, false)
		require.NoError(t, err)
		assert.True(t, outcome.RecordedConflict)
		assert.Empty(t, openPortsOf(t, database, hostAt(t, database, ip)), "unknown whose port it is")
	})
}

// A local scan that another device answered leaves the host as it is and asks the
// operator (#2156).
func TestStoreHostResults_AnotherDeviceRaisesAConflict(t *testing.T) {
	database := setupTestDB(t)
	const ip = "192.0.2.84"
	id, _ := scriptHost(t, database, ip, time.Now())
	_, err := database.ExecContext(t.Context(), `UPDATE hosts SET mac_address = $2, status = 'down' WHERE id = $1`,
		id, deviceA)
	require.NoError(t, err)
	jobID := uuid.New()
	createScanJobForTest(t, t.Context(), database, jobID, ip+"/32")
	store := func() {
		t.Helper()
		hosts := []Host{{Address: ip, Status: db.HostStatusUp, MACAddress: deviceB, Hostname: "router.example.test",
			PortCount: 1, ownershipSnapshot: scanSnapshot(t, database),
			Ports: []Port{{Number: 53, Protocol: "tcp", State: portStateOpen}}}}
		markAnswerTimes(hosts, time.Now().Add(-time.Second), time.Now())
		_, _, err := storeHostResults(t.Context(), database, jobID, hosts)
		require.NoError(t, err)
	}
	row := func() (row string) {
		require.NoError(t, database.GetContext(t.Context(), &row,
			`SELECT to_jsonb(h)::text FROM hosts h WHERE id = $1`, id))
		return row
	}
	before := row()
	store()
	assert.JSONEq(t, before, row())
	assert.Empty(t, openPortsOf(t, database, id))

	hosts := db.NewHostRepository(database)
	conflicts, err := hosts.GetHostMACConflicts(t.Context(), id)
	require.NoError(t, err)
	require.Len(t, conflicts, 1)
	assert.Equal(t, deviceB, conflicts[0].ReportedMAC)
	_, err = hosts.ResolveHostMACConflict(t.Context(), id, deviceB, db.MACConflictActionSameHost)
	require.NoError(t, err)
	store()
	assert.Equal(t, []int{53}, openPortsOf(t, database, id), "a replaced network card")
}

// lateHost adds a host whose ports were scanned just now, so that any report made
// before is a late one.
func lateHost(t *testing.T, database *db.DB, ip string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	_, err := database.ExecContext(t.Context(), `INSERT INTO hosts(id, ip_address, status, last_port_scan_at,
		last_port_scan_ports) VALUES ($1, $2, 'up', NOW(), 7)`, id, ip)
	require.NoError(t, err)
	return id
}

func startedAgo(ago time.Duration) string {
	return fmt.Sprintf(`start="%d"`, time.Now().Add(-ago).Unix())
}

// The ports of a late report are the host's only if the MAC that answered is the host's,
// or neither is known (#2156).
func TestLateReportsOfTwoDevices(t *testing.T) {
	database := setupTestDB(t)
	for i, tc := range []struct {
		name             string
		known, reporting string
		stored           bool
	}{
		{"both unknown", "", "", true},
		{"the same", deviceA, deviceA, true},
		{"the report does not say", deviceA, "", false},
		{"the host has none", "", deviceA, false},
		{"another device", deviceA, deviceB, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ip := fmt.Sprintf("192.0.2.%d", 90+i)
			id := lateHost(t, database, ip)
			_, err := database.ExecContext(t.Context(),
				`UPDATE hosts SET mac_address = NULLIF($2, '')::macaddr WHERE id = $1`, id, tc.known)
			require.NoError(t, err)
			importReport(t, database, ip, deviceReport(ip, tc.reporting, startedAgo(2*time.Hour), openPort(8060)))
			want := []int{}
			if tc.stored {
				want = []int{8060}
			}
			assert.Equal(t, want, openPortsOf(t, database, id))
			var known string
			require.NoError(t, database.GetContext(t.Context(), &known,
				`SELECT COALESCE(mac_address::text, '') FROM hosts WHERE id = $1`, id))
			assert.Equal(t, tc.known, known, "a late report changes nothing on the host")
		})
	}
}

// answerSNMP stores an SNMP answer that the host gave some time ago.
func answerSNMP(t *testing.T, database *db.DB, id uuid.UUID, ip string, ago time.Duration) {
	t.Helper()
	repo, description := db.NewSNMPRepository(database), "Example OS"
	read, err := repo.BeginRead(t.Context())
	require.NoError(t, err)
	read.ObservedAt = time.Now().Add(-ago)
	held, err := repo.UpsertSNMPData(t.Context(), ip,
		&db.HostSNMPData{HostID: id, SysDescr: &description, Read: read})
	require.NoError(t, err)
	require.True(t, held)
}

// A closure that nmap only summarized ends an SNMP answer, also when no scan ever
// listed the port (#2156).
func TestSummarizedClosureEndsAnSNMPAnswer(t *testing.T) {
	database := setupTestDB(t)
	const ip = "192.0.2.94"
	id, _ := scriptHost(t, database, ip, time.Now())
	answerSNMP(t, database, id, ip, 2*time.Hour)
	require.NotEmpty(t, evidenceOf(t, database, id).SNMPSysDescr)
	importReport(t, database, ip, webReport(ip, startedAgo(time.Hour),
		`<extraports state="closed" count="100"><extrareasons reason="port-unreach" count="100" proto="udp"
ports="101-200"/></extraports>`))
	assert.Empty(t, evidenceOf(t, database, id).SNMPSysDescr)
}

// Every summarized closure of a known port counts. Otherwise a late report from between
// two of them would open the port again (#2156).
func TestRepeatedSummarizedClosure(t *testing.T) {
	database := setupTestDB(t)
	const ip = "192.0.2.98"
	id, _ := scriptHost(t, database, ip, time.Now())
	importReport(t, database, ip, webReport(ip, startedAgo(5*time.Hour), openPort(8060)))
	answerSNMP(t, database, id, ip, 5*time.Hour)
	require.Equal(t, []int{8060}, openPortsOf(t, database, id))
	for _, ago := range []time.Duration{4 * time.Hour, time.Hour} {
		importReport(t, database, ip, webReport(ip, startedAgo(ago),
			`<extraports state="closed" count="200">
<extrareasons reason="reset" count="100" proto="tcp" ports="8001-8100"/>
<extrareasons reason="port-unreach" count="100" proto="udp" ports="101-200"/></extraports>`))
	}
	importReport(t, database, ip, webReport(ip, startedAgo(2*time.Hour), openPort(8060)))
	answerSNMP(t, database, id, ip, 2*time.Hour)
	assert.Empty(t, openPortsOf(t, database, id))
	assert.Empty(t, evidenceOf(t, database, id).SNMPSysDescr)
}

// The database keeps microseconds. All that a scan stores has the same time, and
// storing it again changes nothing (#2156).
func TestScanTimesHaveOnePrecision(t *testing.T) {
	database := setupTestDB(t)
	const ip = "192.0.2.95"
	id, host := scriptHost(t, database, ip, time.Now(), Port{Number: 80, Protocol: "tcp", State: "open"})
	host.PortCount = 1
	started := time.Now().Add(-time.Hour).Truncate(time.Microsecond).Add(799 * time.Nanosecond)
	jobID := uuid.New()
	createScanJobForTest(t, t.Context(), database, jobID, ip+"/32")
	var first string
	for range 2 {
		hosts := []Host{*host}
		markAnswerTimes(hosts, started, time.Now())
		_, _, err := storeHostResults(t.Context(), database, jobID, hosts)
		require.NoError(t, err)
		var row string
		var summary, port, stored time.Time
		require.NoError(t, database.QueryRowContext(t.Context(), `SELECT to_jsonb(p)::text, h.last_port_scan_at,
			(p.origin).observed_at, p.scanned_at FROM port_scans p JOIN hosts h ON h.id = p.host_id WHERE h.id = $1`,
			id).Scan(&row, &summary, &port, &stored))
		want := started.Truncate(time.Microsecond)
		assert.True(t, summary.Equal(want), "summary %s", summary)
		assert.True(t, port.Equal(want), "port %s", port)
		assert.True(t, stored.Equal(want), "history %s", stored)
		if first == "" {
			first = row
		}
		assert.Equal(t, first, row)
	}
}

func TestPrepareImport_LateAdapterSighting(t *testing.T) {
	database := setupTestDB(t)
	early := time.Now().UTC().Truncate(time.Second).Add(-2 * time.Hour)
	late := early.Add(time.Hour)
	for i, tc := range []struct {
		name, earlierMAC, laterMAC string
		want                       time.Time
	}{
		{"late report fills a gap", deviceA, "", early},
		{"no MAC on either scan", "", "", time.Time{}},
		{"newer sighting stays", deviceA, deviceA, late},
		{"different MAC", deviceB, "", time.Time{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ip := fmt.Sprintf("192.0.2.%d", 151+i)
			_, err := database.ExecContext(t.Context(), `INSERT INTO hosts(ip_address,status,mac_address)
				VALUES ($1,'up',$2)`, ip, deviceA)
			require.NoError(t, err)
			store := func(mac string, at time.Time, port int) {
				run := fmt.Sprintf(`start="%d"`, at.Unix())
				importReport(t, database, ip, deviceReport(ip, mac, run, openPort(port)))
			}
			store(tc.laterMAC, late, 80)
			store(tc.earlierMAC, early, 443)
			id := hostAt(t, database, ip)
			got := evidenceOf(t, database, id).Adapter.ObservedAt
			assert.True(t, tc.want.Equal(got), "want %v, got %v", tc.want, got)
			var latest time.Time
			require.NoError(t, database.GetContext(t.Context(), &latest,
				"SELECT last_port_scan_at FROM hosts WHERE id=$1", id))
			assert.True(t, late.Equal(latest))
		})
	}
}

// The import starts its statement before the other transaction commits.
// Its adapter check must see the ownership period after the lock wait.
func TestRemoteAdapterAfterLockWait(t *testing.T) {
	database := setupTestDB(t)
	database.SetMaxOpenConns(5)
	ctx := t.Context()
	for _, tc := range []struct{ name, ip, initial string }{
		{"changed adapter", "192.0.2.201", deviceB},
		{"newer sighting", "192.0.2.202", deviceA},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := database.ExecContext(ctx,
				"INSERT INTO hosts(ip_address,status,mac_address) VALUES ($1,'up',$2)", tc.ip, tc.initial)
			require.NoError(t, err)
			at := time.Now().UTC().Truncate(time.Second).Add(-2 * time.Hour)
			cfg := remoteScanConfig()
			cfg.Targets = []string{tc.ip}
			report := deviceReport(tc.ip, deviceA, fmt.Sprintf(`start="%d"`, at.Unix()), openPort(443))
			imported, err := PrepareImport(ctx, database, cfg, report, scanSnapshot(t, database))
			require.NoError(t, err)
			tx, err := database.BeginTx(ctx)
			require.NoError(t, err)
			defer func() { _ = tx.Rollback() }()
			var pid int
			require.NoError(t, tx.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&pid))
			var want time.Time
			if tc.initial == deviceA {
				want = at.Add(time.Hour)
				_, err = tx.ExecContext(ctx,
					"SELECT record_adapter_sighting($1,$2,NULL,$3,pg_current_snapshot())", tc.ip, deviceA, want)
			} else {
				_, err = tx.ExecContext(ctx,
					"UPDATE hosts SET mac_address=$2,vendor='Example Networks' WHERE ip_address=$1", tc.ip, deviceA)
			}
			require.NoError(t, err)
			done := make(chan error, 1)
			go func() {
				finish, err := imported.store(ctx)
				if err == nil {
					finish()
				}
				done <- err
			}()
			require.Eventually(t, func() bool {
				var blocked bool
				return database.GetContext(ctx, &blocked, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity
					WHERE $1=ANY(pg_blocking_pids(pid)) AND query LIKE '%scan_sighting_owner%')`, pid) == nil && blocked
			}, 6*time.Second, 10*time.Millisecond)
			require.NoError(t, tx.Commit())
			require.NoError(t, <-done)
			got := evidenceOf(t, database, hostAt(t, database, tc.ip)).Adapter.ObservedAt
			assert.True(t, want.Equal(got), "want %v, got %v", want, got)
		})
	}
}
