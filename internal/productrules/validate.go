package productrules

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

func validPoints(n int) bool { return n > 0 && n <= 100 }

func validWeights(w Weights) bool {
	if len(w) == 0 {
		return false
	}
	for typ, n := range w {
		if !slices.Contains(typeOrder, typ) || typ == Unknown || !validPoints(n) {
			return false
		}
	}
	return true
}

func validPort(key string) bool {
	raw, proto, _ := strings.Cut(key, "/")
	n, err := strconv.ParseUint(raw, 10, 16)
	return err == nil && n > 0 && strconv.Itoa(int(n)) == raw && (proto == "tcp" || proto == "udp")
}

func (c Catalog) validate() error {
	if c.Version != 1 || len(c.MacModels) == 0 || len(c.OID) == 0 {
		return fmt.Errorf("unsupported or incomplete device catalog")
	}
	if err := c.validateTables(); err != nil {
		return err
	}
	if err := c.validateKeywords(); err != nil {
		return err
	}
	if err := c.validatePatterns(); err != nil {
		return err
	}
	if err := c.validateStructured(); err != nil {
		return err
	}
	if err := c.validatePlatforms(); err != nil {
		return err
	}
	return c.validateComposite()
}

func (c Catalog) validateStructured() error {
	id := regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	for i := range c.Structured {
		rule := &c.Structured[i]
		if !id.MatchString(string(rule.ID)) || !validWeights(rule.Add) {
			return fmt.Errorf("invalid structured rule %q", rule.ID)
		}
		if err := rule.Match.Validate(); err != nil {
			return fmt.Errorf("structured rule %q: %w", rule.ID, err)
		}
		for _, prior := range c.Structured[:i] {
			if prior.ID == rule.ID {
				return fmt.Errorf("duplicate structured rule ID %q", rule.ID)
			}
			if prior.Match.Overlaps(rule.Match) {
				return fmt.Errorf("structured rules %q and %q can score the same reply", prior.ID, rule.ID)
			}
		}
	}
	return nil
}

// Lookup keys are compared to normalized observations without case folding.
func validLookup(s string) bool {
	return s != "" && s == strings.ToLower(strings.TrimSpace(s))
}

// Allow underscores inside service names used in practice, but never
// instance labels, escapes or domains. DNS labels are at most 63 bytes.
var serviceType = regexp.MustCompile(`^_[a-z0-9]([a-z0-9_-]{0,60}[a-z0-9])?\._(tcp|udp)$`)

// ValidMDNSType checks a normalized DNS-SD service type without its domain.
func ValidMDNSType(name string) bool {
	return serviceType.MatchString(name)
}

// Threshold is the minimum score for a device type decision.
const Threshold = 40

// Merge hints into the browse table once, retaining their scoring policy.
func (c *Catalog) loadMDNSHints() error {
	for name, w := range c.MDNSHints {
		_, duplicate := c.MDNS[name]
		if duplicate || !ValidMDNSType(name) || !validWeights(w) || c.MDNS == nil {
			return fmt.Errorf("invalid or duplicate mDNS hint %q", name)
		}
		for _, points := range w {
			if points >= Threshold {
				return fmt.Errorf("mDNS hint %q reaches the classification threshold", name)
			}
		}
		c.MDNS[name] = w
	}
	return nil
}

