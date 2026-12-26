//go:build integration

package db

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	dupSubnet = "203.0.113.0/24"
	dupIP1    = "203.0.113.51"
	dupIP2    = "203.0.113.52"
	dupIP3    = "203.0.113.53"
	dupMAC1   = "00:11:22:33:47:01"
	dupMAC2   = "00:11:22:33:47:02"
)

// duplicateFixture creates hosts for the duplicate tests. Its name is unique,
// so hosts other tests leave in the shared database never share it.
type duplicateFixture struct {
	t         *testing.T
	database  *DB
	hosts     *HostRepository
	discovery *DiscoveryRepository
	name      string
}

func newDuplicateFixture(t *testing.T) *duplicateFixture {
	t.Helper()
	database := connectTestDB(t)
	return &duplicateFixture{
		t: t, database: database,
		hosts: NewHostRepository(database), discovery: NewDiscoveryRepository(database),
		name: "device-" + uuid.NewString() + ".local",
	}
}

func (f *duplicateFixture) exec(query string, args ...any) {
	f.t.Helper()
	_, err := f.database.ExecContext(context.Background(), query, args...)
	require.NoError(f.t, err)
}

func (f *duplicateFixture) deleteAfterTest(id uuid.UUID) {
	f.t.Cleanup(func() {
		_, _ = f.database.ExecContext(context.Background(), "DELETE FROM hosts WHERE id = $1", id)
	})
}

// dupHost is a host as stored, seen from firstDays to lastDays ago.
type dupHost struct {
	ip, mac             string
	firstDays, lastDays int
	vacated             bool
}

// host stores h with the fixture's name as its mDNS name.
func (f *duplicateFixture) host(h dupHost) uuid.UUID {
	f.t.Helper()
	status := HostStatusUp
	if h.vacated {
		status = HostStatusGone
	}
	var id uuid.UUID
	require.NoError(f.t, f.database.QueryRowContext(context.Background(), `
		INSERT INTO hosts (ip_address, mac_address, status, ip_vacated, mdns_name, first_seen, last_seen)
		VALUES ($1, NULLIF($2, '')::macaddr, $3, $4, $5,
		        NOW() - $6 * INTERVAL '1 day', NOW() - $7 * INTERVAL '1 day')
		RETURNING id`, h.ip, h.mac, status, h.vacated, f.name, h.firstDays, h.lastDays).Scan(&id))
	f.deleteAfterTest(id)
	return id
}

// sight records an ARP sighting by discovery, as a sweep does.
func (f *duplicateFixture) sight(ip, mac string) SightingOutcome {
	f.t.Helper()
	outcome, err := f.discovery.RecordDiscoveredHost(context.Background(), &DiscoveredHost{
		IPAddress: ip, Status: HostStatusUp, Method: DiscoveryMethodARP, MACAddress: mac,
	}, dupSubnet, nil, true)
	require.NoError(f.t, err)
	return outcome
}

// discover records the first sighting of a device and names the new host.
func (f *duplicateFixture) discover(ip, mac string) uuid.UUID {
	f.t.Helper()
	require.True(f.t, f.sight(ip, mac).Created)
	host, err := f.hosts.GetByIP(context.Background(), IPAddr{IP: net.ParseIP(ip)})
	require.NoError(f.t, err)
	f.deleteAfterTest(host.ID)
	f.setName(host.ID)
	return host.ID
}

func (f *duplicateFixture) setName(id uuid.UUID) {
	f.t.Helper()
	f.exec(`UPDATE hosts SET mdns_name = $2 WHERE id = $1`, id, f.name)
}

func (f *duplicateFixture) shareCertificate(ids ...uuid.UUID) {
	f.t.Helper()
	for _, id := range ids {
		f.exec(`INSERT INTO certificates (host_id, port, subject_cn, issuer, not_before, not_after)
			VALUES ($1, 443, $2, 'Example CA', '2026-01-01Z', '2027-01-01Z')`, id, f.name)
	}
}

func (f *duplicateFixture) shareSSHKey(ids ...uuid.UUID) {
	f.t.Helper()
	sum := sha256.Sum256([]byte(f.name))
	key := "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
	for _, id := range ids {
		f.exec(`INSERT INTO port_banners (host_id, port, ssh_key_fingerprint) VALUES ($1, 22, $2)`, id, key)
	}
}

// startScan creates a scan job that has been running for the given minutes.
func (f *duplicateFixture) startScan(minutes int) uuid.UUID {
	f.t.Helper()
	id := uuid.New()
	f.exec(`INSERT INTO scan_jobs (id, status, started_at)
		VALUES ($1, 'running', NOW() - $2 * INTERVAL '1 minute')`, id, minutes)
	f.t.Cleanup(func() {
		_, _ = f.database.ExecContext(context.Background(), "DELETE FROM scan_jobs WHERE id = $1", id)
	})
	return id
}

