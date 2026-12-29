//go:build integration

package db

import (
	"fmt"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

func (f *retentionFixture) input(id uuid.UUID, rules ResolverRules) *identity.ResolverInput {
	f.t.Helper()
	page, err := NewIdentityRepository(f.db).ResolverInputs(f.ctx, []uuid.UUID{id}, time.Now(), rules)
	require.NoError(f.t, err)
	require.Contains(f.t, page.Hosts, id)
	return page.Hosts[id]
}

// reported is what the reports about a host say, sorted.
func (f *retentionFixture) reported(id uuid.UUID, rules ResolverRules) []string {
	f.t.Helper()
	in := f.input(id, rules)
	out := make([]string, 0, len(in.Reports))
	for i := range in.Reports {
		r := &in.Reports[i]
		assert.Equal(f.t, in.Host.Period, r.Period)
		assert.Equal(f.t, time.UTC, r.ObservedAt.Location())
		at := ""
		if r.Port != 0 {
			at = fmt.Sprintf("%d/%s", r.Port, r.Transport)
		}
		out = append(out, strings.Join([]string{r.Source, string(r.Strength), at, r.Target.ProductID + r.Target.Label,
			r.Release.Version}, "|"))
	}
	slices.Sort(out)
	return out
}

// product stores what a scan found on an open TCP port.
func (f *retentionFixture) product(id uuid.UUID, ip string, at time.Time, port int, product, version string) {
	f.t.Helper()
	_, err := NewPortScanRepository(f.db).CreateBatch(f.ctx, id, ip, f.read(at), []*PortScan{{
		JobID: f.job("completed", 0, ""), Port: port, Protocol: ProtocolTCP, State: "open",
		ServiceProduct: &product, ServiceVersion: &version,
	}})
	require.NoError(f.t, err)
}

// os stores a detected OS the way scans do since the operator's choice is kept
// elsewhere. The period is that of the address, or NULL if it is not known.
func (f *retentionFixture) os(id uuid.UUID, at time.Time, state string, known bool, name string) {
	f.t.Helper()
	f.exec(`INSERT INTO identity_observations(host_id, observed_at, address, source, state, period, evidence)
		SELECT id, $2, ip_address, 'host-os', $3, CASE WHEN $4 THEN address_period(ip_address) END,
			jsonb_build_array(jsonb_build_object('signal', 'os', 'family', 'Linux', 'name', $5::text, 'version', '1'))
		FROM hosts WHERE id = $1`, id, at, state, known, name)
}

// mdns stores the reply of a device that names its model.
func (f *retentionFixture) mdns(id uuid.UUID, ip, model string, at time.Time) {
	f.t.Helper()
	hosts := NewHostRepository(f.db)
	snapshot, err := hosts.MDNSSnapshot(f.ctx)
	require.NoError(f.t, err)
	saved, err := hosts.UpdateMDNSInfo(f.ctx, id, IPAddr{IP: net.ParseIP(ip)},
		MDNSInfo{Model: model, Snapshot: snapshot, ObservedAt: at})
	require.NoError(f.t, err)
	require.True(f.t, saved)
}

func (f *retentionFixture) choose(id uuid.UUID, d identity.OperatorDecision) *identity.OperatorDecision {
	f.t.Helper()
	catalog, err := identity.DefaultCatalog()
	require.NoError(f.t, err)
	if d.Supersedes == nil {
		d.Supersedes = []string{}
	}
	checked, err := identity.CheckDecision(d, catalog.ProductInfo)
	require.NoError(f.t, err)
	stored, err := NewDecisionRepository(f.db).Decide(f.ctx, id, checked)
	require.NoError(f.t, err)
	return stored
}

func TestResolverInputHostFacts(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	at := func(n int, change string) uuid.UUID {
		id := f.host(fmt.Sprintf("192.0.2.%d", n))
		if change != "" {
			f.exec(`UPDATE hosts SET `+change+` WHERE id = $1`, id)
		}
		return id
	}
	plain, again := at(1, ""), at(2, "")
	f.reclaim(again)
	want := map[uuid.UUID]identity.HostFacts{
		plain:                    {Address: "192.0.2.1"},
		again:                    {Address: "192.0.2.2"},
		at(3, "ip_vacated=true"): {},
		at(4, "is_vip=true"):     {Address: "192.0.2.4", Floating: true},
	}
	const guest = "vendor='VMware, Inc.', os_family='Linux', os_source='manual'"
	want[at(5, guest)] = identity.HostFacts{Address: "192.0.2.5", Virtual: true}
	want[at(6, guest+", hardware_override='physical'")] = identity.HostFacts{Address: "192.0.2.6"}
	want[at(7, "hardware_override='virtual'")] = identity.HostFacts{Address: "192.0.2.7", Virtual: true}
	ids := make([]uuid.UUID, 0, len(want)+1)
	ids = append(ids, uuid.New())
	for id := range want {
		ids = append(ids, id)
	}
	page, err := NewIdentityRepository(f.db).ResolverInputs(f.ctx, ids, time.Now(), defaultRules(t))
	require.NoError(t, err)
	require.Len(t, page.Hosts, len(want), "a host that does not exist is left out")
	for id, facts := range want {
		got := page.Hosts[id].Host
		got.Period = 0
		assert.Equal(t, facts, got)
		assert.Empty(t, page.Hosts[id].Reports)
	}
	assert.Greater(t, page.Hosts[again].Host.Period, page.Hosts[plain].Host.Period)

	empty, err := NewIdentityRepository(f.db).ResolverInputs(f.ctx, nil, time.Now(), defaultRules(t))
	require.NoError(t, err)
	assert.Empty(t, empty.Hosts)
}

// The name that a host gives over mDNS counts like its other replies. The columns of the
// host are for display.
func TestResolverInputMDNSName(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	now := time.Now().Truncate(time.Microsecond)
	const name = "Denon-AVC-X4800H.local"
	named := func(name string, age time.Duration) func(*retentionFixture, uuid.UUID, string) {
		return func(g *retentionFixture, id uuid.UUID, ip string) {
			saved, err := NewHostRepository(g.db).UpdateMDNSInfo(g.ctx, id, IPAddr{IP: net.ParseIP(ip)},
				MDNSInfo{Name: name, Snapshot: g.read(now).Snapshot, ObservedAt: now.Add(-age)})
			require.NoError(g.t, err)
			require.True(g.t, saved)
		}
	}
	for i, tc := range []struct {
		name  string
		store func(g *retentionFixture, id uuid.UUID, ip string)
		want  []string // reports
		guest bool     // still a virtual machine
	}{
		{"current", named(name, time.Hour), []string{"mdns.name|hint||denon-avc-x4800h|"}, false},
		{"old", named(name, 31*24*time.Hour), []string{}, true},
		{"of the previous device", func(g *retentionFixture, id uuid.UUID, ip string) {
			named(name, time.Hour)(g, id, ip)
			g.reclaim(id)
		}, []string{}, true},
		{"replaced", func(g *retentionFixture, id uuid.UUID, ip string) {
			named(name, time.Hour)(g, id, ip)
			named("example.local", time.Minute)(g, id, ip)
		}, []string{}, true},
		{"for display", func(g *retentionFixture, id uuid.UUID, _ string) {
			g.exec(`UPDATE hosts SET mdns_name = $2, hostname = $2::text, hostname_source = 'mdns'
				WHERE id = $1`, id, name)
		}, []string{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := *f
			g.t = t
			ip := fmt.Sprintf("192.0.2.%d", i+1)
			id := g.host(ip)
			g.exec(`UPDATE hosts SET vendor = 'VMware, Inc.', os_family = 'Linux', os_source = 'manual'
				WHERE id = $1`, id)
			g.exec(`UPDATE address_periods SET changed_at = $1`, now.Add(-60*24*time.Hour))
			tc.store(&g, id, ip)
			assert.Equal(t, tc.want, g.reported(id, defaultRules(t)))
			assert.Equal(t, tc.guest, g.input(id, defaultRules(t)).Host.Virtual)
		})
	}
}

func TestResolverInputObservations(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	now := time.Now().Truncate(time.Microsecond)
	ago := func(h int) time.Time { return now.Add(-time.Duration(h) * time.Hour) }
	const day = 24
	for i, tc := range []struct {
		name  string
		store func(g *retentionFixture, id uuid.UUID, ip string)
		want  []string
	}{
		{"software, the newest of each product", func(g *retentionFixture, id uuid.UUID, ip string) {
			g.product(id, ip, ago(3), 443, "nginx", "1.24")
			g.product(id, ip, ago(1), 443, "nginx", "1.26")
			g.product(id, ip, ago(2), 443, "nginx", "1.25")
			g.product(id, ip, ago(4), 443, "Apache httpd", "2.4")
			g.product(id, ip, ago(1), 443, "Example Server", "1")
		}, []string{"port-scan|observed|443/tcp|apache-http-server|2.4", "port-scan|observed|443/tcp|nginx|1.26"}},
		{"outside the window", func(g *retentionFixture, id uuid.UUID, ip string) {
			g.product(id, ip, ago(31*day), 443, "nginx", "1.24")
			g.product(id, ip, now.Add(time.Hour), 80, "nginx", "1.24")
		}, []string{}},
		{"before a closure", func(g *retentionFixture, id uuid.UUID, ip string) {
			g.product(id, ip, ago(3), 443, "nginx", "1.24")
			g.product(id, ip, ago(3), 80, "nginx", "1.24")
			g.scanned(id, ip, g.read(ago(2)), 443, "closed")
			g.scanned(id, ip, g.read(ago(2)), 80, "filtered")
		}, []string{"port-scan|observed|80/tcp|nginx|1.24"}},
		{"of an earlier period", func(g *retentionFixture, id uuid.UUID, ip string) {
			g.product(id, ip, ago(1), 443, "nginx", "1.24")
			g.os(id, ago(1), "", true, "Ubuntu")
			g.reclaim(id)
		}, []string{}},
		{"a MAC conflict", func(g *retentionFixture, id uuid.UUID, ip string) {
			g.product(id, ip, ago(1), 443, "nginx", "1.24")
			g.exec(`UPDATE hosts SET mac_address = '02:00:5e:00:00:01' WHERE id = $1`, id)
			g.exec(`INSERT INTO host_mac_conflicts(host_id, reported_mac) VALUES ($1, '02:00:5e:00:00:02')`, id)
		}, []string{}},
		{"detected OS", func(g *retentionFixture, id uuid.UUID, _ string) {
			g.os(id, ago(4), "", true, "Debian")
			g.os(id, ago(3), "", true, "Ubuntu")
			g.os(id, ago(2), "", false, "Windows 11")
			g.os(id, ago(1), "override", true, "Windows 11")
		}, []string{"host-os|observed||debian|1", "host-os|observed||ubuntu|1"}},
		{"of an unknown period after a known one", func(g *retentionFixture, id uuid.UUID, _ string) {
			g.os(id, ago(2), "", true, "Ubuntu")
			g.os(id, ago(1), "", false, "Ubuntu")
		}, []string{"host-os|observed||ubuntu|1"}},
		{"import", func(g *retentionFixture, id uuid.UUID, ip string) {
			g.importHardware(id, ip, "DiskStation", time.Now())
		}, []string{"inventory-import|observed||synology-diskstation|"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := *f
			g.t = t
			ip := fmt.Sprintf("192.0.2.%d", i+1)
			id := g.host(ip)
			tc.store(&g, id, ip)
			assert.Equal(t, tc.want, g.reported(id, defaultRules(t)))
		})
	}
}

func adapterRules(t *testing.T) ResolverRules {
	t.Helper()
	devices, err := identity.LoadDeviceRecognition([]byte(`version: 1
devices:
  - device_id: hp-printers
    brand: HP
    brand_hints: [{product: hp-printers, source: adapter_vendor, device_type: printer, pattern: 'Example Adapters'}]
`))
	require.NoError(t, err)
	rules := defaultRules(t)
	rules.Devices = devices
	return rules
}

func TestResolverInputHints(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	now := time.Now()
	adapters := adapterRules(t)
	const role = "device_type='printer', last_unobserved_seen_at=NULL, "
	const seen = role + "last_observed_at=NOW(), "
	for i, tc := range []struct {
		name, set string
		rules     ResolverRules
		store     func(g *retentionFixture, id uuid.UUID, ip string)
		want      []string
	}{
		{"device model", "", defaultRules(t), func(g *retentionFixture, id uuid.UUID, ip string) {
			g.mdns(id, ip, "iPhone15,4", now)
		}, []string{"mdns.device|hint||apple-iphone-15|"}},
		{"unlisted device model", "", defaultRules(t), func(g *retentionFixture, id uuid.UUID, ip string) {
			g.mdns(id, ip, "MacBookPro18,3", now)
		}, []string{"mdns.device|hint||MacBookPro18,3|"}},
		{"advertised services", "", defaultRules(t), func(g *retentionFixture, id uuid.UUID, ip string) {
			g.advertise(ip, now, MDNSService{Type: "_ipp._tcp", Port: 631, Model: "HP LaserJet"},
				MDNSService{Type: "_airplay._tcp", Port: 7000, Model: "AppleTV6,2"})
		}, []string{"mdns.service|hint||apple-tv-4k-1|", "mdns.service|hint|||"}},
		{"reviewed service models", "", defaultRules(t), func(g *retentionFixture, id uuid.UUID, ip string) {
			g.advertise(ip, now, MDNSService{Type: "_airplay._tcp", Port: 7000, Model: "Denon AVC-X4800H"},
				MDNSService{Type: "_ipp._tcp", Port: 631, Model: "Denon AVC-X4800H"})
		}, []string{"mdns.service|hint||denon-avc-x4800h|", "mdns.service|hint|||"}},
		{"issuer", "device_type='printer'", defaultRules(t), func(g *retentionFixture, id uuid.UUID, ip string) {
			g.certificate(id, ip, "printer.example", "HP Inc.")
		}, []string{"certificate|hint|443/tcp|hp-printers|"}},
		{"issuer at a floating address", "device_type='printer', is_vip=true", defaultRules(t),
			func(g *retentionFixture, id uuid.UUID, ip string) {
				g.certificate(id, ip, "printer.example", "HP Inc.")
			}, []string{}},
		{"company of an issuer", "device_type='tv_media'", defaultRules(t),
			func(g *retentionFixture, id uuid.UUID, ip string) {
				g.certificate(id, ip, "player.example", "Linkplay")
			}, []string{"certificate|company|443/tcp|wiim|"}},
		{"two models in one browse", "", defaultRules(t), func(g *retentionFixture, id uuid.UUID, ip string) {
			hosts := NewHostRepository(g.db)
			snapshot, err := hosts.MDNSSnapshot(g.ctx)
			require.NoError(g.t, err)
			_, err = hosts.UpdateMDNSInfo(g.ctx, id, IPAddr{IP: net.ParseIP(ip)}, MDNSInfo{
				Conflict: [2]string{"iPhone14,5", "iPhone15,4"}, Snapshot: snapshot, ObservedAt: now})
			require.NoError(g.t, err)
		}, []string{"mdns.device|hint||apple-iphone-13|", "mdns.device|hint||apple-iphone-15|"}},
		{"a reply that names no product", "vendor='Example Networks'", defaultRules(t),
			func(g *retentionFixture, id uuid.UUID, ip string) {
				g.mdns(id, ip, "iPhone15,4", now)
			}, []string{"mdns.device|hint|||"}},
		{"adapter without a report", seen + "vendor='Example Adapters', mac_address='02:00:00:00:00:01'",
			adapters, nil, []string{}},
		{"unknown adapter", seen + "vendor='Example Adapters'", adapters,
			func(g *retentionFixture, id uuid.UUID, ip string) {
				g.scanned(id, ip, g.read(now), 443, "open")
			}, []string{}},
		{"adapter", seen + "vendor='Example Adapters', mac_address='02:00:00:00:00:01'", adapters,
			func(g *retentionFixture, id uuid.UUID, ip string) {
				g.scanned(id, ip, g.read(now), 443, "open")
			}, []string{"mac-vendor|vendor||hp-printers|"}},
		{"adapter without a hint", seen + "vendor='Example'", adapters, nil,
			[]string{}},
		{"adapter last seen before the period",
			role + "vendor='Example Adapters', last_observed_at=NOW()-interval '1 hour'", adapters, nil,
			[]string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := *f
			g.t = t
			ip := fmt.Sprintf("192.0.2.%d", i+1)
			id := g.host(ip)
			if tc.set != "" {
				g.exec(`UPDATE hosts SET `+tc.set+` WHERE id = $1`, id)
			}
			if tc.store != nil {
				tc.store(&g, id, ip)
			}
			assert.Equal(t, tc.want, g.reported(id, tc.rules))
		})
	}
}

