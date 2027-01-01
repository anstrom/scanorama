package db

import (
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"net/netip"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/capability"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
	"github.com/anstrom/scanorama/internal/structured"
)

func TestSetFormClues(t *testing.T) {
	h := &resolverHost{form: devicetype.HardwareSignals{SharedMAC: true}}
	h.Host.DeviceType = devicetype.Hypervisor
	e := &HostEvidence{}
	e.HardwareOverride = devicetype.Physical
	e.HardwareHostname = "manual-name"
	e.MDNS.Name, e.MDNSModel = "device.local", "AppleTV18,1"
	e.Vendor, e.OSFamily, e.OSManual = "Example", "Linux", true
	e.OpenPorts = []devicetype.Port{{Number: 22, Protocol: "tcp"}}

	h.setFormClues(e)
	assert.Equal(t, devicetype.Physical, h.FormOverride)
	assert.Equal(t, &devicetype.HardwareSignals{
		Hypervisor: true, SharedMAC: true, Hostname: "manual-name",
		MDNSName: "device.local", MDNSModel: "AppleTV18,1",
		Vendor: "Example", OSFamily: "Linux", OSManual: true, OpenPorts: []string{"22/tcp"},
	}, h.Form)

	// An advertised name cannot substitute for an independent hostname.
	e.HardwareHostname, e.HardwareOverride = "", ""
	h.Host.DeviceType = devicetype.Unknown
	h.setFormClues(e)
	assert.Empty(t, h.Form.Hostname)
	assert.Empty(t, h.FormOverride)
	assert.False(t, h.Form.Hypervisor)
}

func TestBannerReportsRequireCatalogSoftware(t *testing.T) {
	catalog := defaultRules(t).Catalog
	at := time.Now()
	endpoint := EvidenceEndpoint{
		Source: SourceBannerGrab, Address: "192.0.2.1", Port: 8443, Transport: ProtocolTCP, ObservedAt: at,
	}
	for _, tc := range []struct{ name, version, want string }{
		{"OpenSSH", "9.6p1", "openbsd-openssh"},
		{"dropbear", "2022.83", "dropbear"},
		{"nginx", "1.24.0", "nginx"},
		{"NGINX", "", "nginx"},
		{"lighttpd", "1.4.75", "lighttpd"},
		{"lighttpd-test", "1.4.75", ""},
		{"envoy", "", "envoy-proxy"},
		{"Envoy Admin", "", ""},
		{"Enphase Envoy", "", ""},
		{"GitLab", "17.8.2\r\nprivate", ""},
		{"GitLab", "17.8.2?token=value", ""},
		{"Ubuntu", "22.04", ""},
		{"iPhone", "", ""},
		{"Example", "1.0", ""},
		{"ssh", "", ""},
		{"", "1.0", ""},
	} {
		h := &resolverHost{}
		h.Host.Period = 7
		h.addBannerProducts(uuid.New(), []PortRead{{
			EvidenceEndpoint: endpoint, product: tc.name, productVersion: tc.version,
		}}, catalog)
		if tc.want == "" {
			assert.Empty(t, h.Reports, tc.name)
			continue
		}
		assert.Equal(t, []identity.Report{{
			Kind: productcatalog.Software, Target: identity.Target{ProductID: tc.want},
			Endpoint: identity.Endpoint{Address: endpoint.Address, Port: endpoint.Port, Transport: endpoint.Transport},
			Source:   SourceBannerGrab, Strength: identity.StrengthObserved, ObservedAt: at.UTC(), Period: 7,
			Release: identity.Release{Version: tc.version},
		}}, h.Reports)
	}
}

// resolverQueries are the queries of one page in order, for hosts with a choice.
func resolverQueries(ids []uuid.UUID) []func(sqlmock.Sqlmock) *sqlmock.ExpectedQuery {
	rows := func(columns int, each func(id uuid.UUID) []driver.Value) *sqlmock.Rows {
		out := sqlmock.NewRows(make([]string, columns))
		for _, id := range ids {
			if each != nil {
				out.AddRow(each(id)...)
			}
		}
		return out
	}
	query := func(pattern string, result *sqlmock.Rows) func(sqlmock.Sqlmock) *sqlmock.ExpectedQuery {
		return func(m sqlmock.Sqlmock) *sqlmock.ExpectedQuery {
			return m.ExpectQuery(pattern).WillReturnRows(result)
		}
	}
	queries := make([]func(sqlmock.Sqlmock) *sqlmock.ExpectedQuery, 0, 16)
	queries = append(queries,
		query(`FROM identity_schedules`, sqlmock.NewRows([]string{"snapshot"})),
		query(`LEFT JOIN address_periods held`, rows(7, func(id uuid.UUID) []driver.Value {
			return []driver.Value{id, "192.0.2.1", 1, false, false, "", false}
		})),
		query(`FROM identity_decisions d`, rows(19, func(id uuid.UUID) []driver.Value {
			return []driver.Value{id, uuid.NewString(), "select", "hardware", "", "", 0, "", "apple-iphone", "", "",
				"", "", "", false, "", time.Now(), "{}", "live"}
		})),
		query(`JOIN address_ports p`, rows(7, nil)),
	)
	for range 2 { // before the window and in it
		queries = append(queries,
			query(`DISTINCT ON`, rows(10, nil)),
			query(`host_snmp_data`, rows(len(deviceTypeHostCols), func(id uuid.UUID) []driver.Value {
				return []driver.Value{id, "", "", "", 0, "", "", "", "", "", nil, nil, "", "", "", "", "", "", 0,
					"192.0.2.1", nil, nil, nil, "", "", nil, "", "", false, nil, "", "", false, false, "", "", false}
			})),
			query(`FROM current_ports`, rows(1, nil)),
			query(`FROM port_banners`, rows(1, nil)),
			query(`state='collected'`, rows(1, nil)),
			query(`JOIN reverse_name_observations`, rows(3, nil)),
			query(`FROM certificates`, rows(1, nil)))
	}
	return queries
}

