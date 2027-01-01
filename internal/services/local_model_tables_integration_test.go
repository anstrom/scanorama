//go:build integration

package services

import (
	"fmt"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/evidencerules"
	"github.com/anstrom/scanorama/internal/identity"
)

func applyTableAction(t *testing.T, s *storedInventory, action LocalRuleAction, ruleID string, target uuid.UUID) {
	t.Helper()
	preview, err := s.Preview(t.Context(), tableCaller, LocalRuleRequest{
		Action: action, RuleID: ruleID, TargetHost: target, Revision: s.List().Revision,
	})
	require.NoError(t, err)
	require.NoError(t, s.Confirm(t.Context(), tableCaller, preview.Handle))
}

func TestStoredModelTableDecisions(t *testing.T) {
	s := newStoredInventory(t)
	const ip = "192.0.2.41"
	id := s.host(ip)
	at := time.Now().UTC().Add(-time.Minute)
	s.saved(s.hosts.UpdateMDNSInfo(t.Context(), id, db.IPAddr{IP: net.ParseIP(ip)}, db.MDNSInfo{
		Name: "aster-r2b.local", Snapshot: s.began(at).Snapshot, ObservedAt: at,
	}))
	rule := asterModelTable()
	rule.ModelTable.AdapterBrand = ""
	s.withRules(rule)
	lookup := func() identity.Answer {
		result, err := s.Lookup(t.Context(), id)
		require.NoError(t, err)
		return result.Identity.Hardware
	}
	first := lookup()
	require.Len(t, first.Suggestions, 1)
	require.NotNil(t, first.Suggestions[0].ProductID)
	modelID := *first.Suggestions[0].ProductID
	assert.Equal(t, "Aster R2", first.Suggestions[0].Label)
	assert.Equal(t, identity.AnswerUnidentified, first.State)

	applyTableAction(t, s, LocalRuleDisable, rule.ID, id)
	assert.Empty(t, lookup().Suggestions)
	applyTableAction(t, s, LocalRuleRollback, "", id)
	assert.Equal(t, first, lookup())

	slices.Reverse(rule.ModelTable.Rows)
	rule.ModelTable.Rows = append(rule.ModelTable.Rows, evidencerules.ModelCodeRow{Code: "r3", Model: "Aster R3"})
	s.withRules(rule)
	assert.Equal(t, first, lookup())

	service := NewHostIdentityService(db.NewIdentityRepository(s.db), db.NewDecisionRepository(s.db), s.IdentityCatalog)
	_, err := service.Decide(t.Context(), id, hardwareChoice(modelID))
	require.NoError(t, err)
	assert.Equal(t, new("Aster R2"), lookup().Label)
	rule.ModelTable.Rows = slices.DeleteFunc(rule.ModelTable.Rows, func(row evidencerules.ModelCodeRow) bool {
		return row.Model == "Aster R2"
	})
	s.withRules(rule)
	missing := lookup()
	assert.Equal(t, identity.AnswerAccepted, missing.State)
	assert.Equal(t, &modelID, missing.ProductID)
	assert.Equal(t, &modelID, missing.Label)
	_, found := s.store.Snapshot().Catalog.Product(modelID)
	assert.False(t, found)
	applyTableAction(t, s, LocalRuleRollback, "", id)
	assert.Equal(t, new("Aster R2"), lookup().Label)
}

func TestStoredMDNSModelTableAndOrdinaryRule(t *testing.T) {
	s := newStoredInventory(t)
	const ip = "192.0.2.42"
	id := s.host(ip)
	at := time.Now().Add(-time.Minute)
	announce := func(model string) {
		t.Helper()
		at = at.Add(time.Second)
		s.saved(s.hosts.UpdateMDNSInfo(t.Context(), id, db.IPAddr{IP: net.ParseIP(ip)}, db.MDNSInfo{
			Model: model, Snapshot: s.began(at).Snapshot, ObservedAt: at,
		}))
	}
	rule := asterModelTable()
	rule.ModelTable.Input, rule.ModelTable.AdapterBrand = "mdns.device", ""
	s.withRules(rule)
	lookup := func() LocalRuleLookup {
		result, err := s.Lookup(t.Context(), id)
		require.NoError(t, err)
		return result
	}
	announce("aster-r9")
	got := lookup().Identity.Hardware
	assert.Nil(t, got.ProductID)
	require.Len(t, got.Suggestions, 1)
	assert.Equal(t, &rule.ID, got.Suggestions[0].ProductID)
	announce("aster-r1")
	got = lookup().Identity.Hardware
	assert.Nil(t, got.ProductID)
	require.Len(t, got.Suggestions, 1)
	assert.Equal(t, "Aster R1", got.Suggestions[0].Label)

	rule.ModelTable.AdapterBrand = "Aster Works"
	s.withRules(rule)
	assert.Empty(t, lookup().Matches, "missing adapter maker")
	s.exec(`SELECT record_adapter_sighting(ip_address,mac_address,'Example Adapters',$2,pg_current_snapshot())
		FROM hosts WHERE id=$1`, id, at)
	assert.Empty(t, lookup().Matches, "different adapter maker")

	s.withRules(evidencerules.LocalRule{ID: "local-mdns", YAML: `
product: {id: local-mdns, kind: hardware, name: Sample reader, vendor: Example Labs}
rules: [{signal: mdns_model, operator: exact, pattern: aster-r1}]`})
	matches := lookup().Matches
	require.Len(t, matches, 1)
	assert.Equal(t, "local-mdns", matches[0].ProductID)
	require.Len(t, matches[0].Evidence, 1)
	assert.Equal(t, evidencerules.SignalMDNSModel, matches[0].Evidence[0].Signal)
}

func BenchmarkStoredLocalModelTablePreview(b *testing.B) {
	const hosts = 1000
	for _, rows := range []int{1, 500} {
		b.Run(fmt.Sprintf("%d-rows", rows), func(b *testing.B) {
			s := newStoredInventory(b)
			s.seedSensors(hosts, time.Now().Add(-time.Hour))
			s.exec(`UPDATE reverse_name_observations
				SET names = ARRAY['aster-r' || (ip_address - '198.18.0.0'::inet) || '.example']`)
			rule := asterModelTable()
			rule.ModelTable.Vendor, rule.ModelTable.AdapterBrand = "Example Labs", ""
			rule.ModelTable.Rows = make([]evidencerules.ModelCodeRow, rows)
			for i := range rows {
				rule.ModelTable.Rows[i] = evidencerules.ModelCodeRow{
					Code: fmt.Sprintf("r%d", i+1), Model: fmt.Sprintf("Aster R%d", i+1),
				}
			}
			request := LocalRuleRequest{Action: LocalRuleUpsert, Rule: &rule, Revision: s.List().Revision}
			b.ReportAllocs()
			for b.Loop() {
				s.previews = localRulePreviews{}
				result, err := s.Preview(b.Context(), tableCaller, request)
				require.NoError(b, err)
				require.Equal(b, hosts, result.Impact.Evaluated)
				require.Equal(b, hosts, result.Impact.Affected)
			}
		})
	}
}
