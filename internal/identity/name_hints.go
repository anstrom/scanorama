package identity

import (
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"regexp"
	"regexp/syntax"
	"slices"
	"strconv"
	"strings"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/oui"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

// Name hints match the first DNS label with independent evidence.
// A named mac capture must equal the adapter address or its last five
// bytes. Three bytes suffice only alongside an explicit adapter maker.
type nameHint struct {
	Product              string   `yaml:"product"`
	DeviceType           string   `yaml:"device_type"`
	Name                 string   `yaml:"name"`
	Pattern              string   `yaml:"pattern"`
	AdapterVendors       []string `yaml:"adapter_vendors"`
	MACPrefixes          []string `yaml:"mac_prefixes"`
	OrIssuer             string   `yaml:"or_issuer"`
	ConfirmFamily        bool     `yaml:"confirm_family"`
	SuggestWithoutVendor bool     `yaml:"suggest_without_vendor"`
	RequiredOpenPort     string   `yaml:"required_open_port"`
	port                 devicetype.Port
	brand                string
	pattern              *regexp.Regexp
	macGroup             int
}

var macSuffix = regexp.MustCompile(`^(?:[0-9a-f]{6}|[0-9a-f]{10}(?:[0-9a-f]{2})?)$`)
var macPrefix = regexp.MustCompile(`^[0-9a-f]{6,11}$`)

func (r *DeviceRecognition) indexNames(hints []nameHint) error {
	for i := range hints {
		h := &hints[i]
		if err := h.compile(r.byID[h.Product]); err != nil {
			return fmt.Errorf("name hint %q: %w", h.Product, err)
		}
		if h.DeviceType != "" {
			// Role-specific names also apply to verified certificate names.
			// Use the existing brand and family confirmation paths.
			r.brands[h.DeviceType] = append(r.brands[h.DeviceType], brandHint{
				deviceID: h.Product, pattern: h.pattern, name: h.Name,
				adapterVendors: h.AdapterVendors, confirmFamily: h.ConfirmFamily,
			})
			continue
		}
		if h.ConfirmFamily && r.byID[h.Product].Model != "" {
			h.ConfirmFamily = !r.ambiguous[h.Product] && !r.hasLongerModel(h.Product, h.Name)
		}
		r.names = append(r.names, *h)
	}
	return nil
}

func (h *nameHint) compile(p *productcatalog.Product) error {
	if p == nil || p.Kind != productcatalog.Hardware {
		return errors.New("expected a hardware product")
	}
	if err := h.compileLabel(); err != nil {
		return err
	}
	if p.Model != "" && !h.namesFamily(p) {
		return errors.New("expected a family or the complete product name")
	}
	if h.RequiredOpenPort != "" {
		return h.compilePort(p)
	}
	if h.DeviceType != "" && (!devicetype.Valid(h.DeviceType) || h.DeviceType == string(devicetype.Unknown) ||
		p.Model != "" || h.SuggestWithoutVendor || len(h.MACPrefixes) != 0 || h.macGroup > 0) {
		return errors.New("role-specific family hints require adapter vendors only")
	}
	return h.validateAdapter(p.Vendor)
}

func (h *nameHint) compilePort(p *productcatalog.Product) error {
	port, err := parseNamePort(h.RequiredOpenPort)
	if err != nil {
		return err
	}
	if p.Model != "" || h.DeviceType != "" || len(h.MACPrefixes) != 0 ||
		h.macGroup > 0 || h.OrIssuer != "" || h.ConfirmFamily || h.SuggestWithoutVendor {
		return errors.New("port-corroborated names require a family and no other corroboration rule")
	}
	// Additional makers may supply modules for the brand. They do not corroborate the name.
	makers := []string{p.Vendor}
	for _, vendor := range h.AdapterVendors {
		if strings.TrimSpace(vendor) != vendor || !KnownVendor(vendor) || matchesPortNameMaker(vendor, makers) {
			return fmt.Errorf("invalid or redundant adapter vendor %q", vendor)
		}
		makers = append(makers, vendor)
	}
	h.port, h.brand = port, p.Vendor
	return nil
}

func parseNamePort(key string) (devicetype.Port, error) {
	raw, protocol, _ := strings.Cut(key, "/")
	port, err := strconv.ParseUint(raw, 10, 16)
	if err != nil || port == 0 || strconv.FormatUint(port, 10) != raw || protocol != "tcp" && protocol != udpTransport {
		return devicetype.Port{}, fmt.Errorf("invalid required open port %q", key)
	}
	return devicetype.Port{Number: int(port), Protocol: protocol}, nil
}

// A top-level product may already have a model code (GWY-01). Keep its
// complete family name eligible, but never match the code or a child model.
func (h *nameHint) namesFamily(p *productcatalog.Product) bool {
	name := modelKey(h.Name)
	return p.Relations.Parent == "" && len(h.MACPrefixes) == 0 &&
		name == modelKey(p.Name) && !strings.Contains(name, modelKey(p.Model))
}

func (h *nameHint) compileLabel() error {
	if (h.Name == "") == (h.Pattern == "") || strings.TrimSpace(h.Name) != h.Name || strings.Contains(h.Name, ".") {
		return errors.New("expected one name or pattern")
	}
	expr := h.Pattern
	if h.Name != "" {
		expr = "^" + regexp.QuoteMeta(h.Name) + "$"
	}
	tree, err := syntax.Parse(expr, syntax.Perl)
	if err != nil || tree.Op != syntax.OpConcat || tree.Sub[0].Op != syntax.OpBeginText ||
		tree.Sub[len(tree.Sub)-1].Op != syntax.OpEndText {
		return fmt.Errorf("expected an anchored pattern %q", expr)
	}
	h.pattern, err = regexp.Compile("(?i)" + expr)
	if err != nil || h.pattern.MatchString("") {
		return fmt.Errorf("invalid or empty pattern %q", expr)
	}
	h.macGroup = h.pattern.SubexpIndex("mac")
	return nil
}

func (h *nameHint) validateAdapter(brand string) error {
	for _, prefix := range h.MACPrefixes {
		if !macPrefix.MatchString(prefix) {
			return fmt.Errorf("invalid MAC prefix %q", prefix)
		}
	}
	if len(h.MACPrefixes) == 0 && (h.OrIssuer != "" || len(h.AdapterVendors) == 0 && h.macGroup <= 0) {
		return errors.New("expected adapter vendors, MAC prefixes or a MAC capture")
	}
	if h.SuggestWithoutVendor && !h.ConfirmFamily || h.ConfirmFamily && (h.Name == "" || len(h.AdapterVendors) == 0) {
		return errors.New("confirmation requires an exact name and adapter vendors")
	}
	for _, vendor := range h.AdapterVendors {
		// A registered name can start with a multiword brand. This only
		// validates the configured vendor, matches still require the full name.
		prefix := strings.HasPrefix(strings.ToLower(vendor), strings.ToLower(brand)+" ")
		if !VendorMatchesBrand(vendor, brand) && !prefix {
			return fmt.Errorf("unrelated adapter vendor %q", vendor)
		}
	}
	return nil
}

func matchesVendor(vendors []string, vendor string) bool {
	return slices.ContainsFunc(vendors, func(v string) bool { return strings.EqualFold(v, strings.TrimSpace(vendor)) })
}

func (h *nameHint) matches(label, mac string, issuers []string) bool {
	if h.macGroup > 0 {
		parts := h.pattern.FindStringSubmatch(label)
		if len(parts) <= h.macGroup || !h.matchesMAC(parts[h.macGroup], mac) {
			return false
		}
	} else if !h.pattern.MatchString(label) {
		return false
	}
	if len(h.MACPrefixes) == 0 {
		return true
	}
	address := adapterHex(mac)
	return slices.ContainsFunc(h.MACPrefixes, func(prefix string) bool { return strings.HasPrefix(address, prefix) }) ||
		h.OrIssuer != "" && slices.ContainsFunc(issuers, func(cn string) bool {
			return strings.EqualFold(strings.TrimSpace(cn), h.OrIssuer)
		})
}

func (h *nameHint) matchesMAC(suffix, mac string) bool {
	const shortSuffix = 6
	return macSuffix.MatchString(suffix) && strings.HasSuffix(adapterHex(mac), suffix) &&
		(len(suffix) != shortSuffix || len(h.AdapterVendors) != 0)
}

// ObservedName returns only a product ID and whether its maker confirmed
// the complete name. Never carry a PIN or address into the device answer.
func (r *DeviceRecognition) ObservedName(name, vendor, mac string, issuers []string) (string, bool) {
	label, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(name)), ".")
	var product string
	var confirmed bool
	for i := range r.names {
		h := &r.names[i]
		if h.RequiredOpenPort != "" || !h.matches(label, mac, issuers) {
			continue
		}
		agrees := matchesVendor(h.AdapterVendors, vendor)
		if len(h.AdapterVendors) > 0 && !agrees && !h.SuggestWithoutVendor {
			continue
		}
		if product != "" && product != h.Product {
			return "", false
		}
		product, confirmed = h.Product, confirmed || h.ConfirmFamily && agrees
	}
	return product, confirmed
}

