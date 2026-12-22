package services

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/products"
)

type privateCatalogHostMock struct {
	reads  int
	ids    []uuid.UUID
	data   map[uuid.UUID]devicetype.Signals
	manual uuid.UUID
	err    error
}

func (m *privateCatalogHostMock) ListHostIDs(
	_ context.Context, filters *db.HostFilters, limit int,
) ([]uuid.UUID, error) {
	if filters != nil || limit != 0 {
		return nil, errors.New("expected entire inventory for preview")
	}
	return m.ids, nil
}

func (*privateCatalogHostMock) ListCertificates(context.Context, uuid.UUID) ([]*db.Certificate, error) {
	return nil, nil
}

func (*privateCatalogHostMock) ListPortBanners(context.Context, uuid.UUID) ([]*db.PortBanner, error) {
	return nil, nil
}

func (m *privateCatalogHostMock) LoadDeviceTypeSignals(
	_ context.Context, id uuid.UUID,
) (devicetype.Signals, string, error) {
	m.reads++
	source := ""
	if id == m.manual {
		source = string(devicetype.SourceManual)
	}
	return m.data[id], source, m.err
}

func openPrivateCatalogService(t *testing.T, dir string, hosts *privateCatalogHostMock) *PrivateCatalogService {
	t.Helper()
	store, err := products.OpenStore(dir, "")
	require.NoError(t, err)
	return NewPrivateCatalogService(store, hosts, hosts)
}

func privateHostnameRule() *products.LocalRule {
	return &products.LocalRule{
		ID: "local-heater",
		YAML: `schema_version: 1
kind: product
id: local-heater
name: Local heater
manufacturer: Example
provenance: confirmed locally
rules:
  - {signal: hostname, operator: prefix, pattern: room-heater-, strength: strong}
`,
	}
}

func previewPrivateAction(
	t *testing.T, service *PrivateCatalogService, request PrivateCatalogRequest,
) PrivateCatalogProposal {
	t.Helper()
	request.Revision = service.List().Revision
	proposal, err := service.Preview(t.Context(), "alice", request)
	require.NoError(t, err)
	return proposal
}

func TestPrivateCatalogPreviewConfirmAndLookup(t *testing.T) {
	target, other, nearMiss := uuid.New(), uuid.New(), uuid.New()
	hosts := &privateCatalogHostMock{
		ids: []uuid.UUID{target, other, nearMiss}, manual: other,
		data: map[uuid.UUID]devicetype.Signals{
			target:   {Hostnames: []string{"room-heater-east"}},
			other:    {Hostnames: []string{"room-heater-west-private"}},
			nearMiss: {Hostnames: []string{"heat-room"}},
		},
	}
	dir := t.TempDir()
	service := openPrivateCatalogService(t, dir, hosts)
	rule := privateHostnameRule()
	proposal := previewPrivateAction(t, service, PrivateCatalogRequest{
		Action: PrivateCatalogUpsert, Rule: rule, TargetHost: target,
	})
	require.Len(t, proposal.Changes, 1)
	assert.Nil(t, proposal.Changes[0].Before)
	assert.Equal(t, rule.YAML, proposal.Changes[0].After.YAML)
	require.NotNil(t, proposal.Target)
	assert.Equal(t, target, proposal.Target.HostID)
	assert.Empty(t, proposal.Target.Before.ProductID)
	assert.Equal(t, "local-heater", proposal.Target.After.ProductID)
	assert.Equal(t, products.SourcePrivate, proposal.Target.After.Source)
	assert.Equal(t, PrivateCatalogImpact{
		Evaluated: 3, Affected: 2, UnrelatedAffected: 1, ManualAffected: 1,
	}, proposal.Impact)
	assert.Empty(t, service.List().Rules)
	assert.True(t, strings.HasPrefix(proposal.Handle, "upsert:local-heater:"))
	for _, tampered := range []string{
		strings.Replace(proposal.Handle, "upsert:", "enable:", 1),
		strings.Replace(proposal.Handle, ":local-heater:", ":local-other:", 1),
	} {
		require.ErrorIs(t, service.Confirm(t.Context(), "alice", tampered), ErrPrivatePreviewUnavailable)
	}
	require.ErrorIs(t, service.Confirm(t.Context(), "bob", proposal.Handle), ErrPrivatePreviewUnavailable)
	proposal.Changes[0].After.YAML = "edited after preview"
	require.NoError(t, service.Confirm(t.Context(), "alice", proposal.Handle))
	require.ErrorIs(t, service.Confirm(t.Context(), "alice", proposal.Handle), ErrPrivatePreviewUnavailable)
	assert.Equal(t, rule.YAML, service.List().Rules[0].YAML)

	restarted := openPrivateCatalogService(t, dir, hosts)
	lookup, err := restarted.Lookup(t.Context(), other)
	require.NoError(t, err)
	assert.Equal(t, "local-heater", lookup.Match.ProductID)
	assert.True(t, lookup.Manual)
	lookup, err = restarted.Lookup(t.Context(), nearMiss)
	require.NoError(t, err)
	assert.Empty(t, lookup.Match.ProductID)
	assert.Empty(t, lookup.PlatformCandidates)
	assert.NotNil(t, lookup.PlatformCandidates)
}

