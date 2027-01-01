package services

import (
	"context"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/evidencerules"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/lifecycle"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

// CatalogProduct is the picker row. Descriptions, YAML, evidence, diagnostics
// and recognition rules are deliberately absent from the list.
type CatalogProduct struct {
	Firmware   bool                `json:"firmware,omitempty"`
	HostFilter string              `json:"host_filter,omitempty"`
	ID         string              `json:"id" validate:"required"`
	Kind       productcatalog.Kind `json:"kind" validate:"required" enums:"hardware,os,software"`
	Name       string              `json:"name" validate:"required"`
	Vendor     string              `json:"vendor" validate:"required"`
	Aliases    []string            `json:"aliases" validate:"required"`
	// Model is set when the entry is one exact model instead of a family.
	Model  string   `json:"model,omitempty"`
	Models []string `json:"models" validate:"required"`
	// ModelCodes are the codes by which devices report this entry.
	ModelCodes []string             `json:"model_codes,omitempty"`
	Parent     string               `json:"parent,omitempty"`
	Lifecycle  lifecycle.Mapping    `json:"lifecycle" validate:"required"`
	Source     evidencerules.Source `json:"source" validate:"required" enums:"bundled,administrator,private"`
}

type CatalogList struct {
	Revision    string                          `json:"revision" validate:"required"`
	Products    []CatalogProduct                `json:"products" validate:"required"`
	Diagnostics []productcatalog.RuleDiagnostic `json:"diagnostics,omitempty"`
}

type CatalogDetail struct {
	Recognition     []identity.RecognitionPath      `json:"recognition" validate:"required"`
	Revision        string                          `json:"revision" validate:"required"`
	Product         CatalogProduct                  `json:"product" validate:"required"`
	Rules           []evidencerules.Rule            `json:"rules" validate:"required"`
	StructuredRules []identity.ProductRule          `json:"structured_rules" validate:"required"`
	Diagnostics     []productcatalog.RuleDiagnostic `json:"diagnostics,omitempty"`
}

// CatalogView serves a single revision, with no access to stored evidence.
type CatalogView struct {
	revision    string
	catalog     *evidencerules.Catalog
	structured  *identity.Catalog
	devices     *identity.DeviceRecognition
	diagnostics []productcatalog.RuleDiagnostic
}

// BundledCatalog does not access any installation files.
func BundledCatalog() (*CatalogView, error) {
	c, err := evidencerules.LoadBundled()
	if err != nil {
		return nil, err
	}
	return newCatalogView(c, c.BundledRevision())
}

// CatalogWithoutLocalRules is the authenticated catalog when the store cannot open.
func CatalogWithoutLocalRules() (*CatalogView, error) {
	view, err := BundledCatalog()
	if err != nil {
		return nil, err
	}
	view.diagnostics = unavailableRuleDiagnostics()
	return view, nil
}

func unavailableRuleDiagnostics() []productcatalog.RuleDiagnostic {
	return []productcatalog.RuleDiagnostic{{
		Source: string(evidencerules.SourcePrivate), Message: "Local rules were not applied.",
		Recovery: "Check the local rules directory and reload rules.",
	}}
}

func omittedRuleDiagnostics(layer evidencerules.Source) []productcatalog.RuleDiagnostic {
	if layer == "" {
		return nil
	}
	return []productcatalog.RuleDiagnostic{{
		Source: string(layer), Message: "Some local rules were not applied.",
		Recovery: "Check the local rules and reload them.",
	}}
}

// ActiveCatalog uses the same snapshot as local rule lookups. Listing local
// rules reloads the files, and a successful confirmation replaces the snapshot.
func (s *LocalRuleService) ActiveCatalog() (*CatalogView, error) {
	snapshot := s.store.Snapshot()
	view, err := newCatalogView(snapshot.Catalog, snapshot.Revision)
	if err != nil {
		return nil, err
	}
	view.diagnostics = omittedRuleDiagnostics(snapshot.OmittedLayer)
	return view, nil
}

func newCatalogView(c *evidencerules.Catalog, revision string) (*CatalogView, error) {
	structured, err := identity.DefaultCatalog()
	if err != nil {
		return nil, err
	}
	devices, err := identity.DefaultDeviceRecognition()
	if err != nil {
		return nil, err
	}
	return &CatalogView{revision: revision, catalog: c, structured: structured, devices: devices}, nil
}

// SupportCatalog binds membership and visibility to the revision being listed.
func (v *CatalogView) SupportCatalog(ctx context.Context, public bool) (db.SupportCatalog, error) {
	c, err := identityCatalog(ctx, v.catalog)
	if err != nil {
		return db.SupportCatalog{}, err
	}
	c.PublicOnly = public
	return db.SupportCatalog{Rules: c.Rules, Products: c.Products, Hidden: c.hidden}, nil
}

func (v *CatalogView) List() CatalogList {
	entries := v.catalog.Products()
	list := CatalogList{
		Revision: v.revision, Products: make([]CatalogProduct, len(entries)), Diagnostics: v.diagnostics,
	}
	for i := range entries {
		list.Products[i] = v.summary(&entries[i])
	}
	return list
}

func (v *CatalogView) Detail(id string) (CatalogDetail, bool) {
	entry, ok := v.catalog.Product(id)
	if !ok {
		return CatalogDetail{}, false
	}
	detail := CatalogDetail{Revision: v.revision, Product: v.summary(&entry),
		Rules: v.catalog.BundledRules(id), StructuredRules: v.structured.ProductRules(id), Diagnostics: v.diagnostics}
	detail.Recognition = v.structured.RecognitionPaths(id, detail.StructuredRules)
	if entry.Product.Kind == productcatalog.Hardware {
		detail.Recognition = append(detail.Recognition, v.devices.RecognitionPaths(id)...)
		detail.Recognition = append(detail.Recognition, v.catalog.LocalCodePaths(id)...)
	}
	for _, rule := range detail.Rules {
		detail.Recognition = append(detail.Recognition, identity.RecognitionPath{
			Source: "evidence", SuggestionOnly: true, Conditions: []identity.RecognitionCondition{{
				Field: string(rule.Signal), Operator: string(rule.Operator), Values: []string{rule.Pattern},
			}},
		})
	}
	return detail, true
}

func (v *CatalogView) summary(entry *evidencerules.ProductEntry) CatalogProduct {
	p := &entry.Product
	models := entry.Models
	var codes []string
	var mapping lifecycle.Mapping
	var hostFilter string
	if entry.Source == evidencerules.SourceBundled {
		mapping = lifecycle.ProductMapping(p.ID)
		if p.Kind == productcatalog.Hardware {
			models = v.devices.Models(p.ID)
			codes = v.devices.ModelCodes(p.ID)
		}
	} else {
		hostFilter = identity.LocalProductFilter(p.ID)
		codes = v.catalog.LocalModelCodes(p.ID)
	}
	if len(models) == 0 && p.Model != "" {
		models = []string{p.Model}
	}
	if models == nil {
		models = []string{}
	}
	if p.Aliases == nil {
		p.Aliases = []string{}
	}
	return CatalogProduct{ID: p.ID, Kind: p.Kind, Name: p.Name, Vendor: p.Vendor, Aliases: p.Aliases,
		Firmware: p.OSPlatform == productcatalog.Firmware,
		Model:    p.Model, ModelCodes: codes,
		Models: models, Parent: p.Relations.Parent, Source: entry.Source, Lifecycle: mapping,
		HostFilter: hostFilter}
}