func TestResolverInputs_QueriesDoNotGrowWithHosts(t *testing.T) {
	for _, count := range []int{1, 50, 500} {
		database, mock := newMockDB(t)
		ids := make([]uuid.UUID, count)
		for i := range ids {
			ids[i] = uuid.New()
		}
		mock.ExpectBegin()
		for _, expect := range resolverQueries(ids) {
			expect(mock)
		}
		mock.ExpectRollback()
		page, err := NewIdentityRepository(database).ResolverInputs(t.Context(), ids, time.Now(), defaultRules(t))
		require.NoError(t, err)
		require.Len(t, page.Hosts, count)
		for _, host := range page.Hosts {
			assert.Len(t, host.Decisions, 1)
		}
		require.NoError(t, mock.ExpectationsWereMet())
	}
}

func TestResolverInputs_NoAnswerFromAPartialRead(t *testing.T) {
	ids := []uuid.UUID{uuid.New()}
	for failing := range resolverQueries(ids) {
		database, mock := newMockDB(t)
		mock.ExpectBegin()
		for _, expect := range resolverQueries(ids)[:failing] {
			expect(mock)
		}
		resolverQueries(ids)[failing](mock).WillReturnError(sql.ErrConnDone)
		mock.ExpectRollback()
		page, err := NewIdentityRepository(database).ResolverInputs(t.Context(), ids, time.Now(), defaultRules(t))
		require.Error(t, err, failing)
		assert.Nil(t, page)
		require.NoError(t, mock.ExpectationsWereMet())
	}

	database, mock := newMockDB(t)
	mock.ExpectBegin().WillReturnError(sql.ErrConnDone)
	_, err := NewIdentityRepository(database).ResolverInputs(t.Context(), ids, time.Now(), defaultRules(t))
	require.Error(t, err)

	rules := defaultRules(t)
	rules.Match = func(uuid.UUID, *HostEvidence) ([]identity.Report, error) { return nil, assert.AnError }
	database, mock = newMockDB(t)
	mock.ExpectBegin()
	for _, expect := range resolverQueries(ids) {
		expect(mock)
	}
	mock.ExpectRollback()
	_, err = NewIdentityRepository(database).ResolverInputs(t.Context(), ids, time.Now(), rules)
	require.ErrorIs(t, err, assert.AnError)
}

func defaultRules(t *testing.T) ResolverRules {
	t.Helper()
	catalog, err := identity.DefaultCatalog()
	require.NoError(t, err)
	devices, err := identity.DefaultDeviceRecognition()
	require.NoError(t, err)
	return ResolverRules{Catalog: catalog, Devices: devices}
}

func TestReportedFamilyPreservesModel(t *testing.T) {
	rules := defaultRules(t)
	now := time.Now().UTC()
	resolver := (&ResolverPage{At: now}).Resolver(rules.Catalog.ProductInfo)
	answer := func(model, vendor string) identity.Answer {
		h := &resolverHost{}
		h.Host.Address = "192.0.2.42"
		o := probe.Observation{Source: mdnsDeviceSource, ObservedAt: now,
			Target: probe.Target{Endpoint: netip.MustParseAddrPort("192.0.2.42:0")},
			Facts:  []capability.StoredFact{mdnsFact("mdns.device.model", model)}}
		h.addReply(&o, AdapterSighting{Vendor: vendor}, rules)
		return resolver.Resolve(&h.ResolverInput, now).Identity.Hardware
	}
	for _, tc := range []struct{ model, similar, product string }{
		{"MacBookPro21,7", "MacBookPro21,7X", "apple-mac"},
		{"iPad22,3", "iPad22", "apple-ipad"},
		{"Watch16,2", "Watch16,0", "apple-watch"},
	} {
		got := answer(tc.model, "Apple")
		require.Equal(t, identity.AnswerReported, got.State)
		require.Equal(t, tc.model, *got.Label)
		require.Len(t, got.Suggestions, 1)
		require.Equal(t, tc.product, *got.Suggestions[0].ProductID)
		require.Empty(t, answer(tc.similar, "Apple").Suggestions)
		require.Empty(t, answer(tc.model, "Example Networks").Suggestions)
	}
}

func TestAppleSystemReports(t *testing.T) {
	rules := defaultRules(t)
	now := time.Now().UTC()
	resolver := (&ResolverPage{At: now}).Resolver(rules.Catalog.ProductInfo)
	airplay := func(h *resolverHost, model, version string, port uint16, at time.Time) {
		h.Host.Address = "192.0.2.42"
		reply := mdnsReplies([]MDNSService{{Type: "_airplay._tcp", Port: port, Model: model, Version: version}})[0]
		h.addReply(&probe.Observation{Source: reply.Source, ObservedAt: at, Facts: reply.Facts,
			Target: probe.Target{Endpoint: netip.MustParseAddrPort("192.0.2.42:0")},
		}, AdapterSighting{Vendor: "Apple"}, rules)
	}
	for _, tc := range []struct{ model, version, want string }{
		{"AppleTV6,2", "18.2", "tvOS 18.2"},
		{"AppleTV3,1", "7.8", ""},
		{"AppleTV99,9", "18.2", ""},
		{"AudioAccessory5,1", "18.2", "HomePod Software 18.2"},
		{"AudioAccessory99,1", "18.2", ""},
		{"iPhone15,4", "18.2", "iOS 18.2"},
		{"iPad13,4", "18.2", "iPadOS 18.2"},
		{"iPad5,3", "13.1", "iPadOS 13.1"},
		{"iPad5,3", "12.4", "iOS 12.4"},
		{"MacBookPro18,3", "", "macOS"},
		{"MacBookPro18,3", "15.1", "macOS 15.1"},
		{"", "18.2", ""},
	} {
		h := &resolverHost{}
		airplay(h, tc.model, tc.version, 7000, now)
		answer := resolver.Resolve(&h.ResolverInput, now).Identity.OS
		if tc.want == "" {
			assert.Nil(t, answer.Shown, tc.model)
			continue
		}
		require.NotNil(t, answer.Shown, tc.model)
		assert.Equal(t, tc.want, answer.Shown.Label, tc.model)
		if tc.version == "" {
			assert.Equal(t, identity.AnswerUnidentified, answer.State)
			e := &HostEvidence{}
			e.SNMPSysDescr, e.SNMPObservedAt = "Debian 12", now.Add(-time.Hour)
			h.addSNMP(e, rules)
			assert.Equal(t, "Debian 12", resolver.Resolve(&h.ResolverInput, now).Identity.OS.Shown.Label)
		}
		h.Host.Period++
		assert.Nil(t, resolver.Resolve(&h.ResolverInput, now).Identity.OS.Shown)
	}
	h := &resolverHost{}
	airplay(h, "Mac14,2", "15.2", 7001, now)
	airplay(h, "Mac14,2", "15.1", 7000, now.Add(-time.Hour))
	require.Equal(t, "macOS 15.2", resolver.Resolve(&h.ResolverInput, now).Identity.OS.Shown.Label)
}

