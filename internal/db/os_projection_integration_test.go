//go:build integration

package db

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

func TestCatalogOSInventory(t *testing.T) {
	p := newPrecedence(t)
	const ip = "192.0.2.77"
	id, other := p.host(ip), p.host("192.0.2.78")
	p.exec("UPDATE hosts SET device_type='phone', device_type_source='manual'")
	snapshot, err := p.hosts.MDNSSnapshot(p.ctx)
	require.NoError(t, err)
	requireHeld(t)(p.hosts.SaveMDNSServices(p.ctx, ip, snapshot, time.Now(),
		[]MDNSService{{Type: "_airplay._tcp", Port: 7000, Model: "AppleTV6,2"}}))
	check := func(expected int) {
		t.Helper()
		coverage, err := p.hosts.HostCoverage(p.ctx, nil)
		require.NoError(t, err)
		assert.Equal(t, expected, coverage.MissingOS)
		filter := &HostFilters{Expr: &FilterExpr{Field: "missing", Cmp: "is", Value: MissingOS}}
		ids, err := p.hosts.ListHostIDs(p.ctx, filter, 0)
		require.NoError(t, err)
		assert.Len(t, ids, expected)
		assert.Contains(t, ids, other)
	}
	check(1)
	page, total, err := p.hosts.ListHosts(p.ctx, &HostFilters{OSFamily: "tvOS", SortBy: "os_family"}, 0, 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, page, 1)
	assert.Equal(t, id, page[0].ID)
	assert.Equal(t, new("tvOS"), page[0].OSName)
	assert.Equal(t, []string{"apple-tvos accepted"}, p.current(id))

	requireHeld(t)(p.hosts.SaveMDNSServices(p.ctx, ip, snapshot, time.Now(),
		[]MDNSService{{Type: "_airplay._tcp", Port: 7000, Model: "AppleTV6,2", Version: "18.2"}}))
	check(1)
	page, _, err = p.hosts.ListHosts(p.ctx, &HostFilters{OSFamily: "tvOS"}, 0, 10)
	require.NoError(t, err)
	require.Len(t, page, 1)
	assert.Equal(t, new("18.2"), page[0].OSVersion)

	p.exec("UPDATE address_periods SET period = period + 1000 WHERE ip_address=$1::inet", ip)
	check(2)
	assert.Empty(t, p.current(id))
}

func TestSortByShownOS(t *testing.T) {
	p := newPrecedence(t)
	a, b := p.host("192.0.2.21"), p.host("192.0.2.22")
	p.pin(a, &ManualOS{Family: "Linux", Name: "Ubuntu", Version: "24.04"})
	p.pin(b, &ManualOS{Family: "Linux", Name: "Debian", Version: "12"})
	for order, want := range map[string]uuid.UUID{"asc": b, "desc": a} {
		filters := &HostFilters{SortBy: "os_family", SortOrder: order, OSFamily: "Linux"}
		page, total, err := p.hosts.ListHosts(p.ctx, filters, 0, 1)
		require.NoError(t, err)
		require.EqualValues(t, 2, total)
		require.Len(t, page, 1)
		assert.Equal(t, want, page[0].ID)
	}
}

func TestStoredOSGuesses(t *testing.T) {
	p := newPrecedence(t)
	ap := p.host("192.0.2.21")
	printer := p.host("192.0.2.22")
	unreliable := p.host("192.0.2.23")
	empty := p.host("192.0.2.24")
	ids := []uuid.UUID{ap, printer, unreliable, empty}
	// Seed the old schema directly. No new scan or repair of hosts is needed.
	for _, tc := range []struct {
		id                  uuid.UUID
		family, name, class string
		ports               bool
	}{
		{ap, "Linux", "Example file server (Linux 4.14)", "storage misc", true},
		{printer, "Android", "Android 4.1.1", "phone", true},
		{unreliable, "Windows", "Windows", "general purpose", false},
		{empty, "", "", "", false},
	} {
		p.exec(`UPDATE hosts SET os_family = $2, os_name = $3, os_detected_at = now(), os_method = 'nmap'
			WHERE id = $1`, tc.id, tc.family, tc.name)
		p.exec(`INSERT INTO identity_observations(host_id, observed_at, address, source, period, evidence)
			SELECT id, os_detected_at, ip_address, 'host-os', address_period(ip_address),
				jsonb_build_array(jsonb_build_object('signal', 'os', 'family', os_family, 'name', os_name,
					'device_class', $2::text, 'open_and_closed_tcp', $3::boolean, 'accuracy', 100))
			FROM hosts WHERE id = $1`, tc.id, tc.class, tc.ports)
	}
	p.exec(`UPDATE hosts SET device_type = 'printer', device_type_source = 'manual' WHERE id = $1`, printer)
	assert.Equal(t, new("Linux"), p.resolve(ap).Identity.OS.Family)
	for _, id := range ids[1:] {
		assert.Equal(t, identity.AnswerUnidentified, p.resolve(id).Identity.OS.State)
	}
	coverage, err := p.hosts.HostCoverage(p.ctx, nil)
	require.NoError(t, err)
	assert.Zero(t, coverage.MissingOS)
	assert.Equal(t, 3, coverage.OSUndetermined)
	families, err := NewStatsRepository(p.db).HostsByOSFamily(p.ctx)
	require.NoError(t, err)
	assert.Equal(t, []OSFamilyCount{{Family: "Linux", Count: 1}}, families)
	got, err := p.hosts.ListHostIDs(p.ctx, &HostFilters{OSFamily: OSFamilyUnknown}, 0)
	require.NoError(t, err)
	assert.Empty(t, got)
	page, total, err := p.hosts.ListHosts(p.ctx, &HostFilters{SortBy: "os_family", SortOrder: "asc"}, 0, 1)
	require.NoError(t, err)
	require.EqualValues(t, 4, total)
	require.Len(t, page, 1)
	assert.Equal(t, ap, page[0].ID)
	assert.Equal(t, new("Linux"), page[0].OSFamily)
	assert.Nil(t, page[0].OSName)
	smart := NewSmartScanRepository(p.db)
	up, err := smart.UpHostsByOSFamily(p.ctx)
	require.NoError(t, err)
	assert.Equal(t, []OSFamilyCount{{Family: "Linux", Count: 1}}, up)
	knowledge, err := smart.Knowledge(p.ctx, ids)
	require.NoError(t, err)
	require.Len(t, knowledge, 4)
	for id, k := range knowledge {
		assert.False(t, k.OSDue)
		assert.Equal(t, id == ap, k.HasOS())
		assert.Nil(t, k.Name)
		assert.Nil(t, k.Accuracy)
	}
	scheduled, err := NewSchedulerRepository(p.db).HostsForScheduledScan(p.ctx,
		ScheduledScanFilter{OSFamily: []string{"linux"}})
	require.NoError(t, err)
	require.Len(t, scheduled, 1)
	assert.Equal(t, ap, scheduled[0].ID)
	assert.Nil(t, scheduled[0].OSName)
	_, err = p.hosts.ConfirmOS(p.ctx, printer, SeenOS{Family: "Android", Name: "Android 4.1.1"})
	require.ErrorContains(t, err, "no detected OS")
	p.pin(ap, &ManualOS{Family: "BSD"})
	p.pin(ap, nil)
	assert.Equal(t, [3]string{"Linux", "", ""}, p.os(ap))
}

