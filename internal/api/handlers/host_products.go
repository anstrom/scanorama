package handlers

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"sync"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
	"github.com/anstrom/scanorama/internal/products"
	"github.com/anstrom/scanorama/internal/services"
)

// HostMDNSService is an advertised endpoint, not a verified open port.
type HostMDNSService struct {
	Type  string `json:"type" validate:"required"`
	Port  uint16 `json:"port" validate:"required"`
	Model string `json:"model,omitempty"`
}

func advertisedServices(item db.HostProducts) []HostMDNSService {
	var rows []HostMDNSService
	for _, reply := range item.Structured {
		if reply.Source != "mdns.service" {
			continue
		}
		port, err := strconv.ParseUint(reply.Fields["port"], 10, 16)
		if err != nil || port == 0 || reply.Fields["type"] == "" {
			continue
		}
		rows = append(rows, HostMDNSService{Type: reply.Fields["type"], Port: uint16(port),
			Model: reply.Fields["model"]})
	}
	slices.SortFunc(rows, func(a, b HostMDNSService) int {
		return cmp.Or(cmp.Compare(a.Type, b.Type), cmp.Compare(a.Port, b.Port), cmp.Compare(a.Model, b.Model))
	})
	return slices.Compact(rows)
}

const deviceProductKind = "device"

// HostProductSummary intentionally excludes evidence, versions and operator notes.
type HostProductSummary struct {
	ProductID    string `json:"product_id" validate:"required"`
	Kind         string `json:"kind" validate:"required" enums:"device,hardware,os,software"`
	Name         string `json:"name" validate:"required"`
	Manufacturer string `json:"manufacturer,omitempty"`
	Model        string `json:"model,omitempty"`
	// HardwareProductID references the descriptive hardware catalog for a name match.
	HardwareProductID string `json:"hardware_product_id,omitempty"`
	// DetectionSource identifies the name service or reviewed plugin that suggested this device.
	DetectionSource string `json:"detection_source,omitempty"`
}

type hostProductReader interface {
	HostProducts(context.Context, []uuid.UUID) (map[uuid.UUID]db.HostProducts, error)
}

type hostProductLoader struct {
	reader  hostProductReader
	catalog *ProductsHandler
}

// WithHostProducts shares the same authenticated catalog snapshot as /products.
func (h *HostHandler) WithHostProducts(reader hostProductReader, catalog *ProductsHandler) *HostHandler {
	h.productSummaries = &hostProductLoader{reader: reader, catalog: catalog}
	return h
}

type hostProductPage struct {
	items       map[uuid.UUID]db.HostProducts
	catalog     func() *products.Catalog
	publicOnly  bool
	recognition *identity.DeviceRecognition
}

func (page *hostProductPage) deviceRules() (*identity.DeviceRecognition, error) {
	if page.recognition != nil {
		return page.recognition, nil
	}
	return identity.DefaultDeviceRecognition()
}

// currentHost supplies the same live evidence to hardware inference,
// model matching and display. Never mutate the repository's display cache.
func (page *hostProductPage) currentHost(host *db.Host) *db.Host {
	var item db.HostProducts
	if page != nil {
		item = page.items[host.ID]
	}
	current := db.CurrentMDNSModel(item.Structured)
	if current == "" && host.MDNSModel == nil && item.MDNSName == "" && item.OSFamily == "" &&
		len(item.PlatformCertificates) == 0 {
		return host
	}
	copyHost := *host
	copyHost.PlatformCertificates, copyHost.CurrentMDNSName = item.PlatformCertificates, item.MDNSName
	copyHost.CurrentOSFamily, copyHost.MDNSModel = item.OSFamily, nil
	if current != "" {
		copyHost.MDNSModel = &current
	}
	return &copyHost
}

func (page *hostProductPage) apply(resp *HostResponse, host *db.Host, inputs *services.IdentityInputs) {
	resp.Products = page.forHost(host, inputs)
	if page != nil {
		resp.MDNSServices = advertisedServices(page.items[host.ID])
	}
	resp.DeviceSuggestionsDisabled = page == nil || page.items[host.ID].Declined
	if resp.DeviceSuggestionsDisabled {
		return
	}
	// A weaker client-side guess must not undo a model conflict or a private override.
	item := page.items[host.ID]
	if len(item.Structured) > 0 || len(item.CertIssuers) > 0 {
		r, err := page.deviceRules()
		if err != nil {
			resp.DeviceSuggestionsDisabled = true
			return
		}
		company := r.CorporationFor(stringValue(host.DeviceType), item.CertIssuers)
		resp.IssuerOrganization, resp.RelatedBrands = company.Name, company.Brands
		if len(resp.Products) > 0 && resp.Products[0].Kind == deviceProductKind {
			return
		}
		match, _, consistent := r.StructuredModel(item.Structured)
		brand, ok := r.IssuerBrand(stringValue(host.DeviceType), item.CertIssuers)
		resp.DeviceSuggestionsDisabled = !consistent || match.DeviceID != "" || !ok || brand != "" ||
			company.Suggest != ""
	}
}

func (h *HostHandler) loadHostProducts(ctx context.Context, hosts []*db.Host) *hostProductPage {
	loader := h.productSummaries
	if loader == nil || len(hosts) == 0 {
		return nil
	}
	if caller, _ := privateCatalogCaller(ctx); loader.catalog.AuthEnabled && caller == "" {
		return nil
	}
	ids := make([]uuid.UUID, len(hosts))
	for i, host := range hosts {
		ids[i] = host.ID
	}
	items, err := loader.reader.HostProducts(ctx, ids)
	if err != nil {
		h.logger.WarnContext(ctx, "failed to load host products", "error", err)
		return nil
	}
	return &hostProductPage{items: items, publicOnly: !loader.catalog.AuthEnabled,
		catalog: sync.OnceValue(func() *products.Catalog {
			catalog, err := loader.catalog.Catalog()
			if err != nil {
				h.logger.WarnContext(ctx, "product catalog unavailable")
				return nil
			}
			return catalog
		})}
}

