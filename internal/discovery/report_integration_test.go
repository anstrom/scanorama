//go:build integration

package discovery

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"math/rand/v2"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/localiface"
)

// importNetwork returns a /29 in the benchmarking range for one test, and
// the address of its host number n. The network's hosts and discovery jobs
// are deleted after the test.
func importNetwork(t *testing.T, database *db.DB) (cidr string, host func(n int) string) {
	t.Helper()
	ipnet := mustParseCIDR(fmt.Sprintf("198.18.%d.%d/29", rand.IntN(256), rand.IntN(32)*8))
	cidr = ipnet.String()
	base := ipnet.IP.To4()
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = database.ExecContext(ctx, `DELETE FROM hosts WHERE ip_address <<= $1::cidr`, cidr)
		_, _ = database.ExecContext(ctx, `DELETE FROM discovery_jobs WHERE network = $1::cidr`, cidr)
	})
	_, err := database.ExecContext(context.Background(), `DELETE FROM hosts WHERE ip_address <<= $1::cidr`, cidr)
	require.NoError(t, err)
	return cidr, func(n int) string {
		return net.IPv4(base[0], base[1], base[2], base[3]+byte(n)).String()
	}
}

// sweepXML is the report of a sweep of every address of a /29, started at
// start, that found hosts up. A host given as "ip mac" has that MAC address.
func sweepXML(start time.Time, hosts ...string) []byte {
	const addressesOfASlash29 = 6
	return sweepXMLOf(start, addressesOfASlash29, hosts...)
}

// sweepXMLOf is the report of a sweep that probed the given number of
// addresses.
func sweepXMLOf(start time.Time, probed int, hosts ...string) []byte {
	xml := fmt.Sprintf(`<?xml version="1.0"?><nmaprun scanner="nmap" start="%d" version="7.95">`, start.Unix())
	for _, host := range hosts {
		var ip, mac string
		_, _ = fmt.Sscanf(host, "%s %s", &ip, &mac)
		xml += `<host><status state="up" reason="arp-response"/><address addr="` + ip + `" addrtype="ipv4"/>`
		if mac != "" {
			xml += `<address addr="` + mac + `" addrtype="mac" vendor="Raspberry Pi Foundation"/>`
		}
		xml += `</host>`
	}
	return []byte(xml + fmt.Sprintf(`<runstats><finished exit="success"/><hosts up="%d" down="%d" total="%d"/>`+
		`</runstats></nmaprun>`, len(hosts), probed-len(hosts), probed))
}

// hostRow reads what is stored about the host at ip.
func hostRow(t *testing.T, database *db.DB, ip string) (status, method string, mac, vendor sql.NullString) {
	t.Helper()
	require.NoError(t, database.QueryRowContext(context.Background(),
		`SELECT status, COALESCE(discovery_method, ''), mac_address::text, vendor
		 FROM hosts WHERE ip_address = $1 AND NOT ip_vacated`, ip).Scan(&status, &method, &mac, &vendor))
	return status, method, mac, vendor
}

func importVendor(t *testing.T, database *db.DB, cidr, ip, vendor string, started time.Time) *db.Host {
	t.Helper()
	report := fmt.Sprintf(`<nmaprun start="%d"><host><status state="up"/>
		<address addr="%s" addrtype="ipv4"/>
		<address addr="02:00:00:00:00:07" addrtype="mac" vendor="%s"/>
		</host><runstats><finished exit="success"/><hosts up="1" down="5" total="6"/></runstats></nmaprun>`,
		started.Unix(), ip, vendor)
	job, err := NewEngine(database).ImportReport(t.Context(), ImportInput{
		Network: cidr, Method: methodARP, Report: []byte(report),
	})
	require.NoError(t, err)
	require.Equal(t, 1, job.HostsDiscovered, "the sighting must not have been skipped")
	host, err := db.NewHostRepository(database).GetByIP(t.Context(), db.IPAddr{IP: net.ParseIP(ip)})
	require.NoError(t, err)
	return host
}

