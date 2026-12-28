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

func coverageOf(hosts []*Host) coverage {
	c := coverage{Total: len(hosts)}
	count := func(n *int, missing bool) {
		if missing {
			*n++
		}
	}
	scores := 0
	for _, h := range hosts {
		scores += h.Score
		c.ScoreBands[min(h.Score/25, 3)]++
		open, unidentified := false, false
		for _, p := range h.Ports {
			if p.State == "open" {
				open = true
				unidentified = unidentified || (p.Product == "" && p.Banner == "")
			}
		}
		count(&c.Name, isNameless(h))
		count(&c.OS, h.OSFamily == "")
		count(&c.DeviceType, h.DeviceType == "")
		count(&c.MAC, h.MAC == "")
		count(&c.Ports, len(h.Ports) == 0)
		count(&c.Services, unidentified)
		count(&c.Stale, len(h.Ports) == 0 || h.ScanDaysAgo >= 7)
		count(&c.WithOpenPorts, open)
	}
	if len(hosts) > 0 {
		c.AverageScore = rounded(float64(scores) / float64(len(hosts)))
	}
	return c
}

// A row shows the software of its open ports, a device the operator confirmed,
// and besides those only the two kinds of product below.
var (
	// osProducts maps the OS names that name a product to it.
	osProducts = map[string]string{"Ubuntu": "ubuntu", "Debian": "debian"}
	// issuerSuggestions are the devices a certificate issuer suggests for a
	// host of one device type, until an operator answers.
	issuerSuggestions = []struct{ issuer, deviceType, product string }{
		{"HP Inc.", "printer", "hp-printers"},
		{"WiiM", "tv_media", "wiim"},
	}
)

func productKey(kind, id, model, source string) string {
	return strings.Join([]string{kind, id, model, source}, "/")
}

// expectedProducts are the products a list row of h shows, sorted.
func expectedProducts(h *Host) []string {
	want := []string{}
	rejected := rejectedProduct(h)
	for _, p := range h.Ports {
		if p.State == "open" && p.ProductID != "" && p.ProductID != rejected {
			want = append(want, productKey("software", p.ProductID, "", ""))
		}
	}
	if id := osProducts[h.OSName]; id != "" {
		want = append(want, productKey("os", id, "", ""))
	}
	switch h.Review.Answer {
	case "confirmed":
		want = append(want, productKey("device", h.Review.Product, h.Review.Model, ""))
	case "":
		for _, s := range issuerSuggestions {
			issued := func(c Cert) bool { return c.Issuer == s.issuer }
			if h.DeviceType == s.deviceType && slices.ContainsFunc(h.Certs, issued) {
				want = append(want, productKey("device", s.product, "", "cert_issuer"))
			}
		}
	}
	slices.Sort(want)
	return want
}

// rejectedProduct is the software the operator rejected on h, or empty. No row
// shows it, whatever was decided about the hardware.
func rejectedProduct(h *Host) string {
	for _, p := range h.Ports {
		if p.Number == h.Review.RejectPort && p.State == "open" {
			return p.ProductID
		}
	}
	return ""
}
