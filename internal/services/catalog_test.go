package services

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/evidencerules"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

func TestCatalogView(t *testing.T) {
	bundled, err := BundledCatalog()
	require.NoError(t, err)
	setup := setupLocalRules(t)
	view, err := setup.ActiveCatalog()
	require.NoError(t, err)
	list := view.List()
	assert.Equal(t, setup.List().Revision, list.Revision)
	assert.NotEqual(t, bundled.List().Revision, list.Revision)
	require.Len(t, list.Products, len(setup.List().Products))
	products := map[string]CatalogProduct{}
	for i := range list.Products {
		p := &list.Products[i]
		require.NotNil(t, p.Models)
		require.NotNil(t, p.Aliases)
		products[p.ID] = *p
	}
	assert.Equal(t, productcatalog.Software, products["plex"].Kind)
	assert.Equal(t, productcatalog.OS, products["synology-dsm"].Kind)
	assert.Equal(t, evidencerules.SourceAdministrator, products["local-nas-os"].Source)
	assert.Equal(t, evidencerules.SourcePrivate, products["local-hifi"].Source)
	assert.Equal(t, []string{"HF 1", "HF 2"}, products["local-hifi"].Models)
	assert.Contains(t, products["wiim"].Models, "WiiM Pro")
	assert.Equal(t, "wiim", products["wiim-pro"].Parent)
	assert.Equal(t, "6", products["apple-iphone-6"].Lifecycle.Cycle)
	assert.True(t, products["gitlab"].Lifecycle.Mapped)
	assert.False(t, products["apple-iphone"].Lifecycle.Mapped)
	assert.False(t, products["local-nas-os"].Lifecycle.Mapped)
	_, ok := bundled.Detail("local-hifi")
	assert.False(t, ok)
	local, ok := view.Detail("local-hifi")
	require.True(t, ok)
	assert.Equal(t, list.Revision, local.Revision)
	assert.Equal(t, products["local-hifi"], local.Product)
	assert.Equal(t, []evidencerules.Rule{}, local.Rules)
	assert.Empty(t, local.StructuredRules)
	assert.NotNil(t, local.Recognition)
	assert.Empty(t, local.Recognition)
	// A suppressed rule remains public. Neither the replacement nor an
	// extra private targeting rule changes the public details.
	for _, id := range []string{"synology-dsm", "apple-iphone-6"} {
		public, ok := bundled.Detail(id)
		require.True(t, ok)
		active, ok := view.Detail(id)
		require.True(t, ok)
		assert.Equal(t, public.Rules, active.Rules)
		assert.Equal(t, public.StructuredRules, active.StructuredRules)
		assert.Equal(t, public.Recognition, active.Recognition)
		assert.NotEmpty(t, active.StructuredRules)
	}
	talos, ok := view.Detail("talos-linux")
	require.True(t, ok)
	require.Equal(t, productcatalog.OS, talos.Product.Kind)
	assert.Contains(t, talos.Recognition, identity.RecognitionPath{
		Source: "certificate", Conditions: []identity.RecognitionCondition{
			{Field: "open_tcp_port", Operator: "exact", Values: []string{"50000"}},
			{Field: "dns_san", Operator: "exact", Values: []string{"talos"}},
			{Field: "dns_san", Operator: "exact", Values: []string{"talos.default"}},
		},
	})
	dsm, _ := view.Detail("synology-dsm")
	require.Len(t, dsm.Rules, 1)
	assert.Equal(t, evidencerules.OperatorContains, dsm.Rules[0].Operator)
}
