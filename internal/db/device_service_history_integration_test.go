//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

const (
	serviceHistoryThirdIP = "198.51.100.12"
	serviceHistoryAgent   = "Office"
)

// serviceHistoryFixture seeds scan jobs, sightings and port results directly,
// so each test controls the recorded device, time and observer of every row.
type serviceHistoryFixture struct {
	*discoveryInventoryFixture
	repo *DeviceRepository
	base time.Time
}

func newServiceHistoryFixture(t *testing.T) *serviceHistoryFixture {
	t.Helper()
	f := newDiscoveryInventoryFixture(t)
	return &serviceHistoryFixture{
		discoveryInventoryFixture: f,
		repo:                      NewDeviceRepository(f.database),
		base:                      time.Date(2026, time.March, 2, 9, 0, 0, 0, time.UTC),
	}
}

func (f *serviceHistoryFixture) device(t *testing.T, name string) uuid.UUID {
	t.Helper()
	return inventoryExec(t, f.database, "INSERT INTO devices(name) VALUES ($1) RETURNING id", name)
}

func (f *serviceHistoryFixture) host(t *testing.T, ip string, device *uuid.UUID) uuid.UUID {
	t.Helper()
	return inventoryExec(t, f.database,
		"INSERT INTO hosts(ip_address,device_id) VALUES ($1,$2) RETURNING id", ip, device)
}

func (f *serviceHistoryFixture) job(t *testing.T) uuid.UUID {
	t.Helper()
	return inventoryExec(t, f.database, `INSERT INTO scan_jobs (status,started_at,completed_at)
		VALUES ('completed',now(),now()) RETURNING id`)
}

// at returns a fixed time, offset in minutes from the fixture base.
func (f *serviceHistoryFixture) at(minutes int) time.Time {
	return f.base.Add(time.Duration(minutes) * time.Minute)
}

// sight records a server scan sighting with the device known at the time.
func (f *serviceHistoryFixture) sight(t *testing.T, host uuid.UUID, ip string, device *uuid.UUID,
	run uuid.UUID, at time.Time) {
	t.Helper()
	f.exec(t, `INSERT INTO host_observations (host_id,observed_ip,device_id_at_observation,
		observation_kind,run_id,observer_kind,observer_id,observer_name,observed_at)
		VALUES ($1,$2,$3,'scan',$4,`+serverObserverSQL+`,$5)`, host, ip, device, run, at)
}

// sightAs records a sighting of another kind or by an agent.
func (f *serviceHistoryFixture) sightAs(t *testing.T, kind, observerKind, observerName string,
	host uuid.UUID, ip string, device *uuid.UUID, run uuid.UUID, at time.Time) {
	t.Helper()
	f.exec(t, `INSERT INTO host_observations (host_id,observed_ip,device_id_at_observation,
		observation_kind,run_id,observer_kind,observer_id,observer_name,observed_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		host, ip, device, kind, run, observerKind, uuid.New(), observerName, at)
}

// servicePort is one port_scans row. A nil protocol is stored as SQL NULL.
type servicePort struct {
	port                             int
	state                            string
	protocol, name, product, version *string
}

func open(port int, protocol string, name, product, version *string) servicePort {
	return servicePort{port: port, protocol: &protocol, state: "open", name: name, product: product, version: version}
}

func (f *serviceHistoryFixture) ports(t *testing.T, job, host uuid.UUID, ports ...servicePort) {
	t.Helper()
	for _, p := range ports {
		f.exec(t, `INSERT INTO port_scans (job_id,host_id,port,protocol,state,
			service_name,service_product,service_version) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
			job, host, p.port, p.protocol, p.state, p.name, p.product, p.version)
	}
}

// page reads one page and normalizes times so whole records compare.
func (f *serviceHistoryFixture) page(
	t *testing.T, device uuid.UUID, offset, limit int,
) (rows []DeviceServiceRecord, total int64) {
	t.Helper()
	rows, total, err := f.repo.GetDeviceServiceHistory(f.ctx, device, offset, limit)
	require.NoError(t, err)
	require.NotNil(t, rows, "an empty page must encode as [] rather than null")
	for i := range rows {
		rows[i].ObservedAt = rows[i].ObservedAt.UTC()
	}
	return rows, total
}

