package devicetype

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestVendorNames(t *testing.T) {
	for _, tc := range []struct {
		vendor string
		want   Type
	}{
		{"Oppo Digital", TVMedia},
		{"OPPO Digital, Inc.", TVMedia},
		{"Guangdong OPPO Mobile Telecommunications Corp.,Ltd", Phone},
		{"Oppo", Phone},
		{"OnePlus", Phone},
		{"Develco", SmartHome},
		{"Develcon Electronics Ltd.", Unknown},
		{"Shanghai Dahua Scale Factory", Unknown},
		{"Dahua Technology", Camera},
		{"Brother, Brother & Sons ApS", Unknown},
		{"Brother Industries, Ltd.", Printer},
		{"Juniper Systems", Unknown},
		{"WatchGuard Video", Unknown},
		{"WatchGuard Technologies", Firewall},
		{"Adax, Inc.", Unknown},
		{"Adax AS", Climate},
		{"Yamaha Motor Co.,Ltd", Unknown},
		{"Pico-Tesla Magnetic Therapies", Unknown},
		{"Murata Machinery, Ltd.", Unknown},
		{"Dell'Orto S.P.A.", Unknown},
		{"Italdata Ingegneria dell'Idea S.p.A.", Unknown},
	} {
		t.Run(tc.vendor, func(t *testing.T) {
			got := Classify(Signals{Vendor: tc.vendor})
			assert.Equal(t, tc.want, got.Type)
			if tc.want == Unknown {
				assert.Empty(t, got.Scores)
			}
			if tc.want == TVMedia {
				assert.Zero(t, got.Scores[Phone])
			}
		})
	}
}

func TestVendorHintsSurviveExclusions(t *testing.T) {
	for vendor, want := range map[string]map[Type]int{
		"Juniper Networks":     {Router: 30, Switch: 10},
		"Dell Inc.":            {Server: 10, Workstation: 15},
		"Yamaha Corporation":   {TVMedia: 25},
		"Tesla, Inc.":          {Energy: 35},
		"Murata Manufacturing": {IoT: 20},
	} {
		assert.Equal(t, want, Classify(Signals{Vendor: vendor}).Scores, vendor)
	}
}

func TestGatewayWithOpenWrt(t *testing.T) {
	s := Signals{OSName: "OpenWrt", Banners: []string{"SSH-2.0-Dropbear"}}
	assert.Equal(t, AccessPoint, Classify(s).Type)
	s.Vendor = "Develco"
	got := Classify(s)
	assert.Equal(t, SmartHome, got.Type)
	assert.Equal(t, 45, got.Scores[AccessPoint])
}
