package devicetype

import (
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/anstrom/scanorama/internal/oui"
	"github.com/anstrom/scanorama/internal/productrules"
	"github.com/anstrom/scanorama/internal/structured"
)

// Threshold is the minimum score the best type needs; below it the host is
// classified Unknown. One strong signal (a printer-only port, a camera
// vendor) reaches it alone; weak signals (Linux, SSH) need corroboration.
const Threshold = productrules.Threshold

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
	// Service is the service name the scan or banner enrichment recorded
	// for the port; empty (or "unknown") when nothing identified it.
	Service string
}

// Signals is everything the classifier knows about one host. Every field is
// optional; missing data simply scores nothing.
type Signals struct {
	// Form is fixed by the resolver before the final OS is known.
	Form           *HardwareResult
	KubernetesRole string
	OpenPorts      []Port
	// Vendor is the MAC OUI vendor name.
	Vendor                     string
	MAC, HardwareOverride      string
	HardwareHostname, MDNSName string
	HardwareReverseNames       []string
	VIP, Vacated               bool
	// OSFamily, OSName, OSAccuracy and OSDeviceClass come from nmap OS
	// detection: the normalized family, the best match's name, its accuracy
	// (0-100; 0 when unknown) and the osclass type ("router", "printer",
	// "general purpose", ...). An OS match is a guess unless its accuracy is
	// 100 and the host had an open and a closed TCP port; see osWeight.
	OSFamily string
	OSName   string
	// OSMatches holds the names of nmap's best matches if several are equally
	// good. OSName then joins them, although at most one of them is right.
	OSMatches     []string
	OSAccuracy    int
	OSDeviceClass string
	// OSPortEvidence records whether nmap had an open and a closed TCP port
	// when it fingerprinted the OS, as the scanner stored it. Hosts scanned
	// before it was recorded have OSPortsNotRecorded.
	OSPortEvidence OSPortEvidence
	// OSManual reports that a user set the OS family and name. A manual
	// OS counts as reliable: it scores like an exact match with port
	// evidence, whatever OSAccuracy and OSPortEvidence say.
	OSManual bool
	// OSReported identifies an accepted report independent of an nmap
	// fingerprint. Its weight does not depend on port evidence.
	OSReported bool
	// HasClosedPort reports whether a TCP port's latest stored state is
	// closed. Used only when OSPortEvidence is not recorded: closed ports
	// folded into nmap's <extraports> are never stored, so its absence
	// proves nothing.
	HasClosedPort bool
	// ClosedPorts lists the ports whose latest stored state is closed: a
	// port that was probed and found shut, unlike a port never probed.
	ClosedPorts []Port
	// SNMPSysDescr and SNMPSysObjectID come from SNMP enrichment.
	SNMPSysDescr    string
	SNMPSysObjectID string
	// MDNSModel is the hardware identifier from a DNS-SD TXT record.
	MDNSModel string
	// MDNSServices lists DNS-SD service types the host advertises, e.g.
	// "_ipp._tcp" or "_googlecast._tcp.local.".
	MDNSServices []string
	// Hostnames holds every name known for the host: DNS, mDNS, SNMP
	// sysName and the user's custom name.
	Hostnames []string
	// Banners holds service banner text (raw banner, service and version).
	Banners []string
	// HTTPTitles holds the page titles of the host's web servers.
	HTTPTitles []string
	// CertIssuers holds issuer common names of current TLS certificates on non-VIP addresses.
	CertIssuers []string
	// Structured holds current, validated replies, one observation per entry.
	Structured []structured.Reply
}

// Result is the outcome of Classify.
type Result struct {
	Type Type
	// Confidence is the winning score, capped at 100. Zero for Unknown.
	Confidence int
	// Scores holds the raw score of every type that scored, for tests and
	// debugging.
	Scores map[Type]int
	// Evidence lists the signals that added points to Type, most points
	// first. Empty for Unknown. Always non-nil.
	Evidence []Evidence
}

// EvidenceSource names the kind of signal an Evidence entry came from.
type EvidenceSource string

// Evidence sources.
const (
	EvidenceOSGuess        EvidenceSource = "os_guess"
	EvidenceOSReport       EvidenceSource = "os_report"
	EvidenceOSManual       EvidenceSource = "os_manual"
	EvidenceVendor         EvidenceSource = "vendor"
	EvidenceHardwareManual EvidenceSource = "hardware_manual"
	EvidenceMACPrefix      EvidenceSource = "mac_prefix"
	EvidenceHostname       EvidenceSource = "hostname"
	EvidencePort           EvidenceSource = "port"
	EvidencePortCategory   EvidenceSource = "port_category"
	// EvidenceClosedPort is a port that was probed and found closed.
	EvidenceClosedPort EvidenceSource = "closed_port"
	EvidenceMDNS       EvidenceSource = "mdns"
	EvidenceMDNSModel  EvidenceSource = "mdns_model"
	EvidenceBanner     EvidenceSource = "banner"
	EvidenceSNMPDescr  EvidenceSource = "snmp_sysdescr"
	EvidenceSNMPOID    EvidenceSource = "snmp_sysobjectid"
	EvidenceStructured EvidenceSource = "structured"
	EvidenceNamePort   EvidenceSource = "name_port"
	EvidenceHTTPTitle  EvidenceSource = "http_title"
	EvidenceCertIssuer EvidenceSource = "cert_issuer"
	EvidenceOpenWrt    EvidenceSource = "openwrt"
	// EvidenceManualReason is not a classifier signal: it holds the reason
	// given with a manual device type, the only evidence a manual type keeps.
	EvidenceManualReason EvidenceSource = "manual_reason"
)

