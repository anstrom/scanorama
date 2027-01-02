//go:build integration

package db

import (
	"fmt"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/devicetype"
)

const (
	nasTitle   = "Synology DiskStation"
	linkplayCA = "www.linkplay.com"
)

// originSQL is the origin of what was read from the host in $2 at the time in $5,
// in the current period of its address.
const originSQL = `(SELECT ROW(ip_address, mac_address, $5, address_period(ip_address))::evidence_origin
	FROM hosts WHERE id = $2)`

// listener records the state of a TCP port at a time.
func (f *retentionFixture) listener(id uuid.UUID, port int, state string, at time.Time) {
	f.t.Helper()
	f.exec(`INSERT INTO port_scans(job_id,host_id,port,protocol,state,scanned_at,origin)
		VALUES($1,$2,$3,'tcp',$4,$5,`+originSQL+`)`,
		f.job("completed", 0, ""), id, port, state, at)
}

// read is a read of a port that began at a time, of the devices there now.
func (f *retentionFixture) read(at time.Time) EvidenceRead {
	f.t.Helper()
	read, err := NewBannerRepository(f.db).BeginRead(f.ctx)
	require.NoError(f.t, err)
	read.ObservedAt = at
	return read
}

// evidence is what may identify the host now.
func (f *retentionFixture) evidence(id uuid.UUID) *HostEvidence {
	f.t.Helper()
	all, err := NewHostRepository(f.db).HostEvidence(f.ctx, []uuid.UUID{id}, time.Now())
	require.NoError(f.t, err)
	require.Contains(f.t, all, id)
	return all[id]
}

func (f *retentionFixture) title(id uuid.UUID, ip string, port int, title string) {
	f.t.Helper()
	b := plainBanner(id, port, "http")
	b.HTTPTitle, b.Read = &title, f.read(time.Now())
	saved, err := NewBannerRepository(f.db).UpsertPortBanner(f.ctx, ip, b)
	require.NoError(f.t, err)
	require.True(f.t, saved)
}

func (f *retentionFixture) certificate(id uuid.UUID, ip, cn, issuer string) {
	f.t.Helper()
	saved, err := NewBannerRepository(f.db).UpsertCertificate(f.ctx, ip,
		&Certificate{HostID: id, Port: 443, SubjectCN: &cn, Issuer: &issuer, Read: f.read(time.Now())})
	require.NoError(f.t, err)
	require.True(f.t, saved)
}

func TestClosedListenerTitleDoesNotClassify(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.10"
	id := f.host(ip)
	f.listener(id, 5000, "open", time.Now().Add(-time.Hour))
	f.title(id, ip, 5000, nasTitle)
	require.Equal(t, devicetype.NAS, devicetype.Classify(f.signals(id)).Type)

	f.listener(id, 5000, "filtered", time.Now())
	assert.Equal(t, []string{nasTitle}, f.signals(id).HTTPTitles, "a filtered port is not closed")

	f.listener(id, 5000, "closed", time.Now())
	sig := f.signals(id)
	assert.Empty(t, sig.HTTPTitles)
	assert.Empty(t, sig.Banners)
	assert.NotEqual(t, devicetype.NAS, devicetype.Classify(sig).Type)

	stored, err := NewBannerRepository(f.db).ListPortBanners(f.ctx, id)
	require.NoError(t, err)
	require.Len(t, stored, 1)
	require.NotNil(t, stored[0].HTTPTitle)
	assert.Equal(t, nasTitle, *stored[0].HTTPTitle, "history stays available for inspection")

	// Another service on the reopened port sends no title.
	b := plainBanner(id, 5000, "http")
	b.Read = f.read(time.Now())
	requireHeld(t)(NewBannerRepository(f.db).UpsertPortBanner(f.ctx, ip, b))
	assert.Empty(t, f.signals(id).HTTPTitles)

	f.title(id, ip, 5000, nasTitle)
	assert.Equal(t, devicetype.NAS, devicetype.Classify(f.signals(id)).Type, "a later observation counts")
}

