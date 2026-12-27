package handlers

import (
	"context"
	"sync"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/products"
	"github.com/anstrom/scanorama/internal/services"
)

// HostProductSummary intentionally excludes evidence, versions and operator notes.
type HostProductSummary struct {
	ProductID    string `json:"product_id" validate:"required"`
	Kind         string `json:"kind" validate:"required" enums:"device,hardware,os,software"`
	Name         string `json:"name" validate:"required"`
	Manufacturer string `json:"manufacturer,omitempty"`
	Model        string `json:"model,omitempty"`
	// DetectionSource identifies the observed name used to infer a brand or model.
	DetectionSource string `json:"detection_source,omitempty" enums:"mdns,ptr,cert"`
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
	items   map[uuid.UUID]db.HostProducts
	catalog func() *products.Catalog
}

// singleHostProducts keeps single-host reads and mutation responses consistent.
func (h *HostHandler) singleHostProducts(
	ctx context.Context, host *db.Host, inputs *services.IdentityInputs,
) []HostProductSummary {
	summaries := h.loadHostProducts(ctx, []*db.Host{host})
	return summaries.forHost(host, inputs)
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
	return &hostProductPage{items: items, catalog: sync.OnceValue(func() *products.Catalog {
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
		DeviceType: stringValue(host.DeviceType), Vendor: stringValue(host.Vendor),
		MDNSModel: stringValue(host.MDNSModel), ConfirmedID: item.ConfirmedID,
	})
	if device.ProductID != "" {
		out = append(out, device)
	}
	for i := range item.Current {
		p := &item.Current[i]
		if p.ID == device.ProductID {
			continue
		}
		out = append(out, HostProductSummary{
			ProductID: p.ID, Kind: string(p.Kind), Name: p.Name, Manufacturer: p.Vendor, Model: p.Model,
		})
	}
	return out
}

// A specific operator model takes precedence. A brand-only answer can
// still be refined from the current names without changing the saved answer.
func (page *hostProductPage) device(
	item db.HostProducts, inputs *services.IdentityInputs, hints services.DeviceHints,
) HostProductSummary {
	if item.Declined {
		return HostProductSummary{}
	}
	id, model := item.ConfirmedID, item.Model
	var source services.Source
	catalog := page.catalog()
	if catalog != nil && model == "" {
		match, from := inputs.DetectDevice(catalog, hints)
		if id == "" || (id == match.ProductID && match.Model != "") {
			id, model, source = match.ProductID, match.Model, from
		}
	}
	if id == "" {
		return HostProductSummary{}
	}
	device := HostProductSummary{ProductID: id, Kind: "device", Name: id, Model: model, DetectionSource: string(source)}
	if catalog != nil {
		if p, ok := catalog.FindProduct(id); ok {
			device.Name, device.Manufacturer = p.Name, p.Manufacturer
			if source != "" && model == "" {
				device.Name = p.Manufacturer
			}
		}
	}
	return device
}
