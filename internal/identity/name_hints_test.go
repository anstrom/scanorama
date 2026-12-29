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

func TestHomeAssistantNamePairs(t *testing.T) {
	r, err := DefaultDeviceRecognition()
	require.NoError(t, err)
	for _, tc := range []struct {
		product, name, similar string
		macs                   []string
	}{
		{"airthings-hub", "Airthings-Hub", "airthings-hub-2",
			[]string{"d0:14:11:90:53:42", "70:b3:d5:2a:03:42"}},
		{"irobot-roomba", "Roomba-Lab42", "irobot-lab42",
			[]string{"80:a5:89:00:53:42", "dc:f5:05:00:53:42", "20:4e:f6:00:53:42"}},
		{"logitech-squeezebox", "Squeezebox", "squeezebox-server", []string{"00:04:20:00:53:42"}},
		{"tesla-wall-connector", "TeslaWallConnector_Lab42", "TeslaWallConnector_",
			[]string{"dc:44:27:10:53:42", "98:ed:5c:00:53:42", "4c:fc:aa:00:53:42"}},
		{"velux-klf", "VELUX_KLF123", "velux_klfbackup", []string{"64:61:84:00:53:42"}},
		{"yale-connect-plus", "Yale-Connect-Plus", "yale-connect", []string{"00:17:7a:00:53:42"}},
	} {
		t.Run(tc.product, func(t *testing.T) {
			for _, mac := range tc.macs {
				product, confirmed := r.ObservedName(tc.name+".example", r.Vendor(tc.product), mac, nil)
				require.Equal(t, tc.product, product, mac)
				require.False(t, confirmed, mac)
				require.Empty(t, r.byID[product].Model)
				for _, other := range []string{tc.similar, "x" + tc.name, "lab." + tc.name} {
					id, _ := r.ObservedName(other, "", mac, nil)
					require.Empty(t, id, other)
				}
			}
			for _, mac := range []string{"", "02:00:5e:00:53:42", "invalid",
				"dc:44:27:00:53:42", "70:b3:d5:2a:13:42", "d0:14:11:91:53:42"} {
				id, _ := r.ObservedName(tc.name, r.Vendor(tc.product), mac, nil)
				require.Empty(t, id, mac)
			}
		})
	}
}

func BenchmarkObservedNames(b *testing.B) {
	r, err := DefaultDeviceRecognition()
	require.NoError(b, err)
	names := []string{"lab.example", "roomba-test.example", "other.local", "plejd-gateway.local"}
	b.ReportAllocs()
	for b.Loop() {
		for i := range 10000 {
			r.ObservedName(names[i%len(names)], "", "80:a5:89:00:53:42", nil)
		}
	}
}