func TestAppleSystemNeedsMatchingHardware(t *testing.T) {
	rules := defaultRules(t)
	now := time.Now().UTC()
	resolver := (&ResolverPage{At: now}).Resolver(rules.Catalog.ProductInfo)
	for _, tc := range []struct {
		name, model, vendor, product, want string
		reject, closed                     bool
	}{
		{"rejected", "AppleTV6,2", "Apple", "apple-tv-4k-1", "", true, false},
		{"same hardware", "AppleTV6,2", "Apple", "apple-tv-4k-1", "tvOS 18.2", false, false},
		{"different model", "AppleTV6,2", "Apple", "apple-tv-4k-2", "tvOS", false, false},
		{"different OS", "AppleTV6,2", "Apple", "lg-webos-tv", "webOS", false, false},
		{"proxy", "AudioAccessory5,1", "Example Networks", "", "", false, false},
		{"closed", "AppleTV6,2", "Apple", "", "", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &resolverHost{}
			h.Host.Address = "192.0.2.42"
			s := MDNSService{Type: "_airplay._tcp", Port: 7000, Model: tc.model, Version: "18.2"}
			reply := mdnsReplies([]MDNSService{s})[0]
			h.addReply(&probe.Observation{Source: reply.Source, ObservedAt: now, Facts: reply.Facts,
				Target: probe.Target{Endpoint: netip.MustParseAddrPort("192.0.2.42:0")},
			}, AdapterSighting{Vendor: tc.vendor}, rules)
			if tc.closed {
				h.Ports = []identity.PortState{{ClosedAt: now, Endpoint: identity.Endpoint{
					Address: h.Host.Address, Transport: "tcp", Port: 7000}}}
			}
			if tc.product != "" {
				d := identity.OperatorDecision{ID: "choice", Kind: productcatalog.Hardware, Scope: identity.HostScope(),
					Target: identity.Target{ProductID: tc.product}, Action: identity.ActionSelect, DecidedAt: now}
				if tc.reject {
					d.Action = identity.ActionReject
				}
				h.Decisions = []identity.OperatorDecision{d}
			}
			got := resolver.Resolve(&h.ResolverInput, now).Identity
			if tc.want == "" {
				require.Nil(t, got.OS.Shown)
				require.Nil(t, got.Hardware.ProductID)
			} else {
				require.NotNil(t, got.OS.Shown)
				assert.Equal(t, tc.want, got.OS.Shown.Label)
			}
		})
	}
}

func TestMacOSGeneration(t *testing.T) {
	rules := defaultRules(t)
	now := time.Now().UTC()
	resolver := (&ResolverPage{At: now}).Resolver(rules.Catalog.ProductInfo)
	for _, tc := range []struct{ generation, release, want string }{
		{"22", "", "macOS 13"}, {"24", "", "macOS 15"}, {"25", "", "macOS 26"},
		{"99", "", "macOS"}, {"24", "15.2", "macOS 15.2"},
	} {
		h := &resolverHost{}
		h.Host.Address = "192.0.2.42"
		o := probe.Observation{Source: mdnsDeviceSource, ObservedAt: now,
			Target: probe.Target{Endpoint: netip.MustParseAddrPort("192.0.2.42:0")},
			Facts: []capability.StoredFact{mdnsFact("mdns.device.model", "Mac14,2"),
				mdnsFact("mdns.device.osxvers", tc.generation)}}
		if tc.release != "" {
			o.Facts = append(o.Facts, mdnsFact("mdns.device.osvers", tc.release))
		}
		h.addReply(&o, AdapterSighting{Vendor: "Apple"}, rules)
		got := resolver.Resolve(&h.ResolverInput, now).Identity.OS
		require.NotNil(t, got.Shown)
		assert.Equal(t, tc.want, got.Shown.Label)
	}
}

func TestCurrentSystemReports(t *testing.T) {
	rules := defaultRules(t)
	now := time.Now().UTC()
	resolver := (&ResolverPage{At: now}).Resolver(rules.Catalog.ProductInfo)
	host := &resolverHost{}
	host.Host.Address, host.Host.Period = "192.0.2.14", 3
	e := &HostEvidence{}
	e.SNMPSysDescr, e.SNMPObservedAt = "DSM 7.2.1", now
	host.addSNMP(e, rules)
	os := resolver.Resolve(&host.ResolverInput, now).Identity.OS
	require.NotNil(t, os.Shown)
	assert.Equal(t, "DSM 7.2.1", os.Shown.Label)
	assert.Equal(t, "snmp", os.Shown.Source)
	assert.Equal(t, identity.Endpoint{Address: host.Host.Address, Transport: ProtocolUDP, Port: 161},
		host.Reports[0].Endpoint)

	host.Host.Period++
	assert.Nil(t, resolver.Resolve(&host.ResolverInput, now).Identity.OS.Shown)
	const source = "ubiquiti.discovery"
	o := probe.Observation{Source: source, ObservedAt: now}
	o.Target.Endpoint = netip.MustParseAddrPort("192.0.2.14:10001")
	o.Target.Protocol = "udp"
	o.Facts = []capability.StoredFact{
		{Source: source + ".platform", ParserRef: source + ".v1", Value: "BZ"},
		{Source: source + ".component_firmware", ParserRef: source + ".v1", Value: "BZ.example.v6.5.12.1234"},
	}
	host.addReply(&o, AdapterSighting{Vendor: "Ubiquiti"}, rules)
	os = resolver.Resolve(&host.ResolverInput, now).Identity.OS
	require.NotNil(t, os.Shown)
	assert.Equal(t, "UniFi AP firmware 6.5.12", os.Shown.Label)
	assert.Equal(t, source, os.Shown.Source)
	host.Ports = []identity.PortState{{Period: host.Host.Period, ClosedAt: now,
		Endpoint: identity.Endpoint{Address: host.Host.Address, Transport: "udp", Port: 10001}}}
	assert.Nil(t, resolver.Resolve(&host.ResolverInput, now).Identity.OS.Shown)
}

