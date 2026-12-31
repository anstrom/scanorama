//go:build integration

package db

import (
	"fmt"
	"math/rand/v2"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// store stores the ports of a scan that ended two days ago, so it can be purged.
func (f *retentionFixture) store(id uuid.UUID, ip string, read EvidenceRead, scans ...PortScan) bool {
	f.t.Helper()
	job := f.job("completed", 2*day, "")
	batch := make([]*PortScan, len(scans))
	for i := range scans {
		batch[i] = &scans[i]
		batch[i].JobID, batch[i].Protocol = job, ProtocolTCP
	}
	held, err := NewPortScanRepository(f.db).CreateBatch(f.ctx, id, ip, read, batch)
	require.NoError(f.t, err)
	return held
}

func product(port int, name string) PortScan {
	service := "http"
	return PortScan{Port: port, State: PortStateOpen, ServiceName: &service, ServiceProduct: &name}
}

// services are the open ports of the inventory, each with its service and product.
func (f *retentionFixture) services() []string {
	f.t.Helper()
	groups, _, err := NewServiceInventoryRepository(f.db).ListServices(f.ctx, &ServiceListFilters{}, 0, 100)
	require.NoError(f.t, err)
	out := make([]string, 0, len(groups))
	for i := range groups {
		for _, port := range groups[i].Ports {
			out = append(out, port+" "+groups[i].Service+" "+groups[i].Product)
		}
	}
	slices.Sort(out)
	return out
}

// openEverywhere compares the inventory and host views and checks live coverage separately.
func (f *retentionFixture) openEverywhere(id uuid.UUID) []int {
	f.t.Helper()
	hosts := NewHostRepository(f.db)
	groups, _, err := NewServiceInventoryRepository(f.db).ListServiceHosts(
		f.ctx, &ServiceHostFilters{Service: "unknown"}, 0, 100)
	require.NoError(f.t, err)
	open := make([]int, 0, len(groups))
	for i := range groups {
		open = append(open, groups[i].Port)
	}
	slices.Sort(open)

	host, err := hosts.GetHost(f.ctx, id)
	require.NoError(f.t, err)
	detail := make([]int, 0, len(host.Ports))
	for _, p := range host.Ports {
		if p.State == PortStateOpen {
			detail = append(detail, p.Port)
		}
	}
	assert.Equal(f.t, open, detail, "host details")
	list, _, err := hosts.ListHosts(f.ctx, &HostFilters{}, 0, 10)
	require.NoError(f.t, err)
	require.Len(f.t, list, 1)
	assert.Equal(f.t, len(open), list[0].OpenPorts, "host list")
	assert.Equal(f.t, len(host.Ports), list[0].ObservedPorts, "host list")
	details, err := hosts.HostCoverageDetails(f.ctx, []uuid.UUID{id})
	require.NoError(f.t, err)
	live := f.count("SELECT COUNT(*) FROM current_ports WHERE host_id=$1 AND state='open'", id)
	assert.Equal(f.t, live, details[0].OpenPorts, "coverage details")
	coverage, err := hosts.HostCoverage(f.ctx, nil)
	require.NoError(f.t, err)
	assert.Equal(f.t, live > 0, coverage.WithOpenPorts == 1, "coverage")
	return open
}

// The inventory lists the ports that are open now (current_ports), in whatever order
// the results were stored, and also when their scans are gone.
func TestServiceInventoryAgreesWithTheCurrentState(t *testing.T) {
	now := time.Now().Truncate(time.Microsecond)
	at := func(minutes int) time.Time { return now.Add(time.Duration(minutes-600) * time.Minute) }
	type report struct {
		at    int
		ports map[int]string
	}
	for i, tc := range []struct {
		name    string
		reports []report
		open    []int
	}{
		{"an intermediate report", []report{
			{1, map[int]string{80: "open"}}, {2, map[int]string{443: "closed"}},
			{9, map[int]string{22: "closed"}}, {5, map[int]string{80: "closed", 443: "open"}},
		}, []int{443}},
		{"closed, and open at the same time", []report{
			{1, map[int]string{80: "closed"}}, {1, map[int]string{80: "open"}},
		}, []int{}},
		{"open, and closed at the same time", []report{
			{1, map[int]string{80: "open", 81: "open", 82: "open"}},
			{1, map[int]string{80: "closed", 81: "closed", 82: "closed"}},
		}, []int{}},
		{"filtered since", []report{{5, map[int]string{80: "filtered"}}, {1, map[int]string{80: "open"}}}, []int{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMigratedRetentionFixture(t)
			ip := fmt.Sprintf("192.0.2.%d", 110+i)
			id := f.host(ip)
			for _, r := range tc.reports {
				var scans []PortScan
				for port, state := range r.ports {
					scans = append(scans, PortScan{Port: port, State: state})
				}
				require.True(t, f.store(id, ip, f.read(at(r.at)), scans...))
			}
			assert.Equal(t, tc.open, f.openEverywhere(id))
			// A new period has no state yet, so the history has to tell the same.
			f.reclaim(id)
			assert.Equal(t, tc.open, f.openEverywhere(id), "in a new period")
			f.purge(RetentionLimits{MaxAgeDays: 1})
			require.Zero(t, f.count(`SELECT count(*) FROM port_scans`))
			assert.Equal(t, tc.open, f.openEverywhere(id), "after the purge")
		})
	}
}

// TestCurrentStateOfRandomHistory stores random results in random order, purges some
// and compares every view with the state seen last.
func TestCurrentStateOfRandomHistory(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.120"
	id := f.host(ip)
	now := time.Now().Truncate(time.Microsecond).Add(-time.Hour)
	rng := rand.New(rand.NewPCG(2156, 103))
	type seen struct {
		at    int
		state string
	}
	rank := map[string]int{"filtered": 1, "open": 2, "closed": 3}
	last := map[int]seen{}
	for round := range 60 {
		at := rng.IntN(20) // equal times are common
		var scans []PortScan
		for port := 1; port <= 6; port++ {
			if rng.IntN(2) == 0 {
				continue
			}
			state := []string{"open", "open", "closed", "filtered"}[rng.IntN(4)]
			scans = append(scans, PortScan{Port: port, State: state})
			if old, ok := last[port]; !ok || at > old.at || at == old.at && rank[state] > rank[old.state] {
				last[port] = seen{at, state}
			}
		}
		require.True(t, f.store(id, ip, f.read(now.Add(time.Duration(at)*time.Second)), scans...))
		if round%7 == 0 {
			f.purge(RetentionLimits{MaxScansPerHost: 1 + rng.IntN(4)})
		}
		want := []int{}
		for port, s := range last {
			if s.state == "open" {
				want = append(want, port)
			}
		}
		slices.Sort(want)
		require.Equal(t, want, f.openEverywhere(id), "round %d", round)
	}
}

// Deleting a scan changes the history, not what the scan found.
func TestDeletedScanLeavesTheCurrentState(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.121"
	id := f.host(ip)
	now := time.Now()
	f.store(id, ip, f.read(now.Add(-2*time.Hour)), product(80, "Old"))
	f.store(id, ip, f.read(now.Add(-time.Hour)), PortScan{Port: 80, State: "closed"}, product(443, "New"))
	require.Equal(t, []string{"443/tcp http New"}, f.services())
	f.exec(`DELETE FROM scan_jobs WHERE id = (SELECT job_id FROM port_scans WHERE port = 443)`)
	assert.Equal(t, []string{"443/tcp unknown "}, f.services())
	assert.Equal(t, []int{443}, f.openEverywhere(id))

	// The record that is left can be of an earlier period of the address.
	f.reclaim(id)
	f.store(id, ip, f.read(time.Now()), PortScan{Port: 80, State: "open"})
	f.exec(`DELETE FROM scan_jobs WHERE id = (SELECT job_id FROM port_scans ORDER BY scanned_at DESC LIMIT 1)`)
	require.Equal(t, 1, f.count(`SELECT count(*) FROM port_scans WHERE port = 80 AND service_product = 'Old'`))
	assert.Equal(t, []string{"80/tcp unknown "}, f.services())
}

// assertServiceViews keeps the historical inventory behavior and live
// coverage assertions separate. The missing-service filter follows coverage.
func (f *retentionFixture) assertServiceViews(id uuid.UUID, inventoryKnown, live, coverageKnown bool) {
	f.t.Helper()
	hosts := NewHostRepository(f.db)
	services := f.services()
	require.Len(f.t, services, 1, "the port stays listed in the service inventory")
	if inventoryKnown {
		assert.Equal(f.t, "8080/tcp http Example", services[0])
	} else {
		assert.Equal(f.t, "8080/tcp unknown ", services[0])
	}
	details, err := hosts.HostCoverageDetails(f.ctx, []uuid.UUID{id})
	require.NoError(f.t, err)
	require.Len(f.t, details, 1)
	assert.Equal(f.t, live, details[0].OpenPorts == 1, "coverage details")
	assert.Equal(f.t, coverageKnown, details[0].IdentifiedPorts == 1, "coverage identification")
	assert.Zero(f.t, details[0].GuessedPorts)
	coverage, err := hosts.HostCoverage(f.ctx, nil)
	require.NoError(f.t, err)
	assert.Equal(f.t, live && !coverageKnown, coverage.MissingServices == 1, "coverage")
	_, missing, err := hosts.ListHosts(f.ctx, &HostFilters{
		Expr: &FilterExpr{Field: "missing", Cmp: "is", Value: MissingServices}}, 0, 1)
	require.NoError(f.t, err)
	assert.Equal(f.t, live && !coverageKnown, missing == 1, "the filter")
}

func TestServiceViewsShareTheirCondition(t *testing.T) {
	const mac, otherMAC = "02:00:00:00:00:0a", "02:00:00:00:00:0b"
	ago := func(d time.Duration) time.Time { return time.Now().Add(-d).Truncate(time.Microsecond) }
	const month = 30 * 24 * time.Hour
	scan := func(f *retentionFixture, id uuid.UUID, ip string, at time.Time) {
		f.store(id, ip, f.read(at), product(8080, "Example"))
	}
	banner := func(f *retentionFixture, id uuid.UUID, ip string, at time.Time) {
		f.store(id, ip, f.read(at), PortScan{Port: 8080, State: "open"})
		b := plainBanner(id, 8080, "http")
		b.Version, b.Read = strPtr("Example"), f.read(at)
		requireHeld(f.t)(NewBannerRepository(f.db).UpsertPortBanner(f.ctx, ip, b))
	}
	i := 0
	for source, observe := range map[string]func(*retentionFixture, uuid.UUID, string, time.Time){
		"scan": scan, "banner": banner,
	} {
		for _, tc := range []struct {
			name       string
			age        time.Duration
			event      func(f *retentionFixture, id uuid.UUID)
			known      bool
			historical bool
		}{
			{name: "current", known: true},
			{name: "over 30 days old", age: month + time.Hour, known: source == "scan"},
			{name: "a pending MAC conflict", historical: true, event: func(f *retentionFixture, id uuid.UUID) {
				f.exec(`INSERT INTO host_mac_conflicts(host_id,reported_mac) VALUES($1,$2)`, id, otherMAC)
			}},
			{name: "a floating address in conflict", known: true, event: func(f *retentionFixture, id uuid.UUID) {
				f.exec(`UPDATE hosts SET is_vip = true, mac_address = $2 WHERE id = $1`, id, otherMAC)
				f.exec(`INSERT INTO host_mac_conflicts(host_id,reported_mac) VALUES($1,$2)`, id, mac)
			}},
			{name: "another device", historical: true, event: func(f *retentionFixture, id uuid.UUID) {
				f.exec(`UPDATE hosts SET mac_address = $2 WHERE id = $1`, id, otherMAC)
			}},
			{name: "the address changed hands", historical: true, event: func(f *retentionFixture, id uuid.UUID) {
				f.reclaim(id)
			}},
			{name: "vacated", historical: true, event: func(f *retentionFixture, id uuid.UUID) {
				f.exec(`UPDATE hosts SET ip_vacated = true WHERE id = $1`, id)
			}},
			{name: "closed and open again", event: func(f *retentionFixture, id uuid.UUID) {
				f.exec(`UPDATE address_ports SET closed_at = observed_at`)
			}},
		} {
			i++
			ip := fmt.Sprintf("192.0.2.%d", 130+i)
			t.Run(source+"/"+tc.name, func(t *testing.T) {
				f := newMigratedRetentionFixture(t)
				id := f.host(ip)
				f.exec(`UPDATE hosts SET mac_address = $2 WHERE id = $1`, id, mac)
				observe(f, id, ip, ago(time.Hour+tc.age))
				if tc.event != nil {
					tc.event(f, id)
				}
				coverageKnown := tc.known && tc.age == 0
				f.assertServiceViews(id, tc.known, !tc.historical, coverageKnown)
				f.purge(RetentionLimits{MaxAgeDays: 1})
				f.assertServiceViews(id, tc.known, !tc.historical, coverageKnown)
			})
		}
	}
}

// SNMP names the service of its port as long as the answer counts.
func TestSNMPAnswerIdentifiesItsPort(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.150"
	id := f.host(ip)
	now := time.Now()
	f.exec(`INSERT INTO port_scans(job_id,host_id,port,protocol,state,origin,scanned_at)
		VALUES($1,$2,161,'udp','open',`+
		`(SELECT ROW(ip_address, mac_address, $3::timestamptz, address_period(ip_address))::evidence_origin
		FROM hosts WHERE id=$2), $3)`, f.job("completed", 0, ""), id, now.Add(-time.Hour))
	identified := func(open int) int {
		t.Helper()
		details, err := NewHostRepository(f.db).HostCoverageDetails(f.ctx, []uuid.UUID{id})
		require.NoError(t, err)
		require.Equal(t, open, details[0].OpenPorts)
		return details[0].IdentifiedPorts
	}
	assert.Zero(t, identified(1))
	f.snmp(id, ip, now.Add(-time.Minute))
	assert.Equal(t, 1, identified(1))
	assert.Equal(t, []string{"161/udp snmp "}, f.services())
	f.reclaim(id)
	assert.Zero(t, identified(0))
	assert.Equal(t, []string{"161/udp unknown "}, f.services())
}

// A closure that a scan only summarized has to be stored for a port that nothing but
// an SNMP answer is known of.
func TestSNMPAnswerMakesItsPortKnown(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.151"
	id := f.host(ip)
	known := func() []KnownPort {
		t.Helper()
		ports, err := NewPortScanRepository(f.db).KnownPorts(f.ctx, id)
		require.NoError(t, err)
		return ports
	}
	now := time.Now()
	f.snmp(id, ip, now.Add(-time.Hour))
	assert.Equal(t, []KnownPort{{Port: 161, Protocol: ProtocolUDP}}, known())
	requireHeld(t)(NewPortScanRepository(f.db).CreateBatch(f.ctx, id, ip, f.read(now), []*PortScan{
		{JobID: f.job("completed", 0, ""), Port: 161, Protocol: ProtocolUDP, State: PortStateClosed}}))
	assert.Len(t, known(), 1, "a later closure can end a late answer")
	f.reclaim(id)
	assert.Empty(t, known())
}

// Interfaces that could not be read are those of the last answer, if the same device
// gave it.
func TestSNMPInterfacesStayWithTheirDevice(t *testing.T) {
	const mac, otherMAC = "02:00:00:00:00:0a", "02:00:00:00:00:0b"
	for i, tc := range []struct {
		name  string
		event func(f *retentionFixture, id uuid.UUID)
		kept  bool
	}{
		{name: "the same device", kept: true},
		{name: "another device", event: func(f *retentionFixture, id uuid.UUID) {
			f.exec(`UPDATE hosts SET mac_address = $2 WHERE id = $1`, id, otherMAC)
		}},
		{name: "the address changed hands", event: func(f *retentionFixture, id uuid.UUID) { f.reclaim(id) }},
		{name: "another node of a floating address", event: func(f *retentionFixture, id uuid.UUID) {
			f.exec(`UPDATE hosts SET is_vip = true, mac_address = $2 WHERE id = $1`, id, otherMAC)
		}},
		{name: "an answer of unknown origin", event: func(f *retentionFixture, id uuid.UUID) {
			f.exec(`UPDATE host_snmp_data SET origin = NULL WHERE host_id = $1`, id)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMigratedRetentionFixture(t)
			ip := fmt.Sprintf("192.0.2.%d", 160+i)
			id := f.host(ip)
			f.exec(`UPDATE hosts SET mac_address = $2 WHERE id = $1`, id, mac)
			repo, name := NewSNMPRepository(f.db), "device"
			store := func(interfaces JSONB) {
				t.Helper()
				requireHeld(t)(repo.UpsertSNMPData(f.ctx, ip,
					&HostSNMPData{HostID: id, SysName: &name, Interfaces: interfaces, Read: f.read(time.Now())}))
			}
			store(JSONB(`[{"name":"eth0"}]`))
			if tc.event != nil {
				tc.event(f, id)
			}
			store(nil)
			data, err := repo.GetSNMPData(f.ctx, id)
			require.NoError(t, err)
			want := `[]`
			if tc.kept {
				want = `[{"name":"eth0"}]`
			}
			assert.JSONEq(t, want, string(data.Interfaces))
		})
	}
}

// Storing the results of a job again changes nothing, and a corrected one replaces them.
func TestReplayedResultsAreStoredOnce(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.152"
	id, job := f.host(ip), f.job("completed", 0, "")
	read := f.read(time.Now().Add(-time.Hour))
	store := func(name string) {
		t.Helper()
		scan := product(80, name)
		scan.JobID, scan.Protocol = job, ProtocolTCP
		requireHeld(t)(NewPortScanRepository(f.db).CreateBatch(f.ctx, id, ip, read, []*PortScan{&scan}))
	}
	products := func() int {
		return f.count(`SELECT count(*) FROM identity_observations WHERE host_id=$1 AND source='port-scan'`, id)
	}
	row := func() (text string) {
		require.NoError(t, f.db.GetContext(f.ctx, &text, `SELECT to_jsonb(p)::text FROM port_scans p`))
		return text
	}
	store("Example")
	before := row()
	store("Example")
	assert.Equal(t, before, row())
	assert.Equal(t, 1, products())
	store("Corrected")
	assert.Equal(t, 2, products())
	assert.Equal(t, []string{"80/tcp http Corrected"}, f.services())
}

// An mDNS lookup that is stored late does not replace what a later one read.
func TestLateMDNSLookupKeepsTheDisplay(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.153"
	id, hosts := f.host(ip), NewHostRepository(f.db)
	now := time.Now()
	store := func(info MDNSInfo, at time.Time) {
		t.Helper()
		snapshot, err := hosts.MDNSSnapshot(f.ctx)
		require.NoError(t, err)
		info.Snapshot, info.ObservedAt = snapshot, at
		requireHeld(t)(hosts.UpdateMDNSInfo(f.ctx, id, IPAddr{IP: net.ParseIP(ip)}, info))
	}
	shown := func() []string {
		t.Helper()
		host, err := hosts.GetHost(f.ctx, id)
		require.NoError(t, err)
		out := make([]string, 0, 2)
		for _, value := range []*string{host.MDNSName, host.MDNSModel} {
			if value != nil {
				out = append(out, *value)
			}
		}
		return out
	}
	store(MDNSInfo{Name: "new.local", Model: "AppleTV14,1"}, now.Add(-time.Hour))
	store(MDNSInfo{Name: "old.local", Model: "AppleTV6,2"}, now.Add(-2*time.Hour))
	assert.Equal(t, []string{"new.local", "AppleTV14,1"}, shown())
	store(MDNSInfo{Name: "undated.local"}, time.Time{})
	assert.Equal(t, "new.local", shown()[0])
	store(MDNSInfo{Name: "newest.local"}, now)
	assert.Equal(t, []string{"newest.local", "AppleTV14,1"}, shown())

	// What another device said, whatever its time, holds nothing back.
	f.reclaim(id)
	store(MDNSInfo{Name: "next.local"}, now.Add(-time.Minute))
	assert.Equal(t, "next.local", shown()[0])
}