func (c Catalog) validateMDNSKeys() error {
	for service, weights := range c.MDNS {
		// Only an explicit empty mapping opts into browsing without scoring.
		if !ValidMDNSType(service) || weights == nil || len(weights) > 0 && !validWeights(weights) {
			return fmt.Errorf("invalid mdns entry %q", service)
		}
	}
	if len(c.MDNS) == 0 {
		return fmt.Errorf("empty mdns")
	}
	for _, service := range c.MDNSHardwareServices {
		if len(c.MDNSModelKeys[service]) == 0 {
			return fmt.Errorf("missing mDNS model keys for %q", service)
		}
	}
	for service, keys := range c.MDNSModelKeys {
		if _, ok := c.MDNS[service]; !ok || len(keys) == 0 {
			return fmt.Errorf("invalid mDNS model service %q", service)
		}
		for _, key := range keys {
			if !validLookup(key) || strings.ContainsAny(key, "= ") {
				return fmt.Errorf("invalid mDNS model key %q", key)
			}
		}
	}
	return nil
}
func (c Catalog) validateTables() error {
	if err := c.validateMDNSKeys(); err != nil {
		return err
	}
	for name, table := range map[string]map[string]Weights{
		"port": c.Port, "category": c.Category, "os_family": c.OSFamily, "os_class": c.OSClass,
	} {
		if len(table) == 0 {
			return fmt.Errorf("empty %s", name)
		}
		for key, w := range table {
			if !validLookup(key) || !validWeights(w) || (name == "port" && !validPort(key)) {
				return fmt.Errorf("invalid %s entry %q", name, key)
			}
		}
	}
	return nil
}

func (c Catalog) validatePatterns() error {
	for fam, skip := range c.OSFamilyExclude {
		if c.OSFamily[fam] == nil || !validLookup(skip) {
			return fmt.Errorf("invalid OS exclusion %q", fam)
		}
	}
	for model, typ := range c.MacModels {
		if !validLookup(model) || !slices.Contains(typeOrder, typ) || typ == Unknown {
			return fmt.Errorf("invalid model %q", model)
		}
	}
	oid := regexp.MustCompile(`^\d+(\.\d+)+$`)
	seen := make(map[string]bool, len(c.OID))
	for _, r := range c.OID {
		if !oid.MatchString(r.Prefix) || seen[r.Prefix] || !validWeights(r.Add) {
			return fmt.Errorf("invalid or duplicate OID %q", r.Prefix)
		}
		seen[r.Prefix] = true
	}
	return c.validateModelPatterns()
}

const vendorGroup = "vendor"

func validKeywordOutput(group string, r KeywordRule) bool {
	if group != vendorGroup && (len(r.Exclude) > 0 || len(r.IncludesText) > 0 || len(r.IncludesHostname) > 0) {
		return false
	}
	if r.Hardware == "" {
		return validWeights(r.Add)
	}
	return group == vendorGroup && r.Hardware == "virtual" && (r.Add == nil || validWeights(r.Add))
}

func (c Catalog) validateComponents() error {
	word := regexp.MustCompile("^[a-z]+$")
	for _, vendor := range c.Vendor {
		for _, name := range vendor.IncludesHostname {
			if len(vendor.IncludesText) == 0 || !word.MatchString(name) {
				return fmt.Errorf("invalid component hostname word %q", name)
			}
		}
		for _, key := range vendor.IncludesText {
			if vendor.Add[IoT] == 0 || !slices.ContainsFunc(c.Text, func(row KeywordRule) bool {
				return len(row.Add) == 1 && row.Add[IoT] > 0 && slices.Contains(row.Keywords, key)
			}) {
				return fmt.Errorf("invalid component keyword %q", key)
			}
		}
	}
	return nil
}

func (c Catalog) validateKeywords() error {
	for name, rows := range map[string][]KeywordRule{
		vendorGroup: c.Vendor, "text": c.Text, "title": c.Title, "cert_issuer": c.CertIssuer,
	} {
		if len(rows) == 0 {
			return fmt.Errorf("empty %s rules", name)
		}
		for i, r := range rows {
			if len(r.Keywords) == 0 || !validKeywordOutput(name, r) {
				return fmt.Errorf("invalid %s rule %d", name, i+1)
			}
			for _, k := range slices.Concat(r.Keywords, r.Exclude) {
				if strings.TrimSpace(k) == "" {
					return fmt.Errorf("empty keyword in %s rule %d", name, i+1)
				}
			}
		}
	}
	return c.validateComponents()
}