// storeScan stores a host a scan found up and its open ports, as a scan does
// when it ends.
func (f *duplicateFixture) storeScan(jobID, hostID uuid.UUID, openPorts ...int) {
	f.t.Helper()
	ctx := context.Background()
	host, err := f.hosts.GetHost(ctx, hostID)
	require.NoError(f.t, err)
	if !host.IPVacated {
		_, err = f.hosts.UpsertForScan(ctx, host.IPAddress, HostStatusUp, "", "", time.Time{})
		require.NoError(f.t, err)
	}
	ports := make([]*PortScan, 0, len(openPorts))
	for _, port := range openPorts {
		ports = append(ports, &PortScan{JobID: jobID, HostID: hostID, Port: port, Protocol: "tcp", State: "open"})
	}
	require.NoError(f.t, NewPortScanRepository(f.database).CreateBatch(ctx, ports))
}

// storeTiming stores the time nmap spent on a host, which it does not report
// for every host.
func (f *duplicateFixture) storeTiming(jobID, hostID uuid.UUID) {
	f.t.Helper()
	require.NoError(f.t, NewScanJobRepository(f.database).RecordHostTiming(
		context.Background(), jobID, hostID, 1000, 100))
}

func (f *duplicateFixture) requireSeenAfter(id, firstSeenOf uuid.UUID) {
	f.t.Helper()
	host, err := f.hosts.GetHost(context.Background(), id)
	require.NoError(f.t, err)
	other, err := f.hosts.GetHost(context.Background(), firstSeenOf)
	require.NoError(f.t, err)
	require.True(f.t, host.LastSeen.After(other.FirstSeen), "storing a scan moves last_seen")
}

// duplicates returns the signal kinds of each host offered for id.
func (f *duplicateFixture) duplicates(id uuid.UUID) map[uuid.UUID][]string {
	f.t.Helper()
	matches, err := f.hosts.GetHostDuplicates(context.Background(), id)
	require.NoError(f.t, err)
	found := make(map[uuid.UUID][]string, len(matches))
	for _, m := range matches {
		kinds := make([]string, 0, len(m.Signals))
		for _, s := range m.Signals {
			kinds = append(kinds, s.Kind)
		}
		found[m.HostID] = kinds
	}
	return found
}

// assertPair checks the signals a and b are offered to each other with, and
// that both sides agree. No signals means the pair is not offered.
func (f *duplicateFixture) assertPair(a, b uuid.UUID, signals ...string) {
	f.t.Helper()
	assert.ElementsMatch(f.t, signals, f.duplicates(a)[b], "offered for the first host")
	assert.ElementsMatch(f.t, signals, f.duplicates(b)[a], "offered for the second host")
}

// #1947: a name that three or more hosts share, such as a factory default,
// says nothing about any two of them.
func TestHostDuplicates_NameSharedByThreeHosts(t *testing.T) {
	f := newDuplicateFixture(t)
	a := f.host(dupHost{ip: dupIP1, firstDays: 9})
	b := f.host(dupHost{ip: dupIP2, firstDays: 9})
	f.assertPair(a, b, "name")

	// The third host has the name in a PTR record, in another spelling.
	c := f.host(dupHost{ip: dupIP3, firstDays: 9})
	f.exec(`UPDATE hosts SET mdns_name = NULL WHERE id = $1`, c)
	f.exec(`INSERT INTO host_dns_records (host_id, record_type, value) VALUES ($1, 'PTR', upper($2) || '.')`, c, f.name)
	f.assertPair(a, b)
	f.assertPair(a, c)
	f.assertPair(b, c)

	// Marking a pair as separate does not make the name rarer.
	require.NoError(t, f.hosts.DismissHostDuplicate(context.Background(), a, c))
	f.assertPair(a, b)

	// A pair with another signal is offered without the name.
	f.shareCertificate(a, b)
	f.assertPair(a, b, "certificate")
}

// A virtual IP is not a device: it is never offered and does not count toward
// the hosts that share a name.
func TestHostDuplicates_NameSharedWithVIP(t *testing.T) {
	f := newDuplicateFixture(t)
	a := f.host(dupHost{ip: dupIP1, firstDays: 9})
	b := f.host(dupHost{ip: dupIP2, firstDays: 9})
	vip := f.host(dupHost{ip: dupIP3, firstDays: 9})
	f.exec(`UPDATE hosts SET is_vip = TRUE WHERE id = $1`, vip)

	f.assertPair(a, b, "name")
	f.assertPair(a, vip)
	f.assertPair(b, vip)
}

