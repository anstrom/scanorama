package evidencerules

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/productcatalog"
)

func TestModelTableKeepsLocalProductWhenBundledCatalogAddsModel(t *testing.T) {
	family := productcatalog.Product{
		ID: "aster", Kind: productcatalog.Hardware, Vendor: "Aster Works", Name: "Aster readers",
	}
	bundledModel := productcatalog.Product{
		ID: "aster-r2", Kind: productcatalog.Hardware, Vendor: family.Vendor, Name: "Aster R2", Model: "Aster R2",
		Relations: productcatalog.Relations{Parent: family.ID},
	}
	entry := LocalRule{ID: "local-aster", ModelTable: &LocalModelTable{
		Input: modelMDNSDevice, Pattern: "^aster-(?P<code>[a-z0-9]+)$", FamilyID: family.ID,
		Rows: []ModelCodeRow{{Code: "r2", Model: "Aster R2"}},
	}}
	var keep string
	for _, products := range [][]productcatalog.Product{{family}, {family, bundledModel}} {
		b, err := bundleOf(products)
		require.NoError(t, err)
		b.complete()
		layer := applyLayer(b, nil, []LocalRule{entry}, SourcePrivate, nil)
		require.Empty(t, layer.rejected)
		require.Len(t, layer.definitions, 1)
		generated := layer.definitions[0].table.models
		require.Len(t, generated, 1)
		model := generated[0]
		if keep == "" {
			keep = model.ID
		}
		assert.Equal(t, keep, model.ID)
		catalog := newCatalog(b, layer.definitions)
		product, ok := catalog.Product(keep)
		require.True(t, ok)
		assert.Equal(t, family.ID, product.Product.Relations.Parent)
		assert.Equal(t, SourcePrivate, product.Source)
		assert.Equal(t, "Aster R2", product.Product.Name)
	}
}

