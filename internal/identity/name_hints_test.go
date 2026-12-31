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
		"{product: denon, name: player, required_open_port: 0/tcp}",
		"{product: denon, name: player, required_open_port: 65536/tcp}",
		"{product: denon, name: player, required_open_port: 80/sctp}",
		"{product: denon, name: player, required_open_port: 080/tcp}",
		"{product: denon, name: player, required_open_port: 80/tcp, adapter_vendors: ['']}",
		"{product: denon, name: player, required_open_port: 80/tcp, adapter_vendors: [Unknown]}",
		"{product: denon, name: player, required_open_port: 80/tcp, adapter_vendors: [Maker, maker]}",
		"{product: denon, name: player, required_open_port: 80/tcp, adapter_vendors: [Denon Corp.]}",
		"{product: denon, name: player, required_open_port: 80/tcp, adapter_vendors: [Hon Hai, Hon Hai Precision]}",
		"{product: denon, name: player, required_open_port: 80/tcp, confirm_family: true}",
		"{product: denon, name: player, required_open_port: 80/tcp, device_type: tv_media}",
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

func TestMakerAndLabelOnlySuggestFamily(t *testing.T) {
	r, err := DefaultDeviceRecognition()
	require.NoError(t, err)
	for _, tc := range []struct{ product, vendor, name, miss string }{
		{"raspberry-pi", "Raspberry Pi (Trading) Ltd", "raspberrypi", "raspberrypi-proxy"},
		{"espressif-esp32", "Espressif Inc.", "ESP32-C0FFEE", "ESP8266-C0FFEE"},
		{"espressif-esp32", "Espressif Inc.", "ESP32S3-C0FFEE", "ESP32S3-C0FFEE1"},
		{"sony-playstation", "Sony Interactive Entertainment Inc.", "PS5-Demo42", "PS5"},
		{"sony-playstation", "Sony Computer Entertainment America", "PS3", "PS30"},
		{"tesla-powerwall", "Tesla Inc", "TeslaPW_demo42", "TeslaWallConnector_demo42"},
		{"microsoft-xbox", "Microsoft Corporation", "Xbox", "Xbox-App"},
		{"valve-steam-deck", "Valve Corporation", "steamdeck", "steamdeck-dock"},
	} {
		id, confirmed := r.ObservedName(tc.name, tc.vendor, "", nil)
		require.Equal(t, tc.product, id, tc.name)
		require.False(t, confirmed)
		for _, pair := range [][2]string{{tc.name, ""}, {tc.name, "Other"}, {tc.miss, tc.vendor}, {"", tc.vendor}} {
			id, _ := r.ObservedName(pair[0], pair[1], "", nil)
			require.Empty(t, id, pair)
		}
	}
}

func TestShortMACSuffixRequiresMaker(t *testing.T) {
	r, err := DefaultDeviceRecognition()
	require.NoError(t, err)
	const mac = "02:00:5e:00:53:42"
	const label = "ESP_005342"
	const vendor = "Espressif Inc."
	id, confirmed := r.ObservedName(label, vendor, mac, nil)
	require.Equal(t, "espressif-esp8266", id)
	require.False(t, confirmed)
	for _, pair := range [][2]string{{label, ""}, {label, "Other"}, {"ESP_005343", vendor}, {"ESP-005342", vendor}} {
		id, _ := r.ObservedName(pair[0], pair[1], mac, nil)
		require.Empty(t, id, pair)
	}
	require.False(t, (&nameHint{}).matchesMAC("005342", mac))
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

func TestPortNameRecognitionPath(t *testing.T) {
	r, err := DefaultDeviceRecognition()
	require.NoError(t, err)
	require.Contains(t, r.RecognitionPaths("apple-watch"), RecognitionPath{
		Source: "name",
		Conditions: []RecognitionCondition{
			{Field: "network_name", Operator: "exact", Values: []string{"watch"}},
			{Field: "open_port", Operator: "exact", Values: []string{"62078/tcp"}},
			{Field: "adapter_vendor", Operator: "if_known_brand", Values: []string{"Apple"}},
		},
	})
}

func TestPortNameRecognitionListsModuleMakers(t *testing.T) {
	r, err := DefaultDeviceRecognition()
	require.NoError(t, err)
	require.Contains(t, r.RecognitionPaths("sony-playstation"), RecognitionPath{
		Source: "name",
		Conditions: []RecognitionCondition{
			{Field: "network_name", Operator: "regex", Values: []string{"^(?:ps4-[a-z0-9]{6}|ps5-[0-9]{3})$"}},
			{Field: "open_port", Operator: "exact", Values: []string{"9295/tcp"}},
			{Field: "adapter_vendor", Operator: "if_known_brand", Values: []string{
				"Sony", "AzureWave", "Foxconn", "Hon Hai",
			}},
		},
	})
}