func (c Catalog) validateModelPatterns() error {
	for name, rows := range map[string][]PatternRule{"mdns_model": c.MDNSModel, "hostname": c.Hostname} {
		if len(rows) == 0 {
			return fmt.Errorf("empty %s rules", name)
		}
		for i, r := range rows {
			if !validWeights(r.Add) || r.Hardware != "" && (name != "mdns_model" || r.Hardware != "physical") {
				return fmt.Errorf("invalid %s rule %d", name, i+1)
			}
			if err := validatePattern(r.Pattern); err != nil {
				return fmt.Errorf("%s rule %d: %w", name, i+1, err)
			}
		}
	}
	return nil
}

func validatePattern(pattern string) error {
	re, err := regexp.Compile("(?i)" + pattern)
	if err != nil {
		return err
	}
	if re.MatchString("") {
		return fmt.Errorf("pattern matches empty input: %q", pattern)
	}
	return nil
}

func (c Catalog) validateCompositeSignals() error {
	g := c.Guest
	if len(c.PhysicalNames) == 0 || len(g.VirtualPrefixes) == 0 || len(g.GuestPrefixes) == 0 ||
		!slices.Contains(g.HostPorts, g.SSH) {
		return fmt.Errorf("missing composite signals")
	}
	for _, values := range [][]string{{c.OpenWrt.Banner}, g.HostCategories, g.WebBanners, g.OSFamilies} {
		if len(values) == 0 {
			return fmt.Errorf("missing composite keywords")
		}
		for _, v := range values {
			if !validLookup(v) {
				return fmt.Errorf("invalid composite keyword %q", v)
			}
		}
	}
	return nil
}

func (c Catalog) validateComposite() error {
	if err := c.validateCompositeSignals(); err != nil {
		return err
	}
	g := c.Guest
	for _, n := range []int{c.PhysicalNamePoints, c.MacModelPoints, c.NodePoints, c.MacPoints,
		c.OpenWrt.Points, c.ComponentPoints, g.Points, g.NICPoints, g.ServicePoints, g.OSPoints} {
		if !validPoints(n) {
			return fmt.Errorf("invalid composite points %d", n)
		}
	}
	for _, ports := range [][]string{{c.LockdownPort}, c.NodePorts, c.OpenWrt.RouterPorts, g.HostPorts, g.WebPorts} {
		if len(ports) == 0 {
			return fmt.Errorf("missing composite ports")
		}
		for _, p := range ports {
			if !validPort(p) {
				return fmt.Errorf("invalid composite port %q", p)
			}
		}
	}
	for _, pattern := range slices.Concat([]string{c.MacOSPattern, c.OpenWrt.Title, c.OpenWrt.OS}, c.PhysicalNames) {
		if err := validatePattern(pattern); err != nil {
			return err
		}
	}
	prefix := regexp.MustCompile("^[0-9a-f]{2}(:[0-9a-f]{2}){2}$")
	prefixes := slices.Concat(g.GuestPrefixes, g.VirtualPrefixes)
	for i, p := range prefixes {
		if !prefix.MatchString(p) || slices.Contains(prefixes[:i], p) {
			return fmt.Errorf("invalid MAC prefix %q", p)
		}
	}
	return nil
}

func (c Catalog) validatePlatforms() error {
	for _, r := range c.Platforms {
		if (r.Certificate != nil || r.OSProduct != "") && !validPlatformCertificate(r) {
			return fmt.Errorf("invalid certificate rule for %q", r.Name)
		}
		if strings.TrimSpace(r.Name) == "" || (r.Certificate == nil && len(r.Ports) < 2) {
			return fmt.Errorf("platform %q needs a name and at least two ports", r.Name)
		}
		seen := map[string]bool{}
		for _, p := range r.Ports {
			if !validPort(p) || seen[p] {
				return fmt.Errorf("platform %q has invalid or repeated port %q", r.Name, p)
			}
			seen[p] = true
		}
	}
	return nil
}

func validPlatformCertificate(r PlatformRule) bool {
	if len(r.Ports) != 1 || !strings.HasSuffix(r.Ports[0], "/tcp") || len(r.Certificate) < 2 {
		return false
	}
	for i, name := range r.Certificate {
		if !validLookup(name) || slices.Contains(r.Certificate[:i], name) {
			return false
		}
	}
	return true
}