type linkplayOnlyBanners struct{}

func (linkplayOnlyBanners) ListCertificates(_ context.Context, _ uuid.UUID) ([]*db.Certificate, error) {
	return nil, nil
}

func (linkplayOnlyBanners) ListPortBanners(_ context.Context, _ uuid.UUID) ([]*db.PortBanner, error) {
	return []*db.PortBanner{{HTTPResponseHeaders: db.JSONB(`{"Server":"Linkplay/2.0"}`)}}, nil
}

func TestPrivateCatalogLookupPlatformCandidates(t *testing.T) {
	id := uuid.New()
	hosts := &privateCatalogHostMock{
		ids:  []uuid.UUID{id},
		data: map[uuid.UUID]devicetype.Signals{id: {}},
	}
	service := openPrivateCatalogService(t, t.TempDir(), hosts)
	service.banners = linkplayOnlyBanners{}

	lookup, err := service.Lookup(t.Context(), id)
	require.NoError(t, err)
	assert.Empty(t, lookup.Match.ProductID)
	assert.Equal(t, []string{"linkplay"}, lookup.Match.Platforms)
	assert.Equal(t, []products.ProductRef{{
		ID: "wiim-pro", Name: "WiiM Pro", Manufacturer: "WiiM", Platforms: []string{"linkplay"},
	}}, lookup.PlatformCandidates)
}

