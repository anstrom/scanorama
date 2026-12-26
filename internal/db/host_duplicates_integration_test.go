//go:build integration

package db

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"net"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	dupSubnet = "203.0.113.0/24"
	dupIP1    = "203.0.113.51"
	dupIP2    = "203.0.113.52"
	dupIP3    = "203.0.113.53"
	dupIP4    = "203.0.113.54"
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
	vacated, unnamed    bool
}

// host stores h, with the fixture's name as its mDNS name unless it is unnamed.
func (f *duplicateFixture) host(h dupHost) uuid.UUID {
	f.t.Helper()
	status := HostStatusUp
	if h.vacated {
		status = HostStatusGone
	}
	name := f.name
	if h.unnamed {
		name = ""
	}
	var id uuid.UUID
	require.NoError(f.t, f.database.QueryRowContext(context.Background(), `
		INSERT INTO hosts (ip_address, mac_address, status, ip_vacated, mdns_name, first_seen, last_seen)
		VALUES ($1, NULLIF($2, '')::macaddr, $3, $4, NULLIF($5, ''),
		        NOW() - $6 * INTERVAL '1 day', NOW() - $7 * INTERVAL '1 day')
		RETURNING id`, h.ip, h.mac, status, h.vacated, name, h.firstDays, h.lastDays).Scan(&id))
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

// shareFormerMAC records the MAC of the first host as one the others had.
func (f *duplicateFixture) shareFormerMAC(ids ...uuid.UUID) {
	f.t.Helper()
	for _, id := range ids[1:] {
		f.exec(`INSERT INTO host_known_macs (host_id, mac_address)
			SELECT $1, mac_address FROM hosts WHERE id = $2`, id, ids[0])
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
		_, err = f.hosts.UpsertForScan(ctx, host.IPAddress, HostStatusUp, "", "")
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
	// No two of the hosts were seen during the same period, so only the name
	// decides.
	f := newDuplicateFixture(t)
	a := f.host(dupHost{ip: dupIP1, firstDays: 9, lastDays: 7})
	b := f.host(dupHost{ip: dupIP2, firstDays: 6, lastDays: 4})
	f.assertPair(a, b, "name")

	// The third host has the name in a PTR record, in another spelling.
	c := f.host(dupHost{ip: dupIP3, firstDays: 3})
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
	a := f.host(dupHost{ip: dupIP1, firstDays: 9, lastDays: 7})
	b := f.host(dupHost{ip: dupIP2, firstDays: 6, lastDays: 4})
	vip := f.host(dupHost{ip: dupIP3, firstDays: 3})
	f.exec(`UPDATE hosts SET is_vip = TRUE WHERE id = $1`, vip)

	f.assertPair(a, b, "name")
	f.assertPair(a, vip)
	f.assertPair(b, vip)
}

// #1947, #1968: two hosts seen during the same period are two things that
// answered at once. A name, an SSH host key or a certificate can be copied, so
// only a shared MAC address still offers them. Hosts never seen in the same
// period are offered for any shared value: a device that changed its address
// or its MAC leaves such a pair, with or without MAC addresses.
func TestHostDuplicates_SignalsAndSightings(t *testing.T) {
	type share = func(*duplicateFixture, ...uuid.UUID)
	var (
		certificate = (*duplicateFixture).shareCertificate
		sshKey      = (*duplicateFixture).shareSSHKey
		formerMAC   = (*duplicateFixture).shareFormerMAC
	)
	tests := []struct {
		name  string
		a, b  dupHost
		share []share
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
			// No MAC is visible through a router: two phones with the same
			// default name are still two phones.
			name: "one without a MAC, both seen now",
			a:    dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30},
			b:    dupHost{ip: dupIP2, firstDays: 5},
		},
		{
			name: "both without a MAC, both seen now",
			a:    dupHost{ip: dupIP1, firstDays: 30},
			b:    dupHost{ip: dupIP2, firstDays: 5},
		},
		{
			name: "both without a MAC, one seen only before the other",
			a:    dupHost{ip: dupIP1, firstDays: 30, lastDays: 5},
			b:    dupHost{ip: dupIP2, firstDays: 3},
			want: []string{"name"},
		},
		{
			name: "same MAC, both seen now",
			a:    dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30},
			b:    dupHost{ip: dupIP2, mac: dupMAC1, firstDays: 5},
			want: []string{"mac", "name"},
		},
		{
			name:  "MAC of one was the other's before, both seen now",
			a:     dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30},
			b:     dupHost{ip: dupIP2, mac: dupMAC2, firstDays: 5},
			share: []share{formerMAC},
			want:  []string{"mac", "name"},
		},
		{
			// Units with the same firmware often ship with one certificate.
			name:  "same certificate, both seen now",
			a:     dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30, unnamed: true},
			b:     dupHost{ip: dupIP2, mac: dupMAC2, firstDays: 5, unnamed: true},
			share: []share{certificate},
		},
		{
			name:  "same certificate, one seen only before the other",
			a:     dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30, lastDays: 5, unnamed: true},
			b:     dupHost{ip: dupIP2, mac: dupMAC2, firstDays: 3, unnamed: true},
			share: []share{certificate},
			want:  []string{"certificate"},
		},
		{
			// #1968: two machines cloned from one image, both up.
			name:  "same SSH host key, both seen now",
			a:     dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30, unnamed: true},
			b:     dupHost{ip: dupIP2, mac: dupMAC2, firstDays: 5, unnamed: true},
			share: []share{sshKey},
		},
		{
			name:  "same SSH host key, both without a MAC, both seen now",
			a:     dupHost{ip: dupIP1, firstDays: 30, unnamed: true},
			b:     dupHost{ip: dupIP2, firstDays: 5, unnamed: true},
			share: []share{sshKey},
		},
		{
			// #1968: a device that changed its address and MAC and kept its key.
			name:  "same SSH host key, one seen only before the other",
			a:     dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30, lastDays: 5, unnamed: true},
			b:     dupHost{ip: dupIP2, mac: dupMAC2, firstDays: 3, unnamed: true},
			share: []share{sshKey},
			want:  []string{"ssh_key"},
		},
		{
			name:  "same SSH host key and same MAC, both seen now",
			a:     dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30, unnamed: true},
			b:     dupHost{ip: dupIP2, mac: dupMAC1, firstDays: 5, unnamed: true},
			share: []share{sshKey},
			want:  []string{"mac", "ssh_key"},
		},
		{
			// A clone carries everything its image has. More copied values do
			// not make two machines one.
			name:  "same name, SSH host key and certificate, both seen now",
			a:     dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30},
			b:     dupHost{ip: dupIP2, mac: dupMAC2, firstDays: 5},
			share: []share{sshKey, certificate},
		},
		{
			name:  "same name, SSH host key and certificate, one seen only before the other",
			a:     dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30, lastDays: 5},
			b:     dupHost{ip: dupIP2, mac: dupMAC2, firstDays: 3},
			share: []share{sshKey, certificate},
			want:  []string{"certificate", "name", "ssh_key"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newDuplicateFixture(t)
			a, b := f.host(tc.a), f.host(tc.b)
			for _, share := range tc.share {
				share(f, a, b)
			}
			f.assertPair(a, b, tc.want...)
		})
	}
}

