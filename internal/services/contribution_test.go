package services

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/products"
)

const privateObservation = "secret-kitchen-serial-998218"

type contributionHosts struct {
	certHost uuid.UUID
	reads    map[uuid.UUID]int
	queries  int
	certErr  error
	ids      []uuid.UUID
	signals  map[uuid.UUID]devicetype.Signals
	manual   map[uuid.UUID]devicetype.Type
	listErr  error
}

func (h *contributionHosts) ListHostIDs(_ context.Context, filters *db.HostFilters, limit int) ([]uuid.UUID, error) {
	if filters != nil || limit != 0 {
		return nil, errors.New("unexpected filter")
	}
	return h.ids, h.listErr
}

func (h *contributionHosts) HostEvidence(
	_ context.Context, ids []uuid.UUID, _ time.Time,
) (map[uuid.UUID]*db.HostEvidence, error) {
	h.queries++
	out := make(map[uuid.UUID]*db.HostEvidence, len(ids))
	for _, id := range ids {
		if h.reads != nil {
			h.reads[id]++
		}
		sig, ok := h.signals[id]
		if !ok {
			continue
		}
		evidence := &db.HostEvidence{HostSignals: db.HostSignals{Signals: sig}}
		if manual, ok := h.manual[id]; ok {
			evidence.Type, evidence.Source = manual, string(devicetype.SourceManual)
		}
		if id == h.certHost {
			evidence.Certificates = []*db.CurrentCertificate{{SubjectCN: "WiiM Pro"}}
		}
		out[id] = evidence
	}
	return out, h.certErr
}

func contributionFixture(t *testing.T) (*contributionHosts, ContributionRequest) {
	t.Helper()
	// A previously generated example may already be in the embedded catalog.
	catalog, err := products.LoadEmbedded()
	require.NoError(t, err)
	used := make(map[string]bool)
	definitions := catalog.Definitions()
	for i := range definitions {
		used[definitions[i].ID] = true
	}
	suffix := ""
	for n := 1; used["northstar-wavebox"+suffix]; n++ {
		suffix = strconv.Itoa(n)
	}
	product := "WaveBox" + suffix
	title := "Northstar " + product
	id := uuid.New()
	return &contributionHosts{ids: []uuid.UUID{id}, signals: map[uuid.UUID]devicetype.Signals{
		id: {HTTPTitles: []string{title, privateObservation}, Hostnames: []string{privateObservation}},
	}, manual: make(map[uuid.UUID]devicetype.Type)}, ContributionRequest{
		Target: id, Manufacturer: "Northstar", Product: product, ConfirmedPublicIdentity: true,
	}
}

func TestContributionPreviewCollision(t *testing.T) {
	hosts, req := contributionFixture(t)
	other, unchanged := uuid.New(), uuid.New()
	hosts.ids = append(hosts.ids, other, unchanged)
	hosts.signals[other] = devicetype.Signals{OSName: "Synology DiskStation " + privateObservation,
		HTTPTitles: []string{hosts.signals[req.Target].HTTPTitles[0], "Synology DiskStation"}}
	hosts.signals[unchanged] = devicetype.Signals{HTTPTitles: []string{"Synology DiskStation"}}
	for _, id := range hosts.ids {
		hosts.manual[id] = devicetype.Printer
	}
	service := NewContributionService(hosts)
	draft, err := service.Draft(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, products.ContributionNew, draft.Decision)
	preview, err := service.Preview(t.Context(), req, draft.Patch)
	require.NoError(t, err)
	summary, err := preview.SummaryFor(draft.Patch)
	require.NoError(t, err)
	require.True(t, summary.Validated)
	require.Equal(t, 3, summary.Evaluated)
	require.Equal(t, 1, summary.TargetChanges)
	require.Equal(t, 1, summary.UnrelatedChanges)
	require.Equal(t, 1, summary.ManualDisagreements)
	require.Len(t, summary.Warnings, 2)
	local := preview.LocalResults()
	require.Len(t, local, 3)
	require.Empty(t, local[0].Before.ProductID)
	require.Equal(t, draft.ProductID, local[0].After.ProductID)
	require.Equal(t, devicetype.Unknown, local[0].Inference.Type)
	require.False(t, local[0].ManualDisagreement)
	require.Equal(t, other, local[1].HostID)
	require.Equal(t, "synology-dsm", local[1].Before.ProductID)
	require.True(t, local[1].After.Ambiguous)
	require.Len(t, local[1].After.ProductCandidates, 2)
	require.Equal(t, devicetype.NAS, local[1].Inference.Type)
	require.Positive(t, local[1].Inference.Confidence)
	require.NotEmpty(t, local[1].Inference.Evidence)
	require.Equal(t, devicetype.Printer, local[1].ManualType)
	require.True(t, local[1].ManualDisagreement)
	require.False(t, local[2].ManualDisagreement)
	payload, err := json.Marshal([]any{summary, draft, preview, local})
	require.NoError(t, err)
	require.NotContains(t, string(payload), privateObservation)
	for _, id := range hosts.ids {
		require.NotContains(t, string(payload), id.String())
	}
	require.NotContains(t, string(payload), "synology-dsm")
	require.NotContains(t, string(payload), "printer")
}