// importHardware stores a report about the host itself.
func (f *retentionFixture) importHardware(id uuid.UUID, ip, name string, at time.Time) {
	f.t.Helper()
	_, err := NewIdentityRepository(f.db).Host(f.ctx, id, &identity.Observation{
		Subject: identity.Subject{HostID: id.String(), Address: ip}, ObservedAt: at,
		Evidence: []identity.Evidence{{Signal: "hardware", Name: name}},
	})
	require.NoError(f.t, err)
}

func (f *retentionFixture) advertise(ip string, at time.Time, services ...MDNSService) {
	f.t.Helper()
	hosts := NewHostRepository(f.db)
	snapshot, err := hosts.MDNSSnapshot(f.ctx)
	require.NoError(f.t, err)
	saved, err := hosts.SaveMDNSServices(f.ctx, ip, snapshot, at, services)
	require.NoError(f.t, err)
	require.True(f.t, saved)
}

func (f *retentionFixture) resolve(id uuid.UUID) identity.Resolution {
	f.t.Helper()
	rules := defaultRules(f.t)
	page, err := NewIdentityRepository(f.db).ResolverInputs(f.ctx, []uuid.UUID{id}, time.Now(), rules)
	require.NoError(f.t, err)
	return page.Resolver(rules.Catalog.ProductInfo).Resolve(page.Hosts[id], page.At)
}