func TestRejectedOSReaders(t *testing.T) {
	p := newPrecedence(t)
	id := p.host("192.0.2.12")
	p.exec(`UPDATE hosts SET vendor='Apple',exclude_scheduled_scans=true, last_seen=now() WHERE id=$1`, id)
	p.detect(id, detection{"Android", "Android", "", hoursAgo(1)})
	require.Equal(t, identity.AnswerAccepted, p.resolve(id).Identity.OS.State, "a display vendor cannot veto a match")
	p.exec(`UPDATE hosts SET mac_address='02:00:5e:00:53:12' WHERE id=$1`, id)
	p.exec(`SELECT record_adapter_sighting(ip_address,mac_address,vendor,now(),NULL) FROM hosts WHERE id=$1`, id)
	require.Equal(t, identity.AnswerUnidentified, p.resolve(id).Identity.OS.State)
	host, err := p.hosts.GetHost(p.ctx, id)
	require.NoError(t, err)
	assert.Nil(t, host.OSFamily)
	assert.Equal(t, 10, liveHostScore(t, p.ctx, p.hosts, id))
	skips, err := p.hosts.BatchSkips(p.ctx, HostFilters{ScheduledScan: true, OSFamily: "Android"}, 0, nil)
	require.NoError(t, err)
	assert.Empty(t, skips)
	signals, _, err := p.hosts.LoadDeviceTypeSignals(p.ctx, id)
	require.NoError(t, err)
	assert.Empty(t, signals.OSFamily)
	assert.NotEqual(t, devicetype.Phone, devicetype.Classify(signals).Type)
	require.NoError(t, p.hosts.RefreshDeviceType(p.ctx, id))
	assert.NotEqual(t, string(devicetype.Phone), p.role(id)[0])
	job := p.job("completed", 1, "example")
	p.port(job, id, 80, "closed", "")
	repo := NewScanRepository(p.db)
	rows, _, err := repo.GetScanResults(p.ctx, job, 0, 10, "")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Empty(t, rows[0].OSFamily)
	rows, err = repo.GetAllScanResults(p.ctx, job)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Empty(t, rows[0].OSFamily)
}

