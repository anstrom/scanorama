package services

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/evidencerules"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

func TestLocalRuleReports(t *testing.T) {
	setup := setupLocalRules(t)
	page := slices.Clone(setup.inventory.ids)
	reports, err := setup.Reports(t.Context(), page, sampleNow)
	require.NoError(t, err)
	require.Len(t, setup.inventory.requests, 1, "one read for the page")
	assert.Equal(t, sampleNow, setup.inventory.times[0])

	type summary struct {
		product, rule string
		port          int
	}
	got := make(map[uuid.UUID][]summary)
	for id, host := range reports.Hosts {
		for i := range host {
			assert.Equal(t, identity.StrengthPrivate, host[i].Strength)
			got[id] = append(got[id], summary{host[i].Target.ProductID, host[i].Service, host[i].Port})
		}
	}
	assert.Equal(t, map[uuid.UUID][]summary{
		sampleHost(1): {{"local-hifi", "local-hifi", 80}},
		sampleHost(2): {
			{"local-nas-os", "local-nas-os", 0}, {"local-wiki", "local-wiki", 8080}, {"local-wiki", "local-wiki", 8081},
		},
		sampleHost(3): {
			{"local-hifi", "local-hifi", 80},
			{"local-lab-sensor", "local-lab-sensor", 0}, // DNS
			{"local-lab-sensor", "local-lab-sensor", 0}, // both fields of one SNMP read
		},
		sampleHost(4): {{"apple-iphone-6", "local-old-phone", 0}},
	}, got, "bundled matches, shared text and candidates report nothing")
}

func TestLocalRuleReportProducts(t *testing.T) {
	setup := setupLocalRules(t)
	reports, err := setup.Reports(t.Context(), nil, sampleNow)
	require.NoError(t, err)
	assert.Empty(t, reports.Hosts)

	own, ok := reports.Products("local-hifi")
	require.True(t, ok)
	assert.Equal(t, identity.ProductInfo{
		Kind: productcatalog.Hardware, Name: "Sample Hi-Fi", Vendor: "Example Labs", Private: true,
	}, own)
	overridden, ok := reports.Products("synology-dsm")
	require.True(t, ok)
	assert.True(t, overridden.Overridden)
	assert.False(t, overridden.Private)
	_, ok = reports.Products("local-unknown")
	assert.False(t, ok)

	// Every other bundled product is the same as without local rules.
	bundled, err := identity.DefaultCatalog()
	require.NoError(t, err)
	for _, product := range bundled.Products() {
		if product.ID == "synology-dsm" {
			continue
		}
		want, ok := bundled.ProductInfo(product.ID)
		require.True(t, ok, product.ID)
		info, ok := reports.Products(product.ID)
		require.True(t, ok, product.ID)
		assert.Equal(t, want, info, product.ID)
	}
}

// The rules can change while the evidence is read. The reports and the products
// are still from one state.
func TestLocalRuleReportsUseOneCatalog(t *testing.T) {
	setup := setupLocalRules(t)
	proposal, err := setup.Preview(t.Context(), "user-1",
		LocalRuleRequest{Action: LocalRuleDisableAll, Revision: setup.List().Revision})
	require.NoError(t, err)
	changed := false
	setup.inventory.afterRead = func() {
		if !changed {
			changed = true
			require.NoError(t, setup.Confirm(t.Context(), "user-1", proposal.Handle))
		}
	}
	page := []uuid.UUID{sampleHost(1)}
	reports, err := setup.Reports(t.Context(), page, sampleNow)
	require.NoError(t, err)
	require.True(t, changed)
	require.Len(t, reports.Hosts[sampleHost(1)], 1)
	_, ok := reports.Products("local-hifi")
	assert.True(t, ok)

	reports, err = setup.Reports(t.Context(), page, sampleNow)
	require.NoError(t, err)
	assert.Empty(t, reports.Hosts, "the next page has the new state")
}

func TestLocalRuleReportFailures(t *testing.T) {
	setup := setupLocalRules(t)
	setup.inventory.readErr = errors.New("secret-host 192.0.2.99")
	reports, err := setup.Reports(t.Context(), setup.inventory.ids, sampleNow)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "secret")
	assert.Nil(t, reports.Hosts)

	setup = setupLocalRules(t)
	setup.inventory.hosts[sampleHost(6)].Observations[0].Source = ""
	_, err = setup.Reports(t.Context(), setup.inventory.ids, sampleNow)
	require.Error(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	setup = setupLocalRules(t)
	setup.inventory.afterRead = cancel
	_, err = setup.Reports(ctx, setup.inventory.ids, sampleNow)
	require.ErrorIs(t, err, context.Canceled)
}

