package identity

import (
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/anstrom/scanorama/internal/capability"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/oui"
	"github.com/anstrom/scanorama/internal/structured"
)

// The functions here read one observed value at a time with the reviewed hints and
// return the hardware products it points to, none if no hint knows it. Whether the
// values of a host agree is up to the Resolver. role is the device type of the host
// and vendor the one of its network adapter, "" if unknown.

// ReplyTarget reads what a device said about itself in one reply. A model outside the
// catalog is a label. A reply that names a model of another manufacturer than that of
// the adapter comes from software.
func (r *DeviceRecognition) ReplyTarget(reply structured.Reply, vendor string) Target {
	model := devicetype.MDNSModelName(reply.Fields["model"])
	if model != reply.Fields["model"] {
		reply.Fields = maps.Clone(reply.Fields)
		reply.Fields["model"] = model
	}
	match, _, consistent := r.StructuredModel([]structured.Reply{reply})
	switch {
	case !consistent || !r.AcceptsVendor(match.DeviceID, vendor):
		return Target{}
	case match.Model != "" || match.DeviceID != "" &&
		(reply.Source == mdnsServiceSource || capability.ReportsDeviceInformation(reply.Source)):
		return Target{ProductID: r.HardwareID(match)}
	case !reply.ReportsHardware() &&
		(reply.Source != mdnsServiceSource || !devicetype.MDNSHardwareService(reply.Fields["type"])):
		return Target{}
	}
	// The same exact model may appear on the device and its services.
	// Hostname shortcuts never apply here.
	if models := r.models[modelKey(model)]; len(models) == 1 {
		return Target{ProductID: r.HardwareID(models[0])}
	}
	// Keep even a model that cannot be shown. It can still contradict
	// another report. The resolver validates the text before display.
	return Target{Label: model}
}

// AcceptsProductVendor checks the reviewed family restrictions even when
// a catalog alias supplies the product instead of a protocol identifier.
func (r *DeviceRecognition) AcceptsProductVendor(product, vendor string) bool {
	for p := r.byID[product]; p != nil; p = r.byID[p.Relations.Parent] {
		if !r.AcceptsVendor(p.ID, vendor) {
			return false
		}
	}
	return true
}

