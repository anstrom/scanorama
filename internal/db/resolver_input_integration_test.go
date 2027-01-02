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

	"github.com/anstrom/scanorama/internal/devicetype"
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
		out = append(out, strings.Join([]string{r.Source, string(r.Strength), at,
			r.Target.ProductID + r.Target.Label + r.IssuerBrand,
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
		resolver := page.Resolver(defaultRules(t).Catalog.ProductInfo)
		got.Virtual = resolver.Resolve(page.Hosts[id], page.At).Identity.Form.Hardware == "virtual"
		got.Period = 0
		facts.DeviceType = "unknown"
		if facts.Address == "192.0.2.7" {
			facts.DeviceType = "virtual_machine"
			facts.RoleConfidence = devicetype.Threshold
		}
		assert.Equal(t, facts, got)
		assert.Empty(t, page.Hosts[id].Reports)
	}
	assert.Greater(t, page.Hosts[again].Host.Period, page.Hosts[plain].Host.Period)

	empty, err := NewIdentityRepository(f.db).ResolverInputs(f.ctx, nil, time.Now(), defaultRules(t))
	require.NoError(t, err)
	assert.Empty(t, empty.Hosts)
}

func TestResolverInputFormHostname(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.11"
	id := f.host(ip)
	rules := defaultRules(t)
	for source, want := range map[string]string{
		"mdns": "", "snmp": "", "ptr": "", "manual": "sample",
	} {
		f.exec(`UPDATE hosts SET hostname = 'sample', hostname_source = $2 WHERE id = $1`, id, source)
		assert.Equal(t, want, f.input(id, rules).Form.Hostname, source)
	}
	f.exec(`UPDATE hosts SET hostname_source = 'ptr' WHERE id = $1`, id)
	// A snapshot establishes ownership even if PostgreSQL's clock is ahead.
	f.exec(`UPDATE address_periods SET changed_at = now() + interval '1 day' WHERE ip_address = $1`, ip)
	f.reverseAnswer(ip, time.Now(), "iphone.local")
	form := f.input(id, rules).Form
	assert.Empty(t, form.Hostname)
	assert.Equal(t, []string{"iphone.local"}, form.ReverseNames)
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
			assert.Equal(t, tc.guest, g.resolve(id).Identity.Form.Hardware == "virtual")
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
		{"software, the newest recognized reply on the port", func(g *retentionFixture, id uuid.UUID, ip string) {
			g.product(id, ip, ago(3), 443, "nginx", "1.24")
			g.product(id, ip, ago(1), 443, "nginx", "1.26")
			g.product(id, ip, ago(2), 443, "nginx", "1.25")
			g.product(id, ip, ago(4), 443, "Apache httpd", "2.4")
			g.product(id, ip, ago(5), 443, "Example Server", "1")
			g.exec(`UPDATE port_scans SET service_name = 'https' WHERE host_id = $1 AND port = 443`, id)
		}, []string{"port-scan|observed|443/tcp|nginx|1.26"}},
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
		}, []string{"mdns.device|device||apple-iphone-15|"}},
		{"unlisted device model", "", defaultRules(t), func(g *retentionFixture, id uuid.UUID, ip string) {
			g.mdns(id, ip, "MacBookPro99,3", now)
		}, []string{"mdns.device|hint||apple-mac|", "mdns.device|reported||MacBookPro99,3|"}},
		{"advertised services", "", defaultRules(t), func(g *retentionFixture, id uuid.UUID, ip string) {
			g.advertise(ip, now, MDNSService{Type: "_ipp._tcp", Port: 631, Model: "HP LaserJet"},
				MDNSService{Type: "_airplay._tcp", Port: 7000, Model: "AppleTV6,2"})
		}, []string{"mdns.service|device|7000/tcp|apple-tv-4k-1|", "mdns.service|hint|631/tcp||"}},
		{"reviewed service models", "", defaultRules(t), func(g *retentionFixture, id uuid.UUID, ip string) {
			g.advertise(ip, now, MDNSService{Type: "_airplay._tcp", Port: 7000, Model: "Denon AVC-X4800H"},
				MDNSService{Type: "_ipp._tcp", Port: 631, Model: "Denon AVC-X4800H"})
		}, []string{"mdns.service|device|7000/tcp|denon-avc-x4800h|", "mdns.service|hint|631/tcp||"}},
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
			}, []string{"certificate|hint|443/tcp|wiim|"}},
		{"two models in one browse", "", defaultRules(t), func(g *retentionFixture, id uuid.UUID, ip string) {
			hosts := NewHostRepository(g.db)
			snapshot, err := hosts.MDNSSnapshot(g.ctx)
			require.NoError(g.t, err)
			_, err = hosts.UpdateMDNSInfo(g.ctx, id, IPAddr{IP: net.ParseIP(ip)}, MDNSInfo{
				Conflict: []string{"iPhone14,5", "iPhone15,4"}, Snapshot: snapshot, ObservedAt: now})
			require.NoError(g.t, err)
		}, []string{"mdns.device|device||apple-iphone-13|", "mdns.device|device||apple-iphone-15|"}},
		{"model excluded by the observed maker", "mac_address='02:00:5e:00:53:58'", defaultRules(t),
			func(g *retentionFixture, id uuid.UUID, ip string) {
				g.exec("SELECT record_adapter_sighting($1,'02:00:5e:00:53:58','Example Networks',now(),NULL)", ip)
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
				g.exec("SELECT record_adapter_sighting($1,'02:00:00:00:00:01','Example Adapters',now(),NULL)", ip)
			}, []string{"mac-vendor|hint||hp-printers|"}},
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
	for i := range a.Suggestions {
		s := &a.Suggestions[i]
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
		{"two services agree", with(airplay, first), with(raop, first), identity.SuggestionsEmpty,
			[]string{"apple-tv-4k-1"}},
		{"one service changed", with(airplay, second), with(airplay, first), identity.SuggestionsEmpty,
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
			if tc.state == identity.SuggestionsConflicting {
				assert.ElementsMatch(t, []string{"apple-tv", "apple-tv-4k-1", "apple-tv-4k-2"}, suggested(&hardware))
			} else {
				assert.Empty(t, hardware.Suggestions)
			}
			if len(tc.want) > 0 {
				assert.Equal(t, identity.AnswerAccepted, hardware.State)
				assert.Equal(t, tc.want[0], valueOrEmpty(hardware.ProductID))
			}
			assert.Equal(t, len(tc.want) > 0, g.evidence(id).MDNSModel != "", "the classifier agrees")
		})
	}
}