// Evidence is one signal that contributed to a classification.
type Evidence struct {
	Source EvidenceSource `json:"source"`
	// Detail is the matched value: the OS match name, a hostname, a port
	// ("8291/tcp"), a vendor or the keyword found in a banner.
	Detail string `json:"detail"`
	// Points is what the signal added to the winning type's score.
	Points int `json:"points"`
}

type compiledRule struct {
	re               *regexp.Regexp
	exclude          *regexp.Regexp
	includesText     []string
	includesHostname []string
	add              weights
	hardware         string
}

var (
	compiledVendorRules   = compileKeywordRules(rules.Vendor)
	compiledTextRules     = compileKeywordRules(rules.Text)
	compiledModelRules    = compilePatternRules(rules.MDNSModel)
	compiledHostnameRules = compilePatternRules(rules.Hostname)
	compiledTitleRules    = compileKeywordRules(rules.Title)
)

func compileKeywordRules(rules []productrules.KeywordRule) []compiledRule {
	out := make([]compiledRule, 0, len(rules))
	for _, r := range rules {
		row := compiledRule{re: keywordPattern(r.Keywords), add: r.Add, hardware: r.Hardware}
		row.includesText = r.IncludesText
		row.includesHostname = r.IncludesHostname
		if len(r.Exclude) > 0 {
			row.exclude = keywordPattern(r.Exclude)
		}
		out = append(out, row)
	}
	return out
}

func keywordPattern(keywords []string) *regexp.Regexp {
	quoted := make([]string, len(keywords))
	for i, k := range keywords {
		quoted[i] = regexp.QuoteMeta(k)
	}
	return regexp.MustCompile(`(?i)(?:^|\W)(` + strings.Join(quoted, "|") + `)(?:\W|$)`)
}

func (r compiledRule) matchesVendor(vendor string) bool {
	return r.re.MatchString(vendor) && (r.exclude == nil || !r.exclude.MatchString(vendor))
}

func compilePatternRules(rules []productrules.PatternRule) []compiledRule {
	out := make([]compiledRule, 0, len(rules))
	for _, r := range rules {
		out = append(out, compiledRule{re: regexp.MustCompile(`(?i)` + r.Pattern), add: r.Add, hardware: r.Hardware})
	}
	return out
}

// scores accumulates points per type.
type scores map[Type]int

// tally accumulates points per type and remembers which signal added them,
// so the winning type can be explained.
type tally struct {
	scores    scores
	evidence  map[Type][]Evidence
	component *componentHint
}

func newTally() *tally {
	return &tally{scores: scores{}, evidence: map[Type][]Evidence{}}
}

// add scores w scaled by pct and records it as evidence from src/detail.
func (t *tally) add(src EvidenceSource, detail string, w weights, pct int) {
	for typ, pts := range w {
		t.addPoints(src, detail, typ, pts*pct/percent)
	}
}

func (t *tally) addPoints(src EvidenceSource, detail string, typ Type, pts int) {
	if pts <= 0 {
		return
	}
	t.scores[typ] += pts
	for i, e := range t.evidence[typ] {
		if e.Source == src && e.Detail == detail {
			t.evidence[typ][i].Points += pts
			return
		}
	}
	t.evidence[typ] = append(t.evidence[typ], Evidence{Source: src, Detail: detail, Points: pts})
}

// Classify infers a device type from s. It is pure: the same signals always
// give the same result.
func Classify(s Signals) Result {
	return classify(s, rules.Structured)
}

func classify(s Signals, rows []productrules.StructuredRule) Result {
	if s.KubernetesRole == string(ClusterAddress) || s.KubernetesRole == string(ServiceAddress) {
		return kubernetesType(s.KubernetesRole)
	}
	node := s.KubernetesRole == "control_plane" || s.KubernetesRole == "worker"
	result := classifyDevice(s, rows, node)
	if node && (result.Type == Unknown || result.Type == VirtualMachine || result.Type == Server) {
		return kubernetesType(s.KubernetesRole)
	}
	return result
}