func TestOSMatcherAndExport(t *testing.T) {
	p := newPrecedence(t)
	id := p.host("192.0.2.16")
	p.detect(id, detection{"Linux", "Ubuntu", "", hoursAgo(1)})
	catalog, err := p.identity.supportCatalog(p.ctx)
	require.NoError(t, err)
	calls := 0
	catalog.Rules.Match = func(_ uuid.UUID, h *HostEvidence) ([]identity.Report, error) {
		calls++
		return []identity.Report{{Source: "snmp", Strength: identity.StrengthHint, Kind: "os",
			Endpoint: identity.Endpoint{Address: h.Address}, ObservedAt: hoursAgo(1),
			Target: identity.Target{ProductID: "debian"}, Release: identity.Release{Family: "Linux"}}}, nil
	}
	reader := p.db.WithIdentityCatalog(func(context.Context) (SupportCatalog, error) { return catalog, nil })
	read, err := NewIdentityRepository(reader).BeginInventory(p.ctx)
	require.NoError(t, err)
	defer read.Close()
	ctx := read.Context(p.ctx)
	for range 2 {
		page, _, err := NewHostRepository(reader).ListHosts(ctx, &HostFilters{OSFamily: "Linux"}, 0, 1)
		require.NoError(t, err)
		require.Len(t, page, 1)
		assert.Equal(t, new("Ubuntu"), page[0].OSName)
	}
	// Display-name exports first filter IDs, then load those IDs by page.
	byID, err := NewHostRepository(reader).ListHostsByID(ctx, []uuid.UUID{id})
	require.NoError(t, err)
	require.Len(t, byID, 1)
	assert.Equal(t, new("Ubuntu"), byID[0].OSName)
	assert.Equal(t, 1, calls)
	resolved, err := read.Identities(ctx, []uuid.UUID{id})
	require.NoError(t, err)
	device, ok := resolved[id]
	require.True(t, ok)
	assert.Equal(t, new("Ubuntu"), device.OS.Label)
	require.Len(t, device.OS.Suggestions, 1)
	assert.Equal(t, new("debian"), device.OS.Suggestions[0].ProductID)
	require.NotNil(t, device.OS.NmapGuess)
	assert.Equal(t, "Ubuntu", device.OS.NmapGuess.Name)
	assert.Equal(t, p.resolve(id).Identity.Hardware.State, device.Hardware.State)
	read.Close()
	next, err := NewIdentityRepository(reader).BeginInventory(p.ctx)
	require.NoError(t, err)
	defer next.Close()
	_, err = next.Identities(next.Context(p.ctx), []uuid.UUID{id})
	require.NoError(t, err)
	assert.Equal(t, 2, calls, "a new request must run the matcher again")
}

func TestUncachedOSReportsAcrossReaders(t *testing.T) {
	p := newPrecedence(t)
	const ip = "192.0.2.43"
	imported, smb := p.host(ip), p.host("192.0.2.44")
	p.settle()
	p.report(imported, ip, "Ubuntu", "", hoursAgo(1))
	p.exec(`INSERT INTO identity_observations(host_id,address,observed_at,period,source,evidence)
		SELECT id,ip_address,now(),address_period(ip_address),'smb',
		'[{"signal":"os","family":"Windows","name":"Windows Server","method":"smb"}]'
		FROM hosts WHERE id=$1`, smb)
	want := map[uuid.UUID]string{imported: "Ubuntu", smb: "Windows Server"}
	for id, name := range want {
		assert.Equal(t, &name, p.resolve(id).Identity.OS.Label)
		row, err := p.hosts.GetHost(p.ctx, id)
		require.NoError(t, err)
		assert.Equal(t, &name, row.OSName)
		signals, _, err := p.hosts.LoadDeviceTypeSignals(p.ctx, id)
		require.NoError(t, err)
		assert.Equal(t, name, signals.OSName)
		assert.True(t, signals.OSReported)
	}
	page, _, err := p.hosts.ListHosts(p.ctx, &HostFilters{}, 0, 10)
	require.NoError(t, err)
	scheduled, err := NewSchedulerRepository(p.db).HostsForScheduledScan(p.ctx, ScheduledScanFilter{})
	require.NoError(t, err)
	for _, rows := range [][]*Host{page, scheduled} {
		require.Len(t, rows, 2)
		for _, h := range rows {
			assert.Equal(t, new(want[h.ID]), h.OSName)
		}
	}
}

func TestLegacySMBReadSurvivesSameNamedFingerprint(t *testing.T) {
	p := newPrecedence(t)
	id := p.host("192.0.2.45")
	p.exec(`INSERT INTO identity_observations(host_id,address,observed_at,period,source,evidence)
		SELECT id,ip_address,now()-interval '2 hours',address_period(ip_address),'host-os',
		'[{"signal":"os","family":"Windows","name":"Windows Server","method":"smb"}]'
		FROM hosts WHERE id=$1`, id)
	p.detect(id, detection{"Windows", "Windows Server", "", hoursAgo(1)})
	p.exec(`UPDATE identity_observations SET evidence=jsonb_set(evidence,'{0,open_and_closed_tcp}','false')
		WHERE host_id=$1 AND evidence->0->>'method' IS DISTINCT FROM 'smb'`, id)
	got := p.resolve(id).Identity.OS
	require.Equal(t, identity.AnswerAccepted, got.State)
	assert.Equal(t, "smb", got.Evidence.Source)
	assert.NotNil(t, got.NmapGuess)
}

