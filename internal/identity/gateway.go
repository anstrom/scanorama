package identity

import (
	"encoding/hex"
	"net"
	"regexp"
	"slices"
	"strings"
)

var (
	pulseName   = regexp.MustCompile(`^pulse[0-9a-f]{10}(?:[0-9a-f]{2})?$`)
	overkizName = regexp.MustCompile(`^gateway-\d{4}-\d{4}-\d{4}$`)
)

// GatewayName checks a dated mDNS or reverse DNS name against current
// evidence. Only the product ID and whether the adapter maker confirms it
// leave this check. The gateway PIN and meter address are never models.
func (r *DeviceRecognition) GatewayName(name, vendor, mac string, issuers []string) (string, bool) {
	label, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(name)), ".")
	vendor = strings.ToLower(strings.TrimSpace(vendor))
	product := func(id string) string { return r.HardwareID(ModelMatch{DeviceID: id}) }
	switch {
	// Issue #2230 and https://www.plejd.com/en-is/products/gwy-01
	case label == "plejd-gateway":
		id := product("plejd-gateway")
		agrees := vendor == "plejd" || vendor == "plejd ab"
		return id, id != "" && agrees && !r.ambiguous[id] && !r.hasLongerModel(id, label)
	// Issue #2230. Pulse uses the last five bytes or the entire address.
	// An address match does not establish the maker of the meter.
	case pulseName.MatchString(label):
		if strings.HasSuffix(adapterHex(mac), label[len("pulse"):]) {
			return product("tibber-pulse"), false
		}
	// https://github.com/home-assistant/core/blob/dev/homeassistant/components/overkiz/manifest.json
	// Issue #2230 records the full issuer name. Neither clue selects a model.
	case overkizName.MatchString(label):
		if strings.HasPrefix(adapterHex(mac), "f8811a") || slices.ContainsFunc(issuers, func(cn string) bool {
			return strings.EqualFold(strings.TrimSpace(cn), "Overkiz Device Server CA")
		}) {
			return product("overkiz-gateway"), false
		}
	}
	return "", false
}

func adapterHex(mac string) string {
	const macBytes = 6
	addr, err := net.ParseMAC(mac)
	if err != nil || len(addr) != macBytes {
		return ""
	}
	return hex.EncodeToString(addr)
}
