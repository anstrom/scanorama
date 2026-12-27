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
	return c.validateComposite()
}

func (c Catalog) validateTables() error {
	for name, table := range map[string]map[string]Weights{
		"port": c.Port, "category": c.Category, "mdns": c.MDNS, "os_family": c.OSFamily, "os_class": c.OSClass,
	} {
		if len(table) == 0 {
			return fmt.Errorf("empty %s", name)
		}
		for key, w := range table {
			if key == "" || !validWeights(w) || (name == "port" && !validPort(key)) {
				return fmt.Errorf("invalid %s entry %q", name, key)
			}
		}
	}
	return nil
}

func (c Catalog) validatePatterns() error {
	for fam, skip := range c.OSFamilyExclude {
		if c.OSFamily[fam] == nil || strings.TrimSpace(skip) == "" {
			return fmt.Errorf("invalid OS exclusion %q", fam)
		}
	}
	for model, typ := range c.MacModels {
		if model == "" || !slices.Contains(typeOrder, typ) || typ == Unknown {
			return fmt.Errorf("invalid model %q", model)
		}
	}
	for _, r := range c.OID {
		if r.Prefix == "" || !validWeights(r.Add) {
			return fmt.Errorf("invalid OID %q", r.Prefix)
		}
	}
	return c.validateModelPatterns()
}

func validKeywordOutput(group string, r KeywordRule) bool {
	if r.Hardware == "" {
		return validWeights(r.Add)
	}
	return group == "vendor" && r.Hardware == "virtual" && (r.Add == nil || validWeights(r.Add))
}

func (c Catalog) validateKeywords() error {
	for name, rows := range map[string][]KeywordRule{"vendor": c.Vendor, "text": c.Text, "title": c.Title} {
		if len(rows) == 0 {
			return fmt.Errorf("empty %s rules", name)
		}
		for i, r := range rows {
			if len(r.Keywords) == 0 || !validKeywordOutput(name, r) {
				return fmt.Errorf("invalid %s rule %d", name, i+1)
			}
			for _, k := range r.Keywords {
				if strings.TrimSpace(k) == "" {
					return fmt.Errorf("empty keyword in %s rule %d", name, i+1)
				}
			}
		}
	}
	return nil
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

func (c Catalog) validateComposite() error {
	g := c.Guest
	if c.OpenWrt.Banner == "" || len(g.HostCategories) == 0 || len(g.WebBanners) == 0 ||
		!slices.Contains(g.HostPorts, g.SSH) {
		return fmt.Errorf("missing composite signals")
	}
	for _, n := range []int{c.PhysicalNamePoints, c.MacModelPoints, c.NodePoints, c.MacPoints,
		c.OpenWrt.Points, g.Points, g.NICPoints, g.ServicePoints} {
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
	for _, p := range g.VirtualPrefixes {
		if !prefix.MatchString(p) {
			return fmt.Errorf("invalid MAC prefix %q", p)
		}
	}
	return nil
}