func TestStandaloneSMBDetection(t *testing.T) {
	p := newPrecedence(t)
	const ip = "192.0.2.46"
	id := p.host(ip)
	p.exec(`INSERT INTO identity_observations(host_id,address,observed_at,period,source,evidence)
		SELECT id,ip_address,now()-interval '2 hours',address_period(ip_address),'smb',
		'[{"signal":"os","family":"Windows","name":"Windows Server","method":"smb"}]'
		FROM hosts WHERE id=$1`, id)
	smart := NewSmartScanRepository(p.db)
	check := func() {
		t.Helper()
		knowledge, err := smart.Knowledge(p.ctx, []uuid.UUID{id})
		require.NoError(t, err)
		assert.False(t, knowledge[id].OSDue)
		assert.Equal(t, new("Windows"), knowledge[id].Family)
		counts, err := smart.SuggestionCounts(p.ctx, ip)
		require.NoError(t, err)
		assert.Zero(t, counts.NoOSInfo)
		got := p.evidence(id).Detection
		assert.Equal(t, "Windows Server", got.Name)
		assert.Equal(t, "Windows", got.Family)
	}
	check()
	// A more recent failed attempt renews the check without hiding a
	// still eligible SMB report that would be due for renewal on its own.
	p.exec(`UPDATE identity_observations SET observed_at=now()-interval '22 days'
		WHERE host_id=$1 AND source='smb'`, id)
	p.detect(id, detection{At: hoursAgo(1)})
	check()
	p.exec(`DELETE FROM identity_observations WHERE host_id=$1 AND source='smb'`, id)
	knowledge, err := smart.Knowledge(p.ctx, []uuid.UUID{id})
	require.NoError(t, err)
	assert.False(t, knowledge[id].OSDue, "even an empty fingerprint is a recent attempt")
	assert.False(t, knowledge[id].HasOS())
}

func TestRejectedSMBDoesNotChangeFingerprintWeight(t *testing.T) {
	p := newPrecedence(t)
	id := p.host("192.0.2.47")
	p.exec(`INSERT INTO identity_observations(host_id,address,observed_at,period,source,evidence)
		SELECT id,ip_address,now()-interval '2 hours',address_period(ip_address),'smb',
		'[{"signal":"os","family":"Linux","name":"Debian","method":"smb","accuracy":60}]'
		FROM hosts WHERE id=$1`, id)
	p.detect(id, detection{"Linux", "Ubuntu", "", hoursAgo(1)})
	p.reject(id, "debian")
	signals, _, err := p.hosts.LoadDeviceTypeSignals(p.ctx, id)
	require.NoError(t, err)
	assert.Equal(t, "Ubuntu", signals.OSName)
	assert.Equal(t, 100, signals.OSAccuracy)
	assert.Equal(t, "general purpose", signals.OSDeviceClass)
	assert.Equal(t, devicetype.OSPortsOpenAndClosed, signals.OSPortEvidence)
}

func TestRejectedSMBIsHiddenFromRules(t *testing.T) {
	p := newPrecedence(t)
	id := p.host("192.0.2.49")
	ids := []uuid.UUID{id}
	p.exec(`INSERT INTO identity_observations(host_id,address,observed_at,period,source,evidence)
		SELECT id,ip_address,now()-interval '2 hours',address_period(ip_address),'host-os',
		'[{"signal":"os","family":"Linux","name":"Debian","method":"smb"}]'
		FROM hosts WHERE id=$1`, id)
	catalog, err := identity.DefaultCatalog()
	require.NoError(t, err)
	devices, err := identity.DefaultDeviceRecognition()
	require.NoError(t, err)
	check := func(want string) {
		t.Helper()
		read, err := p.hosts.NamedEvidence(p.ctx, ids, time.Now())
		require.NoError(t, err)
		assert.Equal(t, want, read[id].Detection.Name, "standalone rule preview")
		called := false
		_, err = NewIdentityRepository(p.db).ResolverInputs(p.ctx, ids, time.Now(), ResolverRules{
			Catalog: catalog, Devices: devices,
			Match: func(_ uuid.UUID, evidence *HostEvidence) ([]identity.Report, error) {
				called = true
				assert.Equal(t, want, evidence.Detection.Name, "inventory rules")
				return nil, nil
			},
		})
		require.NoError(t, err)
		assert.True(t, called)
	}
	check("Debian")
	// A legacy SMB row and a fingerprint can share the stored host-os source.
	p.detect(id, detection{"Linux", "Linux 5.4", "", hoursAgo(1)})
	check("Debian")
	p.reject(id, "debian")
	check("Linux 5.4")
	raw := p.evidence(id)
	assert.Equal(t, "Debian", raw.Detection.Name, "the original report remains available")
	assert.Equal(t, new("Linux"), p.resolve(id).Identity.OS.Family)

	// Detection refresh has its own entry point and runs rules while it
	// resolves the raw observations, before updating cached OS fields.
	called := false
	reader := p.db.WithIdentityCatalog(func(context.Context) (SupportCatalog, error) {
		return SupportCatalog{
			Products: catalog.ProductInfo,
			Rules: ResolverRules{Catalog: catalog, Devices: devices,
				Match: func(_ uuid.UUID, e *HostEvidence) ([]identity.Report, error) {
					called = true
					assert.Equal(t, "Linux 5.4", e.Detection.Name)
					return nil, nil
				}},
		}, nil
	})
	window := reader.evidenceWindow(time.Now())
	_, err = reader.resolveDetections(p.ctx, reader, catalog, ids, window, detectionOptions{})
	require.NoError(t, err)
	assert.True(t, called)
}