// Two models in one browse have the same time and contradict each other. Their IDs
// decide nothing.
func TestResolvedModelsOfOneBrowse(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	for i, other := range []string{"iPhone14,5", "ExamplePad18,3"} {
		ip := fmt.Sprintf("192.0.2.%d", i+1)
		id := f.host(ip)
		hosts := NewHostRepository(f.db)
		snapshot, err := hosts.MDNSSnapshot(f.ctx)
		require.NoError(t, err)
		_, err = hosts.UpdateMDNSInfo(f.ctx, id, IPAddr{IP: net.ParseIP(ip)}, MDNSInfo{
			Conflict: []string{other, "iPhone15,4"}, Snapshot: snapshot, ObservedAt: time.Now()})
		require.NoError(t, err)
		a := f.resolve(id).Identity.Hardware
		assert.Equal(t, identity.SuggestionsConflicting, a.SuggestionState)
		assert.Nil(t, a.ProductID)
		assert.Equal(t, identity.SupportNotAssessed, a.Support)
		f.choose(id, identity.OperatorDecision{Action: identity.ActionSelect, Kind: productcatalog.Hardware,
			Scope: identity.HostScope(), Target: identity.Target{ProductID: "apple-iphone-15"}})
		chosen := f.resolve(id).Identity.Hardware
		assert.Equal(t, identity.AnswerAccepted, chosen.State)
		assert.Equal(t, "apple-iphone-15", valueOrEmpty(chosen.ProductID))
		assert.Equal(t, identity.SuggestionsConflicting, chosen.SuggestionState)
		assert.Equal(t, identity.AnswerUnidentified, a.State)
		if i == 0 {
			assert.Equal(t, []string{"apple-iphone", "apple-iphone-13", "apple-iphone-15"}, suggested(&a))
		} else {
			require.Len(t, a.Suggestions, 2)
		}
		require.Len(t, chosen.Suggestions, 1)
		assert.Equal(t, []string{"iPhone 13", "ExamplePad18,3"}[i], chosen.Suggestions[0].Label)
	}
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
		{"beside a device model", func(g *retentionFixture, id uuid.UUID, ip string) {
			g.mdns(id, ip, "WiiM Pro", now)
		}, []string{}},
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

// scanAdapter records the MAC the scan actually saw, separately from port results.
func (f *retentionFixture) scanAdapter(ip, mac string, at time.Time) {
	f.t.Helper()
	_, err := scanHere(f.t, f.db).UpsertForScan(f.ctx, IPAddr{IP: net.ParseIP(ip)}, HostStatusUp, "", mac, at)
	require.NoError(f.t, err)
}

func TestOverkizNameNeedsCurrentEvidence(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.62"
	id := f.host(ip)
	f.reverseAnswer(ip, time.Now(), "gateway-0000-0042-0007.example")
	answer := func() identity.Answer { return f.resolve(id).Identity.Hardware }
	assert.Empty(t, answer().Suggestions)
	f.certificate(id, ip, "example.test", "Overkiz Device Server CA")
	got := answer()
	require.Equal(t, identity.AnswerUnidentified, got.State)
	require.Equal(t, []string{"overkiz-gateway"}, suggested(&got))
	assert.Equal(t, "Overkiz gateway", got.Suggestions[0].Label)
	assert.Equal(t, reverseNameSource, got.Suggestions[0].Evidence.Source)
	f.exec(`UPDATE hosts SET is_vip=true WHERE id=$1`, id)
	assert.Empty(t, answer().Suggestions)
	f.exec(`UPDATE hosts SET is_vip=false WHERE id=$1`, id)
	f.listener(id, 443, "closed", time.Now())
	assert.Empty(t, answer().Suggestions)
}

func TestStoredHardwareNames(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.48"
	id := f.host(ip)
	at := time.Now().UTC().Truncate(time.Microsecond)
	f.exec(`UPDATE hosts SET device_type='appliance', device_type_confidence=95,
        device_type_source='inferred', vendor='Example Networks', mac_address='02:00:5e:00:00:48' WHERE id=$1`, id)
	f.exec(`UPDATE address_periods SET changed_at=$1 WHERE ip_address=$2`, at.Add(-time.Hour), ip)
	f.scanned(id, ip, f.read(at.Add(-time.Minute)), 443, "open")
	f.reverseAnswer(ip, at, "roborock-vacuum-z9876.example")
	answer := func() identity.Answer { return f.resolve(id).Identity.Hardware }
	weak := answer()
	assert.Equal(t, identity.AnswerUnidentified, weak.State)
	assert.Equal(t, []string{"roborock"}, suggested(&weak))
	assert.Equal(t, identity.SupportNotAssessed, weak.Support)

	f.exec(`UPDATE hosts SET vendor='Beijing Roborock Technology', mac_source='arp' WHERE id=$1`, id)
	f.exec(`INSERT INTO host_known_macs(host_id,mac_address,first_seen,last_seen)
        SELECT id,mac_address,now()-interval '90 days',now()-interval '90 days' FROM hosts WHERE id=$1`, id)
	assert.Equal(t, identity.SuggestionsAvailable, answer().SuggestionState, "a routed scan did not see the adapter")
	seen := at.Add(-time.Second)
	f.exec("SELECT record_adapter_sighting($1,'02:00:5e:00:00:48','Beijing Roborock Technology',$2,NULL)", ip, seen)
	strong := answer()
	assert.Equal(t, identity.AnswerAccepted, strong.State)
	assert.Equal(t, "roborock", valueOrEmpty(strong.ProductID))
	if assert.NotNil(t, strong.Evidence) {
		assert.Equal(t, "dns.reverse", strong.Evidence.Source)
		assert.Equal(t, at, strong.Evidence.ObservedAt)
		assert.Equal(t, &seen, strong.Evidence.AdapterObservedAt)
	}
	f.exec(`UPDATE hosts SET vendor='Example Networks' WHERE id=$1`, id)
	assert.Equal(t, identity.AnswerAccepted, answer().State, "a display edit cannot change a sighting")
	f.exec("SELECT record_adapter_sighting($1,'02:00:5e:00:00:48','Example Networks',now(),NULL)", ip)
	assert.Equal(t, identity.SuggestionsAvailable, answer().SuggestionState, "a fresh adapter disagrees")
	f.exec(`UPDATE hosts SET vendor='Beijing Roborock Technology' WHERE id=$1`, id)
	f.reclaim(id)
	changed := answer()
	assert.Nil(t, changed.ProductID)
	assert.Empty(t, changed.Suggestions)
}

func TestStoredHardwareDecisions(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	for i, tc := range []struct {
		action                 identity.DecisionAction
		target, state, product string
	}{
		{"", "", "accepted", "apple-iphone-15"},
		{identity.ActionReject, "apple-iphone-15", "unidentified", ""},
		{identity.ActionSelect, "apple-iphone-13", "accepted", "apple-iphone-13"},
		{identity.ActionUnknown, "", "unknown", ""},
	} {
		ip := fmt.Sprintf("192.0.2.%d", i+1)
		id := f.host(ip)
		f.mdns(id, ip, "iPhone15,4", time.Now())
		f.exec(`UPDATE hosts SET device_type='phone' WHERE id=$1`, id)
		if tc.action != "" {
			f.choose(id, identity.OperatorDecision{Action: tc.action, Kind: productcatalog.Hardware,
				Scope: identity.HostScope(), Target: identity.Target{ProductID: tc.target}})
		}
		a := f.resolve(id).Identity.Hardware
		assert.Equal(t, tc.state, string(a.State), tc.action)
		assert.Equal(t, tc.product, valueOrEmpty(a.ProductID), tc.action)
		if tc.product == "" {
			assert.Empty(t, a.Suggestions)
			assert.Equal(t, identity.SupportNotAssessed, a.Support)
		}
	}
}

func TestStoredHardwareLabels(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	for i, tc := range []struct{ model, state, label, description string }{
		{"Example Pad 42", "reported", "Example Pad 42", ""},
		{"<b>Example</b>", "unidentified", "", "Acme · Access point"},
		{"Untrusted\u202etext", "unidentified", "", "Acme · Access point"},
		{strings.Repeat("x", 121), "unidentified", "", "Acme · Access point"},
		{"", "unidentified", "", "Acme · Access point"},
	} {
		ip := fmt.Sprintf("192.0.2.%d", i+1)
		id := f.host(ip)
		if tc.model != "" {
			f.mdns(id, ip, tc.model, time.Now())
		}
		f.exec(`UPDATE hosts SET vendor='Acme', device_type='access_point' WHERE id=$1`, id)
		a := f.resolve(id).Identity.Hardware
		assert.Equal(t, tc.state, string(a.State))
		assert.Equal(t, tc.label, valueOrEmpty(a.Label))
		assert.Equal(t, tc.description, valueOrEmpty(a.Description))
		assert.Nil(t, a.ProductID)
		assert.Equal(t, identity.SupportNotAssessed, a.Support)
		assert.Empty(t, a.Suggestions)
	}
	assert.Equal(t, identity.AnswerUnidentified, f.resolve(f.host("192.0.2.99")).Identity.Hardware.State)
}

func valueOrEmpty(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func TestStoredHardwareAdapterDate(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip, mac, vendor = "192.0.2.55", "02:00:5e:00:53:55", "Beijing Roborock Technology"
	id := f.host(ip)
	f.exec(`UPDATE hosts SET vendor=$2,mac_address=$3,device_type='appliance' WHERE id=$1`, id, vendor, mac)
	f.exec(`UPDATE address_periods SET changed_at=now()-interval '100 days'`)
	f.listener(id, 443, "open", time.Now().Add(-90*24*time.Hour))
	read := f.read(time.Now())
	saved, err := NewHostRepository(f.db).UpdateMDNSInfo(f.ctx, id, IPAddr{IP: net.ParseIP(ip)},
		MDNSInfo{Name: "roborock-vacuum-z9876.local", Snapshot: read.Snapshot, ObservedAt: read.ObservedAt})
	require.NoError(t, err)
	require.True(t, saved)
	assert.Equal(t, identity.SuggestionsAvailable, f.resolve(id).Identity.Hardware.SuggestionState)
	_, err = NewDiscoveryRepository(f.db).RecordDiscoveredHost(f.ctx, &DiscoveredHost{
		IPAddress: ip, MACAddress: mac, Vendor: vendor, Method: "arp", Status: "up",
	}, "192.0.2.0/24", nil, false)
	require.NoError(t, err)
	assert.Equal(t, identity.AnswerAccepted, f.resolve(id).Identity.Hardware.State)
	f.reclaim(id)
	assert.True(t, f.evidence(id).Adapter.ObservedAt.IsZero())
}

func TestStoredHardwareModelAliases(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.56"
	id := f.host(ip)
	const mac = "00:00:5e:00:53:56"
	f.exec(`UPDATE hosts SET mac_address=$2 WHERE id=$1`, id, mac)
	f.exec("SELECT record_adapter_sighting($1,$2,'Example Networks',now(),NULL)", ip, mac)
	for _, model := range []string{"iPhone15,4", "iPhone 15"} {
		f.mdns(id, ip, model, time.Now())
		a := f.resolve(id).Identity.Hardware
		assert.Nil(t, a.ProductID, model)
		assert.Equal(t, identity.SupportNotAssessed, a.Support)
	}
	f.exec("SELECT record_adapter_sighting($1,$2,'Apple, Inc.',now(),NULL)", ip, mac)
	assert.Equal(t, identity.AnswerAccepted, f.resolve(id).Identity.Hardware.State)
}

func TestStoredHardwareFirstDiscovery(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.57"
	_, err := NewDiscoveryRepository(f.db).RecordDiscoveredHost(f.ctx, &DiscoveredHost{
		IPAddress: ip, MACAddress: "02:00:5e:00:53:57",
		Vendor: "Beijing Roborock Technology", Method: "arp", Status: "up",
	}, "192.0.2.0/24", nil, false)
	require.NoError(t, err)
	var id uuid.UUID
	require.NoError(t, f.db.QueryRowContext(f.ctx,
		"UPDATE hosts SET device_type='appliance' WHERE ip_address=$1 RETURNING id", ip).Scan(&id))
	f.reverseAnswer(ip, time.Now(), "roborock-vacuum-z9876.example")
	a := f.resolve(id).Identity.Hardware
	require.Equal(t, identity.AnswerAccepted, a.State)
	assert.Equal(t, "roborock", valueOrEmpty(a.ProductID))
	f.reclaim(id)
	assert.True(t, f.evidence(id).Adapter.ObservedAt.IsZero())
}

func TestStoredHardwareOwnership(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.50"
	id := f.host(ip)
	f.exec(`UPDATE hosts SET vendor='Denon', mac_address='02:00:5e:00:53:50' WHERE id=$1`, id)
	f.exec("SELECT record_adapter_sighting($1,'02:00:5e:00:53:50','Denon',now(),NULL)", ip)
	f.reverseAnswer(ip, time.Now(), "AVC-X4800H.example")
	require.Equal(t, identity.AnswerAccepted, f.resolve(id).Identity.Hardware.State)
	peer := f.host("192.0.2.51")
	f.exec(`UPDATE hosts SET mac_address='02:00:5e:00:53:50' WHERE id=$1`, peer)
	check := func(id uuid.UUID) {
		t.Helper()
		a := f.resolve(id).Identity.Hardware
		assert.Equal(t, identity.AnswerUnidentified, a.State)
		assert.Nil(t, a.ProductID)
		assert.Equal(t, identity.SupportNotAssessed, a.Support)
	}
	check(id)
	for i, change := range []string{"is_vip=true", "hardware_override='virtual'"} {
		address := fmt.Sprintf("192.0.2.%d", i+52)
		host := f.host(address)
		f.advertise(address, time.Now(), MDNSService{Type: "_airplay._tcp", Port: 7000, Model: "AppleTV6,2"})
		require.Equal(t, identity.AnswerAccepted, f.resolve(host).Identity.Hardware.State)
		f.exec("UPDATE hosts SET "+change+" WHERE id=$1", host)
		check(host)
	}
}

func TestReportedFamilyWithSharedPrinter(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip, code = "192.0.2.120", "MacBookPro99,3"
	id := f.host(ip)
	f.mdns(id, ip, code, time.Now())
	f.advertise(ip, time.Now(), MDNSService{Type: "_ipp._tcp", Port: 631, Model: "HP LaserJet"})
	a := f.resolve(id).Identity.Hardware
	assert.Equal(t, identity.AnswerReported, a.State)
	assert.Equal(t, code, valueOrEmpty(a.Label))
	assert.Nil(t, a.ProductID)
	require.Len(t, a.Suggestions, 1)
	assert.Equal(t, "apple-mac", valueOrEmpty(a.Suggestions[0].ProductID))
}

func TestDeviceAndServiceModelAgreement(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	for i, tc := range []struct{ device, service, want string }{
		{"WiiM Pro", "WiiM Pro", "wiim-pro"},
		{"WiiM Pro Plus Receiver", "WiiM Pro Plus", "wiim-pro-plus"},
		{"AppleTV3,1", "AppleTV3,1@ECOLOR=1,2,3", "apple-tv-3"},
		{"iPhone15,4@ECOLOR=1,2,3", "iPhone15,4", "apple-iphone-15"},
		{"iPhone15,4", "AT&T TV", ""},
		{"iPhone15,4", "iphone15,4", "apple-iphone-15"},
		{"AudioAccessory5,1", "AudioAccessorySingle5,1", "apple-homepod-mini"},
		{"Mac14,2", "mac14,2", "apple-macbook-air-m2-2022"},
		{"Mac14,2", "Mac14,8", ""},
	} {
		ip := fmt.Sprintf("192.0.2.%d", 120+i)
		id := f.host(ip)
		f.mdns(id, ip, tc.device, time.Now())
		f.advertise(ip, time.Now(), MDNSService{Type: "_airplay._tcp", Port: 7000, Model: tc.service})
		a := f.resolve(id).Identity.Hardware
		assert.Equal(t, tc.want, valueOrEmpty(a.ProductID), tc.device)
		if tc.want == "" {
			assert.Equal(t, identity.SuggestionsConflicting, a.SuggestionState)
		}
	}
	for _, suffix := range []string{"bad", "256,0,0", "1,2", "1,2,3more"} {
		const ip = "192.0.2.129"
		id := f.host(ip)
		f.mdns(id, ip, "Synology DS923+@ECOLOR="+suffix, time.Now())
		assert.Nil(t, f.resolve(id).Identity.Hardware.ProductID, suffix)
		f.exec("DELETE FROM hosts WHERE id=$1", id)
	}
}

func TestDeviceAndServiceModelVariants(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	for i, tc := range []struct{ device, service string }{
		{"WiiM Pro", "WiiM Pro Plus Receiver"},
		{"WiiM Pro Plus Receiver", "WiiM Pro"},
	} {
		ip := fmt.Sprintf("192.0.2.%d", 120+i)
		id := f.host(ip)
		f.mdns(id, ip, tc.device, time.Now())
		f.advertise(ip, time.Now(), MDNSService{Type: "_airplay._tcp", Port: 7000, Model: tc.service})
		a := f.resolve(id).Identity.Hardware
		assert.Equal(t, identity.AnswerUnidentified, a.State)
		assert.Equal(t, identity.SuggestionsConflicting, a.SuggestionState)
		assert.Nil(t, a.ProductID)
		assert.Equal(t, identity.SupportNotAssessed, a.Support)
		require.Len(t, a.Suggestions, 2)
		assert.Equal(t, "WiiM Pro Plus", a.Suggestions[0].Label)
		assert.Equal(t, "WiiM Pro", a.Suggestions[1].Label)
	}
}

func TestPairedNameNeedsCurrentAdapter(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip, mac = "192.0.2.63", "d0:14:11:90:53:42"
	id := f.host(ip)
	f.exec("UPDATE hosts SET mac_address=$2 WHERE id=$1", id, mac)
	f.reverseAnswer(ip, time.Now(), "airthings-hub.example")
	answer := func() identity.Answer { return f.resolve(id).Identity.Hardware }
	require.Empty(t, answer().Suggestions)
	f.exec("SELECT record_adapter_sighting($1,$2,'Airthings',now(),NULL)", ip, mac)
	got := answer()
	require.Equal(t, identity.AnswerUnidentified, got.State)
	require.Equal(t, []string{"airthings-hub"}, suggested(&got))
	f.exec("UPDATE hosts SET is_vip=true WHERE id=$1", id)
	require.Empty(t, answer().Suggestions)
}

func TestResolverRejectedLinuxDoesNotEstablishVirtualHost(t *testing.T) {
	f := newRefreshFixture(t)
	f.exec(`UPDATE hosts SET mac_address='52:54:00:00:00:01' WHERE id=$1`, f.id)
	requireHeld(t)(f.hosts.UpdateDetectedOS(f.ctx, f.ip, f.retentionFixture.read(f.read), &Host{
		ID: f.id, OSName: new("Linux 6.1"), OSFamily: new("Linux"), OSMethod: new("nmap"),
		OSConfidence: new(100), OSDetectedAt: &f.read, OSDetails: JSONB(`{"open_and_closed_tcp":false}`),
	}))
	rules := defaultRules(t)
	in := f.input(f.id, rules)
	os := rules.Catalog.DetectedOS(in, time.Now(), 0)
	require.NotNil(t, os.NmapGuess)
	assert.Equal(t, identity.AnswerUnidentified, os.State)
	assert.NotEqual(t, "virtual", f.resolve(f.id).Identity.Form.Hardware)
	f.exec(`UPDATE hosts SET os_source='manual', os_family='Linux' WHERE id=$1`, f.id)
	assert.Equal(t, "virtual", f.resolve(f.id).Identity.Form.Hardware)
}

func TestDeviceEvidenceAgainstOSGuess(t *testing.T) {
	for _, tc := range []struct {
		model, family, name, product string
	}{
		{"MacBookPro18,3", "iOS", "Apple iOS 13.7 (Darwin 19.6.0)", "apple-macbook-pro-14-inch-m1-pro-2021"},
		{"Example printer", "Linux", "Android 11 (Linux 4.19)", ""},
	} {
		t.Run(tc.model, func(t *testing.T) {
			f := newRefreshFixture(t)
			f.model(tc.model, f.read)
			requireHeld(t)(f.hosts.UpdateDetectedOS(f.ctx, f.ip, f.retentionFixture.read(f.read), &Host{
				ID: f.id, OSName: &tc.name, OSFamily: &tc.family, OSMethod: new("nmap"),
				OSConfidence: new(100), OSDetectedAt: &f.read, OSDetails: JSONB(`{"open_and_closed_tcp":true}`),
			}))
			got := f.resolve(f.id).Identity
			if tc.product != "" {
				assert.Equal(t, identity.AnswerAccepted, got.Hardware.State)
				assert.Equal(t, &tc.product, got.Hardware.ProductID)
				require.NotNil(t, got.OS.Shown)
				assert.Equal(t, "macOS", got.OS.Shown.Label)
			} else {
				assert.Equal(t, identity.AnswerReported, got.Hardware.State)
				assert.Equal(t, &tc.model, got.Hardware.Label)
			}
			assert.Equal(t, identity.AnswerUnidentified, got.OS.State)
			require.NotNil(t, got.OS.NmapGuess)
			assert.Equal(t, tc.name, got.OS.NmapGuess.Name)
			row, err := f.hosts.GetHost(f.ctx, f.id)
			require.NoError(t, err)
			assert.Nil(t, row.OSFamily)
		})
	}
}

func TestSharedAdapterAndConflictingModelsWithRejectedOS(t *testing.T) {
	f := newRefreshFixture(t)
	peer := f.host("192.0.2.81")
	f.exec(`UPDATE hosts SET mac_address='02:00:5e:00:53:81',status='up' WHERE id IN ($1,$2)`, f.id, peer)
	f.model("iPhone15,4", f.read)
	f.advertise(f.ip, f.read, MDNSService{Type: "_airplay._tcp", Port: 7000, Model: "AppleTV3,1"})
	requireHeld(t)(f.hosts.UpdateDetectedOS(f.ctx, f.ip, f.retentionFixture.read(f.read), &Host{
		ID: f.id, OSName: new("Linux 6.1"), OSFamily: new("Linux"), OSMethod: new("nmap"),
		OSConfidence: new(100), OSDetectedAt: &f.read, OSDetails: JSONB(`{"open_and_closed_tcp":false}`),
	}))
	in := f.input(f.id, defaultRules(t))
	assert.True(t, in.Host.SharedMAC)
	assert.False(t, in.Host.PhysicalCandidate())
	got := f.resolve(f.id).Identity
	assert.Equal(t, identity.SuggestionsConflicting, got.Hardware.SuggestionState)
	assert.Nil(t, got.Hardware.ProductID)
	assert.Equal(t, identity.AnswerUnidentified, got.OS.State)
	require.NotNil(t, got.OS.NmapGuess)
	assert.Equal(t, "Linux 6.1", got.OS.NmapGuess.Name)
}

func TestGuestOSAndRelayedDevice(t *testing.T) {
	f := newRefreshFixture(t)
	f.exec(`UPDATE hosts SET mac_address='52:54:00:00:00:01' WHERE id=$1`, f.id)
	f.advertise(f.ip, f.read, MDNSService{Type: "_airplay._tcp", Port: 7000, Model: "WiiM Pro"})
	requireHeld(t)(f.hosts.UpdateDetectedOS(f.ctx, f.ip, f.retentionFixture.read(f.read), &Host{
		ID: f.id, OSName: new("Ubuntu"), OSFamily: new("Linux"), OSMethod: new("nmap"),
		OSConfidence: new(100), OSDetectedAt: &f.read, OSDetails: JSONB(`{"open_and_closed_tcp":true}`),
	}))
	got := f.resolve(f.id).Identity
	assert.Nil(t, got.OS.Family, "the fingerprint cannot displace an embedded device")
	assert.Equal(t, identity.AnswerAccepted, got.Hardware.State)
	assert.Equal(t, new("wiim-pro"), got.Hardware.ProductID)
	f.exec("UPDATE hosts SET hardware_override='virtual' WHERE id=$1", f.id)
	got = f.resolve(f.id).Identity
	require.Equal(t, new("Linux"), got.OS.Family)
	assert.Equal(t, []string{"wiim-pro"}, suggested(&got.Hardware))
	f.exec(`UPDATE hosts SET hardware_override='physical' WHERE id=$1`, f.id)
	assert.Equal(t, identity.AnswerAccepted, f.resolve(f.id).Identity.Hardware.State)

	f.exec(`UPDATE hosts SET hardware_override=NULL WHERE id=$1`, f.id)
	f.exec(`UPDATE identity_observations SET evidence=jsonb_set(evidence,'{0,open_and_closed_tcp}','false')
		WHERE host_id=$1 AND source='host-os'`, f.id)
	got = f.resolve(f.id).Identity
	assert.Equal(t, identity.AnswerUnidentified, got.OS.State)
	assert.Equal(t, identity.AnswerAccepted, got.Hardware.State)
}

func TestGuestDescriptionOmitsAdapterVendor(t *testing.T) {
	f := newRefreshFixture(t)
	f.exec(`UPDATE hosts SET mac_address='52:54:00:00:00:01', vendor='Example Adapter', device_type='server'
		WHERE id=$1`, f.id)
	requireHeld(t)(f.hosts.UpdateDetectedOS(f.ctx, f.ip, f.retentionFixture.read(f.read), &Host{
		ID: f.id, OSName: new("Ubuntu"), OSFamily: new("Linux"), OSMethod: new("nmap"),
		OSConfidence: new(100), OSDetectedAt: &f.read, OSDetails: JSONB(`{"open_and_closed_tcp":true}`),
	}))
	got := f.resolve(f.id).Identity
	assert.Equal(t, identity.AnswerUnidentified, got.Hardware.State)
	assert.Nil(t, got.Hardware.Label)
	assert.Equal(t, new("Example Adapter · Server"), got.Hardware.Description)
	f.exec("UPDATE hosts SET hardware_override='virtual' WHERE id=$1", f.id)
	assert.Equal(t, new("Server"), f.resolve(f.id).Identity.Hardware.Description)
}

func TestStoredAirPlayModelResolvesWithoutDeviceRecord(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.131"
	id := f.host(ip)
	f.advertise(ip, time.Now().Add(-time.Hour),
		MDNSService{Type: "_airplay._tcp", Port: 7000, Model: "Mac14,2", Version: "15.2"})

	replies := f.currentReplies(id)[id]
	require.Len(t, replies, 1)
	assert.Equal(t, mdnsServiceSource, replies[0].Source)
	got := f.resolve(id).Identity
	assert.Equal(t, "apple-macbook-air-m2-2022", valueOrEmpty(got.Hardware.ProductID))
	require.NotNil(t, got.OS.Shown)
	assert.Equal(t, "macOS 15.2", got.OS.Shown.Label)
}