func (f *serviceHistoryFixture) all(t *testing.T, device uuid.UUID) []DeviceServiceRecord {
	t.Helper()
	rows, total := f.page(t, device, 0, 100)
	assert.EqualValues(t, len(rows), total)
	return rows
}

// ordered returns two IDs in the order PostgreSQL sorts UUIDs.
func ordered(a, b uuid.UUID) (first, second uuid.UUID) {
	if a.String() > b.String() {
		return b, a
	}
	return a, b
}

func serverRecord(device, host, run uuid.UUID, ip string, at time.Time, p servicePort) DeviceServiceRecord {
	return DeviceServiceRecord{
		RecordedDeviceID: device, HostID: host, RunID: run, ObservedIP: ip,
		ObserverName: serverObserverName, ObserverKind: "server", ObservedAt: at,
		Port: p.port, Protocol: p.protocol,
		ServiceName: p.name, ServiceProduct: p.product, ServiceVersion: p.version,
	}
}

func TestDeviceServiceHistoryUnknownDevice(t *testing.T) {
	f := newServiceHistoryFixture(t)
	rows, total, err := f.repo.GetDeviceServiceHistory(f.ctx, uuid.New(), 0, 10)
	require.Error(t, err)
	assert.True(t, apierrors.IsNotFound(err), "got %v", err)
	assert.Nil(t, rows)
	assert.Zero(t, total)

	// A known device with no sightings is an empty history, not missing.
	rows, total = f.page(t, f.device(t, "Idle"), 0, 10)
	assert.Equal(t, []DeviceServiceRecord{}, rows)
	assert.Zero(t, total)
}

func TestDeviceServiceHistoryAcrossAddresses(t *testing.T) {
	f := newServiceHistoryFixture(t)
	laptop := f.device(t, "Laptop")
	printer := f.device(t, "Printer")
	wired := f.host(t, discoveryInventoryIP, &laptop)
	wifi := f.host(t, discoveryInventoryNewIP, &laptop)
	other := f.host(t, serviceHistoryThirdIP, &printer)

	ssh := open(22, "tcp", strPtr("ssh"), strPtr("OpenSSH"), strPtr("9.6"))
	dnsTCP := open(53, "tcp", strPtr("domain"), nil, nil)
	dnsUDP := open(53, "udp", strPtr("domain"), nil, nil)
	unnamed := open(443, "tcp", nil, nil, nil)
	ipp := open(631, "tcp", strPtr("ipp"), strPtr("CUPS"), nil)
	closed := servicePort{port: 80, protocol: strPtr("tcp"), state: "closed", name: strPtr("http")}
	filtered := servicePort{port: 8080, protocol: strPtr("tcp"), state: "filtered", name: strPtr("http-proxy")}
	unknown := servicePort{port: 8443, protocol: strPtr("tcp"), state: "unknown"}
	// Legacy rows can lack a protocol; they sort after named protocols on the same port.
	dnsNull := servicePort{port: 53, state: "open", name: strPtr("domain")}

	// Before identification: the sighting recorded no device, so its ports
	// stay out of the device history even though the host is linked now.
	before := f.job(t)
	f.sight(t, wired, discoveryInventoryIP, nil, before, f.at(0))
	f.ports(t, before, wired, ssh)

	// One job sees both addresses of the laptop and the printer.
	first := f.job(t)
	f.sight(t, wired, discoveryInventoryIP, &laptop, first, f.at(10))
	f.sight(t, wifi, discoveryInventoryNewIP, &laptop, first, f.at(10))
	f.sight(t, other, serviceHistoryThirdIP, &printer, first, f.at(10))
	f.ports(t, first, wired, ssh, closed, filtered, unknown)
	f.ports(t, first, wifi, unnamed, dnsNull, dnsUDP, dnsTCP)
	f.ports(t, first, other, ipp)

	// A later agent scan sees only the wired address. A discovery sighting with
	// the same run ID must not duplicate its ports.
	second := f.job(t)
	f.sightAs(t, "scan", "agent", serviceHistoryAgent, wired, discoveryInventoryIP, &laptop, second, f.at(20))
	f.sightAs(t, "discovery", "server", serverObserverName, wired, discoveryInventoryIP, &laptop, second, f.at(20))
	f.ports(t, second, wired, ssh)
	// Ports from a job without a sighting of that host are not attributed.
	f.ports(t, second, wifi, unnamed)
	// Ports from a host scanned only in another job are not joined across jobs.
	f.ports(t, second, other, ipp)

	agentSSH := serverRecord(laptop, wired, second, discoveryInventoryIP, f.at(20), ssh)
	agentSSH.ObserverKind, agentSSH.ObserverName = "agent", serviceHistoryAgent
	lo, hi := ordered(wired, wifi)
	ip := map[uuid.UUID]string{wired: discoveryInventoryIP, wifi: discoveryInventoryNewIP}
	byHost := map[uuid.UUID][]servicePort{wired: {ssh}, wifi: {dnsTCP, dnsUDP, dnsNull, unnamed}}
	want := []DeviceServiceRecord{agentSSH}
	for _, h := range []uuid.UUID{lo, hi} {
		for _, p := range byHost[h] {
			want = append(want, serverRecord(laptop, h, first, ip[h], f.at(10), p))
		}
	}
	assert.Equal(t, want, f.all(t, laptop))
	assert.Equal(t, []DeviceServiceRecord{
		serverRecord(printer, other, first, serviceHistoryThirdIP, f.at(10), ipp),
	}, f.all(t, printer))
}

