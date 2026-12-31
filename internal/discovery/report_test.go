package discovery

import (
	"context"
	stderrors "errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Ullaakut/nmap/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/nmapexec"
)

func TestSweepReportVendorEncoding(t *testing.T) {
	run, err := parseSweepReport([]byte(`<nmaprun><host><status state="up"/>
		<address addr="192.0.2.7" addrtype="ipv4"/>
		<address addr="02:00:00:00:00:07" addrtype="mac" vendor="M&#xc3;&#xa4;rk Labs"/>
		<os><osmatch name="Bl&#xc3;&#xa5; OS"/></os></host></nmaprun>`))
	require.NoError(t, err)
	results := (&Engine{}).convertNmapResultsToDiscovery(run, "arp")
	require.Len(t, results, 1)
	assert.Equal(t, "Märk Labs", results[0].Vendor, "only nmap knows this vendor")
	assert.Equal(t, "Blå OS", results[0].OSInfo)
}

// arpSweepXML is the report of an ARP sweep that found two hosts of
// 10.0.5.0/29, one of them with a MAC address.
const arpSweepXML = `<?xml version="1.0"?><nmaprun scanner="nmap" start="1767225600" version="7.95">` +
	`<host><status state="up" reason="arp-response"/><address addr="10.0.5.1" addrtype="ipv4"/>` +
	`<address addr="B8:27:EB:12:34:56" addrtype="mac" vendor="Raspberry Pi Foundation"/></host>` +
	`<host><status state="up" reason="syn-ack"/><address addr="10.0.5.2" addrtype="ipv4"/></host>` +
	`<host><status state="down" reason="no-response"/><address addr="10.0.5.3" addrtype="ipv4"/></host>` +
	`<runstats><finished time="1767225603" elapsed="3.00" exit="success"/>` +
	`<hosts up="2" down="4" total="6"/></runstats></nmaprun>`

// arpSweepNmap installs a fake nmap that records its arguments and prints
// arpSweepXML.
func arpSweepNmap(t *testing.T) (argsFile string) {
	t.Helper()
	argsFile = t.TempDir() + "/args"
	writeFakeNmap(t, `printf '%s\n' "$@" > '`+argsFile+`'`+"\nprintf '%s' '"+arpSweepXML+"'")
	return argsFile
}

func TestSweepReport_ReturnsNmapsReport(t *testing.T) {
	argsFile := arpSweepNmap(t)
	engine := &Engine{rawSockets: rawSockets(true)}

	report, err := engine.SweepReport(context.Background(),
		&Config{Network: "10.0.5.0/29", Method: methodARP}, nil)

	require.NoError(t, err)
	assert.Equal(t, arpSweepXML, string(report.XML))
	assert.Equal(t, 2, report.Hosts)
	assert.Equal(t, 1, report.MACs)
	assert.False(t, report.Unprivileged)
	assert.False(t, report.Partial)
	args := readArgs(t, argsFile)
	assert.Contains(t, args, "-sn")
	assert.Contains(t, args, "-PR")
	assert.Contains(t, args, "--privileged")
	assert.Contains(t, args, "10.0.5.1")
}

func TestSweepReport_DoesNotProbeExcludedAddresses(t *testing.T) {
	argsFile := arpSweepNmap(t)
	engine := &Engine{rawSockets: rawSockets(true)}

	_, err := engine.SweepReport(context.Background(),
		&Config{Network: "10.0.5.0/29", Method: methodPing}, db.ParseExclusionList([]string{"10.0.5.4/30"}))

	require.NoError(t, err)
	args := readArgs(t, argsFile)
	assert.Contains(t, args, "10.0.5.3")
	assert.NotContains(t, args, "10.0.5.4")
	assert.NotContains(t, args, "10.0.5.6")
}

func TestSweepReport_NothingToProbeHasNoReport(t *testing.T) {
	writeFakeNmap(t, `echo "nmap must not run" >&2; exit 1`)
	engine := &Engine{rawSockets: rawSockets(true)}

	report, err := engine.SweepReport(context.Background(),
		&Config{Network: "10.0.5.0/29", Method: methodPing}, db.ParseExclusionList([]string{"10.0.5.0/24"}))

	require.NoError(t, err)
	assert.Nil(t, report.XML)
	assert.Zero(t, report.Hosts)
}

func TestSweepReport_SaysWhenNmapHadNoRawSockets(t *testing.T) {
	argsFile := arpSweepNmap(t)
	engine := &Engine{rawSockets: rawSockets(false)}

	report, err := engine.SweepReport(context.Background(),
		&Config{Network: "10.0.5.0/29", Method: methodARP}, nil)

	require.NoError(t, err)
	assert.True(t, report.Unprivileged)
	assert.Contains(t, readArgs(t, argsFile), "--unprivileged")
}

func TestSweepReport_SaysWhenItProbedOnlyPartOfTheNetwork(t *testing.T) {
	arpSweepNmap(t)
	engine := &Engine{rawSockets: rawSockets(true)}

	report, err := engine.SweepReport(context.Background(),
		&Config{Network: "10.0.5.0/29", Method: methodPing, MaxHosts: 2}, nil)

	require.NoError(t, err)
	assert.True(t, report.Partial)
}