func checkAdapterVendor(t *testing.T, repo *db.HostRepository, id uuid.UUID, vendor string, started time.Time) {
	t.Helper()
	signals, err := repo.DeviceTypeSignals(t.Context(), []uuid.UUID{id}, time.Now())
	require.NoError(t, err)
	require.NotNil(t, signals[id])
	adapter := signals[id].Adapter
	assert.Equal(t, vendor, adapter.Vendor)
	assert.True(t, adapter.ObservedAt.Equal(started), "the latest sweep must have refreshed the sighting")
}

func TestImportReport_RediscoveredVendor(t *testing.T) {
	const (
		old     = "MÃ¤rk Brother Labs"
		escaped = "M&#xc3;&#xa4;rk Brother Labs"
		want    = "Märk Brother Labs"
	)
	database := connectIntegrationDB(t)
	repo := db.NewHostRepository(database)
	for _, source := range []string{"inferred", "confirmed", "manual"} {
		t.Run(source, func(t *testing.T) {
			ctx := t.Context()
			cidr, host := importNetwork(t, database)
			// Reproduce an old sighting with literal text. "Brother" contributes
			// printer evidence whose detail contains the full vendor name.
			start := time.Now().Truncate(time.Second).Add(-4 * time.Minute)
			before := importVendor(t, database, cidr, host(1), old, start)
			require.Contains(t, string(before.DeviceTypeEvidence), old)
			checkAdapterVendor(t, repo, before.ID, old, start)
			// The address was assigned before the later sweeps began.
			_, err := database.ExecContext(ctx,
				"UPDATE address_periods SET changed_at=$1 WHERE ip_address=$2", start, host(1))
			require.NoError(t, err)
			switch source {
			case "confirmed":
				_, err := repo.ConfirmDeviceType(ctx, before.ID, devicetype.Printer)
				require.NoError(t, err)
			case "manual":
				role := devicetype.Server
				_, err := repo.SetManualDeviceType(ctx, before.ID, &role, old)
				require.NoError(t, err)
			}
			after := importVendor(t, database, cidr, host(1), escaped, start.Add(time.Minute))
			require.Equal(t, before.ID, after.ID)
			require.NotNil(t, after.Vendor)
			assert.Equal(t, want, *after.Vendor)
			checkAdapterVendor(t, repo, after.ID, want, start.Add(time.Minute))
			require.NotNil(t, after.DeviceTypeSource)
			assert.Equal(t, source, *after.DeviceTypeSource)
			require.NotNil(t, after.DeviceType)
			if source == "manual" {
				assert.Equal(t, string(devicetype.Server), *after.DeviceType)
				assert.Contains(t, string(after.DeviceTypeEvidence), old, "keep the operator's reason")
				return
			}
			assert.Equal(t, string(devicetype.Printer), *after.DeviceType)
			assert.Contains(t, string(after.DeviceTypeEvidence), want)
			assert.NotContains(t, string(after.DeviceTypeEvidence), old)
			if source == "confirmed" {
				next := importVendor(t, database, cidr, host(1), "Other Labs", start.Add(2*time.Minute))
				assert.Equal(t, after.DeviceTypeEvidence, next.DeviceTypeEvidence,
					"an unrelated name change does not rewrite confirmed evidence")
			} else {
				// No maker for a locally administered MAC yields the randomized label.
				next := importVendor(t, database, cidr, host(1), "", start.Add(2*time.Minute))
				require.Equal(t, after.ID, next.ID)
				assert.Equal(t, after.Vendor, next.Vendor)
				checkAdapterVendor(t, repo, next.ID, want, start.Add(2*time.Minute))
			}
		})
	}
}

