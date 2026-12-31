// Package inventory benchmarks host sorting, the missing-name filter and
// coverage on a synthetic inventory (#2100). See README.md.
//
// This file defines the inventory. It knows nothing of the database schema:
// writer_test.go stores it, so a build with another schema replaces only that
// file. Changing anything here changes the digest and ends comparability.
package inventory

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// seed gives the inventory of the recorded baseline.
const seed = 2100

// Host is one logical host. Ages are relative to the time of writing, so that
// evidence is current whenever the inventory is built.
type Host struct {
	Index int    `json:"index"`
	ID    string `json:"id"`
	IP    string `json:"ip"`
	// Status is up or down.
	Status string `json:"status"`
	// SeenMinutesAgo is when the host was last seen. Many hosts share a value.
	SeenMinutesAgo int    `json:"seen_minutes_ago"`
	RegularScan    bool   `json:"regular_scan,omitempty"`
	MAC            string `json:"mac,omitempty"`
	Vendor         string `json:"vendor,omitempty"`
	DeviceType     string `json:"device_type,omitempty"`
	OSFamily       string `json:"os_family,omitempty"`
	OSName         string `json:"os_name,omitempty"`

	// The names a host can be shown under.
	Custom string   `json:"custom,omitempty"`
	Manual string   `json:"manual,omitempty"` // hostname a user typed
	Plain  string   `json:"plain,omitempty"`  // hostname without a recorded source
	MDNS   string   `json:"mdns,omitempty"`   // without .local
	SNMP   string   `json:"snmp,omitempty"`
	PTR    []string `json:"ptr,omitempty"`
	ZoneA  string   `json:"zone_a,omitempty"`
	ZoneC  string   `json:"zone_cname,omitempty"`

	// Names that are stored but never shown.
	BareMDNS     string `json:"bare_mdns,omitempty"`     // no .local
	BinarySNMP   string `json:"binary_snmp,omitempty"`   // not printable ASCII
	GeneratedPTR string `json:"generated_ptr,omitempty"` // names the address

	Certs []Cert `json:"certs,omitempty"`
	// Ports is empty for a host never port-scanned.
	Ports       []Port        `json:"ports,omitempty"`
	ScanDaysAgo int           `json:"scan_days_ago,omitempty"`
	Services    []MDNSService `json:"mdns_services,omitempty"`
	Review      Review        `json:"review"`
}

// Cert is a certificate a host serves. DNSNames are the names DNS resolves to
// the host, which alone can name it.
type Cert struct {
	Port     int      `json:"port"`
	Issuer   string   `json:"issuer"`
	Subject  string   `json:"subject"`
	SANs     []string `json:"sans"`
	DNSNames []string `json:"dns_names,omitempty"`
}

// Port is a scanned port. State is its latest state.
type Port struct {
	Number int    `json:"number"`
	State  string `json:"state"`
	// Product is the service version detection found, with its catalog ID.
	Product   string `json:"product,omitempty"`
	ProductID string `json:"product_id,omitempty"`
	Version   string `json:"version,omitempty"`
	// Banner is a service name a banner gave.
	Banner string `json:"banner,omitempty"`
	// Before is the state an earlier scan found, when the port was scanned twice.
	Before string `json:"before,omitempty"`
}

// MDNSService is one DNS-SD advertisement.
type MDNSService struct {
	Type  string `json:"type"`
	Port  int    `json:"port"`
	Model string `json:"model,omitempty"`
}

// Review is what an operator decided about a host.
type Review struct {
	// Answer is empty, confirmed, none or unknown.
	Answer  string `json:"answer,omitempty"`
	Product string `json:"product,omitempty"`
	Model   string `json:"model,omitempty"`
	// RejectPort is the port whose product the operator rejected, 0 for none.
	RejectPort int `json:"reject_port,omitempty"`
}

type service struct {
	name, id, version string
	port              int
}

