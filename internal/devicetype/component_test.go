package devicetype

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestComponentEvidence(t *testing.T) {
	for _, tc := range []struct {
		name   string
		in     Signals
		want   Type
		points int
	}{
		{"heater", Signals{OSName: "lwIP", Hostnames: names("loft-heater")}, Climate, 40},
		{"chip prefix", exact(Signals{OSName: "lwIP", Hostnames: names("esp-heater")}), Climate, 40},
		{"default and heater", exact(Signals{OSName: "lwIP", Hostnames: names("espressif", "heater")}), Climate, 40},
		{"default and meter", exact(Signals{OSName: "lwIP",
			Hostnames: names("espressif", "Pulse020000000123")}), Energy, 40},
		{"only chip names", Signals{Hostnames: names("Espressif.local", "ESP_020304")}, IoT, 40},
		{"fuzzy OS", Signals{OSName: "lwIP", OSAccuracy: 93, OpenPorts: ports(tcp(80)),
			Hostnames: names("Pulse020000000456")}, Energy, 40},
		{"meter", exact(Signals{OSName: "lwIP", Hostnames: names("Pulse020000000123.local")}), Energy, 40},
		{"multiple sources", Signals{OSName: "lwIP", SNMPSysDescr: "lwIP", Banners: []string{"lwIP"},
			Hostnames: names("studio-thermostat")}, Climate, 40},
		{"nameless", exact(Signals{OSName: "lwIP"}), IoT, 40},
		{"chip name", exact(Signals{OSName: "Espressif ESP32 lwIP", Hostnames: names("hall-heater")}), Climate, 40},
		{"independent port", Signals{Banners: []string{"lwIP"}, OpenPorts: ports(udp(5683))}, IoT, 75},
		{"other OS keyword", exact(Signals{OSName: "lwIP FreeRTOS"}), IoT, 75},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.in.Vendor = "Espressif Inc."
			got := Classify(tc.in)
			assert.Equal(t, tc.want, got.Type)
			assert.Equal(t, tc.points, got.Scores[IoT])
			if tc.want != IoT {
				assert.Equal(t, 45, got.Confidence)
			}
			if tc.want == IoT && tc.points == 40 {
				assert.Equal(t, []Evidence{{Source: EvidenceVendor, Detail: tc.in.Vendor, Points: 40}}, got.Evidence)
			}
		})
	}
}

func TestIndependentHostnames(t *testing.T) {
	for _, name := range []string{"esp-mqtt", "Zigbee-ESP", "esp-sensor", "iot"} {
		s := Signals{Vendor: "Espressif", Hostnames: names("espressif", name)}
		got := Classify(s)
		assert.Equal(t, 75, got.Scores[IoT], name)
		assert.Contains(t, got.Evidence, Evidence{Source: EvidenceHostname, Detail: name, Points: 35})
	}
	assert.Equal(t, 35, Classify(Signals{Hostnames: names("ESP_020304")}).Scores[IoT])
	assert.Equal(t, 45, Classify(Signals{Hostnames: names("espressif")}).Scores[IoT])
}

func TestOtherComponentVendors(t *testing.T) {
	vendors := map[string]int{
		"Texas Instruments": 25, "Silicon Labs": 25, "Silicon Laboratories": 25, "Murata Manufacturing": 20,
	}
	for vendor, points := range vendors {
		alone := Classify(Signals{Vendor: vendor})
		assert.Equal(t, Unknown, alone.Type, vendor)
		assert.Equal(t, points, alone.Scores[IoT], vendor)
		for _, s := range []Signals{
			exact(Signals{OSName: "lwIP"}),
			{Banners: []string{"lwIP"}},
			{OSName: "lwIP", SNMPSysDescr: "lwIP", Banners: []string{"lwIP"}},
		} {
			s.Vendor = vendor
			got := Classify(s)
			assert.Equal(t, IoT, got.Type, vendor)
			assert.Equal(t, 40, got.Scores[IoT], vendor)
			assert.Equal(t, []Evidence{{Source: EvidenceVendor, Detail: vendor, Points: 40}}, got.Evidence)
			s.Hostnames = names("loft-heater")
			assert.Equal(t, Climate, Classify(s).Type, vendor)
		}
	}
	for _, vendor := range []string{"", "Ampak", "Liteon", "Realtek", "Tuya Smart"} {
		got := Classify(exact(Signals{Vendor: vendor, OSName: "lwIP"}))
		assert.Equal(t, 25, got.Scores[IoT], vendor)
	}
	assert.Equal(t, SmartHome, Classify(exact(Signals{Vendor: "Tuya Smart", OSName: "lwIP"})).Type)
	assert.Equal(t, 60, Classify(exact(Signals{Vendor: "Schneider Electric", OSName: "lwIP"})).Scores[IoT])
}