func TestImportReport_StoresTheSweepAsARemoteDiscovery_Integration(t *testing.T) {
	database := connectIntegrationDB(t)
	ctx := context.Background()
	cidr, host := importNetwork(t, database)
	started := time.Now().Add(-time.Minute).Truncate(time.Second)
	engine := NewEngine(database)

	job, err := engine.ImportReport(ctx, ImportInput{
		Network: cidr, Method: methodARP,
		Report: sweepXML(started, host(1)+" B8:27:EB:12:34:56", host(2)),
	})

	require.NoError(t, err)
	assert.True(t, job.Remote)
	assert.False(t, job.Unprivileged)
	assert.Equal(t, db.DiscoveryJobStatusCompleted, job.Status)
	assert.Equal(t, methodARP, job.Method)
	assert.Equal(t, cidr, job.Network.String())
	assert.Equal(t, 2, job.HostsDiscovered)
	require.NotNil(t, job.StartedAt)
	assert.WithinDuration(t, started, *job.StartedAt, time.Second, "the sweep began when nmap says it did")
	require.NotNil(t, job.CompletedAt)

	status, method, mac, vendor := hostRow(t, database, host(1))
	assert.Equal(t, db.HostStatusUp, status)
	assert.Equal(t, methodARP, method)
	assert.Equal(t, "b8:27:eb:12:34:56", mac.String)
	assert.NotEmpty(t, vendor.String)
	_, _, mac, _ = hostRow(t, database, host(2))
	assert.False(t, mac.Valid, "a host that showed no MAC address has none")

	for _, ip := range []string{host(1), host(2)} {
		var first, last, observed time.Time
		require.NoError(t, database.QueryRowContext(ctx,
			`SELECT first_seen, last_seen, last_observed_at FROM hosts WHERE ip_address = $1`, ip).
			Scan(&first, &last, &observed))
		assert.True(t, first.After(started), "the report created the inventory record")
		assert.Equal(t, first, last, "remote discovery records the sighting at import")
		assert.Equal(t, observed, last)
		assert.False(t, job.CompletedAt.Before(last), "the job ends after storing the hosts")
	}

	diff, err := db.NewDiscoveryRepository(database).GetDiscoveryDiff(ctx, job.ID)
	require.NoError(t, err)
	assert.Len(t, diff.NewHosts, 2)
}

func TestImportReport_MarksHostsThatDidNotAnswerGone_Integration(t *testing.T) {
	database := connectIntegrationDB(t)
	ctx := context.Background()
	repo := db.NewDiscoveryRepository(database)
	knownHost := func(ip string) {
		require.NoError(t, repo.InsertDiscoveredHost(ctx,
			&db.DiscoveredHost{IPAddress: ip, Status: db.HostStatusUp, Method: methodARP}))
	}

	t.Run("a sweep that could see every host", func(t *testing.T) {
		cidr, host := importNetwork(t, database)
		knownHost(host(1))
		knownHost(host(2))
		lastKnownBefore(t, database, cidr, time.Hour)

		job, err := NewEngine(database).ImportReport(ctx, ImportInput{
			Network: cidr, Method: methodARP, Report: sweepXML(time.Now(), host(1)),
		})

		require.NoError(t, err)
		status, _, _, _ := hostRow(t, database, host(2))
		assert.Equal(t, db.HostStatusGone, status)
		diff, err := repo.GetDiscoveryDiff(ctx, job.ID)
		require.NoError(t, err)
		require.Len(t, diff.GoneHosts, 1)
		assert.Equal(t, host(2), diff.GoneHosts[0].IPAddress)
	})

	for name, change := range map[string]func(*ImportInput){
		"a sweep without raw sockets":    func(in *ImportInput) { in.Unprivileged = true },
		"a sweep of part of the network": func(in *ImportInput) { in.Partial = true },
		"a sweep that nothing answered":  func(in *ImportInput) { in.Report = sweepXML(time.Now()) },
		"a sweep of fewer addresses than the network has": func(in *ImportInput) {
			in.Report = bytes.Replace(in.Report, []byte(`total="6"`), []byte(`total="3"`), 1)
		},
		"a sweep that excluded the host": nil, // set below: needs the host's address
	} {
		t.Run(name, func(t *testing.T) {
			cidr, host := importNetwork(t, database)
			knownHost(host(1))
			knownHost(host(2))
			engine := NewEngine(database)
			in := ImportInput{Network: cidr, Method: methodARP, Report: sweepXML(time.Now(), host(1))}
			if change != nil {
				change(&in)
			} else {
				engine.exclusions = staticExclusions(host(2) + "/32")
			}

			_, err := engine.ImportReport(ctx, in)

			require.NoError(t, err)
			status, _, _, _ := hostRow(t, database, host(2))
			assert.Equal(t, db.HostStatusUp, status)
		})
	}
}