// RequiredNamePorts lists the listeners that can corroborate a name rule.
// Callers can use it to include candidates in a batched resolution.
func (r *DeviceRecognition) RequiredNamePorts() []devicetype.Port {
	var ports []devicetype.Port
	for i := range r.names {
		port := r.names[i].port
		if port.Number != 0 && !slices.Contains(ports, port) {
			ports = append(ports, port)
		}
	}
	return ports
}

// PortNameReports interprets the name alone. The resolver checks the other
// observation before any of these reports can compete for a hardware answer.
func (r *DeviceRecognition) PortNameReports(name, vendor, mac string, base *Report) []*Report {
	label, _, _ := strings.Cut(strings.TrimSpace(name), ".")
	var reports []*Report
	for i := range r.names {
		h := &r.names[i]
		if h.port.Number == 0 || !h.pattern.MatchString(label) {
			continue
		}
		if !h.allowsPortNameAdapter(vendor, mac) {
			continue
		}
		report := *base
		report.Target = Target{ProductID: h.Product}
		report.Service, report.Strength, report.portName = h.Product, strengthPortName, h
		reports = append(reports, &report)
	}
	return reports
}

func (h *nameHint) allowsPortNameAdapter(vendor, mac string) bool {
	return mac == "" || oui.IsLocallyAdministered(mac) || !KnownVendor(vendor) ||
		vendorMatchesPortBrand(vendor, h.brand) || matchesPortNameMaker(vendor, h.AdapterVendors)
}

func matchesPortNameMaker(vendor string, makers []string) bool {
	return slices.ContainsFunc(makers, func(maker string) bool { return vendorMatchesPortBrand(vendor, maker) })
}

func vendorMatchesPortBrand(vendor, maker string) bool {
	if VendorMatchesBrand(vendor, maker) {
		return true
	}
	// A multiword maker such as Hon Hai must match a contiguous phrase.
	phrase := vendorWords(maker)
	if len(phrase) < 2 {
		return false
	}
	words := vendorWords(vendor)
	for end := len(phrase); end <= len(words); end++ {
		if slices.EqualFunc(words[end-len(phrase):end], phrase, strings.EqualFold) {
			return true
		}
	}
	return false
}

func adapterHex(mac string) string {
	const macBytes = 6
	addr, err := net.ParseMAC(mac)
	if err != nil || len(addr) != macBytes {
		return ""
	}
	return hex.EncodeToString(addr)
}