// #1947: two hosts with the same name but different MACs are different devices
// when both were seen during the same period.
func TestHostDuplicates_NameAndSightings(t *testing.T) {
	tests := []struct {
		name  string
		a, b  dupHost
		share func(*duplicateFixture, ...uuid.UUID)
		want  []string
	}{
		{
			name: "both seen now",
			a:    dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30},
			b:    dupHost{ip: dupIP2, mac: dupMAC2, firstDays: 5},
		},
		{
			name: "seen together until one left",
			a:    dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30, lastDays: 3},
			b:    dupHost{ip: dupIP2, mac: dupMAC2, firstDays: 5},
		},
		{
			// Losing its address later does not make it the other device.
			name: "seen together until one lost its address",
			a:    dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30, lastDays: 3, vacated: true},
			b:    dupHost{ip: dupIP2, mac: dupMAC2, firstDays: 5},
		},
		{
			name: "one seen only before the other",
			a:    dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30, lastDays: 5},
			b:    dupHost{ip: dupIP2, mac: dupMAC2, firstDays: 3},
			want: []string{"name"},
		},
		{
			name: "one without a MAC",
			a:    dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30},
			b:    dupHost{ip: dupIP2, firstDays: 5},
			want: []string{"name"},
		},
		{
			name: "both without a MAC",
			a:    dupHost{ip: dupIP1, firstDays: 30},
			b:    dupHost{ip: dupIP2, firstDays: 5},
			want: []string{"name"},
		},
		{
			name: "same MAC",
			a:    dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30},
			b:    dupHost{ip: dupIP2, mac: dupMAC1, firstDays: 5},
			want: []string{"mac", "name"},
		},
		{
			name:  "same certificate",
			a:     dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30},
			b:     dupHost{ip: dupIP2, mac: dupMAC2, firstDays: 5},
			share: (*duplicateFixture).shareCertificate,
			want:  []string{"certificate", "name"},
		},
		{
			name:  "same SSH host key",
			a:     dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30},
			b:     dupHost{ip: dupIP2, mac: dupMAC2, firstDays: 5},
			share: (*duplicateFixture).shareSSHKey,
			want:  []string{"ssh_key", "name"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newDuplicateFixture(t)
			a, b := f.host(tc.a), f.host(tc.b)
			if tc.share != nil {
				tc.share(f, a, b)
			}
			f.assertPair(a, b, tc.want...)
		})
	}
}

// Two devices that sweeps keep finding are not offered. A sweep stores its
// sightings one after the other, so a new device looks as if it replaced one
// stored just before it until that one is seen again.
func TestHostDuplicates_BothSeenBySweeps(t *testing.T) {
	f := newDuplicateFixture(t)
	a := f.discover(dupIP1, dupMAC1)
	f.sight(dupIP1, dupMAC1)
	b := f.discover(dupIP2, dupMAC2)
	f.assertPair(a, b, "name")

	f.sight(dupIP1, dupMAC1)
	f.assertPair(a, b)
	f.sight(dupIP2, dupMAC2)
	f.assertPair(a, b)
}

// A device whose MAC changed gets a second record at the same address. The
// first one stays on offer, also when a scan that was running at the time
// stores its results on it afterwards.
func TestHostDuplicates_MACChanged(t *testing.T) {
	f := newDuplicateFixture(t)
	ctx := context.Background()
	oldHost := f.discover(dupIP1, dupMAC1)
	f.sight(dupIP1, dupMAC1)

	require.True(t, f.sight(dupIP1, dupMAC2).RecordedConflict)
	res, err := f.hosts.ResolveHostMACConflict(ctx, oldHost, dupMAC2, MACConflictActionNewHost)
	require.NoError(t, err)
	require.NotNil(t, res.NewHostID)
	newHost := *res.NewHostID
	f.deleteAfterTest(newHost)
	f.setName(newHost)
	f.sight(dupIP1, dupMAC2)

	f.assertPair(oldHost, newHost, "name")
	matches, err := f.hosts.GetHostDuplicates(ctx, newHost)
	require.NoError(t, err)
	require.Len(t, matches, 1)
	assert.True(t, matches[0].IPVacated)

	jobID := f.startScan(20)
	f.storeScan(jobID, oldHost, 22)
	f.requireSeenAfter(oldHost, newHost)
	f.assertPair(oldHost, newHost, "name")

	// The gone mark is enough: deleting the scan keeps the pair on offer.
	f.exec(`DELETE FROM scan_jobs WHERE id = $1`, jobID)
	f.assertPair(oldHost, newHost, "name")
}