func classifyDevice(s Signals, rows []productrules.StructuredRule, node bool) Result {
	t := newTally()
	openWrt := hasOpenWrtEvidence(s)
	guest := scoreVendor(t, s.Vendor)
	scoreCertIssuers(t, s.CertIssuers)
	scoreOS(t, s, openWrt)
	scoreText(t, EvidenceSNMPDescr, s.SNMPSysDescr, percent)
	matched := scoreStructured(t, s.Structured, rows)
	scoreBannersAndTitles(t, s.Banners, s.HTTPTitles, openWrt, matched)
	if c := t.component; c != nil && c.matched {
		t.addPoints(EvidenceVendor, s.Vendor, IoT, rules.ComponentPoints-c.points)
	}
	scoreSysObjectID(t, s.SNMPSysObjectID)
	scorePorts(t, s.OpenPorts, node)
	modelTypes := scoreMDNSModel(t, s.MDNSModel)
	scoreMDNS(t, s.MDNSServices, modelTypes)
	scoreHostnames(t, s.Hostnames)
	scoreMacWithoutLockdown(t, s)
	if openWrt {
		scoreOpenWrt(t, s.OpenPorts)
	}
	// These two read the other scores, so they run last, in this order: the
	// VM guest rule caps a virtual address's Server score.
	scoreKubernetesNode(t, s)
	if guest {
		scoreVMGuest(t, s)
	}
	result := pick(t)
	if result.Type == Unknown && !s.VIP && !s.Vacated && (s.Vendor != "" || s.MAC != "" || s.HardwareOverride != "") {
		result.guestFallback(s)
	}
	return result
}

// A hardware score never competes with a role that met the threshold.
func (r *Result) guestFallback(s Signals) {
	if s.HardwareOverride != "" {
		if s.HardwareOverride == Virtual {
			r.Type, r.Confidence = VirtualMachine, Threshold
			r.Evidence = []Evidence{{Source: EvidenceHardwareManual, Detail: Virtual, Points: Threshold}}
			r.Scores[r.Type] = r.Confidence
		}
		return
	}
	hw := s.Form
	if hw == nil {
		inferred := independentForm(s)
		hw = &inferred
	}
	if hw.Hardware == Virtual {
		r.Type, r.Confidence, r.Evidence = VirtualMachine, hw.Confidence, hw.Evidence
		r.Scores[r.Type] = hw.Confidence
	}
}

func independentForm(s Signals) HardwareResult {
	form := HardwareSignals{
		MAC: s.MAC, Vendor: s.Vendor, OSManual: s.OSManual,
		MDNSModel: s.MDNSModel, MDNSName: s.MDNSName,
		Hostname: s.HardwareHostname, ReverseNames: s.HardwareReverseNames,
	}
	if s.OSManual || s.OSReported {
		form.OSFamily = s.OSFamily
	}
	for _, p := range s.OpenPorts {
		form.OpenPorts = append(form.OpenPorts, portKey(p))
	}
	return ClassifyHardware(form)
}

// scoreVendor reports whether a virtual NIC carries a server hint. A
// workstation hint (e.g. Parallels) does not trigger guest server scoring.
func scoreVendor(t *tally, vendor string) bool {
	guest := false
	// The randomized-MAC label names no manufacturer: it is not evidence.
	if vendor == "" || oui.IsPlaceholder(vendor) {
		return false
	}
	for _, r := range compiledVendorRules {
		if r.matchesVendor(vendor) {
			t.add(EvidenceVendor, vendor, r.add, percent)
			if len(r.includesText) > 0 {
				t.component = &componentHint{text: r.includesText, names: r.includesHostname, points: r.add[IoT]}
			}
			guest = guest || (r.hardware == Virtual && r.add[Server] > 0)
		}
	}
	return guest
}

// OS guess weighting. nmap always names a best match, even for a TCP stack
// it has only seen on a different device, so an OS match counts in full only
// when it is exact (accuracy 100) and the host offered nmap an open and a
// closed TCP port. Otherwise the OS guess adds at most fuzzyOSCap points per
// type, scaled by its accuracy, which keeps a guess alone below Threshold: it
// needs a second signal (port, banner, vendor, hostname, mDNS, SNMP). Without
// an open and a closed port nmap itself flags the result as unreliable, and
// the guess adds at most unreliableOSCap points.
const (
	fuzzyOSCap          = Threshold - 10
	unreliableOSCap     = 10
	unreliableOSPercent = 25
	noOSCap             = -1
)

// OSPortEvidence says whether nmap had an open and a closed TCP port to
// fingerprint an OS against.
type OSPortEvidence int

// OSPortEvidence values.
const (
	// OSPortsNotRecorded: the scan predates recording it; osWeight infers
	// what it can from the stored ports.
	OSPortsNotRecorded OSPortEvidence = iota
	// OSPortsOpenAndClosed: nmap had both, so an exact match is reliable.
	OSPortsOpenAndClosed
	// OSPortsMissing: nmap lacked an open or a closed TCP port and itself
	// warns that the result is unreliable.
	OSPortsMissing
)