func TestSweepReport_RefusesWhatItCannotSweep(t *testing.T) {
	writeFakeNmap(t, `echo "nmap must not run" >&2; exit 1`)
	engine := &Engine{rawSockets: rawSockets(true)}
	for name, cfg := range map[string]*Config{
		"the dns method":      {Network: "10.0.5.0/29", Method: methodDNS},
		"an unknown method":   {Network: "10.0.5.0/29", Method: "telepathy"},
		"no network":          {Method: methodPing},
		"not a CIDR":          {Network: "10.0.5.1", Method: methodPing},
		"too large a network": {Network: "10.0.0.0/8", Method: methodPing},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := engine.SweepReport(context.Background(), cfg, nil)
			require.Error(t, err)
			assert.True(t, errors.IsCode(err, errors.CodeValidation), "got %v", err)
		})
	}
}

func TestSweepReport_ReturnsNmapsFailure(t *testing.T) {
	writeFakeNmap(t, `echo "something broke" >&2; exit 1`)
	engine := &Engine{rawSockets: rawSockets(true)}

	_, err := engine.SweepReport(context.Background(),
		&Config{Network: "10.0.5.0/29", Method: methodPing}, nil)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "nmap scan failed")
}

// importInput is a valid import of arpSweepXML, as a sweep that began now.
func importInput() ImportInput {
	// A sweep that began just now: an old one is refused.
	report := strings.Replace(arpSweepXML, `start="1767225600"`,
		`start="`+strconv.FormatInt(time.Now().Unix(), 10)+`"`, 1)
	return ImportInput{Network: "10.0.5.0/29", Method: methodARP, Report: []byte(report)}
}

// Nothing is written for an import that is refused: the mock database has no
// expectations, so any statement fails the test.
func TestImportReport_RefusesBadInputBeforeStoringAnything(t *testing.T) {
	for name, change := range map[string]func(*ImportInput){
		"the dns method":           func(in *ImportInput) { in.Method = methodDNS },
		"an unknown method":        func(in *ImportInput) { in.Method = "telepathy" },
		"no network":               func(in *ImportInput) { in.Network = "" },
		"too large a network":      func(in *ImportInput) { in.Network = "10.0.0.0/8" },
		"a report that is not XML": func(in *ImportInput) { in.Report = []byte("PORT STATE SERVICE") },
		"an empty report":          func(in *ImportInput) { in.Report = nil },
		"a report nmap ended with an error": func(in *ImportInput) {
			in.Report = []byte(
				`<nmaprun><runstats><finished exit="error" errormsg="out of memory"/></runstats></nmaprun>`)
		},
		"a report of another network": func(in *ImportInput) { in.Network = "10.0.6.0/29" },
	} {
		t.Run(name, func(t *testing.T) {
			database, mock := newMockDB(t)
			engine := &Engine{db: database, exclusions: staticExclusions()}
			in := importInput()
			change(&in)

			job, err := engine.ImportReport(context.Background(), in)

			require.Error(t, err)
			assert.Nil(t, job)
			assert.True(t, errors.IsCode(err, errors.CodeValidation), "got %v", err)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestImportReport_NamesTheHostsOutsideTheNetwork(t *testing.T) {
	database, _ := newMockDB(t)
	engine := &Engine{db: database, exclusions: staticExclusions()}
	in := importInput()
	in.Network = "10.0.5.2/31"

	_, err := engine.ImportReport(context.Background(), in)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "1 host(s) outside 10.0.5.2/31 (10.0.5.1)")
}

func TestImportReport_ImportsNothingWhenExclusionsCannotBeRead(t *testing.T) {
	database, mock := newMockDB(t)
	lookupErr := stderrors.New("connection reset")
	engine := &Engine{db: database, exclusions: func(context.Context, []string) (db.ExclusionList, error) {
		return nil, lookupErr
	}}

	_, err := engine.ImportReport(context.Background(), importInput())

	require.ErrorIs(t, err, lookupErr)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestImportReport_NeedsADatabase(t *testing.T) {
	_, err := (&Engine{}).ImportReport(context.Background(), importInput())
	require.ErrorIs(t, err, ErrImportUnavailable)
}

func TestImportReport_ReportsADiscoveryAlreadyRunning(t *testing.T) {
	database, mock := newMockDB(t)
	engine := &Engine{db: database, exclusions: staticExclusions()}
	expectUnregisteredNetwork(mock)
	mock.ExpectExec(discoverJobInsert).WillReturnError(db.ErrDiscoveryAlreadyRunning)

	job, err := engine.ImportReport(context.Background(), importInput())

	require.ErrorIs(t, err, db.ErrDiscoveryAlreadyRunning)
	assert.Nil(t, job)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSweepStart(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	earlier := now.Add(-10 * time.Minute)

	start, err := sweepStart(&nmapexec.Report{Run: nmap.Run{Start: nmap.Timestamp(earlier)}}, now)
	require.NoError(t, err)
	assert.Equal(t, earlier, start)
	start, err = sweepStart(&nmapexec.Report{Run: nmap.Run{Start: nmap.Timestamp(now.Add(time.Hour))}}, now)
	require.NoError(t, err)
	assert.Equal(t, now, start, "the sender's clock is ahead")

	_, err = sweepStart(&nmapexec.Report{Run: nmap.Run{Start: nmap.Timestamp(now.Add(-48 * time.Hour))}}, now)
	assert.True(t, errors.IsCode(err, errors.CodeValidation), "a report sent long after its sweep: %v", err)
	_, err = sweepStart(&nmapexec.Report{}, now)
	assert.True(t, errors.IsCode(err, errors.CodeValidation), "a report without a start time: %v", err)
}