// A bundled rule describes what a service resembles. Even an exact title
// can be served by a proxy running a different OS.
func TestBundledOSHint(t *testing.T) {
	catalog, err := identity.DefaultCatalog()
	require.NoError(t, err)
	const address = "192.0.2.19"
	scan := func(ports bool) []identity.Report {
		return catalog.ObservedReports(&identity.Observation{
			Source: identity.NmapSource, Subject: identity.Subject{Address: address}, ObservedAt: sampleNow,
		}, []identity.ObservedItem{{
			Evidence: identity.Evidence{Signal: "os", Name: "Ubuntu"}, Family: "Linux",
			Accuracy: 100, OpenAndClosedTCP: &ports,
		}})
	}
	for _, tc := range []struct {
		signal evidencerules.Signal
		source string
		port   int
	}{
		{evidencerules.SignalHTTPTitle, "banner-grab", 443},
		{evidencerules.SignalHTTPServer, "banner-grab", 443},
		{evidencerules.SignalServiceBanner, "banner-grab", 22},
		{evidencerules.SignalTLSProduct, "tls", 443},
		{evidencerules.SignalHostname, "dns.reverse", 0},
		{evidencerules.SignalSNMPText, "snmp", 0},
	} {
		t.Run(string(tc.signal), func(t *testing.T) {
			subject := identity.Subject{Address: address, Port: tc.port}
			if tc.port != 0 {
				subject.Transport = "tcp"
			}
			hints := matchReports(&evidencerules.Match{
				Kind: productcatalog.OS, ProductID: "unifi-os", Source: evidencerules.SourceBundled,
				Evidence: []evidencerules.Evidence{{Signal: tc.signal, Value: "UniFi OS", Subject: subject,
					ReportedBy: tc.source, ObservationID: "example", ObservedAt: sampleNow}},
			}, 0)
			require.Len(t, hints, 1)
			resolve := func(reports []identity.Report) identity.OSAnswer {
				t.Helper()
				in := &identity.ResolverInput{
					Host: identity.HostFacts{Address: address}, Reports: append(hints, reports...),
				}
				got := catalog.DetectedOS(in, sampleNow, 0)
				require.Len(t, got.Suggestions, 1)
				assert.Equal(t, new("unifi-os"), got.Suggestions[0].ProductID)
				assert.Equal(t, identity.StrengthHint, got.Suggestions[0].Source)
				return got
			}
			for _, reports := range [][]identity.Report{nil, scan(false)} {
				got := resolve(reports)
				assert.Equal(t, identity.AnswerUnidentified, got.State)
				assert.Nil(t, got.ProductID)
				assert.Nil(t, got.Label)
				assert.Nil(t, got.Family)
			}
			got := resolve(scan(true))
			assert.Equal(t, identity.AnswerAccepted, got.State)
			assert.Equal(t, new("ubuntu"), got.ProductID)
			assert.Equal(t, new("Linux"), got.Family)
		})
	}
}

func TestLocalRuleCountsObservationSources(t *testing.T) {
	setup := setupLocalRules(t)
	id := sampleHost(3)
	reports, err := setup.Reports(t.Context(), []uuid.UUID{id}, sampleNow)
	require.NoError(t, err)
	found := reports.Hosts[id]
	require.Len(t, found, 3)
	// Two rules reading one newer HTTP response cannot outvote DNS and SNMP.
	found[0].ObservedAt = sampleNow
	another := found[0]
	another.Service = "another-rule"
	in := identity.ResolverInput{
		Host:    identity.HostFacts{Address: another.Address, Period: another.Period},
		Reports: append(found, another),
	}
	r := identity.Resolver{Products: reports.Products}
	got := r.Resolve(&in, sampleNow).Identity.Hardware
	require.Len(t, got.Suggestions, 2)
	assert.Equal(t, new("local-lab-sensor"), got.Suggestions[0].ProductID)
	assert.Equal(t, "private", got.Suggestions[0].Evidence.Source)
}