func TestUniFiConsoleAnswer(t *testing.T) {
	rules := defaultRules(t)
	now := time.Now().UTC()
	page := ResolverPage{At: now}
	resolver := page.Resolver(rules.Catalog.ProductInfo)
	const source = "ubiquiti.discovery"
	answer := func(code string, explicit, shared bool) identity.Answer {
		t.Helper()
		h := &resolverHost{}
		h.Host.Address, h.Host.SharedMAC = "192.0.2.14", shared
		o := probe.Observation{Source: source, ObservedAt: now}
		o.Target.Endpoint = netip.MustParseAddrPort("192.0.2.14:10001")
		o.Facts = []capability.StoredFact{{Source: source + ".platform", ParserRef: source + ".v1", Value: code}}
		if explicit {
			o.Facts = append(o.Facts, capability.StoredFact{
				Source: source + ".model_code", ParserRef: source + ".v1", Value: code,
			})
		}
		h.addReply(&o, AdapterSighting{Vendor: "Ubiquiti"}, rules)
		return resolver.Resolve(&h.ResolverInput, now).Identity.Hardware
	}
	for code, product := range map[string]string{
		"UDR7": "ubiquiti-udr7", "UDM-Pro": "ubiquiti-udm-pro", "UDMPRO": "ubiquiti-udm-pro",
	} {
		for _, explicit := range []bool{false, true} {
			got := answer(code, explicit, false)
			require.Equal(t, identity.AnswerAccepted, got.State, code)
			require.Equal(t, product, *got.ProductID)
			require.Equal(t, source, got.Evidence.Source)
		}
	}
	shared := answer("UDR7", true, true)
	require.Equal(t, identity.AnswerUnidentified, shared.State)
	require.Nil(t, shared.ProductID)
	require.Len(t, shared.Suggestions, 1)
	require.Equal(t, "ubiquiti-udr7", *shared.Suggestions[0].ProductID)
	for _, code := range []string{"LAB-X9", "UDR7X", "udr7", "DS923+"} {
		got := answer(code, true, false)
		require.Equal(t, identity.AnswerReported, got.State, code)
		assert.Nil(t, got.ProductID)
		assert.Equal(t, code, *got.Label)
	}
	assert.Equal(t, identity.AnswerUnidentified, answer("UFP-UAP-B", false, false).State)
	assert.Equal(t, identity.AnswerUnidentified, answer("ABCDEF123456", true, false).State)
}

func TestSNMPModelNeedsExactReviewedProduct(t *testing.T) {
	rules := defaultRules(t)
	for _, tc := range []struct{ description, want string }{
		{"Synology DS923+", "synology-ds923-plus"},
		{"Example service on Synology DS923+", ""},
		{"DiskStation", ""},
	} {
		h := &resolverHost{}
		h.Host.Address = "192.0.2.50"
		e := &HostEvidence{}
		e.SNMPSysDescr, e.SNMPObservedAt = tc.description, time.Now()
		h.addHints(e, rules)
		if tc.want == "" {
			assert.Empty(t, h.Reports)
			continue
		}
		if assert.Len(t, h.Reports, 1) {
			assert.Equal(t, tc.want, h.Reports[0].Target.ProductID)
			assert.Equal(t, "snmp", h.Reports[0].Source)
		}
	}
}

func TestSNMPModelVendor(t *testing.T) {
	rules := defaultRules(t)
	h := &resolverHost{}
	h.Host.Address = "192.0.2.50"
	e := &HostEvidence{}
	e.SNMPSysDescr, e.SNMPObservedAt = "iPhone 15", time.Now()
	e.Adapter = AdapterSighting{MAC: "00:00:5e:00:53:50", Vendor: "Example Networks", ObservedAt: e.SNMPObservedAt}
	h.addHints(e, rules)
	assert.Empty(t, h.Reports)
	e.Adapter.Vendor = "Apple"
	h.addHints(e, rules)
	require.Len(t, h.Reports, 1)
	assert.Equal(t, "apple-iphone-15", h.Reports[0].Target.ProductID)
}

func TestIndependentDeviceNames(t *testing.T) {
	rules := defaultRules(t)
	now := time.Now().UTC()
	page := ResolverPage{At: now}
	resolver := page.Resolver(rules.Catalog.ProductInfo)
	first := ObservedName{Name: "Phantom-Gold.example", ObservedAt: now.Add(-time.Hour)}
	second := ObservedName{Name: "Phantom-Silver.example", ObservedAt: now.Add(-time.Minute)}
	answer := func(mdns ObservedName, seen time.Time, names ...ObservedName) identity.Answer {
		h := &resolverHost{}
		h.Host.Address = "192.0.2.14"
		e := &HostEvidence{}
		e.Adapter = AdapterSighting{MAC: "00:00:5e:00:53:14", Vendor: "Devialet", ObservedAt: seen}
		e.MDNS, e.ReverseNames = mdns, names
		h.addName(e, rules.Devices)
		return resolver.Resolve(&h.ResolverInput, now).Identity.Hardware
	}
	assert.Equal(t, identity.AnswerUnidentified, answer(first, time.Time{}).State)
	assert.Equal(t, identity.AnswerUnidentified, answer(first, now.Add(-31*24*time.Hour)).State)
	a := answer(first, now)
	require.Equal(t, identity.AnswerAccepted, a.State)
	assert.Equal(t, "mdns.name", a.Evidence.Source)
	assert.Equal(t, first.ObservedAt, a.Evidence.ObservedAt)
	for _, conflict := range []identity.Answer{answer(first, now, second), answer(ObservedName{}, now, first, second)} {
		assert.Equal(t, identity.SuggestionsConflicting, conflict.SuggestionState)
		assert.Nil(t, conflict.ProductID)
		assert.Equal(t, identity.SupportNotAssessed, conflict.Support)
	}
}