func TestPrivateCatalogPlatformUpsertDisableRollback(t *testing.T) {
	target, other := uuid.New(), uuid.New()
	hosts := &privateCatalogHostMock{
		ids:    []uuid.UUID{target, other},
		manual: other,
		data: map[uuid.UUID]devicetype.Signals{
			target: {Hostnames: []string{"gateway-2026-6918-8097"}},
			other:  {Hostnames: []string{"gateway-1111-2222-3333"}},
		},
	}
	service := openPrivateCatalogService(t, t.TempDir(), hosts)
	platformRule := &products.LocalRule{
		ID: "local-overkiz",
		YAML: `schema_version: 1
kind: platform
id: local-overkiz
name: Overkiz gateway platform
provenance: Confirmed local gateway family
rules:
  - signal: hostname
    operator: regex
    pattern: '^gateway-[0-9]{4}-[0-9]{4}-[0-9]{4}$'
    strength: moderate
`,
	}

	proposal := previewPrivateAction(t, service, PrivateCatalogRequest{
		Action: PrivateCatalogUpsert, Rule: platformRule, TargetHost: target,
	})
	require.NotNil(t, proposal.Target)
	assert.Empty(t, proposal.Target.Before.Platforms)
	assert.Equal(t, []string{"local-overkiz"}, proposal.Target.After.Platforms)
	assert.Empty(t, proposal.Target.After.ProductID)
	assert.Equal(t, PrivateCatalogImpact{
		Evaluated: 2, Affected: 2, UnrelatedAffected: 1, ManualAffected: 1,
	}, proposal.Impact)

	require.NoError(t, service.Confirm(t.Context(), "alice", proposal.Handle))
	lookup, err := service.Lookup(t.Context(), target)
	require.NoError(t, err)
	assert.Empty(t, lookup.Match.ProductID)
	assert.Equal(t, []string{"local-overkiz"}, lookup.Match.Platforms)

	// Disable the platform rule and confirm it stops matching.
	disable := previewPrivateAction(t, service, PrivateCatalogRequest{
		Action: PrivateCatalogDisable, RuleID: "local-overkiz", TargetHost: target,
	})
	assert.Equal(t, 2, disable.Impact.Affected)
	require.NoError(t, service.Confirm(t.Context(), "alice", disable.Handle))
	lookup, err = service.Lookup(t.Context(), target)
	require.NoError(t, err)
	assert.Empty(t, lookup.Match.Platforms)

	// Roll back to restore the platform match.
	undo := previewPrivateAction(t, service, PrivateCatalogRequest{
		Action: PrivateCatalogRollback, TargetHost: target,
	})
	assert.Equal(t, []string{"local-overkiz"}, undo.Target.After.Platforms)
	require.NoError(t, service.Confirm(t.Context(), "alice", undo.Handle))
	lookup, err = service.Lookup(t.Context(), target)
	require.NoError(t, err)
	assert.Equal(t, []string{"local-overkiz"}, lookup.Match.Platforms)
}

func TestPrivateCatalogReviseDisableEnableRollback(t *testing.T) {
	id := uuid.New()
	hosts := &privateCatalogHostMock{
		ids: []uuid.UUID{id}, data: map[uuid.UUID]devicetype.Signals{id: {Hostnames: []string{"room-heater-east"}}},
	}
	dir := t.TempDir()
	service := openPrivateCatalogService(t, dir, hosts)
	rule := privateHostnameRule()
	first := previewPrivateAction(t, service, PrivateCatalogRequest{Action: PrivateCatalogUpsert, Rule: rule})
	require.NoError(t, service.Confirm(t.Context(), "alice", first.Handle))
	revised := *rule
	revised.YAML = strings.Replace(rule.YAML, "confirmed locally", "confirmed by owner", 1)
	revision := previewPrivateAction(t, service, PrivateCatalogRequest{Action: PrivateCatalogUpsert, Rule: &revised})
	assert.Equal(t, rule.YAML, revision.Changes[0].Before.YAML)
	require.NoError(t, service.Confirm(t.Context(), "alice", revision.Handle))

	disable := previewPrivateAction(t, service, PrivateCatalogRequest{Action: PrivateCatalogDisable, RuleID: rule.ID})
	assert.True(t, disable.Changes[0].After.Disabled)
	assert.Equal(t, revised.YAML, disable.Changes[0].After.YAML)
	assert.Equal(t, 1, disable.Impact.Affected)
	require.NoError(t, service.Confirm(t.Context(), "alice", disable.Handle))

	service = openPrivateCatalogService(t, dir, hosts)
	assert.True(t, service.List().Rules[0].Disabled)
	enable := previewPrivateAction(t, service, PrivateCatalogRequest{Action: PrivateCatalogEnable, RuleID: rule.ID})
	assert.False(t, enable.Changes[0].After.Disabled)
	require.NoError(t, service.Confirm(t.Context(), "alice", enable.Handle))
	rollback := previewPrivateAction(t, service, PrivateCatalogRequest{Action: PrivateCatalogRollback})
	assert.True(t, strings.HasPrefix(rollback.Handle, "rollback:catalog:"))
	assert.True(t, rollback.Changes[0].After.Disabled)
	assert.False(t, service.List().Rules[0].Disabled)
	require.NoError(t, service.Confirm(t.Context(), "alice", rollback.Handle))
	assert.True(t, service.List().Rules[0].Disabled)
}