// Merging a duplicate retires its address, not the one the host keeps.
func TestRetiredPeerKeepsCertificate(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip, peerIP = "192.0.2.11", "192.0.2.12"
	id, peer := f.host(ip), f.host(peerIP)
	f.certificate(id, ip, "speaker.example", linkplayCA)
	_, err := NewHostRepository(f.db).MergeHosts(f.ctx, id, peer)
	require.NoError(t, err)
	require.Equal(t, 1, f.count(`SELECT count(*) FROM identity_observations
		WHERE host_id=$1 AND state='retired' AND address=$2`, id, peerIP))
	assert.Equal(t, []string{linkplayCA}, f.products(id).CertIssuers)
}

// webPort is the port all of a host's evidence comes from in evidenceFixture.
const webPort = 443

// webName is a certificate name that DNS resolves to the host.
const webName = "speaker.example.test"

// The names a host gives over mDNS and SNMP in evidenceFixture.
const (
	mdnsNasName = "diskstation.local"
	snmpNasName = "diskstation-snmp"
)

// observeWeb stores a banner, title, headers and certificate read from webPort at
// one time, and an mDNS reply of the host.
func (f *retentionFixture) observeWeb(id uuid.UUID, ip string, at time.Time) {
	f.t.Helper()
	banners := NewBannerRepository(f.db)
	title, name, issuer := nasTitle, webName, linkplayCA
	b := plainBanner(id, webPort, "http")
	b.HTTPTitle, b.HTTPResponseHeaders, b.Read = &title, JSONB(`{"Server":"Linkplay/1.0"}`), f.read(at)
	saved, err := banners.UpsertPortBanner(f.ctx, ip, b)
	require.NoError(f.t, err)
	require.True(f.t, saved)
	cert := &Certificate{HostID: id, Port: webPort, SubjectCN: &name, SANs: []string{"alt.example.test"},
		Issuer: &issuer, Read: f.read(at)}
	saved, err = banners.UpsertCertificate(f.ctx, ip, cert)
	require.NoError(f.t, err)
	require.True(f.t, saved)
	_, err = banners.SetCertificateDNSNames(f.ctx, ip, cert, []string{webName, "alt.example.test"})
	require.NoError(f.t, err)
	hosts := NewHostRepository(f.db)
	snapshot, err := hosts.MDNSSnapshot(f.ctx)
	require.NoError(f.t, err)
	// Exercise eligible mDNS model evidence without identifying this NAS as a Mac.
	_, err = hosts.SaveMDNSServices(f.ctx, ip, snapshot, at,
		[]MDNSService{{Type: "_airplay._tcp", Port: 7000, Model: "MacBookPro99,3"}})
	require.NoError(f.t, err)
	requireHeld(f.t)(hosts.UpdateMDNSInfo(f.ctx, id, IPAddr{IP: net.ParseIP(ip)},
		MDNSInfo{Name: mdnsNasName, Snapshot: snapshot, ObservedAt: at}))
	f.snmp(id, ip, at)
	f.detectOS(id, ip, at)
}

// detectOS stores the OS that a scan detected at a time.
func (f *retentionFixture) detectOS(id uuid.UUID, ip string, at time.Time) {
	f.t.Helper()
	family, name, accuracy := "Linux", "Linux 4.4", 98
	_, err := NewHostRepository(f.db).UpdateDetectedOS(f.ctx, ip, f.read(at), &Host{
		ID: id, OSFamily: &family, OSName: &name, OSConfidence: &accuracy, OSDetectedAt: &at,
		OSDetails: JSONB(`{"name":"Linux 4.4","device_class":"storage-misc","open_and_closed_tcp":true}`),
	})
	require.NoError(f.t, err)
}

// snmp stores an SNMP answer that the host gave at a time.
func (f *retentionFixture) snmp(id uuid.UUID, ip string, at time.Time) {
	f.t.Helper()
	name, descr, object := snmpNasName, "Linux DiskStation", ".1.3.6.1.4.1.6574.1"
	requireHeld(f.t)(NewSNMPRepository(f.db).UpsertSNMPData(f.ctx, ip, &HostSNMPData{
		HostID: id, SysName: &name, SysDescr: &descr, SysObjectID: &object, Read: f.read(at)}))
}