func TestDeviceServiceHistoryOwnershipChanges(t *testing.T) {
	f := newServiceHistoryFixture(t)
	laptop := f.device(t, "Laptop")
	printer := f.device(t, "Printer")
	ssh := open(22, "tcp", strPtr("ssh"), strPtr("OpenSSH"), strPtr("9.6"))
	ipp := open(631, "tcp", strPtr("ipp"), strPtr("CUPS"), strPtr("2.4"))

	// The laptop leaves its former address, which a printer receives later.
	former := f.host(t, discoveryInventoryIP, &laptop)
	old := f.job(t)
	f.sight(t, former, discoveryInventoryIP, &laptop, old, f.at(0))
	f.ports(t, old, former, ssh)
	original := f.all(t, laptop)
	require.Len(t, original, 1)

	// Relinking the host keeps the report with the device recorded then.
	f.exec(t, "UPDATE hosts SET device_id=$1 WHERE id=$2", printer, former)
	assert.Equal(t, original, f.all(t, laptop))
	assert.Empty(t, f.all(t, printer))

	// Retire the address record and let the printer occupy the same IP.
	f.exec(t, "UPDATE hosts SET device_id=NULL, retired_at=clock_timestamp() WHERE id=$1", former)
	next := f.host(t, discoveryInventoryIP, &printer)
	reuse := f.job(t)
	f.sight(t, next, discoveryInventoryIP, &printer, reuse, f.at(30))
	f.ports(t, reuse, next, ipp)

	// The laptop moved to a new address; its old services stay attributed.
	moved := f.host(t, discoveryInventoryNewIP, &laptop)
	f.sight(t, moved, discoveryInventoryNewIP, &laptop, reuse, f.at(30))
	f.ports(t, reuse, moved, ssh)

	assert.Equal(t, []DeviceServiceRecord{
		serverRecord(laptop, moved, reuse, discoveryInventoryNewIP, f.at(30), ssh),
		serverRecord(laptop, former, old, discoveryInventoryIP, f.at(0), ssh),
	}, f.all(t, laptop))
	assert.Equal(t, []DeviceServiceRecord{
		serverRecord(printer, next, reuse, discoveryInventoryIP, f.at(30), ipp),
	}, f.all(t, printer))
}

