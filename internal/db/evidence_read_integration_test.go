//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const deviceA, deviceB = "02:00:00:00:00:0a", "02:00:00:00:00:0b"

// webGrab is the record of an HTTP grab of webPort.
func webGrab(id uuid.UUID, read EvidenceRead, title, server string) *PortBanner {
	b := plainBanner(id, webPort, "http")
	raw := "HTTP 200 http - " + title
	b.HTTPTitle, b.RawBanner, b.Read = &title, &raw, read
	b.HTTPResponseHeaders = JSONB(`{"Server":"` + server + `"}`)
	return b
}

// What was read from one device never counts for the next one at its address,
// however late it is stored, and not for the first one either when it returns.
func TestEvidenceOfAnotherDevice(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	const ip, spare = "192.0.2.10", "192.0.2.11"
	id := f.host(ip)
	setMAC := func(mac string) { f.exec(`UPDATE hosts SET mac_address = $2 WHERE id = $1`, id, mac) }
	for _, tc := range []struct {
		name   string
		mac    string // the MAC that answered, when the reader saw it
		change func()
		held   bool
	}{
		{name: "same device", change: func() {}, held: true},
		{name: "MAC learned", held: true, change: func() {
			f.exec(`UPDATE hosts SET mac_address = NULL WHERE id = $1`, id)
			f.exec(`UPDATE address_periods SET changed_in = NULL`)
			setMAC(deviceA)
		}},
		{name: "replaced", change: func() { setMAC(deviceB) }},
		{name: "replaced and back", change: func() { setMAC(deviceB); setMAC(deviceA) }},
		{name: "moved and back", change: func() {
			f.exec(`UPDATE hosts SET ip_address = $2::inet WHERE id = $1`, id, spare)
			f.exec(`UPDATE hosts SET ip_address = $2::inet WHERE id = $1`, id, ip)
		}},
		{name: "another device answered", mac: deviceB, change: func() {}},
		{name: "a known MAC answered", mac: deviceB, held: true, change: func() {
			f.exec(`INSERT INTO host_known_macs (host_id, mac_address) VALUES ($1, $2)`, id, deviceB)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := *f
			g.t = t
			g.exec(`DELETE FROM port_banners`)
			g.exec(`DELETE FROM certificates`)
			g.exec(`DELETE FROM host_known_macs`)
			setMAC(deviceA)
			read := g.read(time.Now())
			read.MAC = tc.mac
			tc.change()

			banners, title, name := NewBannerRepository(g.db), nasTitle, webName
			held, err := banners.UpsertPortBanner(g.ctx, ip, webGrab(id, read, title, "x"))
			require.NoError(t, err)
			assert.Equal(t, tc.held, held, "banner")
			held, err = banners.UpsertNSEPortData(g.ctx, ip, &PortBanner{
				HostID: id, Port: 80, Protocol: ProtocolTCP, HTTPTitle: &title, Read: read})
			require.NoError(t, err)
			assert.Equal(t, tc.held, held, "script output")
			held, err = banners.UpsertCertificate(g.ctx, ip,
				&Certificate{HostID: id, Port: webPort, SubjectCN: &name, Read: read})
			require.NoError(t, err)
			assert.Equal(t, tc.held, held, "certificate")
			replaced, err := banners.ReplaceTLSWithHTTP(g.ctx, ip, read.ObservedAt, webGrab(id, read, title, "x"))
			require.NoError(t, err)
			assert.Equal(t, tc.held, replaced != TLSHostMoved, "replacement of TLS data")
			saved, err := NewHostRepository(g.db).SaveMDNSServices(g.ctx, ip, read.Snapshot, time.Now(),
				[]MDNSService{{Type: "_airplay._tcp", Port: 7000, Model: macBookCode}})
			require.NoError(t, err)
			if tc.mac == "" {
				assert.Equal(t, tc.held, saved, "mDNS reply")
			}
			assert.Equal(t, tc.held, len(g.evidence(id).HTTPTitles) > 0)
		})
	}
}