func TestImportReport_LeavesExcludedHostsOut_Integration(t *testing.T) {
	database := connectIntegrationDB(t)
	ctx := context.Background()
	cidr, host := importNetwork(t, database)
	engine := NewEngine(database)
	engine.exclusions = staticExclusions(host(2) + "/32")

	job, err := engine.ImportReport(ctx, ImportInput{
		Network: cidr, Method: methodARP, Report: sweepXML(time.Now(), host(1), host(2)),
	})

	require.NoError(t, err)
	assert.Equal(t, 1, job.HostsDiscovered)
	var stored int
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM hosts WHERE ip_address = $1`, host(2)).Scan(&stored))
	assert.Zero(t, stored, "an excluded address does not enter the inventory through an import")
}

// A registered network has at most one running discovery. An import while
// the server's own discovery of it runs is refused and stores nothing.
func TestImportReport_RefusedWhileADiscoveryOfTheNetworkRuns_Integration(t *testing.T) {
	database := connectIntegrationDB(t)
	ctx := context.Background()
	cidr, host := importNetwork(t, database)
	networkID := uuid.New()
	_, err := database.ExecContext(ctx,
		`INSERT INTO networks (id, name, cidr) VALUES ($1, $2, $3::cidr)`,
		networkID, "import-"+networkID.String(), cidr)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(), `DELETE FROM networks WHERE id = $1`, networkID)
	})
	repo := db.NewDiscoveryRepository(database)
	running, err := repo.CreateDiscoveryJob(ctx,
		db.CreateDiscoveryJobInput{Networks: []string{cidr}, Method: methodPing})
	require.NoError(t, err)
	require.NoError(t, repo.StartDiscoveryJob(ctx, running.ID))

	job, err := NewEngine(database).ImportReport(ctx, ImportInput{
		Network: cidr, Method: methodARP, Report: sweepXML(time.Now(), host(1)),
	})

	require.ErrorIs(t, err, db.ErrDiscoveryAlreadyRunning)
	assert.Nil(t, job)
	var stored int
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM hosts WHERE ip_address = $1`, host(1)).Scan(&stored))
	assert.Zero(t, stored)

	// Once that discovery has ended the import goes through, linked to the network.
	require.NoError(t, repo.StopDiscoveryJob(ctx, running.ID, "test"))
	job, err = NewEngine(database).ImportReport(ctx, ImportInput{
		Network: cidr, Method: methodARP, Report: sweepXML(time.Now(), host(1)),
	})
	require.NoError(t, err)
	require.NotNil(t, job.NetworkID)
	assert.Equal(t, networkID, *job.NetworkID)
}