func TestDeviceServiceHistoryPages(t *testing.T) {
	f := newServiceHistoryFixture(t)
	laptop := f.device(t, "Laptop")
	host := f.host(t, discoveryInventoryIP, &laptop)
	http := open(80, "tcp", strPtr("http"), nil, nil)
	ssh := open(22, "tcp", strPtr("ssh"), nil, nil)

	// Two runs share an observation time; the larger run ID sorts first.
	jobA, jobB := f.job(t), f.job(t)
	for _, run := range []uuid.UUID{jobA, jobB} {
		f.sight(t, host, discoveryInventoryIP, &laptop, run, f.at(10))
		f.ports(t, run, host, http, ssh)
	}
	older := f.job(t)
	f.sight(t, host, discoveryInventoryIP, &laptop, older, f.at(0))
	f.ports(t, older, host, ssh)

	low, high := ordered(jobA, jobB)
	want := []DeviceServiceRecord{
		serverRecord(laptop, host, high, discoveryInventoryIP, f.at(10), ssh),
		serverRecord(laptop, host, high, discoveryInventoryIP, f.at(10), http),
		serverRecord(laptop, host, low, discoveryInventoryIP, f.at(10), ssh),
		serverRecord(laptop, host, low, discoveryInventoryIP, f.at(10), http),
		serverRecord(laptop, host, older, discoveryInventoryIP, f.at(0), ssh),
	}
	assert.Equal(t, want, f.all(t, laptop))

	for _, tc := range []struct {
		name          string
		offset, limit int
		want          []DeviceServiceRecord
	}{
		{"first", 0, 2, want[:2]},
		{"middle", 2, 2, want[2:4]},
		{"last partial", 4, 2, want[4:]},
		{"past end", 5, 2, []DeviceServiceRecord{}},
		{"far past end", 50, 2, []DeviceServiceRecord{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows, total := f.page(t, laptop, tc.offset, tc.limit)
			assert.EqualValues(t, len(want), total, "total counts every service row, not the page")
			assert.Equal(t, tc.want, rows)
		})
	}
}

func TestDeviceServiceHistoryDeletions(t *testing.T) {
	f := newServiceHistoryFixture(t)
	laptop := f.device(t, "Laptop")
	wired := f.host(t, discoveryInventoryIP, &laptop)
	wifi := f.host(t, discoveryInventoryNewIP, &laptop)
	ssh := open(22, "tcp", strPtr("ssh"), nil, nil)
	http := open(80, "tcp", strPtr("http"), nil, nil)

	kept, pruned := f.job(t), f.job(t)
	f.sight(t, wired, discoveryInventoryIP, &laptop, kept, f.at(0))
	f.ports(t, kept, wired, ssh)
	f.sight(t, wired, discoveryInventoryIP, &laptop, pruned, f.at(10))
	f.ports(t, pruned, wired, http)
	f.sight(t, wifi, discoveryInventoryNewIP, &laptop, kept, f.at(0))
	f.ports(t, kept, wifi, http)
	require.Len(t, f.all(t, laptop), 3)

	// Pruning a scan job removes its port results; the sighting alone lists nothing.
	f.exec(t, "DELETE FROM scan_jobs WHERE id=$1", pruned)
	rows := f.all(t, laptop)
	require.Len(t, rows, 2)
	for _, row := range rows {
		assert.Equal(t, kept, row.RunID)
	}

	// Deleting an address record removes its sightings and port results.
	f.exec(t, "DELETE FROM hosts WHERE id=$1", wifi)
	assert.Equal(t, []DeviceServiceRecord{
		serverRecord(laptop, wired, kept, discoveryInventoryIP, f.at(0), ssh),
	}, f.all(t, laptop))

	// Removing a port result leaves the sighting with nothing to list.
	f.exec(t, "DELETE FROM port_scans WHERE job_id=$1 AND host_id=$2", kept, wired)
	assert.Empty(t, f.all(t, laptop))

	// Deleting the device makes it unknown, although snapshots keep its ID.
	f.ports(t, kept, wired, ssh)
	require.Len(t, f.all(t, laptop), 1)
	f.exec(t, "DELETE FROM devices WHERE id=$1", laptop)
	_, _, err := f.repo.GetDeviceServiceHistory(f.ctx, laptop, 0, 10)
	assert.True(t, apierrors.IsNotFound(err), "got %v", err)
}
