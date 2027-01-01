package services

import (
	"slices"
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

func TestCatalogModelCodes(t *testing.T) {
	view, err := BundledCatalog()
	require.NoError(t, err)
	model, ok := view.Detail("roborock-s8-pro-ultra")
	require.True(t, ok)
	assert.Equal(t, "S8 Pro Ultra", model.Product.Model)
	assert.Equal(t, []string{"a70"}, model.Product.ModelCodes)
	family, ok := view.Detail("roborock")
	require.True(t, ok)
	assert.Empty(t, family.Product.Model, "a family is not a model")
	assert.Empty(t, family.Product.ModelCodes)
	table := func(d *CatalogDetail) *identity.RecognitionTable {
		for _, p := range d.Recognition {
			if p.ModelTable != nil {
				return p.ModelTable
			}
		}
		return nil
	}
	got := table(&model)
	require.NotNil(t, got)
	assert.Equal(t, "roborock", got.Fallback)
	assert.Equal(t, "roborock-vacuum-a70", got.Example)
	assert.Equal(t, "Apache-2.0", got.License)
	assert.Contains(t, got.Source, "https://github.com/Python-roborock/python-roborock/")
	require.NotNil(t, table(&family))
	assert.Empty(t, table(&family).Example)
	phone, ok := view.Detail("apple-iphone-6")
	require.True(t, ok)
	assert.Equal(t, []string{"iPhone7,2"}, phone.Product.ModelCodes)
	assert.Nil(t, table(&phone), "codes outside a shared table have no list to cite")
}

func TestAppleModelCodesInCatalog(t *testing.T) {
	view, err := BundledCatalog()
	require.NoError(t, err)
	const air = "apple-macbook-air-m2-2022"
	detail, ok := view.Detail(air)
	require.True(t, ok)
	assert.Equal(t, []string{"Mac14,2"}, detail.Product.ModelCodes)
	i := slices.IndexFunc(detail.Recognition, func(path identity.RecognitionPath) bool {
		return path.ModelTable != nil
	})
	require.NotEqual(t, -1, i)
	table := detail.Recognition[i].ModelTable
	assert.Equal(t, "Mac14,2", table.Example)
	assert.Equal(t, "apple-mac", table.Fallback)
	assert.Equal(t, "MIT", table.License)
	var models []string
	for _, product := range view.List().Products {
		for _, code := range product.ModelCodes {
			if code == "Mac14,2" {
				models = append(models, product.ID)
			}
		}
	}
	assert.Equal(t, []string{air}, models)
}

func TestCatalogLocalModelCodes(t *testing.T) {
	setup := setupLocalRules(t)
	rule := asterModelTable()
	rule.ModelTable.Input = "mdns.device"
	rule.ModelTable.AdapterBrand = ""
	rule.ModelTable.License = "Example license"
	snapshot := setup.store.Snapshot()
	preview, err := setup.store.Preview(snapshot.Revision, append(snapshot.Private, rule))
	require.NoError(t, err)
	require.NoError(t, setup.store.Save(preview))

	view, err := setup.ActiveCatalog()
	require.NoError(t, err)
	var modelID string
	for _, product := range view.List().Products {
		if product.Parent == rule.ID && product.Model == "Aster R2" {
			modelID = product.ID
			assert.Equal(t, []string{"r2", "r2b"}, product.ModelCodes)
			assert.NotEmpty(t, product.HostFilter)
		}
	}
	require.NotEmpty(t, modelID)
	model, ok := view.Detail(modelID)
	require.True(t, ok)
	assert.Equal(t, []string{"r2", "r2b"}, model.Product.ModelCodes)
	require.Len(t, model.Recognition, 1)
	path := model.Recognition[0]
	require.NotNil(t, path.ModelTable)
	assert.Equal(t, "local_rule", path.Source)
	assert.Equal(t, "mdns.device", path.Signal)
	assert.True(t, path.SuggestionOnly)
	assert.Equal(t, rule.ID, path.ModelTable.Fallback)
	assert.Empty(t, path.ModelTable.Source)
	assert.Equal(t, "Example license", path.ModelTable.License)
	assert.Equal(t, "aster-r2", path.ModelTable.Example)
	assert.Equal(t, []identity.RecognitionCondition{
		{Field: "model", Operator: "regex", Values: []string{rule.ModelTable.Pattern}},
		{Field: "model_code", Operator: "exact", Values: []string{"r2", "r2b"}},
	}, path.Conditions)

	family, ok := view.Detail(rule.ID)
	require.True(t, ok)
	assert.Empty(t, family.Product.ModelCodes)
	require.Len(t, family.Recognition, 1)
	assert.Contains(t, family.Recognition[0].Conditions, identity.RecognitionCondition{
		Field: "model_code", Operator: "unmapped", Values: []string{"r1", "r2", "r2b"},
	})
}

func TestCatalogBundledFamilyWithLocalTable(t *testing.T) {
	setup := setupLocalRules(t)
	rule := asterModelTable()
	rule.ModelTable.FamilyID, rule.ModelTable.Family, rule.ModelTable.Vendor = "roborock", "", ""
	rule.ModelTable.AdapterBrand = ""
	snapshot := setup.store.Snapshot()
	preview, err := setup.store.Preview(snapshot.Revision, append(snapshot.Private, rule))
	require.NoError(t, err)
	require.NoError(t, setup.store.Save(preview))
	active, err := setup.ActiveCatalog()
	require.NoError(t, err)
	public, err := BundledCatalog()
	require.NoError(t, err)
	family, ok := active.Detail(rule.ModelTable.FamilyID)
	require.True(t, ok)
	bundled, ok := public.Detail(rule.ModelTable.FamilyID)
	require.True(t, ok)
	require.Len(t, family.Recognition, len(bundled.Recognition)+1)
	assert.Equal(t, bundled.Recognition, family.Recognition[:len(bundled.Recognition)])
	local := family.Recognition[len(bundled.Recognition)]
	assert.Equal(t, "local_rule", local.Source)
	assert.True(t, local.SuggestionOnly)
	require.NotNil(t, local.ModelTable)
	assert.Equal(t, rule.ModelTable.FamilyID, local.ModelTable.Fallback)
}