func suggested(a *identity.Answer) []string {
	out := make([]string, 0, len(a.Suggestions))
	for _, s := range a.Suggestions {
		out = append(out, *s.ProductID)
	}
	return out
}

// Each advertised service is a claim of its own, as for the classifier: a later reply
// of another one does not replace it.
func TestResolvedModelOfAdvertisedServices(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	now := time.Now()
	const first, second = "AppleTV6,2", "AppleTV11,1"
	airplay, raop := MDNSService{Type: "_airplay._tcp", Port: 7000}, MDNSService{Type: "_raop._tcp", Port: 7000}
	with := func(s MDNSService, model string) MDNSService { s.Model = model; return s }
	for i, tc := range []struct {
		name           string
		earlier, later MDNSService
		state          identity.SuggestionState
		want           []string
	}{
		{"two services disagree", with(airplay, first), with(raop, second),
			identity.SuggestionsConflicting, []string{}},
		{"two ports disagree", with(airplay, first), MDNSService{Type: airplay.Type, Port: 7001, Model: second},
			identity.SuggestionsConflicting, []string{}},
		{"two services agree", with(airplay, first), with(raop, first), identity.SuggestionsAvailable,
			[]string{"apple-tv-4k-1"}},
		{"one service changed", with(airplay, second), with(airplay, first), identity.SuggestionsAvailable,
			[]string{"apple-tv-4k-1"}},
		{"one service no longer names a model", with(airplay, first), airplay, identity.SuggestionsEmpty, []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := *f
			g.t = t
			ip := fmt.Sprintf("192.0.2.%d", i+1)
			id := g.host(ip)
			// The browses began before the test, but in this period.
			g.exec(`UPDATE address_periods SET changed_at = $1`, now.Add(-time.Hour))
			g.advertise(ip, now.Add(-2*time.Second), tc.earlier)
			g.advertise(ip, now.Add(-time.Second), tc.later)
			hardware := g.resolve(id).Identity.Hardware
			assert.Equal(t, tc.state, hardware.SuggestionState)
			assert.Equal(t, tc.want, suggested(&hardware))
			assert.Equal(t, len(tc.want) > 0, g.evidence(id).MDNSModel != "", "the classifier agrees")
		})
	}
}

