package services

import (
	"cmp"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/enrichment"
	"github.com/anstrom/scanorama/internal/scanning"
)

const (
	unknownRunService = "It replied, but did not say what it is."
	closedRunService  = "Closed the connection without saying what it is."
	untitledRunPage   = "A web server answered, but its page has no title."
	runWebServer      = "web server"
	// nmap's name for a port that closed the connection before sending anything.
	nmapClosedService = "tcpwrapped"
	runServicesShown  = 3
	serviceHTTP       = "http"
	serviceHTTPS      = "https"
)

var (
	sshGreeting    = regexp.MustCompile(`^ssh (\S.*)$`)
	sshVersion     = regexp.MustCompile(`^([A-Za-z][\w.-]*?)_(v?\d\S*)`)
	runVersionText = regexp.MustCompile(`[\s-]v?\d`)
)

// identifiesService is false for the names nmap gives a service it did not recognize.
func identifiesService(name string) bool {
	switch strings.TrimPrefix(strings.ToLower(strings.TrimSpace(name)), "ssl/") {
	case "", "unknown", nmapClosedService:
		return false
	}
	return true
}

// canonicalService writes a name so that it can be compared. A web server is
// http or https, depending on TLS.
func canonicalService(name string) string {
	name = strings.ToLower(name)
	switch name {
	case serviceHTTP, "http-alt", "http-proxy":
		return serviceHTTP
	case serviceHTTPS, "https-alt", "ssl/http", "ssl/https":
		return serviceHTTPS
	}
	return name
}

// serviceText replaces the protocol name of the services users know by another one.
func serviceText(name string) string {
	switch canonicalService(name) {
	case serviceHTTP, serviceHTTPS:
		return runWebServer
	}
	return name
}

// runProduct is a product the inventory holds for a port.
type runProduct struct {
	name  string
	label string // with the version, if known
}

var notInWords = regexp.MustCompile(`[^a-z0-9]+`)

// supportedBy is whether the reply names the product.
func (p runProduct) supportedBy(reply string) bool {
	words := func(s string) string { return " " + notInWords.ReplaceAllString(strings.ToLower(s), " ") + " " }
	name := strings.TrimSpace(words(p.name))
	return name != "" && strings.Contains(words(reply), " "+name+" ")
}

// greetingText writes an SSH greeting, such as "ssh OpenSSH_10.0p2", as product
// and version. named is false when the greeting only tells the protocol.
func greetingText(value string) (text string, named bool) {
	ssh := sshGreeting.FindStringSubmatch(value)
	if ssh == nil {
		word, _, _ := strings.Cut(value, " ")
		return value, word != strings.ToLower(word) && runVersionText.MatchString(value)
	}
	text = ssh[1]
	if v := sshVersion.FindStringSubmatch(text); v != nil {
		text = strings.ReplaceAll(v[1], "_", " ") + " " + v[2] + text[len(v[0]):]
	}
	return text, runVersionText.MatchString(text)
}

// servicePortResult is the result of one check on one port, in the words of the panel.
func servicePortResult(check, raw string) (outcome, result string) {
	outcome, result = runCheckResult(raw, "No answer was recorded for this request.")
	if outcome != runAnswered {
		return outcome, result
	}
	switch {
	case check == runServiceMatch && !identifiesService(result):
		if strings.Contains(strings.ToLower(result), nmapClosedService) {
			return runAsked, closedRunService
		}
		return runAsked, "No match."
	case check == enrichment.CheckGreeting:
		result, _ = greetingText(result)
	case check == enrichment.CheckWeb && result == unknownRunService:
		result = untitledRunPage
	}
	return outcome, result
}

type runServiceChecks map[portKey]map[string]string