// #1968: an SSH host key that more than two other hosts have is an image's or
// a product's key and says nothing about any two of them, as for MAC addresses
// and certificates. Three records still find each other: a device that changed
// its address twice leaves three.
func TestHostDuplicates_SSHKeySharedByManyHosts(t *testing.T) {
	f := newDuplicateFixture(t)
	a := f.host(dupHost{ip: dupIP1, firstDays: 40, lastDays: 31, unnamed: true})
	b := f.host(dupHost{ip: dupIP2, firstDays: 30, lastDays: 21, unnamed: true})
	c := f.host(dupHost{ip: dupIP3, firstDays: 20, lastDays: 11, unnamed: true})
	f.shareSSHKey(a, b, c)
	f.assertPair(a, b, "ssh_key")
	f.assertPair(a, c, "ssh_key")
	f.assertPair(b, c, "ssh_key")

	d := f.host(dupHost{ip: dupIP4, firstDays: 10, unnamed: true})
	f.shareSSHKey(d)
	for _, id := range []uuid.UUID{a, b, c, d} {
		assert.Empty(t, f.duplicates(id))
	}
}

// Two devices that sweeps keep finding are not offered, whether or not their
// MAC addresses are visible. A sweep stores its sightings one after the other,
// so a new device looks as if it replaced one stored just before it until that
// one is seen again.
func TestHostDuplicates_BothSeenBySweeps(t *testing.T) {
	tests := []struct{ name, macA, macB string }{
		{name: "with MAC addresses", macA: dupMAC1, macB: dupMAC2},
		{name: "without MAC addresses"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newDuplicateFixture(t)
			a := f.discover(dupIP1, tc.macA)
			f.sight(dupIP1, tc.macA)
			b := f.discover(dupIP2, tc.macB)
			f.assertPair(a, b, "name")

			f.sight(dupIP1, tc.macA)
			f.assertPair(a, b)
			f.sight(dupIP2, tc.macB)
			f.assertPair(a, b)
		})
	}
}