func TestRejectedSMBFingerprintFallbackUsesResolvedTarget(t *testing.T) {
	p := newPrecedence(t)
	catalog, err := identity.DefaultCatalog()
	require.NoError(t, err)
	devices, err := identity.DefaultDeviceRecognition()
	require.NoError(t, err)
	for i, tc := range []struct{ name, fingerprint, want string }{
		{"same name", "Debian", ""},
		{"versioned name", "Debian 11", ""},
		{"independent name", "Linux 5.4", "Linux 5.4"},
	} {
		for j, order := range []string{"fingerprint older", "fingerprint newer"} {
			t.Run(tc.name+"/"+order, func(t *testing.T) {
				id := p.host(fmt.Sprintf("192.0.2.%d", 100+i*2+j))
				ids := []uuid.UUID{id}
				smbAt, fingerprintAt := hoursAgo(1), hoursAgo(2)
				if j == 1 {
					smbAt, fingerprintAt = fingerprintAt, smbAt
				}
				p.exec(`INSERT INTO identity_observations(host_id,address,observed_at,period,source,evidence)
					SELECT id,ip_address,$2,address_period(ip_address),'smb',
					'[{"signal":"os","family":"Linux","name":"Debian","method":"smb"}]'
					FROM hosts WHERE id=$1`, id, smbAt)
				p.detect(id, detection{"Linux", tc.fingerprint, "", fingerprintAt})
				p.reject(id, "debian")

				preview, err := p.hosts.NamedEvidence(p.ctx, ids, time.Now())
				require.NoError(t, err)
				assert.Equal(t, tc.want, preview[id].Detection.Name, "preview")
				called := false
				rules := ResolverRules{Catalog: catalog, Devices: devices,
					Match: func(_ uuid.UUID, e *HostEvidence) ([]identity.Report, error) {
						called = true
						assert.Equal(t, tc.want, e.Detection.Name, "live rules")
						return nil, nil
					}}
				reader := p.db.WithIdentityCatalog(func(context.Context) (SupportCatalog, error) {
					return SupportCatalog{Products: catalog.ProductInfo, Rules: rules}, nil
				})
				window := reader.evidenceWindow(time.Now())
				_, err = reader.resolveDetections(p.ctx, reader, catalog, ids, window, detectionOptions{})
				require.NoError(t, err)
				assert.True(t, called)
			})
		}
	}
}

func TestNewerFingerprintAfterSMB(t *testing.T) {
	p := newPrecedence(t)
	id := p.host("192.0.2.48")
	p.exec(`INSERT INTO identity_observations(host_id,address,observed_at,period,source,evidence)
		SELECT id,ip_address,now()-interval '4 hours',address_period(ip_address),'smb',
		'[{"signal":"os","family":"Windows","name":"Windows Server","method":"smb"}]'
		FROM hosts WHERE id=$1`, id)
	for _, tc := range []struct {
		family, name, want string
		age                int
	}{
		{"Windows", "Windows 10", "Windows Server", 3},
		{"Linux", "Ubuntu", "Ubuntu", 2},
		{"Linux", "Linux 6.1", "", 1},
	} {
		p.detect(id, detection{tc.family, tc.name, "", hoursAgo(tc.age)})
		if tc.want != "" {
			assert.Equal(t, tc.want, p.evidence(id).Detection.Name)
		} else {
			assert.Equal(t, tc.name, p.evidence(id).Detection.Name)
		}
		got := p.resolve(id).Identity.OS
		if tc.want == "" {
			assert.Nil(t, got.Label)
			assert.Equal(t, new("Linux"), got.Family)
		} else {
			assert.Equal(t, new(tc.want), got.Label)
		}
		require.NotNil(t, got.NmapGuess)
		assert.Equal(t, tc.name, got.NmapGuess.Name)
	}
}

func TestAcceptedGuessKeepsClassifierSignals(t *testing.T) {
	p := newPrecedence(t)
	id := p.host("192.0.2.49")
	for i, tc := range []struct{ family, name string }{
		{"Linux", "Ubuntu"},
		{"macOS", "Apple macOS 14.5 (Sonoma) (Darwin 23.5.0)"},
	} {
		p.detect(id, detection{tc.family, tc.name, "", hoursAgo(3 - i)})
		s, _, err := p.hosts.LoadDeviceTypeSignals(p.ctx, id)
		require.NoError(t, err)
		assert.Equal(t, tc.name, s.OSName)
		assert.Equal(t, 100, s.OSAccuracy)
		assert.Equal(t, "general purpose", s.OSDeviceClass)
		want := devicetype.Signals{OSName: tc.name, OSFamily: tc.family, OSDeviceClass: "general purpose",
			OSAccuracy: 100, OSPortEvidence: devicetype.OSPortsOpenAndClosed}
		assert.Equal(t, devicetype.Classify(want).Scores, devicetype.Classify(s).Scores, tc.name)
	}
	p.detect(id, detection{"Windows", "Microsoft Windows Server 2019", "", hoursAgo(1)})
	s, _, err := p.hosts.LoadDeviceTypeSignals(p.ctx, id)
	require.NoError(t, err)
	assert.Equal(t, "Windows", s.OSFamily)
	assert.Equal(t, "Microsoft Windows Server 2019", s.OSName)
	assert.Equal(t, "general purpose", s.OSDeviceClass)
	assert.Equal(t, 100, s.OSAccuracy)
	assert.Nil(t, p.resolve(id).Identity.OS.Label)
}

