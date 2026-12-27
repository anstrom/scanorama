package handlers

import (
	"context"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/products"
)

// HostProductSummary intentionally excludes evidence, versions and operator notes.
type HostProductSummary struct {
	ProductID    string `json:"product_id" validate:"required"`
	Kind         string `json:"kind" validate:"required" enums:"device,hardware,os,software"`
	Name         string `json:"name" validate:"required"`
	Manufacturer string `json:"manufacturer,omitempty"`
	Model        string `json:"model,omitempty"`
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

// hostWithProducts keeps single-host reads and mutation responses consistent.
func (h *HostHandler) hostWithProducts(ctx context.Context, host *db.Host) HostResponse {
	resp := h.hostToResponse(host)
	summaries := h.loadHostProducts(ctx, []*db.Host{host})
	resp.Products = append(resp.Products, summaries[host.ID]...)
	return resp
}

func (h *HostHandler) loadHostProducts(ctx context.Context, hosts []*db.Host) map[uuid.UUID][]HostProductSummary {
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
	var catalog *products.Catalog
	for _, item := range items {
		if item.ConfirmedID != "" {
			catalog, err = loader.catalog.Catalog()
			if err != nil {
				h.logger.WarnContext(ctx, "product catalog unavailable")
			}
			break
		}
	}
	out := make(map[uuid.UUID][]HostProductSummary, len(items))
	for id, item := range items {
		out[id] = productSummaries(item, catalog)
	}
	return out
}

func productSummaries(item db.HostProducts, catalog *products.Catalog) []HostProductSummary {
	out := make([]HostProductSummary, 0, len(item.Current)+1)
	if id := item.ConfirmedID; id != "" {
		device := HostProductSummary{ProductID: id, Kind: "device", Name: id, Model: item.Model}
		if catalog != nil {
			if p, ok := catalog.FindProduct(id); ok {
				device.Name, device.Manufacturer = p.Name, p.Manufacturer
			}
		}
		out = append(out, device)
	}
	for i := range item.Current {
		p := &item.Current[i]
		if p.ID == item.ConfirmedID {
			continue
		}
		out = append(out, HostProductSummary{
			ProductID: p.ID, Kind: string(p.Kind), Name: p.Name, Manufacturer: p.Vendor, Model: p.Model,
		})
	}
	return out
}