func (step *SmartRunStage) describeServiceChecks(after runFacts, checks map[string]string) {
	replies := make(runServiceChecks)
	for _, check := range []struct{ id, name, desc string }{
		{enrichment.CheckGreeting, "Greeting", "Connects to read what the service says when it introduces itself."},
		{enrichment.CheckWeb, "Web page", "Requests the front page and reads its title when available."},
		{enrichment.CheckCert, "Certificate", "Starts a secure connection to read the names in its certificate."},
		{runServiceMatch, "Service match", scanning.RunServiceDescription},
	} {
		result := SmartRunCheck{ID: check.id, Name: check.name, Description: check.desc, Outcome: runAsked}
		for _, key := range slices.Sorted(maps.Keys(checks)) {
			kind, suffix, _ := strings.Cut(key, "/")
			if kind != check.id {
				continue
			}
			protocol, number, _ := strings.Cut(suffix, "/")
			port, err := strconv.Atoi(number)
			if err != nil {
				continue
			}
			outcome, value := servicePortResult(check.id, checks[key])
			result.Ports = append(result.Ports, SmartRunPortResult{port, protocol, outcome, value})
			// The names in a certificate don't tell what runs on the port.
			if check.id == enrichment.CheckCert {
				if outcome == runAnswered {
					result.Outcome = runAnswered
				}
				continue
			}
			endpoint := portKey{port, protocol}
			if replies[endpoint] == nil {
				replies[endpoint] = make(map[string]string)
			}
			if outcome == runAnswered {
				result.Outcome = runAnswered
				_, replies[endpoint][check.id], _ = strings.Cut(checks[key], "|")
				if replies[endpoint][check.id] == "" {
					replies[endpoint][check.id] = unknownRunService
				}
			}
		}
		if len(result.Ports) != 0 {
			step.Checks = append(step.Checks, result)
		}
	}
	step.services = make(map[portKey]string)
	for key, reply := range replies {
		if name := plainService(after.servicesByPort[key], reply); name != "" {
			// Only the stored reply tells whether a web server used TLS.
			if name = canonicalService(name); name == serviceHTTP && after.confirmed[key] == serviceHTTPS {
				name = serviceHTTPS
			}
			step.services[key] = name
		}
	}
	step.Result = summarizeRunServices(replies, step.services, after.products)
}

// plainService is the name of the service that answered, without its product.
// stored is the one the scan saved for the port. It only counts when nmap
// recognized the reply, since it can come from nmap's list of usual ports.
func plainService(stored string, reply map[string]string) string {
	if greeting := reply[enrichment.CheckGreeting]; greeting != "" && greeting != unknownRunService {
		if word, _, _ := strings.Cut(greeting, " "); word == strings.ToLower(word) {
			return word
		}
		return greeting
	}
	if match := reply[runServiceMatch]; match != "" && match != unknownRunService {
		if identifiesService(stored) {
			return stored
		}
		return match
	}
	if reply[enrichment.CheckWeb] != "" {
		return serviceHTTP
	}
	return ""
}

// productOnPort is the product, with its version if known, or else the page title
// that says most about a port. What answered comes from this run: the product the
// inventory holds only counts if a reply names it, and can then add a version.
// nmap's match counts only with a version: without one, it is a guess from the
// shape of the reply.
func productOnPort(product runProduct, reply map[string]string) string {
	if text, named := greetingText(reply[enrichment.CheckGreeting]); named {
		return text
	}
	match, page := reply[runServiceMatch], reply[enrichment.CheckWeb]
	versioned := runVersionText.MatchString(match)
	if versioned && product.supportedBy(match) {
		return match
	}
	if slices.ContainsFunc(slices.Collect(maps.Values(reply)), product.supportedBy) {
		return product.label
	}
	if versioned {
		return match
	}
	if page != unknownRunService {
		return page
	}
	return ""
}

type runServiceGroup struct {
	label string
	plain bool // label names only the kind of service
	ports []int
}

func summarizeRunServices(
	replies runServiceChecks, services map[portKey]string, products map[portKey]runProduct,
) string {
	if len(replies) == 0 {
		return "This scan recorded no service matches."
	}
	var groups []*runServiceGroup
	identified := make(map[int]bool)
	for _, key := range sortedRunPorts(replies) {
		label, plain := productOnPort(products[key], replies[key]), false
		if label == "" && services[key] != "" {
			label, plain = serviceText(services[key]), true
			if label == runWebServer {
				label = "a " + label
			}
		}
		if label == "" {
			continue
		}
		identified[key.port] = true
		i := slices.IndexFunc(groups, func(g *runServiceGroup) bool { return g.label == label })
		if i < 0 {
			i, groups = len(groups), append(groups, &runServiceGroup{label: label, plain: plain})
		}
		if !slices.Contains(groups[i].ports, key.port) {
			groups[i].ports = append(groups[i].ports, key.port)
		}
	}
	slices.SortStableFunc(groups, func(a, b *runServiceGroup) int {
		switch {
		case a.plain == b.plain:
			return cmp.Compare(a.ports[0], b.ports[0])
		case a.plain:
			return 1
		}
		return -1
	})
	var silent []int
	for _, key := range sortedRunPorts(replies) {
		if !identified[key.port] && !slices.Contains(silent, key.port) {
			silent = append(silent, key.port)
		}
	}
	return strings.Join(serviceSentences(groups, silent), " ")
}