// A device change that began before a read and commits after it was not visible
// to the read, whatever the times say.
func TestEvidenceReadDuringDeviceChange(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	const ip = "192.0.2.12"
	id := f.host(ip)
	f.exec(`UPDATE hosts SET mac_address = $2 WHERE id = $1`, id, deviceA)
	tx, err := f.db.BeginTx(f.ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(f.ctx, `UPDATE hosts SET mac_address = $2 WHERE id = $1`, id, deviceB)
	require.NoError(t, err)
	read := f.read(time.Now().Add(time.Second))
	require.NoError(t, tx.Commit())
	held, err := NewBannerRepository(f.db).UpsertPortBanner(f.ctx, ip, webGrab(id, read, nasTitle, "x"))
	require.NoError(t, err)
	assert.False(t, held)
}

// Whole reads are ordered, not single fields: the later one wins as a whole, in
// whatever order they are stored.
func TestGrabsAreWholeRecords(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	const ip = "192.0.2.13"
	id := f.host(ip)
	banners := NewBannerRepository(f.db)
	now := time.Now()
	stored := func() *PortBanner {
		t.Helper()
		rows, err := banners.ListPortBanners(f.ctx, id)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		return rows[0]
	}

	requireHeld(t)(banners.UpsertPortBanner(f.ctx, ip, webGrab(id, f.read(now.Add(-time.Hour)), "New", "new")))
	requireHeld(t)(banners.UpsertPortBanner(f.ctx, ip, webGrab(id, f.read(now.Add(-2*time.Hour)), "Old", "old")))
	got := stored()
	assert.Equal(t, "New", *got.HTTPTitle)
	assert.Equal(t, "HTTP 200 http - New", *got.RawBanner)
	assert.JSONEq(t, `{"Server":"new"}`, string(got.HTTPResponseHeaders))

	// A port that is only named after its number says less than the banner.
	bare := &PortBanner{HostID: id, Port: webPort, Protocol: ProtocolTCP, Service: strPtr("https"),
		Read: f.read(now.Add(-time.Minute))}
	requireHeld(t)(banners.UpsertPortBanner(f.ctx, ip, bare))
	assert.Equal(t, "New", *stored().HTTPTitle)

	// SSH took over the port. Nothing of the web server is left.
	raw, key := "SSH OpenSSH_9.6", "SHA256:x"
	requireHeld(t)(banners.UpsertSSHPortData(f.ctx, ip, &PortBanner{HostID: id, Port: webPort,
		Protocol: ProtocolTCP, Service: strPtr("ssh"), RawBanner: &raw, SSHKeyFingerprint: &key,
		Read: f.read(now.Add(-30 * time.Second))}))
	got = stored()
	assert.Equal(t, raw, *got.RawBanner)
	assert.Nil(t, got.HTTPTitle)
	assert.Nil(t, got.HTTPResponseHeaders)
	evidence := f.evidence(id)
	assert.Empty(t, evidence.HTTPTitles)
	require.Len(t, evidence.Reads, 1)
	assert.Nil(t, evidence.Reads[0].HTTPHeaders)

	// Once the port closed, the bare name is all there is.
	f.listener(id, webPort, "closed", now.Add(-20*time.Second))
	bare.Read = f.read(now)
	requireHeld(t)(banners.UpsertPortBanner(f.ctx, ip, bare))
	assert.Nil(t, stored().RawBanner)
	assert.Equal(t, key, *stored().SSHKeyFingerprint, "only an SSH grab reads the key")
}

// The banner grabber and nmap each renew their own record.
func TestSourcesRenewTheirOwnRecords(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	const ip = "192.0.2.14"
	id := f.host(ip)
	banners := NewBannerRepository(f.db)
	now := time.Now()
	const day = 24 * time.Hour
	script := func(at time.Time, banner, title *string) {
		t.Helper()
		requireHeld(t)(banners.UpsertNSEPortData(f.ctx, ip, &PortBanner{HostID: id, Port: webPort,
			Protocol: ProtocolTCP, RawBanner: banner, HTTPTitle: title, Read: f.read(at)}))
	}
	inTwoDays := func() *HostSignals {
		t.Helper()
		sig, err := NewHostRepository(f.db).DeviceTypeSignals(f.ctx, []uuid.UUID{id}, now.Add(2*day))
		require.NoError(t, err)
		return sig[id]
	}
	raw := "220 mail.example ESMTP"
	script(now.Add(-29*day), &raw, strPtr("Old"))
	script(now.Add(-time.Hour), &raw, strPtr("New"))
	assert.Equal(t, []string{raw}, inTwoDays().Banners, "read an hour ago")
	assert.Equal(t, []string{"New"}, inTwoDays().HTTPTitles)

	// The grabber's banner goes first, but does not stop nmap from renewing.
	requireHeld(t)(banners.UpsertPortBanner(f.ctx, ip, webGrab(id, f.read(now.Add(-29*day)), nasTitle, "x")))
	sig := f.signals(id)
	require.Len(t, sig.Banners, 1)
	assert.Contains(t, sig.Banners[0], nasTitle)
	assert.Equal(t, []string{"New"}, sig.HTTPTitles, "the title read last")
	assert.Equal(t, []string{raw}, inTwoDays().Banners)

	// One script record is not mixed with the next, nor with an older one.
	script(now.Add(-time.Minute), nil, strPtr("Newest"))
	script(now.Add(-time.Hour), &raw, strPtr("New"))
	assert.Empty(t, inTwoDays().Banners)
	assert.Equal(t, []string{"Newest"}, inTwoDays().HTTPTitles)
}

func TestCertificatesAreWholeRecords(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	const ip = "192.0.2.15"
	id := f.host(ip)
	banners := NewBannerRepository(f.db)
	const first, second = "aa", "bb"
	at := time.Now().Add(-time.Hour)
	store := func(fingerprint string, issuer *string, sans ...string) *Certificate {
		t.Helper()
		at = at.Add(time.Minute)
		cert := &Certificate{HostID: id, Port: webPort, SubjectCN: strPtr(webName), Issuer: issuer, SANs: sans,
			Fingerprint: fingerprint, Read: f.read(at)}
		requireHeld(t)(banners.UpsertCertificate(f.ctx, ip, cert))
		stored, err := banners.ListCertificates(f.ctx, id)
		require.NoError(t, err)
		require.Len(t, stored, 1)
		return stored[0]
	}
	resolve := func(cert *Certificate) {
		t.Helper()
		requireHeld(t)(banners.SetCertificateDNSNames(f.ctx, ip, cert, []string{webName}))
	}

	resolve(store(first, strPtr("Old CA"), "alt.example.test"))
	got := store(first, nil)
	assert.Equal(t, []string{"alt.example.test"}, got.SANs, "a partial read of the same certificate")
	assert.Equal(t, "Old CA", *got.Issuer)
	assert.Equal(t, []string{webName}, got.DNSNames)
	got = store(first, nil, "alt.example.test", "more.example.test")
	assert.Equal(t, []string{"alt.example.test", "more.example.test"}, got.SANs, "a fuller read adds names")
	assert.Nil(t, got.DNSCheckedAt, "the new names have not been looked up")

	resolve(got)
	got = store(second, strPtr("New CA"))
	assert.Empty(t, got.SANs, "the same CN does not make it the same certificate")
	assert.Equal(t, "New CA", *got.Issuer)
	assert.Nil(t, got.DNSCheckedAt)

	store(second, strPtr("New CA"), "alt.example.test")
	got = store("", nil)
	assert.Empty(t, got.SANs, "a certificate that is not proven to be the same")
	assert.Nil(t, got.Issuer)
	require.Len(t, f.evidence(id).Certificates, 1)
	assert.Empty(t, f.evidence(id).Certificates[0].SANs)
}

// A DNS result says that a name resolves to the address the host had then.
func TestCertificateDNSResultOfAnotherAddress(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	const oldIP, newIP = "192.0.2.16", "192.0.2.17"
	id := f.host(oldIP)
	banners := NewBannerRepository(f.db)
	cert := &Certificate{HostID: id, Port: webPort, SubjectCN: strPtr(webName), Fingerprint: "aa",
		Read: f.read(time.Now())}
	requireHeld(t)(banners.UpsertCertificate(f.ctx, oldIP, cert))
	requireHeld(t)(banners.SetCertificateDNSNames(f.ctx, oldIP, cert, []string{webName}))
	f.exec(`UPDATE hosts SET ip_address = $2::inet WHERE id = $1`, id, newIP)
	cert.Read = f.read(time.Now())
	requireHeld(t)(banners.UpsertCertificate(f.ctx, newIP, cert))
	require.Len(t, f.evidence(id).Certificates, 1)
	assert.Empty(t, f.evidence(id).Certificates[0].DNSNames)
}

// Nor does it hold in another period of the address, or for longer than other
// evidence, which counts from the lookup and not from the last read.
func TestCertificateDNSResultHasItsOwnPeriodAndAge(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	const ip = "192.0.2.18"
	id := f.host(ip)
	banners := NewBannerRepository(f.db)
	cert := &Certificate{HostID: id, Port: webPort, SubjectCN: strPtr(webName), Fingerprint: "aa"}
	read := func() {
		t.Helper()
		cert.Read = f.read(time.Now())
		requireHeld(t)(banners.UpsertCertificate(f.ctx, ip, cert))
	}
	names := func(at time.Time) []string {
		t.Helper()
		all, err := NewHostRepository(f.db).HostEvidence(f.ctx, []uuid.UUID{id}, at)
		require.NoError(t, err)
		require.Len(t, all[id].Certificates, 1)
		return all[id].Certificates[0].DNSNames
	}
	read()
	// PostgreSQL rounds to microseconds, which would store a time after the evaluated one.
	readAt := cert.Read.ObservedAt.Truncate(time.Microsecond)
	requireHeld(t)(banners.SetCertificateDNSNames(f.ctx, ip, cert, []string{webName}))
	read()
	assert.Equal(t, []string{webName}, names(time.Now()), "the same certificate, read again")

	const day = 24 * time.Hour
	for age, want := range map[time.Duration]int{30*day - time.Hour: 1, 30 * day: 0, 40 * day: 0} {
		f.exec(`UPDATE certificates SET dns_checked_at = now() - make_interval(secs => $2) WHERE host_id = $1`,
			id, age.Seconds())
		assert.Len(t, names(time.Now()), want, "looked up %s ago", age)
	}
	f.exec(`UPDATE certificates SET dns_checked_at = $2, origin.observed_at = $3 WHERE host_id = $1`,
		id, readAt.Add(time.Minute), readAt)
	assert.Empty(t, names(readAt.Add(time.Second)), "looked up after the evaluated time")
	assert.Len(t, names(readAt.Add(time.Minute)), 1)

	requireHeld(t)(banners.SetCertificateDNSNames(f.ctx, ip, cert, []string{webName}))
	f.reclaim(id)
	read()
	assert.Empty(t, names(time.Now()), "looked up in the ended period")
}

func TestEvidenceOfUnknownTime(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	const ip = "192.0.2.18"
	id := f.host(ip)
	banners := NewBannerRepository(f.db)
	for _, tc := range []struct {
		name  string
		read  EvidenceRead
		known bool
	}{
		{"no time", f.read(time.Time{}), false},
		{"an hour ahead", f.read(time.Now().Add(time.Hour)), false},
		{"no snapshot", EvidenceRead{ObservedAt: time.Now()}, false},
		{"four minutes ahead", f.read(time.Now().Add(4 * time.Minute)), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requireHeld(t)(banners.UpsertPortBanner(f.ctx, ip, webGrab(id, tc.read, nasTitle, "x")))
			requireHeld(t)(banners.UpsertCertificate(f.ctx, ip,
				&Certificate{HostID: id, Port: webPort, SubjectCN: strPtr(webName), Read: tc.read}))
			evidence := f.evidence(id)
			assert.Equal(t, tc.known, len(evidence.HTTPTitles) > 0)
			assert.Equal(t, tc.known, len(evidence.Certificates) > 0)
			rows, err := banners.ListPortBanners(f.ctx, id)
			require.NoError(t, err)
			require.Len(t, rows, 1, "stays available for inspection")
		})
	}
	requireHeld(t)(banners.UpsertPortBanner(f.ctx, ip, webGrab(id, EvidenceRead{}, "Unknown", "x")))
	assert.Equal(t, []string{nasTitle}, f.evidence(id).HTTPTitles, "an unknown read replaces no known one")
}