// A registered network with discovery disabled takes no sweep, as it takes
// no discovery run by the server.
func TestImportReport_RefusesADisabledNetwork_Integration(t *testing.T) {
	database := connectIntegrationDB(t)
	ctx := context.Background()
	cidr, host := importNetwork(t, database)
	networkID := uuid.New()
	_, err := database.ExecContext(ctx,
		`INSERT INTO networks (id, name, cidr, is_active) VALUES ($1, $2, $3::cidr, false)`,
		networkID, "import-"+networkID.String(), cidr)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(), `DELETE FROM networks WHERE id = $1`, networkID)
	})

	job, err := NewEngine(database).ImportReport(ctx, ImportInput{
		Network: cidr, Method: methodARP, Report: sweepXML(time.Now(), host(1)),
	})

	require.ErrorIs(t, err, ErrNetworkDiscoveryDisabled)
	assert.Nil(t, job)
	var jobs int
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM discovery_jobs WHERE network = $1::cidr`, cidr).Scan(&jobs))
	assert.Zero(t, jobs)
}

// lastKnownBefore sets the hosts of cidr as last seen, observed and changed
// the given time ago.
func lastKnownBefore(t *testing.T, database *db.DB, cidr string, ago time.Duration) {
	t.Helper()
	at := time.Now().Add(-ago)
	_, err := database.ExecContext(context.Background(), `UPDATE hosts
		SET last_seen = $2, last_observed_at = $2, status_changed_at = $2 WHERE ip_address <<= $1::cidr`, cidr, at)
	require.NoError(t, err)
}

// A report is stored after its sweep. What the server learned of a host since
// the sweep began is newer than the sweep, and stays.
func TestImportReport_LeavesWhatTheServerLearnedSinceTheSweep_Integration(t *testing.T) {
	database := connectIntegrationDB(t)
	ctx := context.Background()
	repo := db.NewDiscoveryRepository(database)
	cidr, host := importNetwork(t, database)
	for _, n := range []int{1, 2, 3} {
		require.NoError(t, repo.InsertDiscoveredHost(ctx,
			&db.DiscoveredHost{IPAddress: host(n), Status: db.HostStatusUp, Method: methodARP}))
	}
	lastKnownBefore(t, database, cidr, time.Hour)
	sweepBegan := time.Now().Add(-10 * time.Minute)
	// Since the sweep began the server saw host 2, which the sweep missed, and
	// found host 3 gone, which the sweep saw.
	_, err := database.ExecContext(ctx, `UPDATE hosts SET last_seen = NOW() WHERE ip_address = $1`, host(2))
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `UPDATE hosts SET status = 'gone' WHERE ip_address = $1`, host(3))
	require.NoError(t, err)

	_, err = NewEngine(database).ImportReport(ctx, ImportInput{
		Network: cidr, Method: methodARP, Report: sweepXML(sweepBegan, host(1), host(3)),
	})

	require.NoError(t, err)
	status, _, _, _ := hostRow(t, database, host(2))
	assert.Equal(t, db.HostStatusUp, status, "seen since the sweep that missed it")
	status, _, _, _ = hostRow(t, database, host(3))
	assert.Equal(t, db.HostStatusGone, status, "found gone since the sweep that saw it")
	status, _, _, _ = hostRow(t, database, host(1))
	assert.Equal(t, db.HostStatusUp, status)
}

// A scan stored just before import can have probed a host before or after the
// remote sweep began. Only the latter protects a missed host from going gone.
func TestImportReport_MissedHostsWithDelayedScanResults(t *testing.T) {
	database := connectIntegrationDB(t)
	ctx := t.Context()
	cidr, host := importNetwork(t, database)
	discovery := db.NewDiscoveryRepository(database)
	for _, n := range []int{1, 2} {
		require.NoError(t, discovery.InsertDiscoveredHost(ctx,
			&db.DiscoveredHost{IPAddress: host(n), Status: db.HostStatusUp, Method: methodARP}))
	}
	lastKnownBefore(t, database, cidr, time.Hour)
	started := time.Now().Add(-10 * time.Minute).Truncate(time.Second)
	hosts := db.NewHostRepository(database)
	for n, at := range map[int]time.Time{1: started.Add(-time.Minute), 2: started.Add(time.Minute)} {
		_, err := hosts.UpsertForScan(ctx, db.IPAddr{IP: net.ParseIP(host(n))}, db.HostStatusUp, "", "", at)
		require.NoError(t, err)
	}

	_, err := NewEngine(database).ImportReport(ctx, ImportInput{
		Network: cidr, Method: methodARP, Report: sweepXML(started, host(3)),
	})
	require.NoError(t, err)
	status, _, _, _ := hostRow(t, database, host(1))
	assert.Equal(t, db.HostStatusGone, status, "only the storage was later")
	status, _, _, _ = hostRow(t, database, host(2))
	assert.Equal(t, db.HostStatusUp, status, "the host answered after the sweep began")
}

// A sweep without a recent start must leave no job or host behind.
func TestImportReport_RefusesAnOldSweepWithoutCreatingAJob_Integration(t *testing.T) {
	database := connectIntegrationDB(t)
	ctx := context.Background()
	cidr, host := importNetwork(t, database)

	old := sweepXML(time.Now().Add(-2*time.Hour), host(1))
	missing := bytes.Replace(sweepXML(time.Unix(0, 0), host(1)), []byte(` start="0"`), nil, 1)
	for _, report := range [][]byte{old, missing} {
		_, err := NewEngine(database).ImportReport(ctx, ImportInput{
			Network: cidr, Method: methodARP, Report: report,
		})
		require.Error(t, err)
		assert.True(t, errors.IsCode(err, errors.CodeValidation), "got %v", err)
	}
	var jobs, hosts int
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT (SELECT COUNT(*) FROM discovery_jobs WHERE network = $1::cidr),
			(SELECT COUNT(*) FROM hosts WHERE ip_address <<= $1::cidr)`, cidr).Scan(&jobs, &hosts))
	assert.Zero(t, jobs)
	assert.Zero(t, hosts)
}

