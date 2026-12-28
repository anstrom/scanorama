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

	"github.com/anstrom/scanorama/internal/macidentity"
)

const (
	dupSubnet = "203.0.113.0/24"
	dupIP1    = "203.0.113.51"
	dupIP2    = "203.0.113.52"
	dupIP3    = "203.0.113.53"
	dupIP4    = "203.0.113.54"
	dupIP5    = "203.0.113.55"
	dupMAC1   = "00:11:22:33:47:01"
	dupMAC2   = "00:11:22:33:47:02"
	dupMAC3   = "00:11:22:33:47:03"
	// Locally administered, as phones use per network.
	dupPrivateMAC = "02:11:22:33:47:01"
)

// duplicateFixture creates hosts in a private database for each test.
type duplicateFixture struct {
	t         *testing.T
	database  *DB
	hosts     *HostRepository
	discovery *DiscoveryRepository
	name      string
}

func newDuplicateFixture(t *testing.T) *duplicateFixture {
	t.Helper()
	database := newHostScratchDB(t)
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

// dupHost is a host as stored, seen from firstDays to lastDays ago. Its last
// sighting was an observation unless it is unobserved: then last_seen is all
// that is known, as for every host from before the observation times.
type dupHost struct {
	ip, mac             string
	firstDays, lastDays int
	vacated, unnamed    bool
	unobserved          bool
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
		INSERT INTO hosts (ip_address, mac_address, status, ip_vacated, mdns_name, first_seen, last_seen,
		                   last_observed_at)
		VALUES ($1, NULLIF($2, '')::macaddr, $3, $4, NULLIF($5, ''),
		        NOW() - $6 * INTERVAL '1 day', NOW() - $7 * INTERVAL '1 day',
		        CASE WHEN NOT $8 THEN NOW() - $7 * INTERVAL '1 day' END)
		RETURNING id`, h.ip, h.mac, status, h.vacated, name, h.firstDays, h.lastDays, h.unobserved).Scan(&id))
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
	return id
}

func (f *duplicateFixture) scanStart(jobID uuid.UUID) time.Time {
	f.t.Helper()
	var started time.Time
	require.NoError(f.t, f.database.QueryRowContext(context.Background(),
		`SELECT started_at FROM scan_jobs WHERE id = $1`, jobID).Scan(&started))
	return started
}

// storeScan stores a host a scan found up and its open ports, as a scan does
// when it ends. The scan's observation of the host is its start, as when nmap
// reports no time for the host.
func (f *duplicateFixture) storeScan(jobID, hostID uuid.UUID, openPorts ...int) {
	f.t.Helper()
	ctx := context.Background()
	host, err := f.hosts.GetHost(ctx, hostID)
	require.NoError(f.t, err)
	if host.IPVacated { // It lost its address since the scan stored it.
		for _, port := range openPorts {
			f.exec(`INSERT INTO port_scans (job_id, host_id, port, state) VALUES ($1, $2, $3, 'open')`,
				jobID, hostID, port)
		}
		return
	}
	_, err = f.hosts.UpsertForScan(ctx, host.IPAddress, HostStatusUp, "", "", f.scanStart(jobID))
	require.NoError(f.t, err)
	ports := make([]*PortScan, 0, len(openPorts))
	for _, port := range openPorts {
		ports = append(ports, &PortScan{JobID: jobID, Port: port, Protocol: "tcp", State: "open"})
	}
	requireHeld(f.t)(NewPortScanRepository(f.database).CreateBatch(
		ctx, hostID, host.IPAddress.String(), EvidenceRead{}, ports))
}

// storeTiming stores the time nmap spent on a host, which it does not report
// for every host.
func (f *duplicateFixture) storeTiming(jobID, hostID uuid.UUID) {
	f.t.Helper()
	require.NoError(f.t, NewScanJobRepository(f.database).RecordHostTiming(
		context.Background(), jobID, hostID, 1000, 100))
}

func (f *duplicateFixture) hostTimes(id uuid.UUID) (first, last time.Time) {
	f.t.Helper()
	host, err := f.hosts.GetHost(context.Background(), id)
	require.NoError(f.t, err)
	return host.FirstSeen, host.LastSeen
}

func (f *duplicateFixture) requireSeenBefore(id, firstSeenOf uuid.UUID) {
	f.t.Helper()
	_, last := f.hostTimes(id)
	first, _ := f.hostTimes(firstSeenOf)
	require.True(f.t, last.Before(first), "last seen %s, other host first seen %s", last, first)
}

func (f *duplicateFixture) requireSeenAfter(id, firstSeenOf uuid.UUID) {
	f.t.Helper()
	_, last := f.hostTimes(id)
	first, _ := f.hostTimes(firstSeenOf)
	require.True(f.t, last.After(first), "last seen %s, other host first seen %s", last, first)
}

// duplicates returns the signal kinds of each host offered for id.
func (f *duplicateFixture) duplicates(id uuid.UUID) map[uuid.UUID][]string {
	f.t.Helper()
	matches, err := f.hosts.GetHostDuplicates(context.Background(), id)
	require.NoError(f.t, err)
	found := make(map[uuid.UUID][]string, len(matches))
	for i := range matches {
		m := &matches[i]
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
		// Neither host has the MAC now.
		bothFormerMAC = func(f *duplicateFixture, ids ...uuid.UUID) {
			for _, id := range ids {
				f.exec(`INSERT INTO host_known_macs (host_id, mac_address) VALUES ($1, $2)`, id, dupMAC3)
			}
		}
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
			// A private MAC is not a signal, so it does not show that two
			// hosts seen at once are one.
			name: "same private MAC, both seen now",
			a:    dupHost{ip: dupIP1, mac: dupPrivateMAC, firstDays: 30},
			b:    dupHost{ip: dupIP2, mac: dupPrivateMAC, firstDays: 5},
		},
		{
			// A former MAC proposes a pair but does not keep one seen at
			// once: a dock or an adapter moves between machines.
			name:  "MAC of one was the other's before, both seen now",
			a:     dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30},
			b:     dupHost{ip: dupIP2, mac: dupMAC2, firstDays: 5},
			share: []share{formerMAC},
		},
		{
			name:  "MAC of one was the other's before, one seen only before the other",
			a:     dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30, lastDays: 5, unnamed: true},
			b:     dupHost{ip: dupIP2, mac: dupMAC2, firstDays: 3, unnamed: true},
			share: []share{formerMAC},
			want:  []string{"mac"},
		},
		{
			name:  "MAC both had before, both seen now",
			a:     dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30, unnamed: true},
			b:     dupHost{ip: dupIP2, mac: dupMAC2, firstDays: 5, unnamed: true},
			share: []share{bothFormerMAC},
		},
		{
			name:  "MAC both had before, one seen only before the other",
			a:     dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30, lastDays: 5, unnamed: true},
			b:     dupHost{ip: dupIP2, mac: dupMAC2, firstDays: 3, unnamed: true},
			share: []share{bothFormerMAC},
			want:  []string{"mac"},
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
func TestHostDuplicates_ValueSharedByManyHosts(t *testing.T) {
	tests := []struct {
		signal, mac string
		share       func(*duplicateFixture, ...uuid.UUID)
	}{
		{signal: "ssh_key", share: (*duplicateFixture).shareSSHKey},
		{signal: "certificate", share: (*duplicateFixture).shareCertificate},
		{signal: "mac", mac: dupMAC1, share: func(*duplicateFixture, ...uuid.UUID) {}},
	}
	for _, tc := range tests {
		t.Run(tc.signal, func(t *testing.T) {
			f := newDuplicateFixture(t)
			a := f.host(dupHost{ip: dupIP1, mac: tc.mac, firstDays: 40, lastDays: 31, unnamed: true})
			b := f.host(dupHost{ip: dupIP2, mac: tc.mac, firstDays: 30, lastDays: 21, unnamed: true})
			c := f.host(dupHost{ip: dupIP3, mac: tc.mac, firstDays: 20, lastDays: 11, unnamed: true})
			tc.share(f, a, b, c)
			f.assertPair(a, b, tc.signal)
			f.assertPair(a, c, tc.signal)
			f.assertPair(b, c, tc.signal)

			d := f.host(dupHost{ip: dupIP4, mac: tc.mac, firstDays: 10, unnamed: true})
			tc.share(f, d)
			for _, id := range []uuid.UUID{a, b, c, d} {
				assert.Empty(t, f.duplicates(id))
			}
		})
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
	f.setName(newHost)
	f.sight(dupIP1, dupMAC2)

	f.assertPair(oldHost, newHost, "name")
	matches, err := f.hosts.GetHostDuplicates(ctx, newHost)
	require.NoError(t, err)
	require.Len(t, matches, 1)
	assert.True(t, matches[0].IPVacated)

	jobID := f.startScan(20)
	_, before := f.hostTimes(oldHost)
	f.storeScan(jobID, oldHost, 22)
	_, after := f.hostTimes(oldHost)
	assert.Equal(t, before, after, "late ports leave the former owner alone")
	f.assertPair(oldHost, newHost, "name")

	// Nothing is read from the scan: deleting it keeps the pair on offer.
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

	// A scan that was running when the device changed stores the old record
	// afterwards. The last sweep that saw it still ends its period.
	f.storeScan(f.startScan(60), oldHost, 22)
	f.requireSeenBefore(oldHost, newHost)
	f.assertPair(oldHost, newHost, "name")

	runID := newDiscoveryRun(ctx, t, f.database)
	_, err := f.hosts.MarkGoneHosts(ctx, dupIP1+"/32", nil, nil, runID, 1)
	require.NoError(t, err)
	gone, err := f.hosts.GetHost(ctx, oldHost)
	require.NoError(t, err)
	require.Equal(t, HostStatusGone, gone.Status)
	require.False(t, gone.IPVacated)
	f.sight(dupIP2, dupMAC2)
	f.assertPair(oldHost, newHost, "name")
}

// A delayed scan preserves the answer time across a change of MAC and address.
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
			f.requireSeenBefore(oldHost, newHost)
			f.assertPair(oldHost, newHost, "name")
			require.NoError(t, NewScanRepository(f.database).CompleteScan(ctx, jobID))
			f.assertPair(oldHost, newHost, "name")

			runID := newDiscoveryRun(ctx, t, f.database)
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

	jobID := f.startScan(20)
	f.storeScan(jobID, a, 22)
	f.assertPair(a, b)

	// The observation is stored with the host: it outlives the scan's results.
	f.exec(`DELETE FROM scan_jobs WHERE id = $1`, jobID)
	f.assertPair(a, b)
}

// A host that has not been observed since the observation times exist is read
// by last_seen, the widest it can have been present, and then so is the other
// host of the pair: what is not known about one cannot show that the two were
// never up together.
func TestHostDuplicates_NotObservedYet(t *testing.T) {
	t.Run("neither host, both seen now", func(t *testing.T) {
		f := newDuplicateFixture(t)
		a := f.host(dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30, unobserved: true})
		b := f.host(dupHost{ip: dupIP2, mac: dupMAC2, firstDays: 5, unobserved: true})
		f.assertPair(a, b)
	})
	t.Run("neither host, one seen only before the other", func(t *testing.T) {
		f := newDuplicateFixture(t)
		a := f.host(dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30, lastDays: 5, unobserved: true})
		b := f.host(dupHost{ip: dupIP2, mac: dupMAC2, firstDays: 3, unobserved: true})
		f.assertPair(a, b, "name")
	})
	t.Run("an observed host written to since, and a record created in between", func(t *testing.T) {
		// The known host was observed a day ago, and a PTR lookup
		// moved its last_seen to now. The other record comes from a
		// resolved MAC conflict ten minutes ago. By their observations they
		// were never up together, but the new record has none.
		f := newDuplicateFixture(t)
		known := f.host(dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30, lastDays: 1})
		f.exec(`UPDATE hosts SET last_seen = NOW() WHERE id = $1`, known)
		created := f.host(dupHost{ip: dupIP2, mac: dupMAC2, unobserved: true})
		f.exec(`UPDATE hosts SET first_seen = NOW() - INTERVAL '10 minutes', last_seen = NOW() - INTERVAL '10 minutes',
			last_unobserved_seen_at = NOW() - INTERVAL '10 minutes' WHERE id = $1`, created)
		f.assertPair(known, created)

		// Once a sweep has seen the new record, both are read by what was
		// observed, and the PTR lookup no longer counts.
		f.sight(dupIP2, dupMAC2)
		f.assertPair(known, created, "name")
	})
	t.Run("an old record a scan from before its last sighting stores late", func(t *testing.T) {
		// Even the later unobserved sighting precedes the new record.
		f := newDuplicateFixture(t)
		oldHost := f.host(dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30, unobserved: true})
		f.exec(`UPDATE hosts SET last_seen = NOW() - INTERVAL '15 minutes',
			last_unobserved_seen_at = NOW() - INTERVAL '15 minutes' WHERE id = $1`, oldHost)
		newHost := f.host(dupHost{ip: dupIP2, mac: dupMAC2})
		f.exec(`UPDATE hosts SET first_seen = NOW() - INTERVAL '10 minutes' WHERE id = $1`, newHost)
		f.assertPair(oldHost, newHost, "name")

		f.storeScan(f.startScan(20), oldHost, 22)
		f.requireSeenBefore(oldHost, newHost)
		f.assertPair(oldHost, newHost, "name")
	})
	t.Run("an old record a later scan stores late", func(t *testing.T) {
		// The scan started after the record was last recorded as seen, so its
		// answer accounts for everything, and the time of storing is ignored.
		f := newDuplicateFixture(t)
		oldHost := f.host(dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30, lastDays: 1, unobserved: true})
		newHost := f.host(dupHost{ip: dupIP2, mac: dupMAC2})
		f.exec(`UPDATE hosts SET first_seen = NOW() - INTERVAL '10 minutes' WHERE id = $1`, newHost)

		f.storeScan(f.startScan(20), oldHost, 22)
		f.requireSeenBefore(oldHost, newHost)
		f.assertPair(oldHost, newHost, "name")
	})
	t.Run("a gone record written to after it lost its address", func(t *testing.T) {
		// Late ports cannot extend the period of a host that lost its address.
		f := newDuplicateFixture(t)
		oldHost := f.host(dupHost{
			ip: dupIP1, mac: dupMAC1, firstDays: 30, lastDays: 2, vacated: true, unobserved: true,
		})
		newHost := f.host(dupHost{ip: dupIP2, mac: dupMAC2})
		f.exec(`UPDATE hosts SET first_seen = NOW() - INTERVAL '30 minutes' WHERE id = $1`, newHost)
		f.assertPair(oldHost, newHost, "name")

		f.storeScan(f.startScan(60), oldHost, 22)
		f.assertPair(oldHost, newHost, "name")
	})
}

// A PTR record outlives the device that had the address. A DNS sweep that
// keeps finding it moves last_seen of the old record, and is no observation.
func TestHostDuplicates_PTRRecordOutlivesDevice(t *testing.T) {
	f := newDuplicateFixture(t)
	oldHost := f.discover(dupIP1, "")
	f.sight(dupIP1, "")
	newHost := f.discover(dupIP2, "")
	f.sight(dupIP2, "")
	f.assertPair(oldHost, newHost, "name")

	_, err := f.discovery.RecordDiscoveredHost(context.Background(), &DiscoveredHost{
		IPAddress: dupIP1, Status: HostStatusUp, Method: DiscoveryMethodDNS,
	}, dupSubnet, nil, true)
	require.NoError(t, err)
	f.requireSeenAfter(oldHost, newHost)
	f.assertPair(oldHost, newHost, "name")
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
	f.requireSeenBefore(oldHost, newHost)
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
	f.requireSeenBefore(oldHost, newHost)
	f.assertPair(oldHost, newHost, "name")
}

// A merge preserves the answer time even when port rows collide.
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

	_, last := f.hostTimes(oldHost)
	require.True(t, last.Equal(f.scanStart(jobID)))
	f.assertPair(oldHost, newHost, "name")
}

// Replaying a batch updates the ports without changing the host sighting.
func TestHostDuplicates_ScanStoredTwice(t *testing.T) {
	f := newDuplicateFixture(t)
	ctx := context.Background()
	oldHost := f.host(dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30, lastDays: 1})
	newHost := f.host(dupHost{ip: dupIP2, mac: dupMAC2})
	f.exec(`UPDATE hosts SET first_seen = NOW() - INTERVAL '10 minutes' WHERE id = $1`, newHost)

	jobID := f.startScan(20)
	f.storeScan(jobID, oldHost, 22)
	stored, err := f.hosts.GetHost(ctx, oldHost)
	require.NoError(t, err)

	// The same batch again, without the host update a scan makes before it.
	replay := []*PortScan{{JobID: jobID, Port: 22, Protocol: "tcp", State: "open"}}
	requireHeld(t)(NewPortScanRepository(f.database).CreateBatch(ctx, oldHost, dupIP1, EvidenceRead{}, replay))
	replayed, err := f.hosts.GetHost(ctx, oldHost)
	require.NoError(t, err)
	require.True(t, replayed.LastSeen.Equal(stored.LastSeen), "a batch of known rows leaves last_seen alone")

	var rowsStoredAfterSeen bool
	require.NoError(t, f.database.QueryRowContext(ctx, `
		SELECT h.last_seen < MIN(p.scanned_at)
		FROM hosts h JOIN port_scans p ON p.host_id = h.id
		WHERE h.id = $1 GROUP BY h.id`, oldHost).Scan(&rowsStoredAfterSeen))
	require.True(t, rowsStoredAfterSeen, "the port rows were stored after the answer")
	f.requireSeenBefore(oldHost, newHost)
	f.assertPair(oldHost, newHost, "name")
}

// #1968: a sweep that sees a host while a scan with results for it is
// running is a sighting of its own. The sweep writes the address history in the
// transaction that moves last_seen; a scan does not write it. So the scan's
// start does not end the period before a sighting the history records.
func TestHostDuplicates_SweepDuringScan(t *testing.T) {
	type step = func(f *duplicateFixture, jobID, known uuid.UUID, mac string)
	sweepSeesKnown := func(f *duplicateFixture, _, _ uuid.UUID, mac string) { f.sight(dupIP1, mac) }
	scanStoresKnown := func(f *duplicateFixture, jobID, known uuid.UUID, _ string) { f.storeScan(jobID, known, 22) }
	tests := []struct {
		name       string
		macA, macB string
		steps      []step
	}{
		{name: "sweep after the scan stored, with MAC addresses", macA: dupMAC1, macB: dupMAC2,
			steps: []step{scanStoresKnown, sweepSeesKnown}},
		{name: "sweep after the scan stored, without MAC addresses",
			steps: []step{scanStoresKnown, sweepSeesKnown}},
		{name: "sweep before the scan stored, with MAC addresses", macA: dupMAC1, macB: dupMAC2,
			steps: []step{sweepSeesKnown, scanStoresKnown}},
		{name: "sweep before the scan stored, without MAC addresses",
			steps: []step{sweepSeesKnown, scanStoresKnown}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newDuplicateFixture(t)
			ctx := context.Background()
			known := f.discover(dupIP1, tc.macA)
			f.exec(`UPDATE hosts SET first_seen = NOW() - INTERVAL '2 hours' WHERE id = $1`, known)
			jobID := f.startScan(60)
			arrived := f.discover(dupIP2, tc.macB)

			for _, step := range tc.steps {
				step(f, jobID, known, tc.macA)
			}
			f.requireSeenAfter(known, arrived)
			f.assertPair(known, arrived)

			require.NoError(t, NewScanRepository(f.database).CompleteScan(ctx, jobID))
			f.sight(dupIP2, tc.macB)
			f.assertPair(known, arrived)

			// Merging an older record of the known host into it keeps what the
			// sweep recorded, which is all that shows the two were up together.
			alias := f.host(dupHost{ip: dupIP3, mac: tc.macA, firstDays: 3, lastDays: 1, unnamed: true})
			f.exec(`INSERT INTO host_ip_history (host_id, ip_address, first_seen, last_seen)
				SELECT id, ip_address, first_seen, last_seen FROM hosts WHERE id = $1`, alias)
			_, err := f.hosts.MergeHosts(ctx, known, alias)
			require.NoError(t, err)
			f.assertPair(known, arrived)

			// It stays so when both are gone.
			f.exec(`UPDATE hosts SET status = 'gone' WHERE id IN ($1, $2)`, known, arrived)
			f.assertPair(known, arrived)
		})
	}
}

// A scan creates a record when it stores its results: the host answered at the
// time the scan gives, and first_seen is the later time of storing. Only a host
// seen before that answer and after that first_seen is known to have been up
// with it. One that appeared in between may be the same device after a change,
// so the pair is offered until the record is seen again.
func TestHostDuplicates_RecordCreatedByScan(t *testing.T) {
	tests := []struct {
		name            string
		knownForMinutes int
		want            []string
	}{
		{name: "other host known before the scan started", knownForMinutes: 120},
		{name: "other host appeared while the scan ran", knownForMinutes: 30, want: []string{"name"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newDuplicateFixture(t)
			other := f.discover(dupIP1, dupMAC1)
			f.exec(`UPDATE hosts SET first_seen = NOW() - $2 * INTERVAL '1 minute' WHERE id = $1`,
				other, tc.knownForMinutes)

			host, err := f.hosts.UpsertForScan(context.Background(), IPAddr{IP: net.ParseIP(dupIP2)},
				HostStatusUp, "", "", f.scanStart(f.startScan(60)))
			require.NoError(t, err)
			created := host.ID
			f.setName(created)
			f.exec(`UPDATE hosts SET mac_address = $2 WHERE id = $1`, created, dupMAC2)

			f.sight(dupIP1, dupMAC1)
			f.assertPair(other, created, tc.want...)

			f.sight(dupIP2, dupMAC2)
			f.assertPair(other, created)
		})
	}
}

// #1968: a MAC that is not a signal does not keep a pair seen at once,
// also when the pair shares a name that is one. Here four other hosts have the
// MAC, as behind a router that answers ARP for them.
func TestHostDuplicates_SameMACOverLimit(t *testing.T) {
	f := newDuplicateFixture(t)
	a := f.host(dupHost{ip: dupIP1, mac: dupMAC1, firstDays: 30})
	b := f.host(dupHost{ip: dupIP2, mac: dupMAC1, firstDays: 5})
	f.assertPair(a, b, "mac", "name")

	for _, ip := range []string{dupIP3, dupIP4, dupIP5} {
		f.host(dupHost{ip: ip, mac: dupMAC1, firstDays: 9, unnamed: true})
	}
	f.assertPair(a, b)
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

// A record a scan created has no address history. When the device at its
// address changes its MAC and the conflict is resolved as a new host, the old
// and the new record share the address. Merging them, either way, keeps what a
// sweep recorded for the new record: the merge must not put its own time on
// the address they share.
func TestHostDuplicates_MergeWithScanCreatedRecord(t *testing.T) {
	for _, keep := range []string{"the new record", "the scan-created record"} {
		t.Run("keeping "+keep, func(t *testing.T) {
			f := newDuplicateFixture(t)
			ctx := context.Background()
			created, err := f.hosts.UpsertForScan(ctx, IPAddr{IP: net.ParseIP(dupIP1)}, HostStatusUp, "", "",
				f.scanStart(f.startScan(90)))
			require.NoError(t, err)
			// As a router's ARP table supplies it.
			f.exec(`UPDATE hosts SET mac_address = $2 WHERE id = $1`, created.ID, dupMAC1)

			require.True(t, f.sight(dupIP1, dupMAC2).RecordedConflict)
			res, err := f.hosts.ResolveHostMACConflict(ctx, created.ID, dupMAC2, MACConflictActionNewHost)
			require.NoError(t, err)
			require.NotNil(t, res.NewHostID)
			replaced := *res.NewHostID
			f.setName(replaced)
			f.shareSSHKey(created.ID, replaced)
			f.assertPair(created.ID, replaced, "ssh_key")

			jobID := f.startScan(0)
			arrived := f.discover(dupIP2, dupMAC3)
			f.storeScan(jobID, replaced, 22)
			f.sight(dupIP1, dupMAC2)
			require.NoError(t, NewScanRepository(f.database).CompleteScan(ctx, jobID))
			f.sight(dupIP2, dupMAC3)
			f.assertPair(replaced, arrived)

			kept, merged := replaced, created.ID
			if keep == "the scan-created record" {
				kept, merged = created.ID, replaced
			}
			_, err = f.hosts.MergeHosts(ctx, kept, merged)
			require.NoError(t, err)
			f.assertPair(kept, arrived)

			f.exec(`UPDATE hosts SET status = 'gone' WHERE id IN ($1, $2)`, kept, arrived)
			f.assertPair(kept, arrived)
		})
	}
}

// #1968: a virtual-router MAC floats between devices, so it is never a
// signal: not as the MAC both hosts have, which would keep a pair seen at once,
// and not as a former one.
func TestHostDuplicates_VirtualRouterMAC(t *testing.T) {
	macs := map[string]string{
		"VRRP":      "00:00:5e:00:01:0a",
		"VRRP IPv6": "00:00:5e:00:02:0a",
		"HSRP":      "00:00:0c:07:ac:0a",
		"HSRP v2":   "00:00:0c:9f:f0:01",
		"HSRP IPv6": "00:05:73:a0:00:01",
		"GLBP 00":   "00:07:b4:00:01:01",
		"GLBP 01":   "00:07:b4:01:01:01",
		"GLBP 02":   "00:07:b4:02:01:01",
		"GLBP 03":   "00:07:b4:03:01:01",
	}
	for name, mac := range macs {
		t.Run(name, func(t *testing.T) {
			hw, err := net.ParseMAC(mac)
			require.NoError(t, err)
			require.NotEmpty(t, macidentity.VirtualRouterProtocol(hw))

			f := newDuplicateFixture(t)
			a := f.host(dupHost{ip: dupIP1, mac: mac, firstDays: 30, unnamed: true})
			b := f.host(dupHost{ip: dupIP2, mac: mac, firstDays: 5, unnamed: true})
			f.assertPair(a, b)

			// Not seen at once, and the MAC is a former one of the first.
			f.exec(`UPDATE hosts SET mac_address = $2, last_seen = NOW() - INTERVAL '9 days',
				last_observed_at = NOW() - INTERVAL '9 days' WHERE id = $1`,
				a, dupMAC1)
			f.exec(`INSERT INTO host_known_macs (host_id, mac_address) VALUES ($1, $2)`, a, mac)
			f.assertPair(a, b)
		})
	}
}

func TestHostDuplicates_CertificateDNSNames(t *testing.T) {
	f := newDuplicateFixture(t)
	a := f.host(dupHost{ip: dupIP1, firstDays: 9, lastDays: 7, unnamed: true})
	b := f.host(dupHost{ip: dupIP2, firstDays: 6, lastDays: 4, unnamed: true})
	f.shareCertificate(a, b)
	f.assertPair(a, b, "certificate")
	f.exec("UPDATE certificates SET sans = ARRAY[subject_cn, 'shared.example'] WHERE host_id = $1", a)
	f.exec("UPDATE certificates SET sans = ARRAY['other.example', 'shared.example'] WHERE host_id = $1", b)
	f.assertPair(a, b)
	f.exec("UPDATE certificates SET subject_cn = NULL WHERE host_id IN ($1,$2)", a, b)
	f.assertPair(a, b)
	f.exec("UPDATE certificates SET sans = ARRAY['shared.example', upper($2) || '.', $2] WHERE host_id = $1", b, f.name)
	f.assertPair(a, b, "certificate")
	f.exec("UPDATE certificates SET sans = ARRAY['shared.example', '*.one.example'] WHERE host_id = $1", a)
	f.exec("UPDATE certificates SET sans = ARRAY['shared.example', '*.two.example'] WHERE host_id = $1", b)
	f.assertPair(a, b)
	f.exec("UPDATE certificates SET sans = ARRAY['*.example', '10.1.2.3', '::1'] WHERE host_id IN ($1,$2)", a, b)
	f.assertPair(a, b)
}
