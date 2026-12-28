package services

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
)

type storedBanners struct {
	t                  *testing.T
	id                 uuid.UUID
	certErr, bannerErr error
}

func (b storedBanners) ListCertificates(_ context.Context, id uuid.UUID) ([]*db.Certificate, error) {
	require.Equal(b.t, b.id, id)
	return []*db.Certificate{nil, {SANs: []string{"private.example", "WiiMPro"}}}, b.certErr
}
func (b storedBanners) ListPortBanners(_ context.Context, id uuid.UUID) ([]*db.PortBanner, error) {
	require.Equal(b.t, b.id, id)
	return []*db.PortBanner{{HTTPResponseHeaders: db.JSONB(`{"Server":"Linkplay/1.0","Cookie":"secret"}`)}}, b.bannerErr
}

func TestProductSignals(t *testing.T) {
	id := uuid.New()
	hosts := &privateCatalogHostMock{manual: id, data: map[uuid.UUID]devicetype.Signals{id: {Vendor: "Example"}}}
	banners := storedBanners{t: t, id: id}
	signals, err := ProductSignals(t.Context(), id, hosts, banners)
	require.NoError(t, err)
	require.Equal(t, []string{"Example"}, signals["mac_vendor"])
	require.Equal(t, []string{"wiim-pro"}, signals["tls_product"])
	require.Equal(t, []string{"linkplay"}, signals["http_server"])
	failure := errors.New("unavailable")
	banners.bannerErr = failure
	_, err = ProductSignals(t.Context(), id, hosts, banners)
	require.ErrorIs(t, err, failure)
	banners.bannerErr, banners.certErr = nil, failure
	_, err = ProductSignals(t.Context(), id, hosts, banners)
	require.ErrorIs(t, err, failure)
	hosts.err = failure
	_, err = ProductSignals(t.Context(), id, hosts, nil)
	require.ErrorIs(t, err, failure)
}
