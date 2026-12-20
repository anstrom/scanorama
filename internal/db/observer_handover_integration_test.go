//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

var handoverServer = uuid.MustParse(serverObserverID)

// enrich accepts one enrichment sighting through a freshly read target.
func (f *discoveryInventoryFixture) enrich(t *testing.T, host, observer uuid.UUID, name string, at time.Time) {
	t.Helper()
	target, err := f.repo.GetMACEnrichmentTarget(f.ctx, f.network, host, false)
	require.NoError(t, err)
	result, err := f.repo.RecordMACEnrichment(f.ctx, target, MACEnrichmentReport{
		HostID: host, ObservedIP: target.Address(), MAC: discoveryInventoryMAC, RunID: uuid.New(),
		ObserverID: observer, ObserverName: name, ObservedAt: at,
	})
	require.NoError(t, err)
	require.Equal(t, uuid.Nil, result.CandidateID, "a matching or missing MAC is accepted")
}

// One host keeps its origin when discovery and enrichment come from different observers.
func TestObserverHandoverBetweenServerAndAgent(t *testing.T) {
	agent := uuid.New()
	for name, tc := range map[string]struct {
		discoverer, enricher uuid.UUID
		discoverMAC          string
		firstKind, lastKind  string
	}{
		"server discovers, agent enriches": {handoverServer, agent, "", "server", "agent"},
		"agent discovers, server enriches": {agent, handoverServer, discoveryInventoryMAC, "agent", "server"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newDiscoveryInventoryFixture(t)
			run := f.startRun(t)
			report := f.report(t, run, discoveryInventoryIP, tc.discoverMAC)
			report.ObserverID = tc.discoverer
			host := f.record(t, report).HostID
			f.finishRun(t, run)
			f.enrich(t, host, tc.enricher, "Site agent", f.now(t))

			assert.Equal(t, []string{discoveryInventoryIP + " " + discoveryInventoryMAC + " true"}, f.hosts(t))
			history := f.sightings(t, host)
			require.Equal(t, int64(2), history.Total)
			require.NotNil(t, history.FirstDiscoveredBy)
			assert.Equal(t, run, history.FirstDiscoveredBy.RunID)
			assert.Equal(t, tc.discoverer, history.FirstDiscoveredBy.ObserverID)
			assert.Equal(t, tc.firstKind, history.FirstDiscoveredBy.ObserverKind)
			require.NotNil(t, history.LastObservedBy)
			assert.Equal(t, "enrichment", history.LastObservedBy.ObservationKind)
			assert.Equal(t, tc.enricher, history.LastObservedBy.ObserverID)
			assert.Equal(t, tc.lastKind, history.LastObservedBy.ObserverKind)
			mac := discoveryInventoryMAC
			assert.Equal(t, &mac, history.LastObservedBy.ObservedMAC)
		})
	}
}

// A delayed report from a renamed agent adds history without becoming the
// latest or renaming earlier rows. A later failed run with no sightings
// changes nothing.
func TestObserverHandoverKeepsLatestAndNames(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	run := f.startRun(t)
	report := f.report(t, run, discoveryInventoryIP, discoveryInventoryMAC)
	host := f.record(t, report).HostID
	f.finishRun(t, run)

	f.enrich(t, host, report.ObserverID, "Renamed agent", report.ObservedAt.Add(-time.Hour))
	history := f.sightings(t, host)
	require.Equal(t, int64(2), history.Total)
	require.NotNil(t, history.LastObservedBy)
	mac := discoveryInventoryMAC
	assertDiscoverySighting(t, report, *history.LastObservedBy, &mac)
	assertDiscoverySighting(t, report, *history.FirstDiscoveredBy, &mac)
	assertDiscoverySighting(t, report, history.Data[0], &mac)
	assert.Equal(t, "enrichment", history.Data[1].ObservationKind)
	assert.Equal(t, "Renamed agent", history.Data[1].ObserverName)

	failed := f.startRun(t)
	_, err := f.database.ExecContext(f.ctx,
		"UPDATE discovery_jobs SET status='failed', completed_at=now() WHERE id=$1", failed)
	require.NoError(t, err)
	_, err = f.repo.RecordDiscoveryInventory(f.ctx, f.report(t, failed, discoveryInventoryIP, discoveryInventoryMAC))
	assert.True(t, apierrors.IsConflict(err), "a failed run cannot report: got %v", err)
	assert.Equal(t, history, f.sightings(t, host), "summaries and history unchanged")
	assert.Empty(t, f.receipts(t, failed))
}