// portEvidence is what osWeight knows about the ports behind an OS match.
type portEvidence int

const (
	portsReliable portEvidence = iota
	portsUnreliable
	portsUndetermined
)

// osWeight returns the percentage OS rule points are scaled by and the most
// points the OS guess may add to one type (noOSCap for none).
func osWeight(s Signals) (pct, maxPoints int) {
	if s.OSManual || s.OSReported {
		return percent, noOSCap
	}
	acc := s.OSAccuracy
	if acc <= 0 || acc > percent {
		acc = percent // accuracy unknown: rely on the cap alone
	}
	switch osPortEvidence(s) {
	case portsUnreliable:
		return acc * unreliableOSPercent / percent, unreliableOSCap
	case portsReliable:
		if s.OSAccuracy >= percent {
			return percent, noOSCap
		}
	case portsUndetermined:
	}
	return acc, fuzzyOSCap
}

// OSMatchQuality distinguishes an unreliable fingerprint from a fuzzy
// match and an exact match using the same rules as device classification.
func OSMatchQuality(s Signals) (usable, exact bool) {
	_, limit := osWeight(s)
	return limit != unreliableOSCap, limit == noOSCap
}

// osPortEvidence decides whether the OS match had the open and closed TCP
// port nmap needs. A recorded value wins. Otherwise no stored open TCP port
// means nmap had none (open ports are always listed); a stored closed TCP
// port next to an open one means it had both; an open port alone is
// undetermined, because the closed ones may have been folded into
// <extraports>, so the match is treated as a guess but not as unreliable.
func osPortEvidence(s Signals) portEvidence {
	switch s.OSPortEvidence {
	case OSPortsOpenAndClosed:
		return portsReliable
	case OSPortsMissing:
		return portsUnreliable
	case OSPortsNotRecorded:
	}
	openTCP := false
	for _, p := range s.OpenPorts {
		if strings.EqualFold(p.Protocol, "tcp") {
			openTCP = true
			break
		}
	}
	switch {
	case !openTCP:
		return portsUnreliable
	case s.HasClosedPort:
		return portsReliable
	default:
		return portsUndetermined
	}
}

// scoreOS scores the OS name, family and nmap device class together, then
// adds each type's total, weighted by osWeight, as one piece of evidence.
// Text rules see only the OS name: the normalized family ("Embedded",
// "Linux") is repeated there when it means anything, and feeding it in
// would give every appliance the "embedded" IoT points. With OpenWrt
// evidence the word "OpenWrt" is left to scoreOpenWrt, so the OS name does
// not count it as a router.
func scoreOS(t *tally, s Signals, openWrt bool) {
	raw := newTally()
	raw.component = t.component
	scoreOSNames(raw, s, openWrt)
	if w, ok := rules.OSClass[strings.ToLower(strings.TrimSpace(s.OSDeviceClass))]; ok {
		raw.add(EvidenceOSGuess, "", w, percent)
	}
	fam := strings.ToLower(strings.TrimSpace(s.OSFamily))
	// Cisco IOS, not Apple iOS; rules.Text already scored "cisco ios".
	if skip := rules.OSFamilyExclude[fam]; skip == "" || !strings.Contains(strings.ToLower(s.OSName), skip) {
		if w, ok := rules.OSFamily[fam]; ok {
			raw.add(EvidenceOSGuess, "", w, percent)
		}
	}
	if len(raw.scores) == 0 {
		return
	}
	pct, maxPoints := osWeight(s)
	detail := osDetail(s)
	src := EvidenceOSGuess
	if s.OSManual {
		src = EvidenceOSManual
	} else if s.OSReported {
		src = EvidenceOSReport
	}
	for typ, pts := range raw.scores {
		pts = pts * pct / percent
		if maxPoints != noOSCap {
			pts = min(pts, maxPoints)
		}
		t.addPoints(src, detail, typ, pts)
	}
}

// scoreOSNames applies the text rules to the OS name. Equally good nmap matches
// are alternatives, so a type gets only the points that each of them gives it:
// "Linux 5.4" or "MikroTik RouterOS 7.2" doesn't tell a router from any other host.
func scoreOSNames(t *tally, s Signals, openWrt bool) {
	var shared scores
	component := t.component != nil
	for _, name := range s.osNames() {
		match := newTally()
		if t.component != nil {
			own := *t.component
			own.matched = false
			match.component = &own
		}
		scoreText(match, EvidenceOSGuess, withoutOpenWrt(name, openWrt), percent)
		component = component && match.component.matched
		if shared == nil {
			shared = match.scores
			continue
		}
		for typ, pts := range shared {
			shared[typ] = min(pts, match.scores[typ])
		}
	}
	if component {
		t.component.matched = true
	}
	for typ, pts := range shared {
		t.addPoints(EvidenceOSGuess, "", typ, pts)
	}
}