var modelText = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} ._+,()/:-]*$`)

// A model field can contain a labeled serial or an embedded MAC.
// Ignore punctuation when looking for long identifier runs.
var (
	identifierLabel = regexp.MustCompile(`(?i)\b(?:s/?n|serial(?:\s*(?:no|number))?|mac(?:\s*address)?)\b`)
	identifierRun   = regexp.MustCompile(`(?i)[a-f0-9]{12}`)
)

// ValidReportedModel screens model text before storage and again before display.
func ValidReportedModel(model string) bool {
	if !validLabel(model) || !modelText.MatchString(model) ||
		identifierLabel.MatchString(strings.ReplaceAll(model, "_", " ")) {
		return false
	}
	compact := strings.Map(func(c rune) rune {
		if unicode.IsLetter(c) || unicode.IsNumber(c) {
			return c
		}
		return -1
	}, model)
	return !identifierRun.MatchString(compact)
}

// CorroboratesName requires a reviewed adapter mapping or the catalog brand
// as a whole word in the adapter maker. A typo match alone is never enough.
func (r *DeviceRecognition) CorroboratesName(role, name, vendor, product string) bool {
	p := r.byID[product]
	if p == nil || !KnownVendor(vendor) {
		return false
	}
	label, _, _ := strings.Cut(strings.TrimSpace(name), ".")
	if p.Model != "" {
		// ModelCandidates can strip an instance suffix or correct a typo.
		// Only the complete label can confirm a model.
		if r.ambiguous[product] || strings.Trim(label, "-_ ") != label {
			return false
		}
		matches := r.models[modelKey(label)]
		if !slices.ContainsFunc(matches, func(m ModelMatch) bool { return r.HardwareID(m) == product }) {
			return false
		}
	} else if !slices.ContainsFunc(r.brands[role], func(h brandHint) bool {
		return h.confirmFamily && h.matchesName(label, vendor) &&
			r.HardwareID(ModelMatch{DeviceID: h.deviceID}) == product
	}) {
		return false
	}
	return r.corroboratesAdapter(role, vendor, product, p.Relations.Parent, p.Vendor)
}

func (r *DeviceRecognition) corroboratesAdapter(role, vendor, product, parent, brand string) bool {
	if adapter := r.AdapterProduct(role, vendor); adapter != "" {
		return adapter == product || adapter == parent
	}
	return VendorMatchesBrand(vendor, brand)
}

func vendorWords(vendor string) []string {
	return strings.FieldsFunc(vendor, func(c rune) bool { return !unicode.IsLetter(c) && !unicode.IsDigit(c) })
}

// VendorMatchesBrand accepts the full registered name or a whole brand word.
func VendorMatchesBrand(vendor, brand string) bool {
	words := vendorWords(vendor)
	return slices.ContainsFunc(words, func(word string) bool { return strings.EqualFold(word, brand) }) ||
		strings.EqualFold(strings.TrimSpace(vendor), brand)
}

// KnownVendor excludes the display labels used when a MAC has no maker.
func KnownVendor(vendor string) bool {
	vendor = strings.TrimSpace(vendor)
	return vendor != "" && !oui.IsPlaceholder(vendor) && !strings.EqualFold(vendor, "unknown")
}

// CertificateProducts reads the issuer of a certificate and its names, which have to
// be known as names of the host.
func (r *DeviceRecognition) CertificateProducts(role, issuer string, names []string, vendor string) []string {
	var products []string
	if brand, ok := r.IssuerBrand(role, []string{issuer}); ok {
		products = r.appendProduct(products, ModelMatch{DeviceID: brand})
	}
	for _, name := range names {
		products = r.appendName(products, role, name, vendor)
	}
	return products
}

// NameProducts reads the name that a host gives itself.
func (r *DeviceRecognition) NameProducts(role, name, vendor string) []string {
	return r.appendName(nil, role, name, vendor)
}

func (r *DeviceRecognition) appendName(products []string, role, name, vendor string) []string {
	id := r.matchBrandName(role, name, vendor)
	products = r.appendProduct(products, ModelMatch{DeviceID: id})
	return r.appendModel(products, name, vendor)
}

// AdapterProduct is the product that a reviewed hint names for an adapter vendor, or
// "". Most vendors have none: an adapter alone does not tell what it is built into.
func (r *DeviceRecognition) AdapterProduct(role, vendor string) string {
	var id string
	for _, hint := range r.adapters[role] {
		if !hint.pattern.MatchString(strings.TrimSpace(vendor)) {
			continue
		}
		if id != "" && id != hint.deviceID {
			return ""
		}
		id = hint.deviceID
	}
	return r.HardwareID(ModelMatch{DeviceID: id})
}

// CorporateProduct is the brand that a company behind the certificate issuers of a
// host is best known for, or "". It is a guess for a host without any other hint.
func (r *DeviceRecognition) CorporateProduct(role string, issuers []string) string {
	return r.HardwareID(ModelMatch{DeviceID: r.CorporationFor(role, issuers).Suggest})
}

// appendModel adds the model that a name stands for. The vendor can only choose
// between several.
func (r *DeviceRecognition) appendModel(products []string, name, vendor string) []string {
	models := r.ModelCandidates(name)
	if len(models) > 1 {
		models = slices.DeleteFunc(models, func(m ModelMatch) bool {
			return !strings.EqualFold(r.Vendor(m.DeviceID), strings.TrimSpace(vendor))
		})
	}
	if len(models) != 1 {
		return products
	}
	return r.appendProduct(products, models[0])
}

func (r *DeviceRecognition) appendProduct(products []string, m ModelMatch) []string {
	hardware, err := r.Resolve(m)
	if err != nil || slices.Contains(products, hardware.ID) {
		return products
	}
	return append(products, hardware.ID)
}

// HardwareModels matches an entire model against the catalog's reviewed
// hardware names. A family name on its own is not a model.
func (c *Catalog) HardwareModels(value string) []string {
	var models []string
	claims := c.Recognize(Observation{Evidence: []Evidence{{Signal: hardwareSignal, Name: value}}})
	for i := range claims {
		if p := c.byID[claims[i].Product]; p.Model != "" {
			models = append(models, p.ID)
		}
	}
	return models
}