func TestSuggestedFamilyInInventoryOnly(t *testing.T) {
	p := newPrecedence(t)
	id, other := p.host("192.0.2.53"), p.host("192.0.2.54")
	p.pin(other, &ManualOS{Family: "Windows"})
	p.exec(`UPDATE hosts SET device_type='server', device_type_source='manual', last_seen=now() WHERE id=$1`, id)
	p.exec(`INSERT INTO identity_observations(host_id,address,observed_at,period,source,evidence)
		SELECT id,ip_address,now() - age,address_period(ip_address),source,
			jsonb_build_array(jsonb_build_object('signal','os','family',family))
		FROM hosts CROSS JOIN (VALUES
			('source-a','Linux',interval '2 hours'),
			('source-b','Linux',interval '1 hour'),
			('source-c','Windows',interval '1 minute')
		) AS evidence(source,family,age) WHERE id=$1`, id)
	a := p.resolve(id).Identity.OS
	require.Equal(t, identity.AnswerUnidentified, a.State)
	require.Len(t, a.Suggestions, 2)
	assert.Equal(t, "Linux", a.Suggestions[0].Label)
	assert.Nil(t, a.Family)
	read, err := p.identity.BeginInventory(p.ctx)
	require.NoError(t, err)
	defer read.Close()
	ctx := read.Context(p.ctx)
	page, total, err := p.hosts.ListHosts(ctx, &HostFilters{SortBy: "os_family", SortOrder: "asc"}, 0, 1)
	require.NoError(t, err)
	require.EqualValues(t, 2, total)
	require.Len(t, page, 1)
	assert.Equal(t, id, page[0].ID)
	resolved, err := read.Identities(ctx, []uuid.UUID{id})
	require.NoError(t, err)
	view, ok := resolved[id]
	require.True(t, ok)
	assert.Equal(t, a.Suggestions, view.OS.Suggestions)
	assert.Equal(t, new("Linux"), view.OS.DisplayFamily())
	ids, err := p.hosts.ListHostIDs(p.ctx, &HostFilters{OSFamily: "Linux"}, 0)
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{id}, ids)
	families, err := NewStatsRepository(p.db).HostsByOSFamily(p.ctx)
	require.NoError(t, err)
	assert.ElementsMatch(t, []OSFamilyCount{{Family: "Linux", Count: 1}, {Family: "Windows", Count: 1}}, families)
	signals, _, err := p.hosts.LoadDeviceTypeSignals(p.ctx, id)
	require.NoError(t, err)
	assert.Empty(t, signals.OSFamily)
	assert.False(t, signals.OSReported)
	knowledge, err := NewSmartScanRepository(p.db).Knowledge(p.ctx, []uuid.UUID{id})
	require.NoError(t, err)
	assert.False(t, knowledge[id].HasOS())
	assert.Equal(t, 25, liveHostScore(t, p.ctx, p.hosts, id), "only the known device type earns points")
	coverage, err := p.hosts.HostCoverage(p.ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, 1, coverage.MissingOS)
	missing, err := p.hosts.ListHostIDs(p.ctx, &HostFilters{Expr: &FilterExpr{
		Field: "missing", Cmp: "is", Value: "os"}}, 0)
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{id}, missing)
	_, err = p.hosts.ConfirmOS(p.ctx, id, SeenOS{Family: "Linux"})
	require.ErrorContains(t, err, "no detected OS")
}

func TestOSApplicabilityInventory(t *testing.T) {
	p := newPrecedence(t)
	printer, nas := p.host("192.0.2.71"), p.host("192.0.2.72")
	server := p.host("192.0.2.73")
	p.host("192.0.2.74")
	p.settle()
	for id, role := range map[uuid.UUID]string{printer: "printer", nas: "nas", server: "server"} {
		p.exec("UPDATE hosts SET device_type=$2,device_type_source='manual' WHERE id=$1", id, role)
	}
	p.detect(printer, detection{"Linux", "Lovebox", "", hoursAgo(1)})
	p.report(nas, "192.0.2.72", "DSM", "7.2", hoursAgo(1))
	check := func() {
		t.Helper()
		coverage, err := p.hosts.HostCoverage(p.ctx, nil)
		require.NoError(t, err)
		assert.Equal(t, 1, coverage.OSGeneral)
		assert.Equal(t, 1, coverage.OSUndetermined)
		assert.Equal(t, 1, coverage.MissingOS)
		families, err := NewStatsRepository(p.db).HostsByOSFamily(p.ctx)
		require.NoError(t, err)
		assert.ElementsMatch(t, []OSFamilyCount{{Family: "DSM", Count: 1}, {Family: "Unknown", Count: 1}}, families)
		for group, id := range map[string]uuid.UUID{"Unknown": server, "DSM": nas, "synology dsm": nas, "dsm": nas} {
			ids, err := p.hosts.ListHostIDs(p.ctx, &HostFilters{OSFamily: group}, 0)
			require.NoError(t, err)
			assert.Equal(t, []uuid.UUID{id}, ids)
		}
		page, _, err := p.hosts.ListHosts(p.ctx, &HostFilters{SortBy: "os_family", SortOrder: "asc"}, 0, 1)
		require.NoError(t, err)
		require.Len(t, page, 1)
		assert.Equal(t, nas, page[0].ID)
		assert.Equal(t, new("DSM"), page[0].OSName)
		assert.Nil(t, page[0].OSFamily)
	}
	check()
	_, err := p.hosts.ConfirmOS(p.ctx, nas, SeenOS{Name: "DSM", Version: "7.2"})
	require.NoError(t, err)
	check()
	p.pin(nas, &ManualOS{Name: "DSM", Version: "7.2"})
	check()
}