// Two models in one browse have the same time and contradict each other. Their IDs
// decide nothing.
func TestResolvedModelsOfOneBrowse(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.1"
	id := f.host(ip)
	hosts := NewHostRepository(f.db)
	snapshot, err := hosts.MDNSSnapshot(f.ctx)
	require.NoError(t, err)
	_, err = hosts.UpdateMDNSInfo(f.ctx, id, IPAddr{IP: net.ParseIP(ip)}, MDNSInfo{
		Conflict: [2]string{"iPhone14,5", "iPhone15,4"}, Snapshot: snapshot, ObservedAt: time.Now()})
	require.NoError(t, err)
	assert.Equal(t, identity.SuggestionsConflicting, f.resolve(id).Identity.Hardware.SuggestionState)
}

// The company behind a certificate is a guess for a host about which nothing else is
// known. What has been replaced or does not count is nothing.
func TestResolvedCompanyOfACertificate(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	now := time.Now().Truncate(time.Microsecond)
	reject := func(product string) identity.OperatorDecision {
		return identity.OperatorDecision{Action: identity.ActionReject, Kind: productcatalog.Hardware,
			Scope: identity.HostScope(), Target: identity.Target{ProductID: product}}
	}
	for i, tc := range []struct {
		name  string
		store func(g *retentionFixture, id uuid.UUID, ip string)
		want  []string
	}{
		{"alone", func(*retentionFixture, uuid.UUID, string) {}, []string{"wiim"}},
		{"beside a report", func(g *retentionFixture, id uuid.UUID, ip string) {
			g.importHardware(id, ip, "DiskStation", now)
		}, []string{}},
		{"after the report was replaced", func(g *retentionFixture, id uuid.UUID, ip string) {
			g.importHardware(id, ip, "DiskStation", now.Add(-time.Minute))
			g.importHardware(id, ip, "Example Box", now)
		}, []string{"wiim"}},
		{"beside a rejected report", func(g *retentionFixture, id uuid.UUID, ip string) {
			g.importHardware(id, ip, "DiskStation", now)
			g.choose(id, reject("synology-diskstation"))
		}, []string{"wiim"}},
		{"beside a hint", func(g *retentionFixture, id uuid.UUID, ip string) {
			g.mdns(id, ip, "WiiM Pro", now)
		}, []string{"wiim-pro"}},
		{"beside a choice", func(g *retentionFixture, id uuid.UUID, _ string) {
			g.choose(id, identity.OperatorDecision{Action: identity.ActionSelect, Kind: productcatalog.Hardware,
				Scope: identity.HostScope(), Target: identity.Target{ProductID: "apple-iphone-15"}})
		}, []string{}},
		{"rejected", func(g *retentionFixture, id uuid.UUID, _ string) { g.choose(id, reject("wiim")) }, []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := *f
			g.t = t
			ip := fmt.Sprintf("192.0.2.%d", i+1)
			id := g.host(ip)
			g.exec(`UPDATE hosts SET device_type = 'tv_media' WHERE id = $1`, id)
			g.exec(`UPDATE address_periods SET changed_at = $1`, now.Add(-time.Hour))
			g.certificate(id, ip, "player.example", "Linkplay")
			tc.store(&g, id, ip)
			hardware := g.resolve(id).Identity.Hardware
			assert.Equal(t, tc.want, suggested(&hardware))
		})
	}
}