func TestPrivateCatalogRejectsStaleAndExpiredPreviews(t *testing.T) {
	service := openPrivateCatalogService(t, t.TempDir(), &privateCatalogHostMock{})
	timeNow := time.Now()
	service.now = func() time.Time { return timeNow }
	request := PrivateCatalogRequest{Action: PrivateCatalogUpsert, Rule: privateHostnameRule()}
	expired := previewPrivateAction(t, service, request)
	timeNow = expired.ExpiresAt
	require.ErrorIs(t, service.Confirm(t.Context(), "alice", expired.Handle), ErrPrivatePreviewUnavailable)

	first := previewPrivateAction(t, service, request)
	second := previewPrivateAction(t, service, request)
	require.NoError(t, service.Confirm(t.Context(), "alice", first.Handle))
	require.ErrorIs(t, service.Confirm(t.Context(), "alice", second.Handle), products.ErrStaleRevision)
	rollback := previewPrivateAction(t, service, PrivateCatalogRequest{Action: PrivateCatalogRollback})
	disable := previewPrivateAction(t, service, PrivateCatalogRequest{
		Action: PrivateCatalogDisable, RuleID: request.Rule.ID,
	})
	require.NoError(t, service.Confirm(t.Context(), "alice", disable.Handle))
	require.ErrorIs(t, service.Confirm(t.Context(), "alice", rollback.Handle), products.ErrStaleRevision)
	assert.True(t, service.List().Rules[0].Disabled)
}

func TestPrivateCatalogPreviewValidationAndPrivacy(t *testing.T) {
	id := uuid.New()
	hosts := &privateCatalogHostMock{ids: []uuid.UUID{id}, err: errors.New("unexpected host " + id.String())}
	service := openPrivateCatalogService(t, t.TempDir(), hosts)
	request := PrivateCatalogRequest{
		Revision: service.List().Revision, Action: PrivateCatalogUpsert, Rule: privateHostnameRule(),
	}
	request.Rule.YAML = "invalid YAML"
	_, err := service.Preview(t.Context(), "alice", request)
	require.Error(t, err)
	request.Rule = privateHostnameRule()
	_, err = service.Preview(t.Context(), "alice", request)
	require.ErrorContains(t, err, "load stored host signals")
	assert.NotContains(t, err.Error(), id.String())
	_, err = service.Preview(t.Context(), "", request)
	require.ErrorContains(t, err, "caller identity")
	assert.Empty(t, service.List().Rules)
}

func TestPrivateCatalogPreviewCapacity(t *testing.T) {
	service := openPrivateCatalogService(t, t.TempDir(), &privateCatalogHostMock{})
	timeNow := time.Now()
	service.now = func() time.Time { return timeNow }
	request := PrivateCatalogRequest{
		Revision: service.List().Revision, Action: PrivateCatalogUpsert, Rule: privateHostnameRule(),
	}
	for range maxPreviewsPerCaller {
		_, err := service.Preview(t.Context(), "alice", request)
		require.NoError(t, err)
	}
	_, err := service.Preview(t.Context(), "alice", request)
	require.ErrorContains(t, err, "too many live catalog previews")
	for range maxPrivatePreviews - maxPreviewsPerCaller {
		_, err = service.Preview(t.Context(), uuid.NewString(), request)
		require.NoError(t, err)
	}
	_, err = service.Preview(t.Context(), "bob", request)
	require.ErrorIs(t, err, ErrPrivatePreviewLimit)
	timeNow = timeNow.Add(privatePreviewTTL)
	_, err = service.Preview(t.Context(), "alice", request)
	require.NoError(t, err)
	assert.Len(t, service.pending, 1)
}