func TestEnphaseGatewayNames(t *testing.T) {
	rules := defaultRules(t)
	now := time.Now().UTC()
	page := ResolverPage{At: now}
	resolver := page.Resolver(rules.Catalog.ProductInfo)
	const product = "enphase-iq-gateway"
	for _, tc := range []struct {
		name, vendor string
		want         string
	}{
		{"Envoy.local", "Enphase Energy", "accepted"},
		{"envoy-2.local", "Enphase Energy", "suggested"},
		{"envoy-20.local", "Enphase", "suggested"},
		{"envoy-2", "Example Networks", ""},
		{"envoy", "", ""},
		{"envoy", "Example Networks", ""},
		{"envoy-proxy", "Enphase Energy", ""},
	} {
		h := &resolverHost{}
		h.Host.Address = "192.0.2.42"
		e := &HostEvidence{}
		e.Type = "energy"
		e.MDNS = ObservedName{Name: tc.name, ObservedAt: now}
		if tc.vendor != "" {
			e.Adapter = AdapterSighting{Vendor: tc.vendor, MAC: "02:00:5e:00:53:42", ObservedAt: now}
		}
		h.addName(e, rules.Devices)
		a := resolver.Resolve(&h.ResolverInput, now).Identity.Hardware
		if tc.want == "" {
			require.Nil(t, a.Shown)
			continue
		}
		require.NotNil(t, a.Shown)
		require.Equal(t, tc.want, a.Shown.State, tc)
		switch tc.want {
		case "accepted":
			assert.Equal(t, product, *a.ProductID)
			assert.Equal(t, &now, a.Evidence.AdapterObservedAt)
		case "suggested":
			require.Len(t, a.Suggestions, 1)
			assert.Equal(t, product, *a.Suggestions[0].ProductID)
		}
	}
}

func TestGatewayNames(t *testing.T) {
	const (
		plejd   = "plejd-gateway"
		pulse   = "tibber-pulse"
		overkiz = "overkiz-gateway"
		pin     = "gateway-0000-0042-0007"
		ca      = "Overkiz Device Server CA"
		mac     = "02:00:5e:00:53:42"
		oui     = "f8:81:1a:00:53:42"
	)
	rules := defaultRules(t)
	now := time.Now().UTC()
	page := ResolverPage{At: now}
	resolver := page.Resolver(rules.Catalog.ProductInfo)
	for _, tc := range []struct {
		name, vendor, mac, issuer, want string
		accepted                        bool
	}{
		{"Plejd-Gateway.local", "Plejd AB", mac, "", plejd, true},
		{"PLEJD-GATEWAY", "", "", "", plejd, false},
		{"Plejd-Gateway-2.local", "Plejd AB", mac, "", "", false},
		{"Plejd-Gateway-backup", "Plejd", mac, "", "", false},
		{"lamp", "Plejd", mac, "", "", false},
		{"Pulse005E005342.example", "Example Module", mac, "", pulse, false},
		{"pulse02005e005342", "", mac, "", pulse, false},
		{"Pulse02005e005343", "", mac, "", "", false},
		{"Pulse02005e005342", "", "", "", "", false},
		{"Pulse005e005342", "", "bad-mac", "", "", false},
		{"Pulse005e00534z", "", mac, "", "", false},
		{"Pulse", "Tibber", mac, "", "", false},
		{pin + ".local", "", mac, ca, overkiz, false},
		{pin, "", oui, "", overkiz, false},
		{pin, "", mac, "", "", false},
		{pin, "", mac, ca + " Backup", "", false},
		{"other", "", mac, ca, "", false},
		{"other", "", oui, ca, "", false},
		{pin + "9", "", oui, ca, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &resolverHost{}
			h.Host.Address = "192.0.2.42"
			e := &HostEvidence{}
			e.MDNS = ObservedName{Name: tc.name, ObservedAt: now}
			if tc.mac != "" {
				e.Adapter = AdapterSighting{Vendor: tc.vendor, MAC: tc.mac, ObservedAt: now}
			}
			if tc.issuer != "" {
				e.CertIssuers = []string{tc.issuer}
				e.Certificates = []*CurrentCertificate{{Issuer: tc.issuer, EvidenceEndpoint: EvidenceEndpoint{
					Address: h.Host.Address, Source: SourceCertificate, ObservedAt: now, Port: 443, Transport: "tcp",
				}}}
			}
			h.addName(e, rules.Devices)
			h.addHints(e, rules)
			a := resolver.Resolve(&h.ResolverInput, now).Identity.Hardware
			switch {
			case tc.want == "":
				assert.Equal(t, identity.AnswerUnidentified, a.State)
			case tc.accepted:
				require.Equal(t, identity.AnswerAccepted, a.State)
				assert.Equal(t, &tc.want, a.ProductID)
				assert.Equal(t, &now, a.Evidence.AdapterObservedAt)
			default:
				require.Equal(t, identity.AnswerUnidentified, a.State)
				require.Len(t, a.Suggestions, 1)
				assert.Equal(t, &tc.want, a.Suggestions[0].ProductID)
			}
			data, err := json.Marshal(a)
			require.NoError(t, err)
			assert.NotContains(t, string(data), "0000-0042-0007")
			assert.NotContains(t, string(data), "005342")
		})
	}
}