// PostgreSQL rounds nanoseconds, so an import has to drop them as other writers do.
func TestImportedTimesHaveMicroseconds(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	base := time.Now().Add(-time.Hour).Truncate(time.Microsecond)
	const late = 750 * time.Nanosecond
	software := func(g *retentionFixture, id uuid.UUID, ip string, at time.Time) {
		_, err := NewIdentityRepository(g.db).Host(g.ctx, id, &identity.Observation{
			Subject: identity.Subject{HostID: id.String(), Address: ip, Transport: ProtocolTCP, Port: 443},
			State:   "open", ObservedAt: at, Evidence: []identity.Evidence{{Signal: "service", Name: "nginx"}},
		})
		require.NoError(g.t, err)
	}
	for i, tc := range []struct {
		name  string
		began time.Time // when the period of the address did
		at    time.Time // of the evaluation
		store func(g *retentionFixture, id uuid.UUID, ip string)
		want  int
	}{
		{"closed at the same time", base.Add(-time.Hour), base.Add(time.Hour),
			func(g *retentionFixture, id uuid.UUID, ip string) {
				g.scanned(id, ip, g.read(base.Add(late)), 443, "closed")
				software(g, id, ip, base.Add(late))
				assert.Equal(g.t, 1, g.count(`SELECT count(*) FROM address_ports WHERE ip_address = $1::inet
					AND state = 'closed' AND opened_at = closed_at`, ip))
			}, 0},
		{"at the start of the period", base, base.Add(time.Hour),
			func(g *retentionFixture, id uuid.UUID, ip string) { software(g, id, ip, base.Add(late)) }, 0},
		{"at the start of the window", base.Add(-time.Hour), base.Add(30*24*time.Hour + late),
			func(g *retentionFixture, id uuid.UUID, ip string) { software(g, id, ip, base.Add(late)) }, 0},
		{"a microsecond later", base.Add(-time.Hour), base.Add(30*24*time.Hour + late),
			func(g *retentionFixture, id uuid.UUID, ip string) {
				software(g, id, ip, base.Add(late+time.Microsecond))
			}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := *f
			g.t = t
			ip := fmt.Sprintf("192.0.2.%d", i+1)
			id := g.host(ip)
			g.exec(`UPDATE address_periods SET changed_at = $1 WHERE ip_address = $2::inet`, tc.began, ip)
			tc.store(&g, id, ip)
			page, err := NewIdentityRepository(g.db).ResolverInputs(g.ctx, []uuid.UUID{id}, tc.at, defaultRules(t))
			require.NoError(t, err)
			assert.Len(t, page.Hosts[id].Reports, tc.want)
		})
	}
}

