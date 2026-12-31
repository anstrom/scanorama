package inventory

// The expectations in this file are worked out from the logical inventory
// alone. They call no production code, so they can disagree with it.

import (
	"bytes"
	"cmp"
	"math"
	"net/netip"
	"slices"
	"strings"

	"github.com/google/uuid"
)

// defaultRankOrder is the documented default order of the automatic name
// sources; swappedRankOrder reverses it.
var (
	defaultRankOrder = []string{"cert", "mdns", "snmp", "dns_zone", "ptr"}
	swappedRankOrder = []string{"ptr", "dns_zone", "snmp", "mdns", "cert"}
)

// displayName is the name h is shown under, or "" when only its address is left.
func displayName(h *Host, order []string) string {
	if h.Custom != "" {
		return h.Custom
	}
	if h.Manual != "" {
		return h.Manual
	}
	for _, source := range order {
		if name := sourceName(h, source); name != "" {
			return name
		}
	}
	return h.Plain
}

func sourceName(h *Host, source string) string {
	switch source {
	case "cert":
		// Certificates are read by port, and the first name wins.
		for _, c := range h.Certs {
			if len(c.DNSNames) > 0 {
				return c.DNSNames[0]
			}
		}
	case "mdns":
		return h.MDNS
	case "snmp":
		return h.SNMP
	case "dns_zone":
		// An address record names the host before an alias does.
		return h.ZoneA
	case "ptr":
		if len(h.PTR) > 0 {
			return slices.Min(h.PTR)
		}
	}
	return ""
}

func compareID(a, b *Host) int {
	x, y := uuid.MustParse(a.ID), uuid.MustParse(b.ID)
	return bytes.Compare(x[:], y[:])
}

// byLastSeen is the default order: last seen first, then by ID.
func byLastSeen(hosts []*Host) []string {
	sorted := slices.Clone(hosts)
	slices.SortFunc(sorted, func(a, b *Host) int {
		return cmp.Or(cmp.Compare(a.SeenMinutesAgo, b.SeenMinutesAgo), compareID(a, b))
	})
	return ids(sorted)
}

// byName is the display name order: by name without regard to case, then by
// address, both in the direction asked, and then by ID. Hosts without a name
// come last in either direction.
func byName(hosts []*Host, order []string, ascending bool) []string {
	type entry struct {
		host *Host
		name string
		ip   netip.Addr
	}
	entries := make([]entry, len(hosts))
	for i, h := range hosts {
		entries[i] = entry{h, strings.ToLower(displayName(h, order)), netip.MustParseAddr(h.IP)}
	}
	direction := -1
	if ascending {
		direction = 1
	}
	slices.SortFunc(entries, func(a, b entry) int {
		if (a.name == "") != (b.name == "") {
			if a.name == "" {
				return 1
			}
			return -1
		}
		return cmp.Or(direction*cmp.Or(strings.Compare(a.name, b.name), a.ip.Compare(b.ip)), compareID(a.host, b.host))
	})
	sorted := make([]*Host, len(entries))
	for i := range entries {
		sorted[i] = entries[i].host
	}
	return ids(sorted)
}

func ids(hosts []*Host) []string {
	out := make([]string, len(hosts))
	for i, h := range hosts {
		out[i] = h.ID
	}
	return out
}

func filtered(hosts []*Host, keep func(*Host) bool) []*Host {
	out := make([]*Host, 0, len(hosts))
	for _, h := range hosts {
		if keep(h) {
			out = append(out, h)
		}
	}
	return out
}

func isUp(h *Host) bool { return h.Status == "up" }

func isNameless(h *Host) bool { return displayName(h, defaultRankOrder) == "" }

func inSelectiveNetwork(h *Host) bool {
	return netip.MustParsePrefix(selectiveNetwork).Contains(netip.MustParseAddr(h.IP))
}

// matches reports whether a search for token finds h: in its address or in any
// stored name it can be found by.
func matches(token string) func(*Host) bool {
	token = strings.ToLower(token)
	return func(h *Host) bool {
		names := []string{h.IP, h.Custom, h.Manual, h.Plain, h.SNMP, h.ZoneA, h.ZoneC, h.MDNS, h.GeneratedPTR}
		names = append(names, h.PTR...)
		for _, c := range h.Certs {
			names = append(names, c.DNSNames...)
		}
		return slices.ContainsFunc(names, func(name string) bool {
			return strings.Contains(strings.ToLower(name), token)
		})
	}
}