// After an import this server does not reach out to the hosts: the hooks that
// enrich and scan new hosts, and walk the gateway's ARP table, do not run.
func TestImportReport_RunsNoHooks_Integration(t *testing.T) {
	database := connectIntegrationDB(t)
	ctx := context.Background()
	cidr, host := importNetwork(t, database)
	hooked := make(chan string, 8)
	SetPostDiscoveryHook(func(_ *db.DB, _ []net.IP) { hooked <- "new hosts" })
	SetSweepHook(func(swept string) {
		if swept == cidr {
			hooked <- "sweep"
		}
	})
	t.Cleanup(func() { SetPostDiscoveryHook(nil); SetSweepHook(nil) })

	_, err := NewEngine(database).ImportReport(ctx, ImportInput{
		Network: cidr, Method: methodARP, Report: sweepXML(time.Now(), host(1)),
	})

	require.NoError(t, err)
	status, _, _, _ := hostRow(t, database, host(1))
	require.Equal(t, db.HostStatusUp, status)
	select {
	case hook := <-hooked:
		t.Fatalf("the %s hook ran", hook)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestDiscoveryRecordsScannerInterfaceOnlyForLocalSweep(t *testing.T) {
	database := connectIntegrationDB(t)
	cidr, hostIP := importNetwork(t, database)
	ip := net.ParseIP(hostIP(1))
	_, network, err := net.ParseCIDR(cidr)
	require.NoError(t, err)
	mac, err := net.ParseMAC("bc:24:11:00:53:01")
	require.NoError(t, err)
	engine := NewEngine(database)
	lookups := 0
	engine.localInterfaces = func() []localiface.Interface {
		lookups++
		return []localiface.Interface{{Flags: net.FlagUp, MAC: mac, IPs: []net.IP{ip}}}
	}
	runID := uuid.New()
	sweep := sweep{started: time.Now(), remote: true, hosts: []Result{{
		IPAddress: ip, Method: methodPing, Status: db.HostStatusUp,
	}}}
	_, err = engine.recordResults(t.Context(), *network, methodPing, sweep, runID)
	require.NoError(t, err)
	assert.Zero(t, lookups)
	_, _, storedMAC, _ := hostRow(t, database, ip.String())
	assert.False(t, storedMAC.Valid)

	sweep.remote = false
	// A DNS sweep still has direct evidence for an assigned interface address.
	sweep.hosts[0].Method = methodDNS
	sweep.started = time.Now().Truncate(time.Microsecond)
	sweep.scannerMACs = localiface.MACs(engine.localInterfaces)
	_, err = engine.recordResults(t.Context(), *network, methodDNS, sweep, runID)
	require.NoError(t, err)
	assert.Equal(t, 2, lookups)
	_, _, storedMAC, _ = hostRow(t, database, ip.String())
	assert.Equal(t, mac.String(), storedMAC.String)
	repo := db.NewHostRepository(database)
	host, err := repo.GetByIP(t.Context(), db.IPAddr{IP: ip})
	require.NoError(t, err)
	checkAdapterVendor(t, repo, host.ID, "Proxmox Server Solutions GmbH", sweep.started)
	require.NotNil(t, host.DeviceType)
	assert.Equal(t, string(devicetype.VirtualMachine), *host.DeviceType)
}