func TestApplianceNames(t *testing.T) {
	const bsh = "BSH HausgerÃ¤te GmbH"
	const other = "Example Module Works"
	const mac = "02:00:5e:00:53:42"
	const miele = "00:1d:63:00:53:42"
	rules := defaultRules(t)
	now := time.Now().UTC()
	page := ResolverPage{At: now}
	resolver := page.Resolver(rules.Catalog.ProductInfo)
	for _, tc := range []struct{ name, vendor, mac, state, label string }{
		{"BoScH-TEST42-02005e005343.example", bsh, mac, "accepted", "Bosch TEST42"},
		{"GAGGENAU-GT42-02005E005342.local", other, mac, "accepted", "Gaggenau GT42"},
		{"neff-LAB8-02005e005342", "", mac, "accepted", "Neff LAB8"},
		{"balay-Test7-02005e005343", "BSH Home Appliances", mac, "accepted", "Balay TEST7"},
		{"siemens-dishwasher-123456789012345678.example", bsh, mac, "accepted", "Siemens Dishwasher"},
		{"thermador-oven-000000000000000001", "BSH", mac, "accepted", "Thermador Oven"},
		{"neff-futuretype-000000000000000002", bsh, mac, "accepted", "Neff Futuretype"},
		{"Miele-001d63fffe005342.example", other, miele, "accepted", "Miele"},
		{"miele-021D63FFFE005342.local", other, miele, "accepted", "Miele"},
		{"Miele-001d63fffe005343", "Miele & Cie. KG", mac, "accepted", "Miele"},
		{"Miele-001D63FFFE005343", other, miele, "suggested", "Miele"},
		{"Miele-001D63FFFF005342", "Miele", miele, "suggested", "Miele"},
		{"Bosch-TEST42-02005e005343", other, mac, "suggested", "Bosch"},
		{"Siemens-oven-000000000000000001", other, mac, "suggested", "Siemens"},
		{"Bosch-kitchen", bsh, mac, "suggested", "Bosch"},
		{"Gaggenau", bsh, mac, "suggested", "Gaggenau"},
		{"Bosch-Oven--123456789012345678", bsh, mac, "unidentified", ""},
		{"Bosch-SteAm-Oven-123456789012345678", bsh, mac, "accepted", "Bosch Steam oven"},
		{"BOSCH-DINION-5000", "Bosch Security Systems", mac, "unidentified", ""},
		{"lab.bosch-TEST42-02005e005342", bsh, mac, "unidentified", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, source := range []string{"mdns.name", "dns.reverse"} {
				h := &resolverHost{}
				h.Host.Address = "192.0.2.42"
				h.form.MAC = tc.mac
				e := &HostEvidence{}
				e.Adapter = AdapterSighting{MAC: tc.mac, Vendor: tc.vendor, ObservedAt: now}
				n := ObservedName{Name: tc.name, ObservedAt: now}
				if source == "mdns.name" {
					e.MDNS = n
				} else {
					e.ReverseNames = []ObservedName{n}
				}
				h.addName(e, rules.Devices)
				a := resolver.Resolve(&h.ResolverInput, now).Identity.Hardware
				if tc.state == "unidentified" {
					require.Nil(t, a.Shown)
				} else {
					require.NotNil(t, a.Shown)
					require.Equal(t, tc.state, a.Shown.State, source)
				}
				assert.Nil(t, a.ProductID)
				assert.Equal(t, identity.SupportNotAssessed, a.Support)
				switch tc.state {
				case "accepted":
					require.NotNil(t, a.Label)
					assert.Equal(t, tc.label, *a.Label)
					assert.Equal(t, source, a.Evidence.Source)
				case "suggested":
					require.Len(t, a.Suggestions, 1)
					assert.Equal(t, tc.label, a.Suggestions[0].Label)
				}
				data, err := json.Marshal(a)
				require.NoError(t, err)
				assert.NotContains(t, string(data), "005342")
				assert.NotContains(t, string(data), "123456789012345678")
			}
		})
	}
}

func TestReportedModelRefinesObservedFamily(t *testing.T) {
	rules := defaultRules(t)
	now := time.Now().UTC()
	resolver := (&ResolverPage{At: now}).Resolver(rules.Catalog.ProductInfo)
	h := &resolverHost{}
	h.Host.Address = "192.0.2.42"
	e := &HostEvidence{}
	e.Type = "printer"
	e.MDNS = ObservedName{Name: "HPIABC123", ObservedAt: now}
	e.Adapter = AdapterSighting{Vendor: "HP", ObservedAt: now}
	h.addName(e, rules.Devices)
	family := resolver.Resolve(&h.ResolverInput, now).Identity.Hardware
	require.Equal(t, identity.AnswerAccepted, family.State)
	require.Equal(t, new("hp-printers"), family.ProductID)
	o := probe.Observation{Source: "hp.printer", ObservedAt: now,
		Target: probe.Target{Endpoint: netip.MustParseAddrPort("192.0.2.42:631"), Protocol: "tcp"},
		Facts: []capability.StoredFact{{Source: "hp.printer.model", ParserRef: "hp.printer.ipp.v1",
			Value: "HP LaserJet Example"}}}
	h.addReply(&o, AdapterSighting{Vendor: "HP"}, rules)
	got := resolver.Resolve(&h.ResolverInput, now).Identity.Hardware
	require.Equal(t, identity.AnswerReported, got.State)
	assert.Equal(t, new("HP LaserJet Example"), got.Label)
	assert.True(t, resolver.Resolve(&h.ResolverInput, now).Established.ModelAnswered)

	// The collector can also establish a direct printer with a third-party adapter.
	other := &resolverHost{}
	other.Host.Address = h.Host.Address
	other.addReply(&o, AdapterSighting{Vendor: "Example Networks"}, rules)
	reported := resolver.Resolve(&other.ResolverInput, now).Identity.Hardware
	require.Equal(t, identity.AnswerReported, reported.State)
	assert.Equal(t, got.Label, reported.Label)
}

