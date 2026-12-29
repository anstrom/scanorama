package identity

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestObservedNameHints(t *testing.T) {
	const config = `version: 1
devices:
  - device_id: denon
    brand: Denon
    brand_hints: [{product: denon, device_type: tv_media, pattern: 'receiver'}]
name_hints:
  - {product: denon, device_type: tv_media, name: player, adapter_vendors: [Denon]}
  - {product: denon, name: player, mac_prefixes: ['02005e']}
`
	r, err := LoadDeviceRecognition([]byte(config))
	require.NoError(t, err)
	require.Empty(t, r.CertificateProducts("tv_media", "", []string{"Player.local"}, "Other"))
	require.Equal(t, []string{"denon"}, r.CertificateProducts("tv_media", "", []string{"Player.local"}, "Denon"))
	require.Equal(t, []string{"denon"}, r.NameProducts("tv_media", "Player.local", "Denon"))
	id, confirmed := r.ObservedName("Player.local", "Denon", "02:00:5e:00:53:01", nil)
	require.Equal(t, "denon", id)
	require.False(t, confirmed)
}

func TestInvalidNameHints(t *testing.T) {
	const config = `version: 1
devices:
  - {device_id: denon, brand: Denon, brand_hints: [{product: denon, device_type: tv_media, pattern: player}]}
name_hints:
  - `
	for _, rule := range []string{
		"{product: missing, name: player, mac_prefixes: ['02005e']}",
		"{product: plex, name: player, mac_prefixes: ['02005e']}",
		"{product: denon, name: player}",
		"{product: denon, name: player, adapter_vendors: [Other]}",
		"{product: denon, name: player, device_type: server, mac_prefixes: ['02005e']}",
		"{product: denon, name: player, adapter_vendors: [Denon], suggest_without_vendor: true}",
		"{product: denon, pattern: '^player.*$', adapter_vendors: [Denon], confirm_family: true}",
		"{product: denon-avc-x4800h, name: player, adapter_vendors: [Denon], confirm_family: true}",
		"{product: devialet-dione, name: dione, adapter_vendors: [Devialet], confirm_family: true}",
		"{product: ubiquiti-udm-pro, name: dream-machine-pro, adapter_vendors: [Ubiquiti], confirm_family: true}",
		"{product: denon, name: player, or_issuer: 'Example CA'}",
		"{product: denon, name: player, mac_prefixes: ['']}",
		"{product: denon, name: player, mac_prefixes: ['02zz34']}",
		"{product: denon, name: player, mac_prefixes: ['02']}",
		"{product: denon, name: player, mac_prefixes: ['02005e'], confirm_family: true}",
		"{product: denon, pattern: '^player', mac_prefixes: ['02005e']}",
		"{product: denon, pattern: 'player$', mac_prefixes: ['02005e']}",
		"{product: denon, pattern: '^player|speaker$', mac_prefixes: ['02005e']}",
		"{product: denon, pattern: '^.*$', mac_prefixes: ['02005e']}",
		"{product: denon, pattern: '', mac_prefixes: ['02005e']}",
		"{product: denon, name: player, pattern: '^player$', mac_prefixes: ['02005e']}",
	} {
		_, err := LoadDeviceRecognition([]byte(config + rule))
		require.Error(t, err, rule)
	}
}
