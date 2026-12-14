package devicetype

import (
	"regexp"
	"strconv"
	"strings"
)

// Threshold is the minimum score the best type needs; below it the host is
// classified Unknown. One strong signal (a printer-only port, a camera
// vendor) reaches it alone; weak signals (Linux, SSH) need corroboration.
const Threshold = 40

// maxConfidence caps the reported confidence.
const maxConfidence = 100

// bannerWeightPercent scales text rules matched in service banners, which
// are noisier than OS fingerprints and SNMP sysDescr (a reverse proxy can
// echo another product's name).
const bannerWeightPercent = 80

const percent = 100

// Port is an open port observed on a host.
type Port struct {
	Number   int
	Protocol string // "tcp" or "udp"
	// Category is the port_definitions.category for the port, if any.
	Category string
}

// Signals is everything the classifier knows about one host. Every field is
// optional; missing data simply scores nothing.
type Signals struct {
	OpenPorts []Port
	// Vendor is the MAC OUI vendor name.
	Vendor string
	// OSFamily and OSName come from nmap OS detection.
	OSFamily string
	OSName   string
	// SNMPSysDescr and SNMPSysObjectID come from SNMP enrichment.
	SNMPSysDescr    string
	SNMPSysObjectID string
	// MDNSServices lists DNS-SD service types the host advertises, e.g.
	// "_ipp._tcp" or "_googlecast._tcp.local.".
	MDNSServices []string
	// Hostnames holds every name known for the host: DNS, mDNS, SNMP
	// sysName and the user's custom name.
	Hostnames []string
	// Banners holds service banner text (raw banner, service and version).
	Banners []string
}

// Result is the outcome of Classify.
type Result struct {
	Type Type
	// Confidence is the winning score, capped at 100. Zero for Unknown.
	Confidence int
	// Scores holds the raw score of every type that scored, for tests and
	// debugging.
	Scores map[Type]int
}

type compiledKeywordRule struct {
	re  *regexp.Regexp
	add weights
}

type compiledHostnameRule struct {
	re  *regexp.Regexp
	add weights
}

var (
	compiledVendorRules   = compileKeywordRules(vendorRules)
	compiledTextRules     = compileKeywordRules(textRules)
	compiledHostnameRules = compileHostnameRules(hostnameRules)
)

func compileKeywordRules(rules []keywordRule) []compiledKeywordRule {
	out := make([]compiledKeywordRule, 0, len(rules))
	for _, r := range rules {
		quoted := make([]string, len(r.keywords))
		for i, k := range r.keywords {
			quoted[i] = regexp.QuoteMeta(k)
		}
		re := regexp.MustCompile(`(?i)(?:^|\W)(?:` + strings.Join(quoted, "|") + `)(?:\W|$)`)
		out = append(out, compiledKeywordRule{re: re, add: r.add})
	}
	return out
}

func compileHostnameRules(rules []hostnameRule) []compiledHostnameRule {
	out := make([]compiledHostnameRule, 0, len(rules))
	for _, r := range rules {
		out = append(out, compiledHostnameRule{re: regexp.MustCompile(`(?i)` + r.pattern), add: r.add})
	}
	return out
}

// scores accumulates points per type.
type scores map[Type]int

func (s scores) add(w weights, pct int) {
	for t, pts := range w {
		s[t] += pts * pct / percent
	}
}

// Classify infers a device type from s. It is pure: the same signals always
// give the same result.
func Classify(s Signals) Result {
	sc := scores{}
	scoreVendor(sc, s.Vendor)
	scoreOS(sc, s.OSFamily, s.OSName)
	scoreText(sc, s.SNMPSysDescr, percent)
	scoreText(sc, strings.Join(s.Banners, "\n"), bannerWeightPercent)
	scoreSysObjectID(sc, s.SNMPSysObjectID)
	scorePorts(sc, s.OpenPorts)
	scoreMDNS(sc, s.MDNSServices)
	scoreHostnames(sc, s.Hostnames)
	return pick(sc)
}

func scoreVendor(sc scores, vendor string) {
	if vendor == "" {
		return
	}
	for _, r := range compiledVendorRules {
		if r.re.MatchString(vendor) {
			sc.add(r.add, percent)
		}
	}
}