func serviceSentences(groups []*runServiceGroup, silent []int) []string {
	var sentences []string
	if len(groups) > 0 {
		shown := groups[:min(runServicesShown, len(groups))]
		entries := make([]string, 0, len(shown))
		for _, g := range shown {
			where := fmt.Sprintf("port %d", g.ports[0])
			if len(g.ports) > 1 {
				where = fmt.Sprintf("%d ports", len(g.ports))
			}
			entries = append(entries, g.label+" on "+where)
		}
		text := joinWords(entries)
		if strings.HasPrefix(text, "a ") {
			text = upperFirst(text)
		}
		sentences = append(sentences, text+".")
	}
	switch more := len(groups) - runServicesShown; {
	case more == 1:
		sentences = append(sentences, "1 more service is in the check details.")
	case more > 1:
		sentences = append(sentences, fmt.Sprintf("%d more services are in the check details.", more))
	}
	switch n := len(silent); {
	case n == 1:
		sentences = append(sentences, fmt.Sprintf("Port %d did not say what it is.", silent[0]))
	case n > 1 && len(groups) > 0:
		sentences = append(sentences, fmt.Sprintf("%d other ports did not say what they are.", n))
	case n > 1:
		sentences = append(sentences, fmt.Sprintf("None of the %d ports said what they are.", n))
	}
	return sentences
}

// runServiceChange is the same change of service on one or more ports.
type runServiceChange struct {
	old, current string
	ports        []portKey
}

// serviceChanges compares the services that answered with those confirmed before,
// port by port, and then joins the ports with the same change.
func (step *SmartRunStage) serviceChanges(before runFacts) []*runServiceChange {
	var changes []*runServiceChange
	for _, key := range sortedRunPorts(step.services) {
		current := step.services[key]
		old := canonicalService(before.confirmed[key])
		// A stored name that no reply confirmed can be the usual one for the port, so
		// it is no answer to replace. It can also come from a reply without a product.
		if stored := canonicalService(before.servicesByPort[key]); old == "" && stored == current {
			old = current
		}
		old, current = serviceChangeText(old, current)
		i := slices.IndexFunc(changes, func(c *runServiceChange) bool { return c.old == old && c.current == current })
		if i < 0 {
			i, changes = len(changes), append(changes, &runServiceChange{old: old, current: current})
		}
		changes[i].ports = append(changes[i].ports, key)
	}
	return changes
}

// serviceChangeText words a change so that two services never read the same.
func serviceChangeText(old, current string) (oldText, currentText string) {
	oldText, currentText = serviceText(old), serviceText(current)
	if oldText == currentText && old != current {
		oldText += " (" + strings.ToUpper(old) + ")"
		currentText += " (" + strings.ToUpper(current) + ")"
	}
	return oldText, currentText
}

func (step *SmartRunStage) serviceChange(before runFacts) string {
	added, known := false, false
	for _, c := range step.serviceChanges(before) {
		if c.old != "" && c.old != c.current {
			return runChanged
		}
		added = added || c.old == ""
		known = known || c.old != ""
	}
	switch {
	case added && known:
		return runChanged
	case added:
		return runNew
	}
	return runSame
}

func (r *SmartRunReport) compareCheckedServices(before runFacts) {
	stage := r.stage(db.ScanDecision{Stage: db.StageServices})
	if stage.State != db.RunDone || stage.observed == nil {
		return
	}
	for _, c := range stage.serviceChanges(before) {
		old, current := c.old, c.current
		if strings.HasPrefix(current, runWebServer) {
			current = upperFirst(current)
		}
		if strings.HasPrefix(old, runWebServer) {
			old = upperFirst(old)
		}
		numbers := make([]int, 0, len(c.ports))
		for _, key := range c.ports {
			numbers = append(numbers, key.port)
		}
		numbers = slices.Compact(numbers)
		label := fmt.Sprintf("Service on port %d", numbers[0])
		switch {
		case len(numbers) > 1:
			same := old == current
			label, current = "Services", fmt.Sprintf("%s on %d ports", current, len(numbers))
			if same {
				old = current
			}
		case len(c.ports) == 1:
			label += "/" + c.ports[0].protocol
		}
		r.compareValue(label, old, current)
	}
}