func addReceiverReply(t *testing.T, h *resolverHost, rules ResolverRules, now time.Time,
	source, manufacturer, model string,
) {
	t.Helper()
	port := uint16(7000)
	if source == capability.CastInfo {
		port = 8443
	}
	o := probe.Observation{
		Source: source, ObservedAt: now,
		Target: probe.Target{
			Endpoint: netip.AddrPortFrom(netip.MustParseAddr(h.Host.Address), port), Protocol: ProtocolTCP,
		},
	}
	fields := map[string]string{"model": model, "manufacturer": manufacturer, "firmware": "4.3.2"}
	for field, text := range fields {
		output, ok := capability.Field(o.Source, field)
		require.True(t, ok)
		o.Facts = append(o.Facts, capability.StoredFact{
			Source: o.Source + "." + field, ParserRef: output.ParserRef, Value: text,
		})
	}
	h.addReply(&o, AdapterSighting{}, rules)
}

func TestReceiverCatalogModels(t *testing.T) {
	rules := defaultRules(t)
	now := time.Now().UTC()
	resolver := (&ResolverPage{At: now}).Resolver(rules.Catalog.ProductInfo)
	for _, tc := range []struct {
		source, manufacturer, model, product string
	}{
		{capability.AirPlayInfo, "Denon", "Denon AVC-X4800H", "denon-avc-x4800h"},
		{capability.AirPlayInfo, "Devialet", "Phantom 108 dB", "devialet-phantom-108-db"},
		{capability.AirPlayInfo, "Linkplay Technology Inc.", "WiiM Pro Plus Receiver", "wiim-pro-plus"},
		{capability.CastInfo, "Google Inc.", "Nest Audio", "google-nest-audio"},
		{capability.CastInfo, "Linkplay Technology Inc", "WiiM Pro Receiver", "wiim"},
		{capability.CastInfo, "Example Audio", "Chromecast", "google-chromecast"},
		{capability.CastInfo, "Example Audio", "Google Home", "google-home"},
	} {
		t.Run(tc.model, func(t *testing.T) {
			match, _, ok := rules.Devices.StructuredModel([]structured.Reply{{
				Source: tc.source, Fields: map[string]string{"manufacturer": tc.manufacturer, "model": tc.model},
			}})
			require.True(t, ok)
			assert.Equal(t, tc.product, rules.Devices.HardwareID(match))
			h := &resolverHost{}
			h.Host.Address = "192.0.2.42"
			addReceiverReply(t, h, rules, now, tc.source, tc.manufacturer, tc.model)
			got := resolver.Resolve(&h.ResolverInput, now).Identity
			assert.Equal(t, new(tc.product), got.Hardware.ProductID)
			assert.Equal(t, new("4.3.2"), got.OS.Version)
			assert.Nil(t, got.OS.Family)
			require.NotNil(t, got.OS.Shown)
			if tc.product == "devialet-phantom-108-db" {
				assert.Equal(t, new("devialet-os"), got.OS.ProductID)
				assert.Equal(t, "Devialet OS 4.3.2", got.OS.Shown.Label)
				assert.Equal(t, "catalog", got.OS.Shown.Source)
				return
			}
			assert.Equal(t, "Firmware 4.3.2", got.OS.Shown.Label)
			assert.Equal(t, tc.source, got.OS.Shown.Source)
		})
	}
}

func TestReceiverFirmwareVersionOfACatalogOS(t *testing.T) {
	rules := defaultRules(t)
	now := time.Now().UTC()
	resolver := (&ResolverPage{At: now}).Resolver(rules.Catalog.ProductInfo)
	receiver := func(versions ...string) *resolverHost {
		h := &resolverHost{}
		h.Host.Address = "192.0.2.42"
		for i, version := range versions {
			h.add(&identity.Report{
				Kind: productcatalog.Hardware, Target: identity.Target{ProductID: "devialet-phantom-108-db"},
				Endpoint: identity.Endpoint{Address: h.Host.Address, Transport: ProtocolTCP, Port: 7000 + i},
				Source:   []string{capability.AirPlayInfo, capability.CastInfo}[i],
				Strength: identity.StrengthDevice, ObservedAt: now, ReportedFirmware: version,
			})
		}
		return h
	}
	disputed := resolver.Resolve(&receiver("4.3.2", "4.4.0").ResolverInput, now).Identity.OS
	assert.Equal(t, new("devialet-os"), disputed.ProductID)
	assert.Nil(t, disputed.Version, "equally recent replies disagree")

	h := receiver("4.3.2")
	h.Decisions = append(h.Decisions, identity.OperatorDecision{
		ID: "1", Kind: productcatalog.OS, Scope: identity.HostScope(), Action: identity.ActionReject,
		Target: identity.Target{Label: "Firmware"},
	})
	rejected := resolver.Resolve(&h.ResolverInput, now).Identity.OS
	assert.Equal(t, new("devialet-os"), rejected.ProductID)
	assert.Nil(t, rejected.Version, "the user rejected the firmware answer")
}

// webOS has a version of its own, apart from the firmware number of the TV.
func TestReceiverFirmwareIsNotEveryCatalogOSVersion(t *testing.T) {
	rules := defaultRules(t)
	now := time.Now().UTC()
	h := &resolverHost{}
	h.Host.Address = "192.0.2.42"
	h.add(&identity.Report{
		Kind: productcatalog.Hardware, Target: identity.Target{ProductID: "lg-webos-tv"},
		Endpoint: identity.Endpoint{Address: h.Host.Address, Transport: ProtocolTCP, Port: 7000},
		Source:   capability.AirPlayInfo, Strength: identity.StrengthDevice, ObservedAt: now,
		ReportedFirmware: "4.3.2",
	})
	got := (&ResolverPage{At: now}).Resolver(rules.Catalog.ProductInfo).Resolve(&h.ResolverInput, now).Identity
	require.Equal(t, new("lg-webos-tv"), got.Hardware.ProductID)
	assert.Equal(t, new("lg-webos"), got.OS.ProductID)
	assert.Nil(t, got.OS.Version)
}