func (page *hostProductPage) forHost(host *db.Host, inputs *services.IdentityInputs) []HostProductSummary {
	if page == nil {
		return []HostProductSummary{}
	}
	item := page.items[host.ID]
	out := make([]HostProductSummary, 0, len(item.Current)+1)
	device := page.device(item, inputs, services.DeviceHints{
		CertIssuers: item.CertIssuers,
		DeviceType:  stringValue(host.DeviceType), Vendor: stringValue(host.Vendor),
		MDNSModel: stringValue(host.MDNSModel), ConfirmedID: item.ConfirmedID, Structured: item.Structured,
	})
	if device.ProductID != "" {
		out = append(out, device)
	}
	hardwareID := device.HardwareProductID
	if len(item.Current) > 0 && hardwareID == "" && item.Model != "" {
		hardwareID = page.confirmedHardwareID(item.ConfirmedID, item.Model)
	}
	for i := range item.Current {
		p := &item.Current[i]
		if p.Kind == productcatalog.Hardware && (p.ID == device.ProductID || p.ID == hardwareID) {
			continue
		}
		out = append(out, HostProductSummary{
			ProductID: p.ID, Kind: string(p.Kind), Name: p.Name, Manufacturer: p.Vendor, Model: p.Model,
		})
	}
	return out
}

// Deduplicate a saved choice by exact ID and model only. Never fuzzy-match a manual value.
func (page *hostProductPage) confirmedHardwareID(id, model string) string {
	r, err := page.deviceRules()
	c := page.catalog()
	if err != nil || c == nil || !useDeviceHints(c, r, id) {
		return ""
	}
	return r.HardwareID(identity.ModelMatch{DeviceID: id, Model: model})
}

// A specific operator model takes precedence. A brand-only answer can
// still be refined from the current names without changing the saved answer.
func (page *hostProductPage) device(
	item db.HostProducts, inputs *services.IdentityInputs, hints services.DeviceHints,
) HostProductSummary {
	if item.Declined {
		return HostProductSummary{}
	}
	catalog := page.catalog()
	if page.publicOnly && item.ConfirmedID != "" {
		// An ID that the bundled catalog doesn't have can name a private product.
		if catalog == nil {
			return HostProductSummary{}
		}
		if _, ok := catalog.FindProduct(item.ConfirmedID); !ok {
			return HostProductSummary{}
		}
	}
	if catalog != nil && item.Model == "" {
		if inferred := page.detectHardware(catalog, &item, inputs, hints); inferred.ProductID != "" {
			return inferred
		}
	}
	if item.ConfirmedID == "" {
		return HostProductSummary{}
	}
	device := HostProductSummary{ProductID: item.ConfirmedID, Kind: deviceProductKind,
		Name: item.ConfirmedID, Model: item.Model}
	if catalog != nil {
		if p, ok := catalog.FindProduct(item.ConfirmedID); ok {
			device.Name, device.Manufacturer = p.Name, p.Manufacturer
		}
	}
	return device
}

// currentCertSubjects keeps the names of certificates that may still identify
// the host. The others remain names of the host, but say nothing about what
// answers there now.
func currentCertSubjects(subjects []services.CertSubject, current []string) []services.CertSubject {
	return slices.DeleteFunc(slices.Clone(subjects), func(subject services.CertSubject) bool {
		key := certNameKey(subject.Name)
		return !slices.ContainsFunc(current, func(name string) bool { return certNameKey(name) == key })
	})
}

// detectHardware uses the names in inputs that may still identify the host. The mDNS
// name and the certificate names there are the last ones known, for display, and so is
// a hostname that came from mDNS.
func (page *hostProductPage) detectHardware(
	catalog *products.Catalog, item *db.HostProducts, inputs *services.IdentityInputs, hints services.DeviceHints,
) HostProductSummary {
	r, err := page.deviceRules()
	if err != nil {
		return HostProductSummary{}
	}
	current := *inputs
	current.CertSubjects = currentCertSubjects(inputs.CertSubjects, item.CertDNSNames)
	if current.HostnameSource == services.SourceMDNS {
		current.Hostname = nil
	}
	current.MDNSName = nil
	if item.MDNSName != "" {
		current.MDNSName = &item.MDNSName
	}
	match, from := current.DetectDevice(r, hints)
	if !useDeviceHints(catalog, r, match.DeviceID) || (hints.ConfirmedID != "" && match.Model == "") {
		return HostProductSummary{}
	}
	if hints.ConfirmedID != "" && !useDeviceHints(catalog, r, hints.ConfirmedID) {
		return HostProductSummary{}
	}
	hardware, err := r.Resolve(match)
	if err != nil {
		return HostProductSummary{}
	}
	name := hardware.Vendor
	if match.Model == "" && hardware.Family != "" {
		name = hardware.Vendor + " " + hardware.Family
	} else if r.IsFamily(match.DeviceID) {
		if product, ok := catalog.FindProduct(match.DeviceID); ok {
			name = product.Name
		}
	}
	productID := match.DeviceID
	if hints.ConfirmedID != "" {
		productID = hints.ConfirmedID
	}
	return HostProductSummary{
		ProductID: productID, HardwareProductID: hardware.ID, Kind: deviceProductKind,
		Name: name, Manufacturer: hardware.Vendor, Model: hardware.Model, DetectionSource: string(from),
	}
}