// hostInputs reports whether the SNMP data and the mDNS name of a host count now.
func (f *retentionFixture) hostInputs(id uuid.UUID) (snmp, name bool) {
	f.t.Helper()
	sig := f.signals(id)
	snmp, name = sig.SNMPSysDescr != "", slices.Contains(sig.Hostnames, mdnsNasName)
	assert.Equal(f.t, snmp, sig.SNMPSysObjectID != "", "system object ID")
	assert.Equal(f.t, snmp, slices.Contains(sig.Hostnames, snmpNasName), "system name")
	assert.Equal(f.t, sig.Hostnames, f.evidence(id).Hostnames, "preview input")
	assert.Equal(f.t, name, f.products(id).MDNSName != "", "summary input")
	system := devicetype.Signals{}
	if name { // which ends with the same events as the OS
		system = devicetype.Signals{OSFamily: "Linux", OSName: "Linux 4.4", OSAccuracy: 98,
			OSDeviceClass: "storage-misc", OSPortEvidence: devicetype.OSPortsOpenAndClosed}
	}
	preview := f.evidence(id).Signals
	for input, got := range map[string]*devicetype.Signals{"classifier": &sig, "preview": &preview} {
		want := system
		if input == "classifier" {
			// Only rule previews retain the NAS fingerprint.
			want = devicetype.Signals{}
		}
		assert.Equal(f.t, want, devicetype.Signals{OSFamily: got.OSFamily, OSName: got.OSName,
			OSAccuracy: got.OSAccuracy, OSDeviceClass: got.OSDeviceClass, OSPortEvidence: got.OSPortEvidence}, input)
	}
	host, err := NewHostRepository(f.db).GetHost(f.ctx, id)
	require.NoError(f.t, err)
	assert.Nil(f.t, host.OSFamily, "no kernel guesses on a NAS")
	return snmp, name
}

// eligible reports what may identify the host now: evidence of webPort, and the
// mDNS reply. All kinds of evidence of the port must agree, in the classifier
// input, the rule input and the host summary.
func (f *retentionFixture) eligible(id uuid.UUID) (port, mdns bool) {
	f.t.Helper()
	sig, products := f.signals(id), f.products(id)
	evidence := f.evidence(id)
	port = len(sig.HTTPTitles) > 0
	assert.Equal(f.t, port, len(sig.Banners) > 0, "banner")
	assert.Equal(f.t, port, len(evidence.Reads) > 0, "reads with their headers")
	assert.Equal(f.t, port, len(evidence.Certificates) > 0, "certificate")
	assert.Equal(f.t, port, len(products.PlatformCertificates) > 0, "summary certificate")
	if port {
		require.NotEmpty(f.t, evidence.Certificates)
		assert.NotEmpty(f.t, evidence.Certificates[0].DNSNames, "eligible certificate names")
	}
	mdns = sig.MDNSModel != ""
	assert.Equal(f.t, sig.Structured, products.Structured, "structured replies")
	return port, mdns
}