// A device that came back with another MAC at another address leaves a record
// that still holds its address. It is offered before and after sweeps mark it
// gone.
func TestHostDuplicates_MACAndAddressChanged(t *testing.T) {
	f := newDuplicateFixture(t)
	ctx := context.Background()
	oldHost := f.discover(dupIP1, dupMAC1)
	f.sight(dupIP1, dupMAC1)

	newHost := f.discover(dupIP2, dupMAC2)
	f.sight(dupIP2, dupMAC2)
	f.assertPair(oldHost, newHost, "name")

	runID := newDiscoveryRun(ctx, t, f.database)
	t.Cleanup(func() { _, _ = f.database.ExecContext(ctx, "DELETE FROM discovery_jobs WHERE id = $1", runID) })
	_, err := f.hosts.MarkGoneHosts(ctx, dupIP1+"/32", nil, nil, runID, 1)
	require.NoError(t, err)
	gone, err := f.hosts.GetHost(ctx, oldHost)
	require.NoError(t, err)
	require.Equal(t, HostStatusGone, gone.Status)
	require.False(t, gone.IPVacated)
	f.sight(dupIP2, dupMAC2)
	f.assertPair(oldHost, newHost, "name")
}

// A scan stores its results when it ends. One that was running when a device
// changed its MAC and address moves last_seen of the old record past the first
// sighting of the new one, but the device answered it before that.
func TestHostDuplicates_ScanStoredAfterChange(t *testing.T) {
	tests := []struct {
		name      string
		openPorts []int
		timing    bool
	}{
		{name: "ports only", openPorts: []int{22, 443}},
		{name: "timing only", timing: true},
		{name: "ports and timing", openPorts: []int{22}, timing: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newDuplicateFixture(t)
			ctx := context.Background()
			oldHost := f.host(dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30, lastDays: 1})
			newHost := f.host(dupHost{ip: dupIP2, mac: dupMAC2})
			f.exec(`UPDATE hosts SET first_seen = NOW() - INTERVAL '10 minutes' WHERE id = $1`, newHost)

			jobID := f.startScan(20)
			f.storeScan(jobID, oldHost, tc.openPorts...)
			if tc.timing {
				f.storeTiming(jobID, oldHost)
			}
			f.requireSeenAfter(oldHost, newHost)
			f.assertPair(oldHost, newHost, "name")
			require.NoError(t, NewScanRepository(f.database).CompleteScan(ctx, jobID))
			f.assertPair(oldHost, newHost, "name")

			runID := newDiscoveryRun(ctx, t, f.database)
			t.Cleanup(func() { _, _ = f.database.ExecContext(ctx, "DELETE FROM discovery_jobs WHERE id = $1", runID) })
			_, err := f.hosts.MarkGoneHosts(ctx, dupIP1+"/32", nil, nil, runID, 1)
			require.NoError(t, err)
			gone, err := f.hosts.GetHost(ctx, oldHost)
			require.NoError(t, err)
			require.Equal(t, HostStatusGone, gone.Status)
			f.assertPair(oldHost, newHost, "name")

			// Once it answers after the scan, it is another device after all.
			f.sight(dupIP1, dupMAC1)
			f.assertPair(oldHost, newHost)
		})
	}
}

// A scan that started after both devices were known proves they coexist.
func TestHostDuplicates_BothSeenByScan(t *testing.T) {
	f := newDuplicateFixture(t)
	a := f.host(dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30, lastDays: 6})
	b := f.host(dupHost{ip: dupIP2, mac: dupMAC2, firstDays: 5, lastDays: 4})
	f.assertPair(a, b, "name")

	f.storeScan(f.startScan(20), a, 22)
	f.assertPair(a, b)
}

// Stopping a scan stamps its end before its run is cancelled, so a port batch
// already on its way is stored after that end.
func TestHostDuplicates_ScanStoredAfterStop(t *testing.T) {
	f := newDuplicateFixture(t)
	oldHost := f.host(dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30, lastDays: 1})
	newHost := f.host(dupHost{ip: dupIP2, mac: dupMAC2})
	f.exec(`UPDATE hosts SET first_seen = NOW() - INTERVAL '10 minutes' WHERE id = $1`, newHost)

	jobID := f.startScan(20)
	require.NoError(t, NewScanRepository(f.database).StopScan(context.Background(), jobID))
	f.storeScan(jobID, oldHost, 22)
	f.requireSeenAfter(oldHost, newHost)
	f.assertPair(oldHost, newHost, "name")
}

// A scan whose end was never stored must not discount every later sighting.
func TestHostDuplicates_ScanWithoutEnd(t *testing.T) {
	f := newDuplicateFixture(t)
	a := f.host(dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30})
	b := f.host(dupHost{ip: dupIP2, mac: dupMAC2, firstDays: 5})

	const tenDays = 10 * 24 * 60
	stuck := f.startScan(tenDays)
	f.storeScan(stuck, a, 22)
	f.storeTiming(stuck, a)
	f.exec(`UPDATE port_scans SET scanned_at = NOW() - INTERVAL '10 days' WHERE job_id = $1`, stuck)

	f.sight(dupIP1, dupMAC1)
	f.assertPair(a, b)

	later := f.startScan(20)
	f.storeScan(later, a, 22)
	f.storeTiming(later, a)
	f.assertPair(a, b)
}
