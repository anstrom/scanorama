package identity

import (
	"encoding/hex"
	"net"
	"regexp"
	"slices"
	"strings"
)

// Appliance describes a corroborated maker outside the product catalog.
// Never carry the raw name, serial number or address into a device answer.
type Appliance struct {
	Maker      string `json:"maker" validate:"required"`
	Model      string `json:"model,omitempty"`
	Type       string `json:"type,omitempty"`
	MatchedMAC bool   `json:"matched_mac" validate:"required"`
}

// Label is the public name used in the inventory and for operator decisions.
func (a Appliance) Label() string {
	switch {
	case a.Model != "":
		return a.Maker + " " + a.Model
	case a.Type != "":
		return a.Maker + " " + a.Type
	default:
		return a.Maker
	}
}

var applianceMakers = map[string]string{
	"bosch": "Bosch", "siemens": "Siemens", "gaggenau": "Gaggenau", "neff": "Neff",
	"thermador": "Thermador", "balay": "Balay", "miele": "Miele",
}

var (
	homeModel    = regexp.MustCompile(`^([a-z0-9]{1,32})-([0-9a-f]{12})$`)
	homeType     = regexp.MustCompile(`^([a-z]+(?:-[a-z]+)*)-\d{18}$`)
	mieleAddress = regexp.MustCompile(`^([0-9a-f]{6})fffe([0-9a-f]{6})$`)
	bshVendor    = regexp.MustCompile(`(?i)^bsh(?:$| hausger| home appliances)`)
	mieleVendor  = regexp.MustCompile(`(?i)^miele\b`)
)

// ApplianceName returns a maker hint and whether the adapter confirms the
// whole name. A short prefix alone can only suggest the maker. Do not infer
// appliances from other multi-part names used by cameras or industrial devices.
func ApplianceName(name, vendor, mac string) (Appliance, bool) {
	label, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(name)), ".")
	brand, rest, _ := strings.Cut(label, "-")
	maker := applianceMakers[brand]
	if maker == "" {
		return Appliance{}, false
	}
	vendor = strings.TrimSpace(vendor)
	a := Appliance{Maker: maker}
	if brand == "miele" {
		if parts := mieleAddress.FindStringSubmatch(rest); parts != nil {
			a.MatchedMAC = matchesAdapter(mac, parts[1]+parts[2], true)
			return a, a.MatchedMAC || mieleVendor.MatchString(vendor)
		}
	} else if parts := homeModel.FindStringSubmatch(rest); parts != nil {
		if !ValidReportedModel(parts[1]) {
			return a, false
		}
		a.Model = strings.ToUpper(parts[1])
		a.MatchedMAC = matchesAdapter(mac, parts[2], false)
		return a, a.MatchedMAC || bshVendor.MatchString(vendor)
	} else if parts := homeType.FindStringSubmatch(rest); len(parts) == 2 && len(parts[1]) <= 32 {
		a.Type = strings.ToUpper(parts[1][:1]) + strings.ReplaceAll(parts[1][1:], "-", " ")
		return a, bshVendor.MatchString(vendor)
	}
	if strings.Contains(rest, "-") {
		return Appliance{}, false
	}
	return a, false
}

// Miele names use both the original OUI and the EUI-64 form that inverts
// the universal/local bit. Other brands must match all six bytes exactly.
func matchesAdapter(mac, encoded string, eui bool) bool {
	const localBit = 0x02
	adapter, err := net.ParseMAC(mac)
	if err != nil {
		return false
	}
	name, err := hex.DecodeString(encoded)
	if err != nil || len(name) == 0 {
		return false
	}
	if eui && !slices.Equal(name, []byte(adapter)) {
		name[0] ^= localBit
	}
	return slices.Equal(name, []byte(adapter))
}