// TestEvidenceEligibility runs every kind of evidence through every event that
// can end it, and observes it again.
func TestEvidenceEligibility(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const mac, otherMAC = "02:00:00:00:00:0a", "02:00:00:00:00:0b"
	const day = 24 * time.Hour
	seen := time.Now().Add(-time.Hour).Truncate(time.Microsecond)
	later := seen.Add(time.Minute)
	move := func(id uuid.UUID, ip string) { f.exec(`UPDATE hosts SET ip_address = $2::inet WHERE id = $1`, id, ip) }

	for i, tc := range []struct {
		name       string
		seen       time.Time
		event      func(id uuid.UUID, ip, spare string)
		port, mdns bool // still eligible after the event
		address    func(ip, spare string) string
		final      bool // the host cannot be observed again as it is
	}{
		{name: "nothing", port: true, mdns: true},
		{name: "a filtered port", port: true, mdns: true,
			event: func(id uuid.UUID, _, _ string) { f.listener(id, webPort, "filtered", later) }},
		{name: "a scan without the port", port: true, mdns: true,
			event: func(id uuid.UUID, _, _ string) { f.listener(id, 22, "open", later) }},
		{name: "another closed port", port: true, mdns: true,
			event: func(id uuid.UUID, _, _ string) { f.listener(id, 80, "closed", later) }},
		{name: "a closure from before", port: true, mdns: true,
			event: func(id uuid.UUID, _, _ string) { f.listener(id, webPort, "closed", seen.Add(-time.Minute)) }},
		{name: "a closed port", mdns: true,
			event: func(id uuid.UUID, _, _ string) { f.listener(id, webPort, "closed", later) }},
		{name: "a port closed at the time of the read", mdns: true,
			event: func(id uuid.UUID, _, _ string) { f.listener(id, webPort, "closed", seen) }},
		{name: "a closed port, filtered since", mdns: true,
			event: func(id uuid.UUID, _, _ string) {
				f.listener(id, webPort, "closed", later)
				f.listener(id, webPort, "filtered", later.Add(time.Minute))
			}},
		{name: "another address retired", port: true, mdns: true,
			event: func(id uuid.UUID, _, spare string) {
				f.exec(`INSERT INTO identity_observations(host_id,address,observed_at,state,source)
					VALUES($1,$2,NOW(),'retired','inventory')`, id, spare)
			}},
		{name: "moved away", address: func(_, spare string) string { return spare },
			event: func(id uuid.UUID, _, spare string) { move(id, spare) }},
		{name: "moved away and back",
			event: func(id uuid.UUID, ip, spare string) { move(id, spare); move(id, ip) }},
		{name: "vacated", final: true,
			event: func(id uuid.UUID, _, _ string) { f.exec(`UPDATE hosts SET ip_vacated = true WHERE id = $1`, id) }},
		{name: "vacated and reclaimed",
			event: func(id uuid.UUID, _, _ string) {
				f.exec(`UPDATE hosts SET ip_vacated = true WHERE id = $1`, id)
				f.exec(`UPDATE hosts SET ip_vacated = false WHERE id = $1`, id)
			}},
		{name: "another device at the address",
			event: func(id uuid.UUID, _, _ string) {
				f.exec(`UPDATE hosts SET mac_address = $2 WHERE id = $1`, id, otherMAC)
			}},
		{name: "another device at the address, and back",
			event: func(id uuid.UUID, _, _ string) {
				f.exec(`UPDATE hosts SET mac_address = $2 WHERE id = $1`, id, otherMAC)
				f.exec(`UPDATE hosts SET mac_address = $2 WHERE id = $1`, id, mac)
			}},
		{name: "a floating address", port: true, mdns: true,
			event: func(id uuid.UUID, _, _ string) {
				f.exec(`UPDATE hosts SET is_vip = true, mac_address = $2 WHERE id = $1`, id, otherMAC)
			}},
		{name: "a pending MAC conflict", final: true,
			event: func(id uuid.UUID, _, _ string) {
				f.exec(`INSERT INTO host_mac_conflicts(host_id,reported_mac) VALUES($1,$2)`, id, otherMAC)
			}},
		{name: "almost 30 days", seen: time.Now().Add(-30*day + time.Hour), port: true, mdns: true},
		{name: "30 days", seen: time.Now().Add(-30 * day)},
		{name: "an unknown origin", mdns: true,
			event: func(id uuid.UUID, _, _ string) {
				f.exec(`UPDATE port_banners SET origin=NULL WHERE host_id=$1`, id)
				f.exec(`UPDATE certificates SET origin=NULL WHERE host_id=$1`, id)
			}},
		{name: "an unknown period",
			event: func(id uuid.UUID, _, _ string) {
				f.exec(`UPDATE port_banners SET origin.period=NULL WHERE host_id=$1`, id)
				f.exec(`UPDATE certificates SET origin.period=NULL WHERE host_id=$1`, id)
				f.exec(`UPDATE identity_observations SET period=NULL WHERE host_id=$1`, id)
				f.exec(`UPDATE host_snmp_data SET origin.period=NULL WHERE host_id=$1`, id)
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := *f
			g.t = t
			ip, spare := fmt.Sprintf("192.0.2.%d", 20+i), fmt.Sprintf("198.51.100.%d", 20+i)
			id := g.host(ip)
			g.exec(`UPDATE hosts SET mac_address = $2 WHERE id = $1`, id, mac)
			at := tc.seen
			if at.IsZero() {
				at = seen
			}
			g.observeWeb(id, ip, at)
			if tc.event != nil {
				tc.event(id, ip, spare)
			}
			port, mdns := g.eligible(id)
			assert.Equal(t, tc.port, port, "evidence of the port")
			assert.Equal(t, tc.mdns, mdns, "mDNS evidence")
			snmp, name := g.hostInputs(id)
			assert.Equal(t, tc.mdns, snmp, "SNMP data")
			assert.Equal(t, tc.mdns, name, "mDNS name")

			stored, err := NewBannerRepository(g.db).ListPortBanners(g.ctx, id)
			require.NoError(t, err)
			require.Len(t, stored, 1)
			assert.Equal(t, nasTitle, *stored[0].HTTPTitle, "stays available for inspection")
			certs, err := NewBannerRepository(g.db).ListCertificates(g.ctx, id)
			require.NoError(t, err)
			require.Len(t, certs, 1)
			assert.Equal(t, linkplayCA, *certs[0].Issuer)
			data, err := NewSNMPRepository(g.db).GetSNMPData(g.ctx, id)
			require.NoError(t, err)
			assert.Equal(t, snmpNasName, *data.SysName)
			host, err := NewHostRepository(g.db).GetHost(g.ctx, id)
			require.NoError(t, err)
			require.NotNil(t, host.MDNSName)
			assert.Equal(t, mdnsNasName, *host.MDNSName, "the name stays on display")
			if tc.final {
				return
			}
			if tc.address != nil {
				ip = tc.address(ip, spare)
			}
			g.observeWeb(id, ip, time.Now())
			port, mdns = g.eligible(id)
			assert.True(t, port, "a later observation of the port counts")
			assert.True(t, mdns, "a later mDNS reply counts")
			snmp, name = g.hostInputs(id)
			assert.True(t, snmp, "a later SNMP answer counts")
			assert.True(t, name, "a later mDNS name counts")
		})
	}
}

