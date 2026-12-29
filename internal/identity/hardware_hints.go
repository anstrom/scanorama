package identity

import (
	"slices"
	"strings"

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
	match, _, consistent := r.StructuredModel([]structured.Reply{reply})
	switch {
	case !consistent || !r.AcceptsVendor(match.DeviceID, vendor):
		return Target{}
	case match.DeviceID != "":
		return Target{ProductID: r.HardwareID(match)}
	case !reply.ReportsHardware():
		return Target{}
	}
	if products := r.appendModel(nil, reply.Fields["model"], vendor); len(products) > 0 {
		return Target{ProductID: products[0]}
	}
	model, _, _ := strings.Cut(reply.Fields["model"], "@") // the color of some Macs
	if model = strings.TrimSpace(model); !validLabel(model) {
		return Target{}
	}
	return Target{Label: model}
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
	products = r.appendProduct(products, ModelMatch{DeviceID: r.MatchBrandName(role, name)})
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
