package scanning

import (
	"context"
	"net"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/enrichment"
)

type stubMDNSEnricher struct {
	updated []uuid.UUID
	called  bool
}

func (s *stubMDNSEnricher) EnrichHosts(
	_ context.Context, _ []*db.Host, _ enrichment.MDNSWriter,
) []uuid.UUID {
	s.called = true
	return s.updated
}

type stubMDNSWriter struct{}

func (stubMDNSWriter) UpdateMDNSInfo(context.Context, uuid.UUID, db.IPAddr, db.MDNSInfo) (bool, error) {
	return true, nil
}

type stubRefresher struct {
	refreshed []uuid.UUID
}

func (r *stubRefresher) RefreshDeviceType(_ context.Context, hostID uuid.UUID) error {
	r.refreshed = append(r.refreshed, hostID)
	return nil
}

func TestEnrichHostsMDNS_RefreshesUpdatedHostsOnly(t *testing.T) {
	updatedID := uuid.New()
	otherID := uuid.New()
	hosts := []*db.Host{
		{ID: updatedID, IPAddress: db.IPAddr{IP: net.ParseIP("192.168.1.10")}},
		{ID: otherID, IPAddress: db.IPAddr{IP: net.ParseIP("192.168.1.11")}},
	}
	enricher := &stubMDNSEnricher{updated: []uuid.UUID{updatedID}}
	refresher := &stubRefresher{}

	enrichHostsMDNS(context.Background(), hosts, enricher, stubMDNSWriter{}, refresher)

	assert.True(t, enricher.called)
	assert.Equal(t, []uuid.UUID{updatedID}, refresher.refreshed)
}

func TestEnrichHostsMDNS_NoUpdatesSkipsRefresh(t *testing.T) {
	hosts := []*db.Host{
		{ID: uuid.New(), IPAddress: db.IPAddr{IP: net.ParseIP("192.168.1.12")}},
	}
	enricher := &stubMDNSEnricher{}
	refresher := &stubRefresher{}

	enrichHostsMDNS(context.Background(), hosts, enricher, stubMDNSWriter{}, refresher)

	assert.True(t, enricher.called)
	assert.Empty(t, refresher.refreshed)
}

func TestEnrichHostsMDNS_RefreshesEvenWhenEnrichContextExpired(t *testing.T) {
	updatedID := uuid.New()
	hosts := []*db.Host{
		{ID: updatedID, IPAddress: db.IPAddr{IP: net.ParseIP("192.168.1.13")}},
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	enricher := &stubMDNSEnricher{updated: []uuid.UUID{updatedID}}
	refresher := &stubRefresher{}

	enrichHostsMDNS(ctx, hosts, enricher, stubMDNSWriter{}, refresher)

	assert.Equal(t, []uuid.UUID{updatedID}, refresher.refreshed,
		"already-persisted mDNS names must still trigger device-type refresh when the query budget expires")
}

func (stubMDNSWriter) MDNSSnapshot(context.Context) (string, error) { return "snapshot", nil }