// The evaluation time decides, not the clock at the query.
func TestEvidenceEvaluationTime(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.14"
	id := f.host(ip)
	seen := time.Date(2026, 1, 2, 3, 4, 5, 6000, time.UTC)
	f.observeWeb(id, ip, seen)
	const window = 30 * 24 * time.Hour
	for _, tc := range []struct {
		name string
		at   time.Time
		want bool
	}{
		{"just before", seen.Add(-time.Microsecond), false},
		{"at the observation", seen, true},
		{"last moment", seen.Add(window - time.Microsecond), true},
		{"expired", seen.Add(window), false},
	} {
		sig, err := NewHostRepository(f.db).DeviceTypeSignals(f.ctx, []uuid.UUID{id, uuid.New()}, tc.at)
		require.NoError(t, err)
		require.Len(t, sig, 1, "a missing host is left out")
		evidence, err := NewHostRepository(f.db).HostEvidence(f.ctx, []uuid.UUID{id}, tc.at)
		require.NoError(t, err)
		assert.Equal(t, tc.want, len(sig[id].HTTPTitles) > 0, tc.name)
		assert.Equal(t, tc.want, sig[id].MDNSModel != "", tc.name)
		assert.Equal(t, tc.want, len(evidence[id].Certificates) > 0, tc.name)
		assert.Equal(t, tc.want, len(evidence[id].Reads) > 0, tc.name)
		assert.Equal(t, tc.want, evidence[id].SNMPSysDescr != "", tc.name)
		assert.Equal(t, tc.want, slices.Contains(evidence[id].Hostnames, mdnsNasName), tc.name)
	}
	short := f.db.WithObservationMaxAge(time.Hour)
	sig, err := NewHostRepository(short).DeviceTypeSignals(f.ctx, []uuid.UUID{id}, seen.Add(time.Hour))
	require.NoError(t, err)
	assert.Empty(t, sig[id].HTTPTitles, "the configured age applies")
	evidence, err := NewHostRepository(short).HostEvidence(f.ctx, []uuid.UUID{id}, seen.Add(time.Hour))
	require.NoError(t, err)
	assert.Empty(t, evidence[id].Certificates)
}