var serviceProducts = []service{
	{"nginx", "nginx", "1.26.2", 80},
	{"OpenSSH", "openbsd-openssh", "9.7", 22},
	{"Apache httpd", "apache-http-server", "2.4.62", 8080},
	{"GitLab", "gitlab", "17.8.2", 443},
	{"PostgreSQL", "postgresql", "17.2", 5432},
	{"Redis", "redis", "7.4.1", 6379},
}

var (
	deviceTypes = []string{"server", "workstation", "printer", "router", "nas", "tv_media", "phone", "iot"}
	vendors     = []string{"Ubiquiti", "HP", "Dell", "Apple", "Synology", "Intel", "Raspberry Pi"}
	// sharedNames are names many hosts have, in differing case, so that the
	// address and the ID have to order them.
	sharedNames = []string{"printer", "Printer", "iPhone", "iphone", "living-room", "ESP-device"}
	stems       = []string{"atlas", "Beacon", "cobalt", "delta", "Ember", "falcon", "granite", "Harbor"}
)

// selectiveToken is in the names of about one host in a hundred.
const selectiveToken = "zeta"

// selectiveNetwork holds about one host in sixty-four.
const selectiveNetwork = "10.64.0.0/14"

// Scan jobs are part of the inventory's shape, as the host list gets slower
// with more of them. One job covers the latest results of those hosts in a
// block of hostsPerJob consecutive indexes that were scanned the same number of
// days ago. Their earlier results, from rescanEarlier before, share a second
// job.
const (
	day           = 24 * time.Hour
	hostsPerJob   = 500
	rescanEarlier = 2 * day
)

// generate returns the first n hosts of the inventory. Host i depends only on
// the seed and i.
func generate(n int) []*Host {
	hosts := make([]*Host, n)
	for i := range hosts {
		hosts[i] = generateHost(i)
	}
	return hosts
}

func generateHost(i int) *Host {
	r := rand.New(rand.NewPCG(seed, uint64(i)))
	chance := func(percent int) bool { return r.IntN(100) < percent }
	// Multiplying by an odd number permutes the 24-bit host part, so address
	// order differs from insertion order and no two hosts share an address.
	part := (uint32(i)*2654435761 + 12345) & 0xffffff
	h := &Host{
		Index:  i,
		ID:     uuid.NewSHA1(uuid.NameSpaceOID, fmt.Appendf(nil, "scanorama-2100/%d/%d", seed, i)).String(),
		IP:     fmt.Sprintf("10.%d.%d.%d", part>>16, (part>>8)&0xff, part&0xff),
		Status: "up", SeenMinutesAgo: 5 + r.IntN(500), RegularScan: i%3 == 0,
	}
	// Keep the original draws for the fields after the removed stored score.
	_ = r.IntN(101)
	if chance(15) {
		h.Status = "down"
	}
	if chance(70) {
		h.MAC = fmt.Sprintf("02:00:%02x:%02x:%02x:%02x", byte(i>>24), byte(i>>16), byte(i>>8), byte(i))
	}
	if chance(60) {
		h.Vendor = vendors[r.IntN(len(vendors))]
	}
	if chance(65) {
		h.DeviceType = deviceTypes[r.IntN(len(deviceTypes))]
	}
	if chance(55) {
		setOS(h, r.IntN(4))
	}
	if chance(78) {
		setNames(h, r, chance)
	} else {
		setUnusableNames(h, r.IntN(5))
	}
	setPorts(h, r, chance)
	setCerts(h, r, chance)
	setServices(h, r, chance)
	setReview(h, r)
	return h
}

func setOS(h *Host, choice int) {
	switch choice {
	case 0:
		h.OSFamily, h.OSName = "Linux", "Ubuntu"
	case 1:
		h.OSFamily, h.OSName = "Linux", "Debian"
	case 2:
		h.OSFamily, h.OSName = "Linux", "Linux 5.15"
	default:
		h.OSFamily, h.OSName = "Windows", "Microsoft Windows 11"
	}
}

