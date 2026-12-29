package services

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
			got[id] = append(got[id], summary{host[i].Target.ProductID, host[i].Source, host[i].Port})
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
	assert.Equal(t, identity.ProductInfo{Kind: productcatalog.Hardware, Name: "Sample Hi-Fi", Private: true}, own)
	overridden, ok := reports.Products("synology-dsm")
	require.True(t, ok)
	assert.True(t, overridden.Overridden)
	assert.False(t, overridden.Private)
	_, ok = reports.Products("local-unknown")
	assert.False(t, ok)

	// A bundled product is the same as without local rules.
	bundled, err := identity.DefaultCatalog()
	require.NoError(t, err)
	want, ok := bundled.ProductInfo("apple-iphone-6")
	require.True(t, ok)
	info, ok := reports.Products("apple-iphone-6")
	require.True(t, ok)
	assert.Equal(t, want, info)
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