// osNames returns the names the OS may have: nmap's tied matches, or else the one name.
func (s *Signals) osNames() []string {
	if len(s.OSMatches) > 0 {
		return s.OSMatches
	}
	return []string{s.OSName}
}

// osDetail describes an OS guess: "Cisco Catalyst 1900 switch (85%)".
func osDetail(s Signals) string {
	d := strings.TrimSpace(s.OSName)
	if d == "" {
		d = strings.TrimSpace(s.OSFamily)
	}
	if d == "" {
		d = strings.TrimSpace(s.OSDeviceClass)
	}
	if s.OSAccuracy > 0 && !s.OSManual && !s.OSReported {
		d += " (" + strconv.Itoa(s.OSAccuracy) + "%)"
	}
	return d
}

// scoreText applies every text rule that matches text once, scaled by pct.
// The evidence detail is the keyword that matched.
func scoreText(t *tally, src EvidenceSource, text string, pct int) {
	if strings.TrimSpace(text) == "" {
		return
	}
	for _, r := range compiledTextRules {
		if m := r.re.FindString(text); m != "" {
			keyword := strings.TrimFunc(m, isNotWordRune)
			if c := t.component; c != nil && slices.Contains(c.text, strings.ToLower(keyword)) {
				c.matched = true
				continue
			}
			t.add(src, keyword, r.add, pct)
		}
	}
}

// scoreStructured evaluates every rule once, regardless of how many endpoints
// returned the same reply. Only trusted catalog identifiers enter evidence.
func scoreStructured(
	t *tally, replies []structured.Reply, rows []productrules.StructuredRule,
) []productrules.StructuredRule {
	var matched []productrules.StructuredRule
	for _, row := range rows {
		if slices.ContainsFunc(replies, row.Match.Matches) {
			t.add(EvidenceStructured, row.Match.Source+" ("+string(row.ID)+")", row.Add, percent)
			matched = append(matched, row)
		}
	}
	return matched
}

// scoreBannersAndTitles scores the text rules against banners and the title
// rules against HTTP titles. A banner can repeat the page title ("HTTP 200
// http - Devialet Configuration"), so titles are cut out of the banner text
// first: each title counts once, through the title rules.
func scoreBannersAndTitles(t *tally, banners, titles []string, openWrt bool, matched []productrules.StructuredRule) {
	text := withoutOpenWrt(strings.Join(banners, "\n"), openWrt)
	cleaned := make([]string, 0, len(titles))
	for _, title := range titles {
		title = strings.TrimSpace(title)
		if title == "" {
			continue
		}
		cleaned = append(cleaned, title)
		text = strings.ReplaceAll(text, title, " ")
	}
	scoreText(t, EvidenceBanner, text, bannerWeightPercent)
	scoreTitles(t, strings.Join(cleaned, "\n"), matched)
}

// A repeated label contributes the higher score. Attribute only the excess
// to the title so the original structured evidence remains intact.
func scoreTitles(t *tally, text string, matched []productrules.StructuredRule) {
	if text == "" {
		return
	}
	for _, r := range compiledTitleRules {
		first := r.re.FindStringSubmatchIndex(text)
		if first == nil {
			continue
		}
		for typ, pts := range r.add {
			detail, remaining := titleContribution(r.re, text, first, matched, typ, pts)
			t.addPoints(EvidenceHTTPTitle, detail, typ, remaining)
		}
	}
}

// Each title rule scores once per role. Choose the alias with the most
// independent points, even when a repeated label precedes it.
func titleContribution(re *regexp.Regexp, text string, index []int,
	matched []productrules.StructuredRule, typ Type, points int,
) (best string, score int) {
	for index != nil {
		keyword := strings.TrimFunc(text[index[0]:index[1]], isNotWordRune)
		remaining := points - structuredLabelPoints(matched, typ, keyword)
		if remaining > score {
			best, score = keyword, remaining
		}
		if score == points {
			break
		}
		// Leave the closing delimiter available to the next adjacent keyword.
		text = text[index[3]:]
		index = re.FindStringSubmatchIndex(text)
	}
	return best, score
}

func structuredLabelPoints(matched []productrules.StructuredRule, typ Type, keyword string) int {
	points := 0
	for _, row := range matched {
		if row.Add[typ] == 0 {
			continue
		}
		for _, v := range row.Match.Fields {
			if strings.EqualFold(v, keyword) {
				points += row.Add[typ]
				break
			}
		}
	}
	return points
}

func isNotWordRune(r rune) bool {
	return !unicode.IsLetter(r) && !unicode.IsDigit(r)
}

func scoreSysObjectID(t *tally, oid string) {
	oid = strings.TrimPrefix(strings.TrimSpace(oid), ".")
	if oid == "" {
		return
	}
	var best *productrules.OIDRule
	for i := range rules.OID {
		r := &rules.OID[i]
		if oid != r.Prefix && !strings.HasPrefix(oid, r.Prefix+".") {
			continue
		}
		if best == nil || len(r.Prefix) > len(best.Prefix) {
			best = r
		}
	}
	if best != nil {
		t.add(EvidenceSNMPOID, oid, best.Add, percent)
	}
}