func scoreOS(sc scores, family, name string) {
	scoreText(sc, strings.TrimSpace(family+" "+name), percent)
	fam := strings.ToLower(strings.TrimSpace(family))
	if fam == "ios" && strings.Contains(strings.ToLower(name), "cisco") {
		return // Cisco IOS, not Apple iOS; textRules already scored "cisco ios".
	}
	if w, ok := osFamilyRules[fam]; ok {
		sc.add(w, percent)
	}
}

// scoreText applies every text rule that matches text once, scaled by pct.
func scoreText(sc scores, text string, pct int) {
	if strings.TrimSpace(text) == "" {
		return
	}
	for _, r := range compiledTextRules {
		if r.re.MatchString(text) {
			sc.add(r.add, pct)
		}
	}
}

func scoreSysObjectID(sc scores, oid string) {
	oid = strings.TrimPrefix(strings.TrimSpace(oid), ".")
	if oid == "" {
		return
	}
	var best *oidRule
	for i := range oidRules {
		r := &oidRules[i]
		if oid != r.prefix && !strings.HasPrefix(oid, r.prefix+".") {
			continue
		}
		if best == nil || len(r.prefix) > len(best.prefix) {
			best = r
		}
	}
	if best != nil {
		sc.add(best.add, percent)
	}
}

func scorePorts(sc scores, ports []Port) {
	seenPort := make(map[string]bool, len(ports))
	seenCategory := make(map[string]bool)
	for _, p := range ports {
		key := strconv.Itoa(p.Number) + "/" + strings.ToLower(p.Protocol)
		if !seenPort[key] {
			seenPort[key] = true
			if w, ok := portRules[key]; ok {
				sc.add(w, percent)
			}
		}
		cat := normaliseCategory(p.Category)
		if cat == "" || seenCategory[cat] {
			continue
		}
		seenCategory[cat] = true
		if w, ok := categoryRules[cat]; ok {
			sc.add(w, percent)
		}
	}
}

func normaliseCategory(c string) string {
	c = strings.ToLower(strings.TrimSpace(c))
	return strings.NewReplacer("-", "_", " ", "_").Replace(c)
}

// normaliseService turns "_IPP._tcp.local." into "_ipp._tcp".
func normaliseService(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimSuffix(s, ".")
	return strings.TrimSuffix(s, ".local")
}

func scoreMDNS(sc scores, services []string) {
	seen := make(map[string]bool, len(services))
	for _, svc := range services {
		key := normaliseService(svc)
		if seen[key] {
			continue
		}
		seen[key] = true
		if w, ok := mdnsRules[key]; ok {
			sc.add(w, percent)
		}
	}
}

// scoreHostnames applies each hostname rule at most once, however many of
// the host's names match it. Rules see only the host label of a DNS name, so
// the domain does not count: every host behind a Fritz!Box resolves to
// <name>.fritz.box, and that suffix says nothing about the host itself.
func scoreHostnames(sc scores, names []string) {
	labels := make([]string, 0, len(names))
	for _, n := range names {
		if l := hostLabel(n); l != "" {
			labels = append(labels, l)
		}
	}
	for _, r := range compiledHostnameRules {
		for _, n := range labels {
			if r.re.MatchString(n) {
				sc.add(r.add, percent)
				break
			}
		}
	}
}

// hostLabel returns the first label of a DNS name ("laptop" for
// "laptop.fritz.box"). Free-text names (with spaces, such as a custom name
// "Living room TV") are returned whole.
func hostLabel(name string) string {
	name = strings.TrimSpace(name)
	if strings.ContainsAny(name, " \t") {
		return name
	}
	label, _, _ := strings.Cut(name, ".")
	return label
}

// pick returns the highest-scoring type, breaking ties by the order of all.
// Below Threshold the result is Unknown with zero confidence.
func pick(sc scores) Result {
	best, bestScore := Unknown, 0
	for _, t := range all {
		if sc[t] > bestScore {
			best, bestScore = t, sc[t]
		}
	}
	res := Result{Type: Unknown, Scores: map[Type]int(sc)}
	if bestScore < Threshold {
		return res
	}
	res.Type = best
	res.Confidence = min(bestScore, maxConfidence)
	return res
}