// coverage is what GET /hosts/coverage should count.
type coverage struct {
	Total, Name, OS, DeviceType, MAC, Ports, Services, Stale, WithOpenPorts int
	// ScoreBands count the knowledge scores below 25, 50 and 75, and the rest.
	ScoreBands   [4]int
	AverageScore float64
}

// rounded drops the digits in which two ways of averaging may differ.
func rounded(v float64) float64 { return math.Round(v*1e6) / 1e6 }

func openServiceCounts(h *Host) (open, identified int) {
	for _, p := range h.Ports {
		if p.State == "open" {
			open++
			if p.Product != "" || p.Banner != "" {
				identified++
			}
		}
	}
	return open, identified
}

func knowledgeScoreOf(h *Host, open, identified int) int {
	score := 0
	if h.DeviceType != "" {
		score += 25
	}
	switch {
	case h.Review.Answer == "confirmed":
		score += 20
	case h.Vendor != "":
		score += 10
	}
	if h.RegularScan {
		score += 20
	}
	switch {
	case open > 0:
		score += 25 * identified / open
	case h.RegularScan:
		score += 25
	}
	if osApplicability(h) == "embedded" || h.OSFamily != "" {
		score += 10
	}
	return score
}

func coverageOf(hosts []*Host) coverage {
	c := coverage{Total: len(hosts)}
	count := func(n *int, missing bool) {
		if missing {
			*n++
		}
	}
	scores := 0
	for _, h := range hosts {
		open, identified := openServiceCounts(h)
		score := knowledgeScoreOf(h, open, identified)
		scores += score
		c.ScoreBands[min(score/25, 3)]++
		count(&c.Name, isNameless(h))
		count(&c.OS, osApplicability(h) == "general" && h.OSFamily == "")
		count(&c.DeviceType, h.DeviceType == "")
		count(&c.MAC, h.MAC == "")
		count(&c.Ports, len(h.Ports) == 0 && !h.RegularScan)
		count(&c.Services, identified < open)
		count(&c.Stale, len(h.Ports) == 0 && !h.RegularScan || h.ScanDaysAgo >= 7)
		count(&c.WithOpenPorts, open > 0)
	}
	if len(hosts) > 0 {
		c.AverageScore = rounded(float64(scores) / float64(len(hosts)))
	}
	return c
}

// Keep the benchmark's logical inventory stable across catalog changes.
func modelID(h *Host) string {
	switch h.Review.Model {
	case "USW-Flex":
		return "ubiquiti-usw-flex"
	case "Dione":
		return "devialet-dione"
	}
	return h.Review.Product
}

// A certificate can suggest hardware even alongside a different selection.
// A decline hides it, and a hint for the selected product is redundant.
func suggestedHardware(h *Host) string {
	if h.Review.Answer == "none" || h.Review.Answer == "unknown" {
		return ""
	}
	for _, cert := range h.Certs {
		switch {
		case h.DeviceType == "printer" && cert.Issuer == "HP Inc." && modelID(h) != "hp-printers":
			return "hp-printers"
		case h.DeviceType == "tv_media" && cert.Issuer == "WiiM":
			return "wiim"
		}
	}
	return ""
}

// Every confirmed model in the generated inventory is embedded.
func osApplicability(h *Host) string {
	if h.Review.Answer == "confirmed" {
		return "embedded"
	}
	switch h.DeviceType {
	case "server", "workstation", "phone":
		return "general"
	case "":
		return "undetermined"
	default:
		return "embedded"
	}
}

// Other fingerprints supply at most a family.
func osProduct(name string) string {
	switch name {
	case "Ubuntu":
		return "ubuntu"
	case "Debian":
		return "debian"
	}
	return ""
}

// rejectedProduct is the software the operator rejected on h, or empty. It remains
// in the rejection list of its endpoint, outside the accepted inventory.
func rejectedProduct(h *Host) string {
	for _, p := range h.Ports {
		if p.Number == h.Review.RejectPort && p.State == "open" {
			return p.ProductID
		}
	}
	return ""
}
