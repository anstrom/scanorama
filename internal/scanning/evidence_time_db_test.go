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