// Many speakers run Linux, and an OS answer never decides the hardware.
func TestReceiverKeepsItsModelBesideAnOSAnswer(t *testing.T) {
	rules := defaultRules(t)
	now := time.Now().UTC()
	resolver := (&ResolverPage{At: now}).Resolver(rules.Catalog.ProductInfo)
	h := &resolverHost{}
	h.Host.Address = "192.0.2.42"
	e := &HostEvidence{}
	e.SNMPSysDescr, e.SNMPObservedAt = "Debian 12", now
	h.addSNMP(e, rules)
	os := resolver.Resolve(&h.ResolverInput, now).Identity.OS
	require.NotNil(t, os.Family)
	addReceiverReply(t, h, rules, now, capability.AirPlayInfo, "Devialet", "Phantom 108 dB")
	got := resolver.Resolve(&h.ResolverInput, now).Identity
	assert.Equal(t, new("devialet-phantom-108-db"), got.Hardware.ProductID)
	assert.Equal(t, os.Family, got.OS.Family)
}

func TestReceiverSoftwareDoesNotIdentifyItsHost(t *testing.T) {
	rules := defaultRules(t)
	now := time.Now().UTC()
	resolver := (&ResolverPage{At: now}).Resolver(rules.Catalog.ProductInfo)
	for _, tc := range []struct {
		name          string
		role          devicetype.Type
		virtual       bool
		system        string
		product       string
		reportedModel bool
	}{
		{name: "Linux server", role: devicetype.Server, system: "Debian 12"},
		{name: "virtual machine", virtual: true},
		{name: "workstation without an OS answer", role: devicetype.Workstation},
		{name: "catalog computer without an OS answer", product: "raspberry-pi"},
		{name: "computer without a device type", system: "Debian 12", reportedModel: true},
		{name: "receiver with no independent clues", reportedModel: true},
		{name: "media device without a catalog model", role: devicetype.TVMedia, reportedModel: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &resolverHost{}
			h.Host.Address, h.Host.DeviceType, h.Host.Virtual = "192.0.2.42", tc.role, tc.virtual
			if tc.system != "" {
				e := &HostEvidence{}
				e.SNMPSysDescr, e.SNMPObservedAt = tc.system, now
				h.addSNMP(e, rules)
			}
			h.RoleSignals = &devicetype.Signals{}
			if tc.product != "" {
				h.add(&identity.Report{
					Kind: productcatalog.Hardware, Target: identity.Target{ProductID: tc.product},
					Endpoint: identity.Endpoint{Address: h.Host.Address}, Source: "example.device",
					Strength: identity.StrengthDevice, ObservedAt: now,
				})
			}
			baseline := resolver.Resolve(&h.ResolverInput, now)
			addReceiverReply(t, h, rules, now, capability.AirPlayInfo, "Shairport", "ShairportSync")
			got := resolver.Resolve(&h.ResolverInput, now)
			assert.Equal(t, baseline.Identity.OS, got.Identity.OS)
			assert.Equal(t, baseline.Identity.Form, got.Identity.Form)
			assert.Equal(t, baseline.Established.Role, got.Established.Role)
			if tc.reportedModel {
				assert.Equal(t, identity.AnswerReported, got.Identity.Hardware.State)
				assert.Equal(t, new("ShairportSync"), got.Identity.Hardware.Label)
			} else {
				assert.Equal(t, baseline.Identity.Hardware, got.Identity.Hardware)
			}
		})
	}
}

func TestMDNSDeviceIdentity(t *testing.T) {
	rules := defaultRules(t)
	now := time.Now().UTC()
	resolver := (&ResolverPage{At: now}).Resolver(rules.Catalog.ProductInfo)
	const address = "192.0.2.42"
	for _, tc := range []struct {
		service, model, version, product, maker, system string
		role                                            devicetype.Type
	}{
		{"_adx._tcp", "", "", "adax-heater", "Adax", "", devicetype.Climate},
		{"_plejd._tcp", "GWY-01", "", "plejd-gateway", "Plejd", "", devicetype.SmartHome},
		{"_heos-audio._tcp", "Denon AVC-X4800H", "4.123.456", "denon-avc-x4800h", "Denon", "", devicetype.Unknown},
		{"_devialet-http._tcp", "Phantom 108 dB", "4.3.2.12345", "devialet-phantom-108-db", "Devialet",
			"Devialet OS 4.3.2", devicetype.Unknown},
	} {
		t.Run(tc.service, func(t *testing.T) {
			h := &resolverHost{}
			h.Host.Address = address
			h.Host.DeviceType = devicetype.Classify(devicetype.Signals{MDNSServices: []string{tc.service}}).Type
			require.Equal(t, tc.role, h.Host.DeviceType)
			facts := mdnsReplies([]MDNSService{{Type: tc.service, Port: 8000, Model: tc.model, Version: tc.version}})
			h.addReply(&probe.Observation{Source: mdnsServiceSource, ObservedAt: now, Facts: facts[0].Facts,
				Target: probe.Target{Endpoint: netip.MustParseAddrPort(address + ":0")}}, AdapterSighting{}, rules)
			require.Equal(t, tc.model, h.Reports[0].ReportedModel)

			check := func() {
				got := resolver.Resolve(&h.ResolverInput, now).Identity
				require.Equal(t, new(tc.product), got.Hardware.ProductID)
				p, ok := rules.Catalog.Product(tc.product)
				require.True(t, ok)
				require.Equal(t, tc.maker, p.Vendor)
				if tc.model == "" {
					require.Empty(t, p.Model)
				}
				if tc.system == "" {
					require.Nil(t, got.OS.Shown)
				} else {
					require.NotNil(t, got.OS.Shown)
					require.Equal(t, tc.system, got.OS.Shown.Label)
				}
			}
			check()
			if tc.maker == "Devialet" {
				addReceiverReply(t, h, rules, now, capability.AirPlayInfo, tc.maker, tc.model)
				check()
			}
		})
	}
}