func TestInferredOSApplicability(t *testing.T) {
	p := newPrecedence(t)
	id := p.host("192.0.2.75")
	p.exec(`UPDATE hosts SET device_type='printer', device_type_source='inferred',
		device_type_confidence=90 WHERE id=$1`, id)
	p.detect(id, detection{"Linux", "Lovebox", "", hoursAgo(1)})
	assert.Equal(t, "embedded", p.resolve(id).Identity.OS.Applicability)
	p.exec(`UPDATE hosts SET device_type_confidence=1 WHERE id=$1`, id)
	assert.Equal(t, "undetermined", p.resolve(id).Identity.OS.Applicability)
	p.exec(`UPDATE hosts SET device_type_confidence=90, device_type_evidence=
		'[{"source":"os_guess","points":90,"detail":"Lovebox"}]' WHERE id=$1`, id)
	assert.Equal(t, "undetermined", p.resolve(id).Identity.OS.Applicability)
}

func TestKnowledgeScoreAfterManualEdits(t *testing.T) {
	p := newPrecedence(t)
	id, other := p.host("192.0.2.90"), p.host("192.0.2.91")
	p.exec("UPDATE hosts SET last_seen=now()")
	host, err := p.hosts.SetManualDeviceType(p.ctx, id, new(devicetype.Printer), "")
	require.NoError(t, err)
	assert.Equal(t, 35, host.KnowledgeScore)
	host, err = p.hosts.UpdateHost(p.ctx, id, UpdateHostInput{HardwareOverride: new("virtual")})
	require.NoError(t, err)
	assert.Equal(t, 25, host.KnowledgeScore)
	host, err = p.hosts.UpdateHost(p.ctx, id, UpdateHostInput{HardwareOverride: new("")})
	require.NoError(t, err)
	assert.Equal(t, 35, host.KnowledgeScore)
	_, err = p.hosts.BulkSetDeviceType(p.ctx, []uuid.UUID{id, other}, new(devicetype.Server), "")
	require.NoError(t, err)
	score := func(id uuid.UUID) int { return liveHostScore(t, p.ctx, p.hosts, id) }
	assert.Equal(t, 25, score(id))
	assert.Equal(t, 25, score(other))

	decisions := NewDecisionRepository(p.db)
	decide := func(d identity.OperatorDecision) string {
		t.Helper()
		checked, err := identity.CheckDecision(d, testIdentityCatalog(t).ProductInfo)
		require.NoError(t, err)
		stored, err := decisions.Decide(p.ctx, id, checked)
		require.NoError(t, err)
		return stored.ID
	}
	chosen := decide(identity.OperatorDecision{Action: identity.ActionSelect, Kind: productcatalog.Hardware,
		Scope: identity.HostScope(), Target: identity.Target{ProductID: "wiim-pro"}})
	assert.Equal(t, 55, score(id))
	decide(identity.OperatorDecision{Action: identity.ActionRevoke, Supersedes: []string{chosen}})
	assert.Equal(t, 25, score(id))
}

func TestKnowledgeScoreWithoutOSQuestion(t *testing.T) {
	p := newPrecedence(t)
	id := p.host("192.0.2.87")
	p.port(p.job("completed", 1, "example"), id, 80, "open", "")
	p.exec(`INSERT INTO port_banners(host_id,port,protocol,service) VALUES ($1,80,'tcp','http')`, id)
	for _, tc := range []struct {
		role, shared string
		want         int
	}{
		{"server", "", 50}, {"printer", "", 60}, {"server", "cluster_address", 50},
		{"server", "service_address", 50},
	} {
		p.exec(`UPDATE hosts SET device_type=$2,device_type_source='manual',
			last_seen=now(),kubernetes_role=$3 WHERE id=$1`,
			id, tc.role, tc.shared)
		assert.Equal(t, tc.want, liveHostScore(t, p.ctx, p.hosts, id), tc)
	}
}

func TestSSHAndFingerprintDoNotEstablishApplicability(t *testing.T) {
	p := newPrecedence(t)
	id := p.host("192.0.2.88")
	p.port(p.job("completed", 1, "example"), id, 22, "open", "")
	p.detect(id, detection{"Linux", "Linux 6.1", "", hoursAgo(1)})
	p.exec(`UPDATE hosts SET device_type='server',device_type_source='inferred',device_type_confidence=90,
		device_type_evidence='[{"source":"os_guess","points":60},{"source":"port","points":30}]' WHERE id=$1`, id)
	coverage, err := p.hosts.HostCoverage(p.ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, 1, coverage.OSUndetermined)
	assert.Zero(t, coverage.OSGeneral)
}