// setNames gives a host one or more usable names.
func setNames(h *Host, r *rand.Rand, chance func(int) bool) {
	base := fmt.Sprintf("%s-%06d", stems[r.IntN(len(stems))], r.IntN(1_000_000))
	if h.Index%100 == 17 {
		base = selectiveToken + "-" + base
	}
	name := func(kind string) string {
		if chance(6) {
			return sharedNames[r.IntN(len(sharedNames))]
		}
		return base + "-" + kind
	}
	for h.Custom == "" && h.Manual == "" && h.Plain == "" && h.MDNS == "" && h.SNMP == "" &&
		len(h.PTR) == 0 && h.ZoneA == "" {
		if chance(5) {
			h.Custom = name("custom")
		}
		switch {
		case chance(6):
			h.Manual = name("manual")
		case chance(8):
			h.Plain = name("plain")
		}
		if chance(25) {
			h.MDNS = name("mdns")
		}
		if chance(12) {
			h.SNMP = name("snmp")
		}
		if chance(50) {
			h.PTR = []string{name("ptr") + ".lab.example.test"}
			if chance(10) {
				// Sorts after the first name under any collation.
				h.PTR = append(h.PTR, h.PTR[0]+".alt")
			}
		}
		if chance(12) {
			h.ZoneA = name("zone") + ".zone.example.test"
			if chance(20) {
				h.ZoneC = "svc-" + base + ".zone.example.test"
			}
		}
	}
}

func setUnusableNames(h *Host, choice int) {
	switch choice {
	case 0:
		h.BareMDNS = fmt.Sprintf("bare-%06d", h.Index)
	case 1:
		h.BinarySNMP = fmt.Sprintf("bin\u00e9-%06d", h.Index)
	case 2:
		h.GeneratedPTR = fmt.Sprintf("ip-%06d.isp.example.test", h.Index)
	}
	// The rest have no name at all.
}

func setPorts(h *Host, r *rand.Rand, chance func(int) bool) {
	if !chance(60) {
		return
	}
	// Half the scans are recent; the rest are older than the 7-day preset.
	h.ScanDaysAgo = 1 + r.IntN(4)
	if chance(50) {
		h.ScanDaysAgo = 9 + r.IntN(12)
	}
	rescanned := chance(30)
	used := map[int]bool{}
	for range 1 + r.IntN(5) {
		p := Port{Number: 1024 + r.IntN(200), State: "open"}
		if chance(55) {
			s := serviceProducts[r.IntN(len(serviceProducts))]
			p.Number = s.port
			if chance(75) {
				p.Product, p.ProductID, p.Version = s.name, s.id, s.version
			}
		}
		if used[p.Number] {
			continue
		}
		used[p.Number] = true
		if chance(15) {
			p.State = []string{"closed", "filtered"}[r.IntN(2)]
			p.Product, p.ProductID, p.Version = "", "", ""
		}
		if p.State == "open" && p.Product == "" && chance(30) {
			p.Banner = "http"
		}
		if rescanned {
			p.Before = []string{"open", "open", "closed"}[r.IntN(3)]
		}
		h.Ports = append(h.Ports, p)
	}
}

func setCerts(h *Host, r *rand.Rand, chance func(int) bool) {
	if !chance(15) {
		return
	}
	issuers := []string{"Example Test CA", "HP Inc.", "WiiM", "Example Device CA"}
	for i := range 1 + r.IntN(2) {
		host := fmt.Sprintf("tls%d-%06d.example.test", i, h.Index)
		if h.Index%100 == 17 {
			host = selectiveToken + "-" + host
		}
		c := Cert{Port: 8443 + i, Issuer: issuers[r.IntN(len(issuers))], Subject: host, SANs: []string{host}}
		// A host left without a name keeps only unverified certificate names.
		if h.BareMDNS == "" && h.BinarySNMP == "" && h.GeneratedPTR == "" && named(h) && chance(60) {
			c.DNSNames = []string{host}
		}
		h.Certs = append(h.Certs, c)
	}
}

