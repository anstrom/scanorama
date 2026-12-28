package scanning

import (
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"testing"

	"github.com/Ullaakut/nmap/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/ubnt"
)

func TestUbiquitiCandidates(t *testing.T) {
	h := Host{Status: db.HostStatusUp}
	assert.False(t, wantsUbiquiti(&h))
	h.Ports = []Port{{Number: 10001, Protocol: "udp", State: "open"}}
	assert.True(t, wantsUbiquiti(&h))
	h.remote = true
	assert.False(t, wantsUbiquiti(&h))
	h.remote = false
	h.Status = db.HostStatusUnknown
	assert.False(t, wantsUbiquiti(&h))
	h.Status = db.HostStatusUp
	h.Ports[0].Protocol = "tcp"
	assert.False(t, wantsUbiquiti(&h))
	h.Ports[0] = Port{Number: 10001, Protocol: "udp", State: "filtered"}
	assert.False(t, wantsUbiquiti(&h))
	h.Ports[0].openOrFiltered = true
	assert.True(t, wantsUbiquiti(&h))
	h.Ports = nil
	for _, state := range []string{"open|filtered", "filtered", "closed"} {
		var result nmap.Run
		require.NoError(t, nmap.Parse([]byte(`<nmaprun><host><address addr="192.0.2.1"/><ports>
 <extraports state="`+state+`" count="2"><extrareasons proto="udp" ports="10000-10001" count="2"/>
 </extraports></ports></host></nmaprun>`), &result))
		h.folded = foldedPortsByAddress(&result)["192.0.2.1"]
		assert.Equal(t, state == "open|filtered", wantsUbiquiti(&h))
	}
}

type discoveryStore struct {
	held   bool
	banner *db.PortBanner
	ip     string
}

func (s *discoveryStore) UpsertPortBanner(_ context.Context, ip string, b *db.PortBanner) (bool, error) {
	s.ip, s.banner = ip, b
	return s.held, nil
}

func TestUbiquitiEvidence(t *testing.T) {
	const ip = "192.0.2.1"
	host := &db.Host{ID: uuid.New(), IPAddress: db.IPAddr{IP: net.ParseIP(ip)}}
	obs := &Host{Address: ip}
	writer := &discoveryStore{held: true}
	want := ubnt.Device{Address: netip.MustParseAddr(ip), Name: "Office",
		MAC: "02:00:00:00:00:01", Platform: "UFP-UAP-B"}
	probe := func(_ context.Context, addr netip.Addr) (ubnt.Device, bool) {
		require.Equal(t, want.Address, addr)
		return want, true
	}
	assert.True(t, enrichUbiquiti(t.Context(), writer, host, obs, probe))
	require.NotNil(t, writer.banner)
	assert.Equal(t, ip, writer.ip)
	assert.Equal(t, host.ID, writer.banner.HostID)
	assert.Equal(t, 10001, writer.banner.Port)
	assert.Equal(t, "udp", writer.banner.Protocol)
	assert.Equal(t, "ubiquiti-discovery", *writer.banner.Service)
	assert.Nil(t, writer.banner.Version)
	var got ubnt.Device
	require.NoError(t, json.Unmarshal([]byte(*writer.banner.RawBanner), &got))
	assert.Equal(t, want, got)
	writer.held = false
	assert.False(t, enrichUbiquiti(t.Context(), writer, host, obs, probe))
	writer.banner = nil
	obs.MACAddress = "02:00:00:00:00:02"
	assert.False(t, enrichUbiquiti(t.Context(), writer, host, obs, probe))
	obs.MACAddress = ""
	host.MACAddress = &db.MACAddr{HardwareAddr: net.HardwareAddr{2, 0, 0, 0, 0, 3}}
	assert.False(t, enrichUbiquiti(t.Context(), writer, host, obs, probe))
	assert.Nil(t, writer.banner)
}