// A choice needs to know when its product was last seen, however long ago, and what
// became of its port, whether or not the scans are still there.
func TestResolverInputOfChoices(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip, other = "192.0.2.1", "192.0.2.2"
	now := time.Now().Truncate(time.Microsecond)
	old := now.Add(-40 * 24 * time.Hour)
	chosen, plain := f.host(ip), f.host(other)
	for id, address := range map[uuid.UUID]string{chosen: ip, plain: other} {
		f.product(id, address, old, 443, "nginx", "1.24")
		f.product(id, address, now.Add(-time.Hour), 80, "nginx", "1.26")
	}
	d := f.choose(chosen, identity.OperatorDecision{
		Action: identity.ActionSelect, Kind: productcatalog.Software, Target: identity.Target{ProductID: "nginx"},
		Scope: identity.EndpointScope(identity.Endpoint{Address: ip, Transport: ProtocolTCP, Port: 443}),
	})

	var seen []evidenceWindow
	rules := defaultRules(t)
	rules.Match = func(host uuid.UUID, evidence *HostEvidence) ([]identity.Report, error) {
		if host == chosen {
			seen = append(seen, evidenceWindow{})
		}
		assert.NotNil(t, evidence)
		return []identity.Report{
			{Kind: productcatalog.Hardware, Target: identity.Target{ProductID: "apple-iphone"}, Source: "rule",
				Strength: identity.StrengthHint, ObservedAt: now, Period: 99},
			{Kind: productcatalog.Hardware, Target: identity.Target{ProductID: "apple-iphone"}, Source: "local",
				Strength: identity.StrengthObserved, ObservedAt: now},
		}, nil
	}
	assert.Equal(t, []string{"local|private||apple-iphone|", "port-scan|observed|80/tcp|nginx|1.26",
		"rule|hint||apple-iphone|"}, f.reported(plain, rules))
	assert.Contains(t, f.reported(chosen, rules), "port-scan|observed|443/tcp|nginx|1.24")
	assert.Len(t, seen, 2, "the window and what is older")

	f.scanned(chosen, ip, f.read(now.Add(-3*time.Hour)), 443, "closed")
	f.scanned(chosen, ip, f.read(now.Add(-2*time.Hour)), 443, "open")
	f.scanned(chosen, ip, f.read(now.Add(-time.Hour)), 443, "filtered")
	f.exec(`DELETE FROM scan_jobs`)
	in := f.input(chosen, defaultRules(t))
	require.Len(t, in.Decisions, 1)
	assert.Equal(t, d.ID, in.Decisions[0].ID)
	assert.Equal(t, []identity.PortState{{
		Endpoint: identity.Endpoint{Address: ip, Transport: ProtocolTCP, Port: 443}, Period: in.Host.Period,
		OpenedAt: now.Add(-2 * time.Hour).UTC(), ClosedAt: now.Add(-3 * time.Hour).UTC(),
	}}, utcPorts(in.Ports), "only the port of the choice")
	assert.Empty(t, f.input(plain, defaultRules(t)).Ports)

	f.reclaim(chosen)
	assert.Empty(t, f.input(chosen, defaultRules(t)).Ports, "a new period")
	f.exec(`UPDATE hosts SET ip_vacated = true WHERE id = $1`, chosen)
	in = f.input(chosen, defaultRules(t))
	assert.Empty(t, in.Ports)
	assert.Len(t, in.Decisions, 1)
}

func utcPorts(ports []identity.PortState) []identity.PortState {
	for i := range ports {
		ports[i].OpenedAt, ports[i].ClosedAt = ports[i].OpenedAt.UTC(), ports[i].ClosedAt.UTC()
	}
	return ports
}
