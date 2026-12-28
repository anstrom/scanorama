//go:build integration

package db

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/ubnt"
)

func TestUbiquitiDiscoveryEvidence(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	const ip = "192.0.2.48"
	id := f.host(ip)
	banners := NewBannerRepository(f.db)
	data := `{"address":"192.0.2.48","mac":"02:00:00:00:00:01","platform":"UFP-UAP-B",
 "description":"Unifi-Protect-UAP-Bridge","firmware":"UFP-UAP-B.MT7622_SOC.v1","board":"a620","name":"HP LaserJet"}`
	service := ubnt.Service
	b := &PortBanner{HostID: id, Port: ubnt.Port, Protocol: "udp", Service: &service, RawBanner: &data}
	stored, err := banners.UpsertPortBanner(f.ctx, ip, b)
	require.NoError(t, err)
	require.True(t, stored)
	check := func(want bool) {
		t.Helper()
		sig, _, err := NewHostRepository(f.db).LoadDeviceTypeSignals(f.ctx, id)
		require.NoError(t, err)
		products, err := NewIdentityRepository(f.db).HostProducts(f.ctx, []uuid.UUID{id})
		require.NoError(t, err)
		if want {
			assert.Equal(t, []string{"UniFi AP bridge"}, sig.Banners)
			assert.Equal(t, devicetype.AccessPoint, devicetype.Classify(sig).Type)
			assert.Equal(t, "UFP-UAP-B.MT7622_SOC.a620", products[id].UniFiBoard)
		} else {
			assert.Empty(t, sig.Banners)
			assert.Empty(t, products[id].UniFiBoard)
		}
	}
	check(true)
	f.exec("UPDATE hosts SET mac_address='02:00:00:00:00:02' WHERE id=$1", id)
	check(false)
	f.exec("UPDATE hosts SET mac_address=NULL,ip_address='192.0.2.49' WHERE id=$1", id)
	check(false)
	stored, err = banners.UpsertPortBanner(f.ctx, ip, b)
	require.NoError(t, err)
	assert.False(t, stored)
	f.exec("UPDATE hosts SET ip_address=$2 WHERE id=$1", id, ip)
	f.exec(`INSERT INTO identity_port_closures(host_id,address,port,transport,observed_at)
 VALUES ($1,$2,10001,'udp',clock_timestamp())`, id, ip)
	check(false)
}