func TestPrivateCatalogListRefreshesAfterExternalSave(t *testing.T) {
	dir := t.TempDir()
	hosts := &privateCatalogHostMock{}
	reader := openPrivateCatalogService(t, dir, hosts)
	writer := openPrivateCatalogService(t, dir, hosts)
	request := PrivateCatalogRequest{Action: PrivateCatalogUpsert, Rule: privateHostnameRule()}
	pending := previewPrivateAction(t, reader, request)
	other := previewPrivateAction(t, writer, request)
	require.NoError(t, writer.Confirm(t.Context(), "alice", other.Handle))
	require.ErrorIs(t, reader.Confirm(t.Context(), "alice", pending.Handle), products.ErrStaleRevision)

	current := reader.List()
	require.Equal(t, writer.List().Revision, current.Revision)
	require.Len(t, current.Rules, 1)
	retry, err := reader.Preview(t.Context(), "alice", PrivateCatalogRequest{
		Revision: current.Revision, Action: PrivateCatalogDisable, RuleID: current.Rules[0].ID,
	})
	require.NoError(t, err)
	require.NoError(t, reader.Confirm(t.Context(), "alice", retry.Handle))
	assert.True(t, writer.List().Rules[0].Disabled)
}

func TestPrivateCatalogStoredProductConflict(t *testing.T) {
	id := uuid.New()
	hosts := &privateCatalogHostMock{ids: []uuid.UUID{id}, manual: id,
		data: map[uuid.UUID]devicetype.Signals{id: {HTTPTitles: []string{"room-heater-private"}}}}
	service := openPrivateCatalogService(t, t.TempDir(), hosts)
	service.banners = storedBanners{t: t, id: id}
	rule := privateHostnameRule()
	rule.YAML = strings.Replace(rule.YAML, "hostname", "http_title", 1)
	proposal := previewPrivateAction(t, service, PrivateCatalogRequest{
		Action: PrivateCatalogUpsert, Rule: rule, TargetHost: id,
	})
	require.Equal(t, 1, hosts.reads)
	require.NotNil(t, proposal.Target)
	require.Equal(t, "wiim-pro", proposal.Target.Before.ProductID)
	require.True(t, proposal.Target.After.Ambiguous)
	require.Empty(t, proposal.Target.After.ProductID)
	require.Equal(t, 1, proposal.Impact.ManualAffected)
	require.NoError(t, service.Confirm(t.Context(), "alice", proposal.Handle))

	lookup, err := service.Lookup(t.Context(), id)
	require.NoError(t, err)
	require.Equal(t, 2, hosts.reads)
	require.True(t, lookup.Manual)
	require.Equal(t, proposal.Target.After, lookup.Match)

	signals, err := ProductSignals(t.Context(), id, hosts, service.banners)
	require.NoError(t, err)
	require.Equal(t, 3, hosts.reads)
	summary := service.ActiveCatalog().MatchSummary(signals)
	require.True(t, summary.Ambiguous)
	require.Empty(t, summary.ProductID)
	require.Len(t, summary.Candidates, 2)
	require.Len(t, summary.Platforms, 1)
	require.Equal(t, []string{"http_server"}, summary.Platforms[0].Signals)
	wire, err := json.Marshal([]any{proposal.Target, lookup, summary})
	require.NoError(t, err)
	for _, raw := range []string{"room-heater-private", "Linkplay/1.0", "secret"} {
		require.NotContains(t, string(wire), raw)
	}
}

func TestPrivateCatalogStoredEvidenceFailure(t *testing.T) {
	id := uuid.New()
	hosts := &privateCatalogHostMock{ids: []uuid.UUID{id}}
	service := openPrivateCatalogService(t, t.TempDir(), hosts)
	service.banners = storedBanners{t: t, id: id, bannerErr: errors.New("private header for " + id.String())}
	_, err := service.Preview(t.Context(), "alice", PrivateCatalogRequest{
		Action: PrivateCatalogUpsert, Rule: privateHostnameRule(), Revision: service.List().Revision,
	})
	require.Error(t, err)
	require.NotContains(t, err.Error(), id.String())
	_, err = service.Lookup(t.Context(), id)
	require.Error(t, err)
	require.NotContains(t, err.Error(), id.String())
}