func TestModelTableValidationMessages(t *testing.T) {
	family := productcatalog.Product{
		ID: "birch-hub", Kind: productcatalog.Hardware, Vendor: "Birch Labs", Name: "Birch hub",
	}
	model := productcatalog.Product{
		ID: "birch-hub-2", Kind: productcatalog.Hardware, Vendor: family.Vendor,
		Name: "Birch hub 2", Model: "Birch hub 2",
		Relations: productcatalog.Relations{Parent: family.ID},
	}
	system := productcatalog.Product{
		ID: "birch-os", Kind: productcatalog.OS, Vendor: family.Vendor, Name: "Birch OS",
	}
	b, err := bundleOf([]productcatalog.Product{family, model, system})
	require.NoError(t, err)
	b.complete()

	const (
		byItself  = "leave out yaml and override in a rule with a model list"
		tooLarge  = "the list is too large; use fewer rows or shorter names (at most 256 KiB in total)"
		mistake   = "the pattern has a mistake or repeats a part too often; check its brackets and repeat counts"
		structure = "start the pattern with ^, end it with $ and mark the code once with (?P<code>...), " +
			"where it has at least one character"
		patternSize = "enter a pattern of at most 256 bytes"
		names       = "enter a family and vendor of up to 120 characters each"
		bundledOnly = "choose a device family that comes with Scanorama, and leave out family and vendor"
		codeSize    = "enter a code of up to 64 bytes"
		codeText    = "start the code with a letter (A to Z) or digit, use only letters, digits, commas, " +
			"hyphens and underscores, and check that it fits the pattern"
		modelName = "enter a model name of up to 120 characters"
		repeated  = "code already appears in this table"
		https     = "use an HTTPS URL for the source"
		brand     = "enter an adapter maker of up to 120 characters"
		license   = "enter a license of up to 120 characters"
	)
	long := strings.Repeat("a", maxModelLength+1)
	rows := func(n int, name string) []ModelCodeRow {
		list := make([]ModelCodeRow, n)
		for i := range list {
			list[i] = ModelCodeRow{Code: fmt.Sprintf("r%d", i), Model: name}
		}
		return list
	}
	pattern := func(p string) func(*LocalRule) { return func(r *LocalRule) { r.ModelTable.Pattern = p } }
	second := func(code, name string) func(*LocalRule) {
		return func(r *LocalRule) { r.ModelTable.Rows[1] = ModelCodeRow{Code: code, Model: name} }
	}
	table := func(change func(*LocalModelTable)) func(*LocalRule) {
		return func(r *LocalRule) { change(r.ModelTable) }
	}
	useFamily := func(id string) func(*LocalRule) {
		return table(func(d *LocalModelTable) { d.Family, d.Vendor, d.FamilyID = "", "", id })
	}
	for _, tc := range []struct {
		name    string
		change  func(*LocalRule)
		field   string
		row     int
		message string
	}{
		{"valid", func(*LocalRule) {}, "", 0, ""},
		{"valid bundled family", useFamily(family.ID), "", 0, ""},
		{"longest ID", func(r *LocalRule) { r.ID = "local-" + strings.Repeat("a", maxTableIDBytes-6) }, "", 0, ""},
		{"most rows", table(func(d *LocalModelTable) { d.Rows = rows(maxTableRows, "Aster R1") }), "", 0, ""},
		{"with YAML", func(r *LocalRule) { r.YAML = "target: birch-hub" }, "model_table", 0, byItself},
		{"with an override", func(r *LocalRule) { r.Override = &Override{} }, "model_table", 0, byItself},
		{"over 256 KiB", table(func(d *LocalModelTable) {
			d.Rows = rows(maxTableRows, strings.Repeat("\U0001F4E1", maxModelLength))
			for i := range d.Rows {
				d.Rows[i].Code += strings.Repeat("a", maxModelCodeSize-len(d.Rows[i].Code))
			}
		}), "model_table", 0, tooLarge},
		{"no input", table(func(d *LocalModelTable) { d.Input = "" }), "input", 0,
			"choose where the code is: network_name or mdns.device"},
		{"unknown input", table(func(d *LocalModelTable) { d.Input = "hostname" }), "input", 0,
			"choose where the code is: network_name or mdns.device"},
		{"long ID", func(r *LocalRule) { r.ID = "local-" + strings.Repeat("a", maxTableIDBytes-5) }, "id", 0,
			"use a table ID of at most 96 bytes"},
		{"no rows", table(func(d *LocalModelTable) { d.Rows = nil }), "rows", 0, tableRowLimit},
		{"too many rows", table(func(d *LocalModelTable) { d.Rows = rows(maxTableRows+1, "Aster R1") }), "rows", 0,
			tableRowLimit},
		{"no pattern", pattern(""), "pattern", 0, patternSize},
		{"long pattern",
			pattern("^" + strings.Repeat("a", maxPatternBytes) + "(?P<code>.+)$"), "pattern", 0, patternSize},
		{"broken pattern", pattern("^aster-(?P<code>[a-z0-9]+$"), "pattern", 0, mistake},
		{"large repetition", pattern("^aster-(?P<code>[a-z0-9]{999})$"), "pattern", 0, mistake},
		{"pattern without a start", pattern("aster-(?P<code>[a-z0-9]+)$"), "pattern", 0, structure},
		{"pattern without an end", pattern("^aster-(?P<code>[a-z0-9]+)"), "pattern", 0, structure},
		{"pattern without a code", pattern("^aster-[a-z0-9]+$"), "pattern", 0, structure},
		{"pattern with another name", pattern("^aster-(?P<model>[a-z0-9]+)$"), "pattern", 0, structure},
		{"pattern with two groups", pattern("^(aster)-(?P<code>[a-z0-9]+)$"), "pattern", 0, structure},
		{"pattern with an optional code", pattern("^aster-(?P<code>[a-z0-9]*)$"), "pattern", 0, structure},
		{"long source", table(func(d *LocalModelTable) {
			d.Source = "https://example.com/" + strings.Repeat("a", maxSourceSize)
		}), "source", 0, "use a source URL of at most 2,048 bytes"},
		{"source without HTTPS",
			table(func(d *LocalModelTable) { d.Source = "http://example.com" }), "source", 0, https},
		{"source that is no URL", table(func(d *LocalModelTable) { d.Source = "my list" }), "source", 0, https},
		{"long adapter maker", table(func(d *LocalModelTable) { d.AdapterBrand = long }), "adapter_brand", 0, brand},
		{"adapter maker with a space",
			table(func(d *LocalModelTable) { d.AdapterBrand = " Aster" }), "adapter_brand", 0, brand},
		{"long license", table(func(d *LocalModelTable) { d.License = long }), "license", 0, license},
		{"blank license", table(func(d *LocalModelTable) { d.License = " " }), "license", 0, license},
		{"no family", table(func(d *LocalModelTable) { d.Family = "" }), "family", 0, names},
		{"long family", table(func(d *LocalModelTable) { d.Family = long }), "family", 0, names},
		{"no vendor", table(func(d *LocalModelTable) { d.Vendor = "" }), "family", 0, names},
		{"long vendor", table(func(d *LocalModelTable) { d.Vendor = long }), "family", 0, names},
		{"unknown family ID", useFamily("birch-unknown"), "family_id", 0, bundledOnly},
		{"family ID of a model", useFamily(model.ID), "family_id", 0, bundledOnly},
		{"family ID of an OS", useFamily(system.ID), "family_id", 0, bundledOnly},
		{"family ID with a name",
			table(func(d *LocalModelTable) { d.FamilyID = family.ID }), "family_id", 0, bundledOnly},
		{"empty code", second("", "Aster R2"), "code", 2, codeSize},
		{"long code", second(strings.Repeat("a", maxModelCodeSize+1), "Aster R2"), "code", 2, codeSize},
		{"repeated code", second("r1", "Aster R2"), "code", 2, repeated},
		{"repeated code in capitals", second("R1", "Aster R2"), "code", 2, repeated},
		{"code outside the pattern", second("r-2", "Aster R2"), "code", 2, codeText},
		{"code with a space", second("r 2", "Aster R2"), "code", 2, codeText},
		{"empty model", second("r2", ""), "model", 2, modelName},
		{"long model", second("r2", long), "model", 2, modelName},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entry := LocalRule{ID: "local-aster", ModelTable: &LocalModelTable{
				Input: modelNetworkName, Pattern: "^aster-(?P<code>[a-z0-9]+)$",
				Vendor: "Aster Works", Family: "Aster readers",
				Rows: []ModelCodeRow{{Code: "r1", Model: "Aster R1"}, {Code: "r2", Model: "Aster R2"}},
			}}
			tc.change(&entry)
			_, err := b.decodeModelTable(&entry, SourcePrivate)
			if tc.message == "" {
				require.NoError(t, err)
				return
			}
			var got *RuleValidation
			require.ErrorAs(t, err, &got)
			assert.Equal(t, RuleValidation{Field: tc.field, Row: tc.row, Message: tc.message}, *got)
		})
	}
}