// All evidence of a batch comes from one snapshot: a port that closes during the
// read does not take its certificate and leave its title.
func TestHostEvidenceReadsOneState(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	const ip = "192.0.2.21"
	id := f.host(ip)
	f.observeWeb(id, ip, time.Now().Add(-time.Hour))
	window := f.db.evidenceWindow(time.Now())
	tx, err := f.db.beginSnapshot(f.ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	ids := []uuid.UUID{id}
	signals, err := readDeviceTypeSignals(f.ctx, tx, ids, window)
	require.NoError(t, err)
	require.NotEmpty(t, signals[id].HTTPTitles)
	f.listener(id, webPort, "closed", time.Now().Add(-time.Minute))
	certificates := 0
	require.NoError(t, readCurrentCertificates(f.ctx, tx, ids, window,
		func(uuid.UUID, bool, *CurrentCertificate) { certificates++ }))
	assert.Equal(t, 1, certificates)
	_, err = tx.ExecContext(f.ctx, `UPDATE hosts SET status = 'down'`)
	require.Error(t, err, "the read cannot write")
	assert.Empty(t, f.evidence(id).Certificates)
}

// Each eligible value comes with the endpoint, time and source it was read from.
func TestHostEvidenceNamesTheEndpoint(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	for name, ip := range map[string]string{"IPv4": "192.0.2.23", "IPv6": "2001:db8:2156::23"} {
		t.Run(name, func(t *testing.T) {
			g := *f
			g.t = t
			id := g.host(ip)
			banners, now := NewBannerRepository(g.db), time.Now().Truncate(time.Microsecond)
			at := func(source, transport string, port int, age time.Duration) EvidenceEndpoint {
				return EvidenceEndpoint{Source: source, Address: ip, Transport: transport, Port: port,
					ObservedAt: now.Add(-age)}
			}
			grab := webGrab(id, g.read(now.Add(-time.Hour)), nasTitle, "nas")
			grab.ServiceGuessed, grab.Version = true, strPtr("1.2")
			requireHeld(t)(banners.UpsertPortBanner(g.ctx, ip, grab))
			script := &PortBanner{HostID: id, Port: webPort, Protocol: ProtocolTCP, HTTPTitle: strPtr("Login"),
				Read: g.read(now.Add(-time.Minute))}
			requireHeld(t)(banners.UpsertNSEPortData(g.ctx, ip, script))
			udp := &PortBanner{HostID: id, Port: 53, Protocol: ProtocolUDP, RawBanner: strPtr("dnsmasq"),
				Read: g.read(now.Add(-2 * time.Minute))}
			requireHeld(t)(banners.UpsertNSEPortData(g.ctx, ip, udp))
			ended := webGrab(id, g.read(now.Add(-time.Hour)), "Ended", "x")
			ended.Port = 81
			requireHeld(t)(banners.UpsertPortBanner(g.ctx, ip, ended))
			g.listener(id, 81, "closed", now.Add(-time.Minute))
			requireHeld(t)(banners.UpsertCertificate(g.ctx, ip, &Certificate{HostID: id, Port: webPort,
				SubjectCN: strPtr(webName), Read: g.read(now.Add(-3 * time.Minute))}))

			evidence := g.evidence(id)
			for i := range evidence.Reads {
				evidence.Reads[i].ObservedAt = evidence.Reads[i].ObservedAt.Local()
			}
			assert.Equal(t, []PortRead{
				{EvidenceEndpoint: at(SourceNmapScript, "udp", 53, 2*time.Minute), Banner: "dnsmasq"},
				{EvidenceEndpoint: at(SourceBannerGrab, "tcp", webPort, time.Hour), Service: "http",
					ServiceGuessed: true, Version: "1.2", Banner: "HTTP 200 http - " + nasTitle, HTTPTitle: nasTitle,
					HTTPHeaders: JSONB(`{"Server": "nas"}`)},
				{EvidenceEndpoint: at(SourceNmapScript, "tcp", webPort, time.Minute), HTTPTitle: "Login"},
			}, evidence.Reads)
			require.Len(t, evidence.Certificates, 1)
			cert := evidence.Certificates[0].EvidenceEndpoint
			cert.ObservedAt = cert.ObservedAt.Local()
			assert.Equal(t, at(SourceCertificate, "tcp", webPort, 3*time.Minute), cert)
		})
	}
}

// A closure counts from when the scan saw it. Imported reports are stored later.
func TestClosureTimeIsTheObservation(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	const ip = "192.0.2.22"
	id := f.host(ip)
	now := time.Now()
	f.observeWeb(id, ip, now.Add(-10*24*time.Hour))
	f.scanned(id, ip, f.read(now.Add(-20*24*time.Hour)), webPort, "closed")
	port, _ := f.eligible(id)
	assert.True(t, port, "a report from before the read")
	f.scanned(id, ip, f.read(now.Add(-5*24*time.Hour)), webPort, "closed")
	port, _ = f.eligible(id)
	assert.False(t, port)
}