// The Linux ephemeral port range. A full or wide scan of a device with a
// streaming or RPC stack can find many listeners bound to random ports in it;
// once a host has randomPortsMin of them with no identified service, those
// ports say nothing about the device, even when one happens to equal a port a
// rule knows (37777 is also Dahua's camera port).
const (
	ephemeralPortLow  = 32768
	ephemeralPortHigh = 60999
	randomPortsMin    = 5
)

// scorePorts scores port rules and port categories. Each port counts once,
// and each category once per host. A port scores the higher of its port rule
// and its category, not the sum: a category adds only the points its ports'
// rules did not already add for the same type.
func scorePorts(t *tally, ports []Port, node bool) {
	ports = significantPorts(ports)
	minRule := map[string]map[Type]int{} // category -> type -> lowest rule points among its ports
	categories := make([]string, 0)
	for _, p := range ports {
		key := portKey(p)
		if node && key == "9100/tcp" {
			continue // Node exporter.
		}
		rule := rules.Port[key]
		if rule != nil {
			t.add(EvidencePort, key, rule, percent)
		}
		cat := normaliseCategory(p.Category)
		cw, ok := rules.Category[cat]
		if !ok {
			continue
		}
		seen, counted := minRule[cat]
		if !counted {
			seen = make(map[Type]int, len(cw))
			minRule[cat] = seen
			categories = append(categories, cat)
		}
		for typ := range cw {
			if prev, ok := seen[typ]; !ok || rule[typ] < prev {
				seen[typ] = rule[typ]
			}
		}
	}
	for _, cat := range categories {
		for typ, pts := range rules.Category[cat] {
			t.addPoints(EvidencePortCategory, cat, typ, pts-minRule[cat][typ])
		}
	}
}

// significantPorts returns ports once each ("port/protocol"), without the
// unidentified ephemeral ports of a host that has randomPortsMin or more.
func significantPorts(ports []Port) []Port {
	seen := make(map[string]bool, len(ports))
	out := make([]Port, 0, len(ports))
	random := 0
	for _, p := range ports {
		key := portKey(p)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, p)
		if isRandomPort(p) {
			random++
		}
	}
	if random < randomPortsMin {
		return out
	}
	kept := out[:0]
	for _, p := range out {
		if !isRandomPort(p) {
			kept = append(kept, p)
		}
	}
	return kept
}

// isRandomPort reports whether p lies in the ephemeral range with no
// identified service.
func isRandomPort(p Port) bool {
	if p.Number < ephemeralPortLow || p.Number > ephemeralPortHigh {
		return false
	}
	svc := strings.ToLower(strings.TrimSpace(p.Service))
	return svc == "" || svc == "unknown"
}

