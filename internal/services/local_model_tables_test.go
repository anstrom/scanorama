package services

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/evidencerules"
	"github.com/anstrom/scanorama/internal/identity"
)

const tableCaller = "table-editor"

func asterModelTable() evidencerules.LocalRule {
	return evidencerules.LocalRule{
		ID: "local-aster",
		ModelTable: &evidencerules.LocalModelTable{
			Input: "network_name", Pattern: "^aster-(?P<code>[a-z0-9]+)$",
			Family: "Aster readers", Vendor: "Aster Works", AdapterBrand: "Aster Works",
			Rows: []evidencerules.ModelCodeRow{
				{Code: "r1", Model: "Aster R1"}, {Code: "r2", Model: "Aster R2"}, {Code: "r2b", Model: "Aster R2"},
			},
		},
	}
}

func TestLocalModelTablePreviewSample(t *testing.T) {
	setup := setupLocalRules(t)
	rule := asterModelTable()
	preview, err := setup.Preview(t.Context(), "user-1", setup.upsert(&rule, sampleHost(7)))
	require.NoError(t, err)
	preview.Handle = "sample-handle"
	require.NotNil(t, preview.Target)
	got := preview.Target.After.Identity.Hardware.Suggestions
	require.Len(t, got, 1)
	assert.Equal(t, "Aster R2", got[0].Label)
	setup.checkSample(t, "model-table-preview.json", preview)
}

func TestLocalModelTablesConflict(t *testing.T) {
	setup := setupLocalRules(t)
	id := sampleHost(7)
	first := asterModelTable()
	p, err := setup.Preview(t.Context(), tableCaller, setup.upsert(&first, id))
	require.NoError(t, err)
	require.NoError(t, setup.Confirm(t.Context(), tableCaller, p.Handle))

	second := asterModelTable()
	second.ID, second.ModelTable.Family = "local-aster-special", "Aster special readers"
	second.ModelTable.Rows = []evidencerules.ModelCodeRow{{Code: "r2b", Model: "Aster special"}}
	p, err = setup.Preview(t.Context(), tableCaller, setup.upsert(&second, id))
	require.NoError(t, err)
	require.NotNil(t, p.Target)
	assert.Len(t, p.Target.After.Matches, 2)
	assert.Equal(t, identity.SuggestionsConflicting, p.Target.After.Identity.Hardware.SuggestionState)
	require.NoError(t, setup.Confirm(t.Context(), tableCaller, p.Handle))
	lookup, err := setup.Lookup(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, p.Target.After.Identity, lookup.Identity)
}

func TestLocalModelTableAdapter(t *testing.T) {
	const maker = "SampleChips"
	for _, tc := range []struct {
		name, required, vendor, mac string
		matches                     bool
	}{
		{name: "name only", matches: true},
		{name: "different maker from product vendor", required: maker, vendor: "SampleChips Inc",
			mac: "00:00:5e:00:53:01", matches: true},
		{name: "different adapter maker", required: maker, vendor: "Other Chips", mac: "00:00:5e:00:53:01"},
		{name: "missing adapter maker", required: maker},
		{name: "private address with a vendor label", required: maker, vendor: maker, mac: "02:00:5e:00:53:01"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setup := setupLocalRules(t)
			rule := asterModelTable()
			rule.ModelTable.AdapterBrand = tc.required
			snapshot := setup.store.Snapshot()
			candidate, err := setup.store.Preview(snapshot.Revision, append(snapshot.Private, rule))
			require.NoError(t, err)
			host := &db.HostEvidence{}
			host.Address = "192.0.2.7"
			host.ReverseNames = []db.ObservedName{{Name: "aster-r2b.example", ObservedAt: sampleNow}}
			host.Adapter = db.AdapterSighting{Vendor: tc.vendor, MAC: tc.mac, ObservedAt: sampleNow}
			found, err := candidate.Catalog().Evaluate(ruleObservations(sampleHost(7), host))
			require.NoError(t, err)
			if tc.matches {
				require.Len(t, found.Matches, 1)
				assert.Equal(t, "Aster R2", found.Matches[0].Label)
			} else {
				assert.Empty(t, found.Matches)
			}
		})
	}
}