// A port says what a host is only as long as other evidence does, and not before it
// was found. Its state has no age.
func TestClassifierPortsHaveTheWindow(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	id := f.host("192.0.2.19")
	seen := time.Now().AddDate(0, 0, -40).Truncate(time.Microsecond)
	f.listener(id, 8060, "open", seen)
	f.listener(id, 62078, "closed", seen)
	const window = 30 * 24 * time.Hour
	for _, tc := range []struct {
		name string
		at   time.Time
		want int
	}{
		{"just before", seen.Add(-time.Microsecond), 0}, {"when found", seen, 1},
		{"last moment", seen.Add(window - time.Microsecond), 1}, {"expired", seen.Add(window), 0},
		{"now", time.Now(), 0},
	} {
		sig, err := NewHostRepository(f.db).DeviceTypeSignals(f.ctx, []uuid.UUID{id}, tc.at)
		require.NoError(t, err)
		assert.Len(t, sig[id].OpenPorts, tc.want, tc.name)
		assert.Len(t, sig[id].ClosedPorts, tc.want, tc.name)
	}
	assert.Equal(t, 1, f.count(`SELECT COUNT(*) FROM current_ports WHERE host_id = $1 AND state = 'open'`, id))
}

// Banners, certificates, SNMP data and mDNS names count at IPv6 addresses. Structured replies do not:
// their collectors and probe.Observation accept only IPv4.
func TestEvidenceAddressFamilies(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "2001:db8::15"
	id := f.host(ip)
	f.observeWeb(id, ip, time.Now().Add(-time.Hour))
	port, mdns := f.eligible(id)
	assert.True(t, port)
	assert.False(t, mdns)
	snmp, name := f.hostInputs(id)
	assert.True(t, snmp)
	assert.True(t, name)
	f.listener(id, webPort, "closed", time.Now())
	port, _ = f.eligible(id)
	assert.False(t, port)
}

// The adopted address keeps its certificate without waiting for another read.
func TestMergedEvidenceOfRetiredAddress(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const oldIP, newIP = "192.0.2.16", "192.0.2.17"
	target, source := f.host(oldIP), f.host(newIP)
	f.certificate(target, oldIP, "old.example.test", "Old CA")
	f.certificate(source, newIP, "new.example.test", linkplayCA)
	f.exec(`UPDATE hosts SET ip_vacated = true, status = 'gone' WHERE id = $1`, target)
	_, err := NewHostRepository(f.db).MergeHosts(f.ctx, target, source)
	require.NoError(t, err)
	require.Equal(t, 1, f.count(`SELECT count(*) FROM hosts WHERE id = $1 AND ip_address = $2`, target, newIP))
	assert.Equal(t, []string{linkplayCA}, f.products(target).CertIssuers)
	f.certificate(target, newIP, "new.example.test", linkplayCA)
	assert.Equal(t, []string{linkplayCA}, f.products(target).CertIssuers)
}

// Script output of a long scan can be stored after a newer read of the port.
func TestLateWriteKeepsNewerEvidence(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.18"
	id := f.host(ip)
	banners := NewBannerRepository(f.db)
	now := time.Now()
	f.listener(id, webPort, "closed", now.Add(-time.Hour))
	f.observeWeb(id, ip, now.Add(-time.Minute))

	title, name, issuer := "Old title", "old.example.test", "Old CA"
	saved, err := banners.UpsertNSEPortData(f.ctx, ip, &PortBanner{
		HostID: id, Port: webPort, Protocol: ProtocolTCP, HTTPTitle: &title,
		Read: f.read(now.Add(-2 * time.Hour)),
	})
	require.NoError(t, err)
	require.True(t, saved)
	cert := &Certificate{HostID: id, Port: webPort, SubjectCN: &name, Issuer: &issuer,
		Read: f.read(now.Add(-2 * time.Hour))}
	saved, err = banners.UpsertCertificate(f.ctx, ip, cert)
	require.NoError(t, err)
	assert.True(t, saved, "the host still holds the address")
	assert.Equal(t, []string{nasTitle}, f.signals(id).HTTPTitles)
	assert.Equal(t, []string{linkplayCA}, f.products(id).CertIssuers)

	f.exec(`UPDATE hosts SET ip_vacated = true WHERE id = $1`, id)
	saved, err = banners.UpsertCertificate(f.ctx, ip, cert)
	require.NoError(t, err)
	assert.False(t, saved, "the host left the address")
}