func TestContributionPreviewRequiresExactPatch(t *testing.T) {
	hosts, req := contributionFixture(t)
	service := NewContributionService(hosts)
	draft, err := service.Draft(t.Context(), req)
	require.NoError(t, err)
	require.NotNil(t, draft.Patch)
	preview, err := service.Preview(t.Context(), req, draft.Patch)
	require.NoError(t, err)
	for name, edit := range map[string]func(*products.ContributionPatch){
		"schema":     func(p *products.ContributionPatch) { p.SchemaVersion++ },
		"base":       func(p *products.ContributionPatch) { p.BaseRulesHash = "stale" },
		"candidate":  func(p *products.ContributionPatch) { p.CandidateRulesHash = "stale" },
		"metadata":   func(p *products.ContributionPatch) { p.PRTitle += privateObservation },
		"definition": func(p *products.ContributionPatch) { p.Files[0].Content += "\n" },
		"fixture":    func(p *products.ContributionPatch) { p.Files[1].Content += "\n" },
	} {
		t.Run(name, func(t *testing.T) {
			original := *draft.Patch
			original.Files = append([]products.ContributionFile(nil), draft.Patch.Files...)
			edit(draft.Patch)
			_, err := preview.SummaryFor(draft.Patch)
			require.ErrorIs(t, err, ErrContributionChanged)
			_, err = service.Preview(t.Context(), req, draft.Patch)
			require.ErrorIs(t, err, ErrContributionChanged)
			*draft.Patch = original
		})
	}
	hosts.signals[req.Target] = devicetype.Signals{}
	hosts.manual[req.Target] = devicetype.Printer
	_, err = service.Preview(t.Context(), req, draft.Patch)
	require.ErrorIs(t, err, ErrContributionChanged)
	local, err := service.Draft(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, products.ContributionKeepLocal, local.Decision)
	_, err = service.Preview(t.Context(), req, nil)
	require.ErrorIs(t, err, ErrContributionChanged)
}

func TestContributionPreviewFailsClosed(t *testing.T) {
	for name, fail := range map[string]func(*contributionHosts){
		"empty":   func(h *contributionHosts) { h.ids = nil },
		"target":  func(h *contributionHosts) { delete(h.signals, h.ids[0]) },
		"list":    func(h *contributionHosts) { h.listErr = errors.New(privateObservation) },
		"partial": func(h *contributionHosts) { h.ids = append(h.ids, uuid.New()) },
	} {
		t.Run(name, func(t *testing.T) {
			hosts, req := contributionFixture(t)
			service := NewContributionService(hosts)
			draft, err := service.Draft(t.Context(), req)
			require.NoError(t, err)
			require.NotNil(t, draft.Patch)
			fail(hosts)
			preview, err := service.Preview(t.Context(), req, draft.Patch)
			require.Error(t, err)
			require.NotContains(t, err.Error(), privateObservation)
			require.Zero(t, preview)
		})
	}
}

// Manual types come with the evidence, so classifying more hosts by hand costs
// no more reads.
func TestContributionPreviewReadsManualTypesInBatch(t *testing.T) {
	for _, count := range []int{1, 100} {
		hosts, req := contributionFixture(t)
		for range count {
			id := uuid.New()
			hosts.ids = append(hosts.ids, id)
			hosts.signals[id] = devicetype.Signals{}
			hosts.manual[id] = devicetype.Printer
		}
		service := NewContributionService(hosts)
		draft, err := service.Draft(t.Context(), req)
		require.NoError(t, err)
		hosts.queries = 0
		preview, err := service.Preview(t.Context(), req, draft.Patch)
		require.NoError(t, err)
		require.Equal(t, 2, hosts.queries, "the target, then one batch")
		require.Equal(t, devicetype.Printer, preview.LocalResults()[count].ManualType)
	}
}

func TestContributionStoredConflict(t *testing.T) {
	hosts, req := contributionFixture(t)
	service := NewContributionService(hosts)
	hosts.certHost = req.Target
	blocked, err := service.Draft(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, products.ContributionKeepLocal, blocked.Decision)
	require.Nil(t, blocked.Patch)
	other := uuid.New()
	hosts.certHost = other
	hosts.ids = append(hosts.ids, other)
	hosts.signals[other] = hosts.signals[req.Target]
	draft, err := service.Draft(t.Context(), req)
	require.NoError(t, err)
	require.NotNil(t, draft.Patch)
	hosts.reads = make(map[uuid.UUID]int)
	preview, err := service.Preview(t.Context(), req, draft.Patch)
	require.NoError(t, err)
	require.Equal(t, map[uuid.UUID]int{req.Target: 1, other: 1}, hosts.reads)
	impact := preview.LocalResults()[1]
	require.Equal(t, "wiim-pro", impact.Before.ProductID)
	require.True(t, impact.After.Ambiguous)
	summary, err := preview.SummaryFor(draft.Patch)
	require.NoError(t, err)
	require.Equal(t, 1, summary.UnrelatedChanges)
	hosts.certErr = errors.New(privateObservation)
	failed, err := service.Preview(t.Context(), req, draft.Patch)
	require.Error(t, err)
	require.NotContains(t, err.Error(), privateObservation)
	require.Zero(t, failed)
}