func TestUncatalogedOSCountsAsKnown(t *testing.T) {
	p := newPrecedence(t)
	id := p.host("192.0.2.89")
	p.settle()
	p.exec(`UPDATE hosts SET device_type='server', device_type_source='manual', last_seen=now() WHERE id=$1`, id)
	p.report(id, "192.0.2.89", "Example OS", "", hoursAgo(1))
	a := p.resolve(id).Identity.OS
	require.Equal(t, identity.AnswerAccepted, a.State)
	require.Equal(t, new("Example OS"), a.Label)
	require.Nil(t, a.Family)
	require.Nil(t, a.ProductID)
	assert.Equal(t, 35, liveHostScore(t, p.ctx, p.hosts, id))
	coverage, err := p.hosts.HostCoverage(p.ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, 1, coverage.OSGeneral)
	assert.Zero(t, coverage.MissingOS)
	for _, filter := range []*HostFilters{
		{OSFamily: OSFamilyUnknown},
		{Expr: &FilterExpr{Field: "missing", Cmp: "is", Value: "os"}},
	} {
		ids, err := p.hosts.ListHostIDs(p.ctx, filter, 0)
		require.NoError(t, err)
		assert.Empty(t, ids)
	}
	families, err := NewStatsRepository(p.db).HostsByOSFamily(p.ctx)
	require.NoError(t, err)
	assert.Equal(t, []OSFamilyCount{{Family: "Other", Count: 1}}, families)
	rows, _, err := p.hosts.ListHosts(p.ctx, &HostFilters{OSFamily: "Other"}, 0, 1)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, new("Example OS"), rows[0].OSName)
	assert.Nil(t, rows[0].OSFamily)
}

func TestEmbeddedPluginEvidenceWithFingerprint(t *testing.T) {
	p := newPrecedence(t)
	printer, nas := p.host("192.0.2.91"), p.host("192.0.2.92")
	p.port(p.job("completed", 1, "example"), printer, 631, "open", "")
	p.exec(`UPDATE hosts SET vendor='HP', device_type='printer', device_type_source='manual' WHERE id=$1`, printer)
	// A legacy classification has no stored signals. The planner must see
	// the same applicability as inventory even when it reuses plugin evidence.
	p.exec(`UPDATE hosts SET device_type='nas', device_type_source='inferred', device_type_confidence=90
		WHERE id=$1`, nas)
	ids := []uuid.UUID{printer, nas}
	for _, id := range ids {
		p.detect(id, detection{"Linux", "Ubuntu", "", hoursAgo(1)})
		assert.Equal(t, identity.OSEmbedded, p.resolve(id).Identity.OS.Applicability)
	}
	facts, err := p.hosts.ProbeEvidence(p.ctx, ids)
	require.NoError(t, err)
	knowledge, err := NewSmartScanRepository(p.db).Knowledge(p.ctx, ids)
	require.NoError(t, err)
	for id, role := range map[uuid.UUID]string{printer: "printer", nas: "nas"} {
		assert.Equal(t, role, facts[id].Role)
		assert.Equal(t, role, knowledge[id].Evidence.Role)
		assert.False(t, knowledge[id].HasOS(), role)
	}
	host, err := p.hosts.GetHost(p.ctx, printer)
	require.NoError(t, err)
	decision := DecideScan(ScanRequest{Stage: StageIdentify, Now: time.Now()}, host, knowledge[printer], nil, false)
	assert.Equal(t, StageIdentify, decision.Stage)
	assert.Equal(t, "hp.printer", decision.Variant)
}

// A commit after membership selection must not change the page, names,
// aggregate, or answer, even for a host that has left the inventory.
func TestInventoryReadConcurrentChange(t *testing.T) {
	p := newPrecedence(t)
	id := p.host("192.0.2.80")
	p.detect(id, detection{"Linux", "Ubuntu", "", hoursAgo(1)})
	loaded := 0
	p.identity.SupportCatalog = func(ctx context.Context) (SupportCatalog, error) {
		loaded++
		return NewIdentityRepository(p.db).supportCatalog(ctx)
	}
	read, err := p.identity.BeginInventory(p.ctx)
	require.NoError(t, err)
	defer read.Close()
	ctx := read.Context(p.ctx)
	counts, err := p.hosts.ProductCounts(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, counts["ubuntu"])

	// The writer uses a second connection and commits before any page read.
	p.exec("DELETE FROM hosts WHERE id=$1", id)
	f := &HostFilters{Product: "ubuntu", OSFamily: "Linux", SortBy: "os_family"}
	page, total, err := p.hosts.ListHosts(ctx, f, 0, 1)
	require.NoError(t, err)
	require.Len(t, page, 1)
	assert.EqualValues(t, counts["ubuntu"], total)
	assert.Equal(t, id, page[0].ID)
	names, err := p.hosts.ListHostNames(ctx, f)
	require.NoError(t, err)
	require.Len(t, names, 1)
	assert.Equal(t, id, names[0].ID)
	coverage, err := p.hosts.HostCoverage(ctx, f)
	require.NoError(t, err)
	assert.Equal(t, counts["ubuntu"], coverage.Total)
	answers, err := read.Identities(ctx, []uuid.UUID{id})
	require.NoError(t, err)
	assert.Equal(t, new("ubuntu"), answers[id].OS.ProductID)
	assert.Equal(t, 1, loaded)
	read.Close()

	next, err := p.identity.BeginInventory(p.ctx)
	require.NoError(t, err)
	defer next.Close()
	page, total, err = p.hosts.ListHosts(next.Context(p.ctx), f, 0, 1)
	require.NoError(t, err)
	assert.Empty(t, page)
	assert.Zero(t, total)
}

func liveHostScore(t *testing.T, ctx context.Context, repo *HostRepository, id uuid.UUID) int {
	t.Helper()
	host, err := repo.GetHost(ctx, id)
	require.NoError(t, err)
	return host.KnowledgeScore
}