func portKey(p Port) string {
	return strconv.Itoa(p.Number) + "/" + strings.ToLower(p.Protocol)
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

func scoreMDNS(t *tally, services []string, modelTypes weights) {
	seen := make(map[string]bool, len(services))
	established := make(map[Type]bool)
	best := make(map[Type]Evidence)
	for _, svc := range services {
		key := normaliseService(svc)
		if seen[key] {
			continue
		}
		seen[key] = true
		for typ, pts := range rules.MDNS[key] {
			// A receiver on a known computer does not make it a media appliance.
			if len(modelTypes) > 0 && modelTypes[typ] == 0 {
				continue
			}
			if _, hint := rules.MDNSHints[key]; !hint {
				established[typ] = true
				t.addPoints(EvidenceMDNS, key, typ, pts)
				continue
			}
			// A proxy can publish many related services. Break ties by name
			// so evidence does not depend on response order.
			prev := best[typ]
			if pts > prev.Points || pts == prev.Points && key < prev.Detail {
				best[typ] = Evidence{Source: EvidenceMDNS, Detail: key, Points: pts}
			}
		}
	}
	for typ, hint := range best {
		if !established[typ] {
			t.addPoints(EvidenceMDNS, hint.Detail, typ, hint.Points)
		}
	}
}

// MDNSHardwareService says whether a model can describe the device itself.
// A print queue, for example, may describe a different host.
func MDNSHardwareService(service string) bool {
	return slices.Contains(rules.MDNSHardwareServices, service)
}

// MDNSHardwareModel requires both an eligible service and a recognized
// hardware identifier. Free-form models remain service metadata.
func MDNSHardwareModel(service, model string) bool {
	return MDNSHardwareService(service) && len(scoreMDNSModel(newTally(), model)) > 0
}

// SameMDNSHardware reports whether two models have the same hardware identifier.
func SameMDNSHardware(a, b string) bool {
	return strings.EqualFold(MDNSModelName(a), MDNSModelName(b))
}

// MDNSModelName strips only a complete RGB suffix from a device model.
// Preserve malformed values for conflict detection.
func MDNSModelName(model string) string {
	model = strings.TrimSpace(model)
	name, color, found := strings.Cut(model, "@ECOLOR=")
	if !found || name == "" {
		return model
	}
	const channels, digits = 3, 3
	parts := strings.Split(color, ",")
	if len(parts) != channels {
		return model
	}
	for _, part := range parts {
		if _, err := strconv.ParseUint(part, 10, 8); err != nil || len(part) > digits {
			return model
		}
	}
	return name
}

// ModelType applies the existing identifier and product keyword rules to
// a hardware label without including any OS or port evidence.
func ModelType(label string) Type {
	t := newTally()
	scoreMDNSModel(t, label)
	scoreText(t, EvidenceMDNSModel, label, percent)
	return pick(t).Type
}

// scoreMDNSModel scores the hardware identifier alone.
func scoreMDNSModel(t *tally, model string) weights {
	model = MDNSModelName(model)
	if kind, ok := rules.MacModels[strings.ToLower(model)]; ok {
		w := weights{kind: rules.MacModelPoints}
		t.add(EvidenceMDNSModel, model, w, percent)
		return w
	}
	for _, r := range compiledModelRules {
		if r.re.MatchString(model) {
			t.add(EvidenceMDNSModel, model, r.add, percent)
			return r.add
		}
	}
	return nil
}

// scoreHostnames applies each hostname rule at most once, however many of
// the host's names match it. Rules see only the host label of a DNS name, so
// the domain does not count: every host behind a Fritz!Box resolves to
// <name>.fritz.box, and that suffix says nothing about the host itself.
func scoreHostnames(t *tally, names []string) {
	labels := make([]string, 0, len(names))
	for _, n := range names {
		if l := hostLabel(n); l != "" {
			labels = append(labels, l)
		}
	}
	for _, r := range compiledHostnameRules {
		for _, n := range labels {
			label := n
			if r.add[IoT] > 0 && t.component != nil {
				label = t.component.withoutChipNames(n)
			}
			if r.re.MatchString(label) {
				t.add(EvidenceHostname, n, r.add, percent)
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
func pick(t *tally) Result {
	sc := t.scores
	best, bestScore := Unknown, 0
	for _, typ := range all {
		if sc[typ] > bestScore {
			best, bestScore = typ, sc[typ]
		}
	}
	res := Result{Type: Unknown, Scores: map[Type]int(sc), Evidence: make([]Evidence, 0)}
	if bestScore < Threshold {
		return res
	}
	res.Type = best
	res.Confidence = min(bestScore, maxConfidence)
	res.Evidence = append(res.Evidence, t.evidence[best]...)
	sort.SliceStable(res.Evidence, func(i, j int) bool {
		return res.Evidence[i].Points > res.Evidence[j].Points
	})
	return res
}

var macOSName = regexp.MustCompile("(?i)" + rules.MacOSPattern)

// scoreMacWithoutLockdown tells a Mac from the iOS devices nmap often gives
// the same fingerprint ("Apple macOS 10.13 - 10.15 or iOS 11.0 - 13.4").
// When the guess names macOS and the lockdown port was probed and found
// closed, the iOS readings are ruled out and the host is a Mac. A port
// never probed proves nothing.
// The guess must name macOS itself: nmap names iOS, tvOS and watchOS
// fingerprints after their Darwin kernel too ("Apple iOS 13.7 (Darwin 19.6.0)").
func scoreMacWithoutLockdown(t *tally, s Signals) {
	if !macOSName.MatchString(s.OSName) && !strings.EqualFold(strings.TrimSpace(s.OSFamily), "macos") {
		return
	}
	for _, p := range s.ClosedPorts {
		if portKey(p) == rules.LockdownPort {
			t.addPoints(EvidenceClosedPort, rules.LockdownPort, Workstation, rules.MacPoints)
			return
		}
	}
}

// scoreKubernetesNode raises Server for a Linux host with a Kubernetes port,
// once per host. A host that already has another type keeps it: laptops, NAS
// and printers run Kubernetes or containers too. An unknown OS family gets
// nothing, as nothing says the host runs Linux.
func scoreKubernetesNode(t *tally, s Signals) {
	if !strings.EqualFold(strings.TrimSpace(s.OSFamily), "linux") {
		return
	}
	for typ, pts := range t.scores {
		if typ != Server && pts >= Threshold {
			return
		}
	}
	for _, key := range rules.NodePorts {
		if hasPort(s.OpenPorts, key) {
			t.addPoints(EvidencePort, key, Server, rules.NodePoints)
			return
		}
	}
}

// scoreVMGuest tells server VM guests from what else answers with a virtual
// NIC: appliances (a firewall, a NAS, a media server) and Kubernetes ingress
// or load balancer VIPs, which borrow their node's MAC. Without a host service
// (see isHostEvidence), Server stays below Threshold, as a VIP serves only its
// apps. With SSH, a sign of a Linux or web server and no hint of another type,
// a guest gets a server bonus. Windows guests are left alone: they are servers
// without SSH. Only a Linux or unrecorded OS family gets the points, as BSD
// guests are often firewalls.
func scoreVMGuest(t *tally, s Signals) {
	family := strings.ToLower(strings.TrimSpace(s.OSFamily))
	if family == "windows" {
		return
	}
	if s.VIP || s.Vacated || !slices.ContainsFunc(t.evidence[Server], isHostEvidence) {
		if t.scores[Server] >= Threshold {
			t.scores[Server] = Threshold - 1
		}
		return
	}
	if family != "" && family != "linux" || !hasPort(s.OpenPorts, rules.Guest.SSH) ||
		!corroboratesServer(t, s, family) {
		return
	}
	for typ, pts := range t.scores {
		if typ != Server && pts >= rules.Guest.Points {
			return
		}
	}
	t.addPoints(EvidenceVendor, s.Vendor, Server, rules.Guest.Points)
}

// isHostEvidence reports Server evidence from a host service: one of
// the configured host ports, a database or mail port category, or a banner naming
// more than a web server or Linux. Names, SNMP, OS guesses and page titles do
// not count, as a VIP can have its own name and answer with its node's data.
func isHostEvidence(e Evidence) bool {
	switch e.Source {
	case EvidencePort:
		return slices.Contains(rules.Guest.HostPorts, e.Detail)
	case EvidencePortCategory:
		return slices.Contains(rules.Guest.HostCategories, e.Detail)
	case EvidenceBanner:
		return !slices.Contains(rules.Guest.WebBanners, strings.ToLower(e.Detail))
	default:
		return false
	}
}

// corroboratesServer reports, for a guest with SSH open, a Linux OS family, a
// web port or Server evidence besides SSH and the vendor.
func corroboratesServer(t *tally, s Signals, family string) bool {
	return family == "linux" ||
		slices.ContainsFunc(rules.Guest.WebPorts, func(key string) bool { return hasPort(s.OpenPorts, key) }) ||
		slices.ContainsFunc(t.evidence[Server], func(e Evidence) bool {
			return e.Source != EvidenceVendor && e.Detail != rules.Guest.SSH
		})
}

func hasPort(ports []Port, key string) bool {
	return slices.ContainsFunc(ports, func(p Port) bool { return portKey(p) == key })
}

var (
	openWrtTitle = regexp.MustCompile("(?i)" + rules.OpenWrt.Title)
	openWrtOS    = regexp.MustCompile("(?i)" + rules.OpenWrt.OS)
)

// scoreOpenWrt tells OpenWrt routers from OpenWrt access points and mesh
// nodes, which run the same firmware; the caller has found OpenWrt evidence
// (see hasOpenWrtEvidence). A host that serves DNS or DHCP is the router; one
// that does not is an access point. The text rules' router points for the
// word "OpenWrt" are left out in that case (withoutOpenWrt), so an accurate
// OpenWrt fingerprint does not outvote this decision.
//
// Only scanned ports count: a host whose 53 and 67 were never probed reads
// as "without DNS/DHCP", and an access point that runs dnsmasq for DNS reads
// as a router.
func scoreOpenWrt(t *tally, open []Port) {
	if servesDNSOrDHCP(open) {
		t.addPoints(EvidenceOpenWrt, "OpenWrt with DNS/DHCP", Router, rules.OpenWrt.Points)
		return
	}
	t.addPoints(EvidenceOpenWrt, "OpenWrt without DNS/DHCP", AccessPoint, rules.OpenWrt.Points)
}

// withoutOpenWrt removes the word "OpenWrt" from text when drop is set.
func withoutOpenWrt(text string, drop bool) string {
	if !drop {
		return text
	}
	return openWrtOS.ReplaceAllString(text, " ")
}

// hasOpenWrtEvidence reports a LuCI or OpenWrt page title, or an OpenWrt OS
// guess together with a Dropbear SSH banner (OpenWrt's SSH server). The OS
// guess alone is a stale fingerprint nmap also gives Hue bridges, and
// Dropbear alone also runs on cameras and NAS. So if nmap has several equally
// good matches, each of them must be OpenWrt.
func hasOpenWrtEvidence(s Signals) bool {
	for _, title := range s.HTTPTitles {
		if openWrtTitle.MatchString(title) {
			return true
		}
	}
	for _, name := range s.osNames() {
		if !openWrtOS.MatchString(name) {
			return false
		}
	}
	for _, b := range s.Banners {
		if strings.Contains(strings.ToLower(b), rules.OpenWrt.Banner) {
			return true
		}
	}
	return false
}

// servesDNSOrDHCP reports whether 53/tcp, 53/udp or 67/udp is open.
func servesDNSOrDHCP(ports []Port) bool {
	for _, p := range ports {
		if slices.Contains(rules.OpenWrt.RouterPorts, portKey(p)) {
			return true
		}
	}
	return false
}