func setServices(h *Host, r *rand.Rand, chance func(int) bool) {
	if h.MAC == "" || !chance(12) {
		return
	}
	models := []string{"Mac14,3", "AppleTV14,1", ""}
	h.Services = []MDNSService{{Type: "_device-info._tcp", Port: 9, Model: models[r.IntN(len(models))]}}
	if chance(50) {
		h.Services = append(h.Services, MDNSService{Type: "_http._tcp", Port: 80})
	}
}

func setReview(h *Host, r *rand.Rand) {
	var productPorts []int
	for _, p := range h.Ports {
		if p.State == "open" && p.ProductID != "" {
			productPorts = append(productPorts, p.Number)
		}
	}
	devices := []struct{ product, model string }{
		{"devialet", "Dione"}, {"ubiquiti", "USW-Flex"}, {"hp-printers", ""}, {"ubiquiti", ""},
	}
	switch roll := r.IntN(100); {
	case roll < 6:
		d := devices[r.IntN(len(devices))]
		h.Review = Review{Answer: "confirmed", Product: d.product, Model: d.model}
	case roll < 7:
		h.Review.Answer = "none"
	case roll < 8:
		h.Review.Answer = "unknown"
	}
	if len(productPorts) > 0 && r.IntN(100) < 4 {
		h.Review.RejectPort = productPorts[r.IntN(len(productPorts))]
	}
}

// named reports whether any name outside certificates can show the host.
func named(h *Host) bool {
	return h.Custom != "" || h.Manual != "" || h.Plain != "" || h.MDNS != "" || h.SNMP != "" ||
		len(h.PTR) > 0 || h.ZoneA != ""
}

// digest identifies a logical inventory independently of how it is stored.
func digest(hosts []*Host) string {
	sum := sha256.New()
	encoder := json.NewEncoder(sum)
	for _, h := range hosts {
		if err := encoder.Encode(h); err != nil {
			panic(err) // a struct of strings, numbers and slices always encodes
		}
	}
	return hex.EncodeToString(sum.Sum(nil))
}

// workloadDigest also covers how the hosts are grouped into scan jobs, which
// their own digest does not.
func workloadDigest(hosts []*Host) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s hosts_per_job=%d rescan_earlier=%s",
		digest(hosts), hostsPerJob, rescanEarlier))
	return hex.EncodeToString(sum[:])
}

// The pinned digests are what lets a later build show it measured the same data.
func TestInventoryDigest(t *testing.T) {
	hosts := generate(1000)
	assert.Equal(t, "5f09b930f59ecddaaabfebfc248b1f7cb0343f13e2dc9f83ee690c2fc4bf03cf", digest(hosts))
	assert.Equal(t, "b15f6713a5b0eb3f16f25dbc67853e1db104cb1ade812ec068f19265b6a270cd", workloadDigest(hosts))
	assert.Equal(t, digest(hosts[:100]), digest(generate(100)), "a smaller size is a prefix")

	var unnamed, shared, products, reviews, certs, services int
	addresses := map[string]bool{}
	for _, h := range hosts {
		addresses[h.IP] = true
		name := displayName(h, defaultRankOrder)
		if name == "" {
			unnamed++
		}
		for _, s := range sharedNames {
			if name == s {
				shared++
			}
		}
		for _, p := range h.Ports {
			if p.ProductID != "" {
				products++
				break
			}
		}
		if h.Review.Answer != "" || h.Review.RejectPort != 0 {
			reviews++
		}
		certs += len(h.Certs)
		services += len(h.Services)
	}
	require.Len(t, addresses, len(hosts), "addresses are unique")
	assert.Positive(t, unnamed)
	assert.Positive(t, shared)
	assert.Positive(t, products)
	assert.Positive(t, reviews)
	assert.Positive(t, certs)
	assert.Positive(t, services)
}