// #1968: a device behind a router shows no MAC. When it moves to a new address,
// sweeps stop finding the old record as the new one appears, so the two are
// offered. If the old address answers again, it is another device after all.
func TestHostDuplicates_AddressChangedWithoutMAC(t *testing.T) {
	f := newDuplicateFixture(t)
	oldHost := f.discover(dupIP1, "")
	f.sight(dupIP1, "")

	newHost := f.discover(dupIP2, "")
	f.sight(dupIP2, "")
	f.assertPair(oldHost, newHost, "name")

	f.sight(dupIP1, "")
	f.assertPair(oldHost, newHost)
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

// Ports a scan without an end stores are its results however late they come:
// their own time shows that the scan was still storing.
func TestHostDuplicates_ScanWithoutEndStoresLate(t *testing.T) {
	f := newDuplicateFixture(t)
	oldHost := f.host(dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30, lastDays: 3})
	newHost := f.host(dupHost{ip: dupIP2, mac: dupMAC2})
	f.exec(`UPDATE hosts SET first_seen = NOW() - INTERVAL '10 minutes' WHERE id = $1`, newHost)

	const twoDays = 2 * 24 * 60
	f.storeScan(f.startScan(twoDays), oldHost, 22)
	f.requireSeenAfter(oldHost, newHost)
	f.assertPair(oldHost, newHost, "name")
}

// #1968: a merge keeps the later last_seen of the two records, but of two port
// rows for the same scan, port and protocol it keeps the target's. The scan
// that stored last_seen is then found by its results for the host, not by the
// time of one row.
func TestHostDuplicates_ScanStoredBeforeMerge(t *testing.T) {
	f := newDuplicateFixture(t)
	ctx := context.Background()
	oldHost := f.host(dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30, lastDays: 1})
	oldAlias := f.host(dupHost{ip: dupIP2, firstDays: 30, lastDays: 1})
	newHost := f.host(dupHost{ip: dupIP3, mac: dupMAC2})
	f.exec(`UPDATE hosts SET first_seen = NOW() - INTERVAL '10 minutes' WHERE id = $1`, newHost)

	// The scan started before the device changed and stores both old records.
	jobID := f.startScan(20)
	f.storeScan(jobID, oldHost, 22)
	f.storeScan(jobID, oldAlias, 22)
	_, err := f.hosts.MergeHosts(ctx, oldHost, oldAlias)
	require.NoError(t, err)

	var seenAfterStoredRows bool
	require.NoError(t, f.database.QueryRowContext(ctx, `
		SELECT h.last_seen > MAX(p.scanned_at)
		FROM hosts h JOIN port_scans p ON p.host_id = h.id
		WHERE h.id = $1 GROUP BY h.id`, oldHost).Scan(&seenAfterStoredRows))
	require.True(t, seenAfterStoredRows, "the merge keeps last_seen of the row it drops")
	f.requireSeenAfter(oldHost, newHost)
	f.assertPair(oldHost, newHost, "name")
}

// #1968: storing a batch again updates its rows without moving last_seen to
// their time, as only an inserted row does that.
func TestHostDuplicates_ScanStoredTwice(t *testing.T) {
	f := newDuplicateFixture(t)
	ctx := context.Background()
	oldHost := f.host(dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30, lastDays: 1})
	newHost := f.host(dupHost{ip: dupIP2, mac: dupMAC2})
	f.exec(`UPDATE hosts SET first_seen = NOW() - INTERVAL '10 minutes' WHERE id = $1`, newHost)

	jobID := f.startScan(20)
	f.storeScan(jobID, oldHost, 22)
	f.storeScan(jobID, oldHost, 22)

	var rowsStoredAfterSeen bool
	require.NoError(t, f.database.QueryRowContext(ctx, `
		SELECT h.last_seen < MIN(p.scanned_at)
		FROM hosts h JOIN port_scans p ON p.host_id = h.id
		WHERE h.id = $1 GROUP BY h.id`, oldHost).Scan(&rowsStoredAfterSeen))
	require.True(t, rowsStoredAfterSeen, "the second batch updates rows without moving last_seen")
	f.requireSeenAfter(oldHost, newHost)
	f.assertPair(oldHost, newHost, "name")
}

// #1968: a host that answered a scan was up after that scan started. An older
// scan that is still running and has results for the host does not take that
// away.
func TestHostDuplicates_LaterScanSawHost(t *testing.T) {
	f := newDuplicateFixture(t)
	a := f.host(dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30, lastDays: 6})
	b := f.host(dupHost{ip: dupIP2, mac: dupMAC2})
	f.exec(`UPDATE hosts SET first_seen = NOW() - INTERVAL '20 minutes' WHERE id = $1`, b)

	older := f.startScan(30)
	f.storeScan(older, a)
	f.storeTiming(older, a)
	f.assertPair(a, b, "name")

	f.storeScan(f.startScan(10), a, 22)
	f.assertPair(a, b)
}
