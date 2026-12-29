package mcpserver

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/anstrom/scanorama/internal/evidencerules"
	"github.com/anstrom/scanorama/internal/services"
)

const localRulesPath = "/local-rules"

const productsPath = "/catalog/products"

type catalogPageInput struct {
	Page int `json:"page,omitempty" jsonschema:"page of 25 products, from 1"`
}

type localRulesInput struct {
	Page int `json:"page,omitempty" jsonschema:"page of five rules and five local products, from 1"`
}

type catalogProductInput struct {
	ProductID string `json:"product_id" jsonschema:"canonical catalog product ID"`
}

type catalogPreviewInput struct {
	Revision   string                   `json:"revision" jsonschema:"current revision from list_local_rules"`
	Action     string                   `json:"action"`
	Rule       *evidencerules.LocalRule `json:"rule,omitempty" jsonschema:"required for upsert only"`
	RuleID     string                   `json:"rule_id,omitempty" jsonschema:"required for disable or enable only"`
	TargetHost string                   `json:"target_host,omitempty" jsonschema:"intended host UUID"`
}

type catalogConfirmInput struct {
	Handle string `json:"handle" jsonschema:"one-time handle from the exact preview approved by the user"`
}

func (t *tools) addCatalogTools(s *mcp.Server, writes bool) {
	mcp.AddTool(s, &mcp.Tool{
		Name: "list_catalog_products", Annotations: readOnly("List scoped products"),
		Description: "List hardware, OS and software choices. Lifecycle mapping alone says nothing about host support.",
	}, t.listCatalogProducts)
	mcp.AddTool(s, &mcp.Tool{
		Name: "get_catalog_product", Annotations: readOnly("Read a catalog product"),
		Description: "Read a product by canonical ID with its public rules. Local product names are private.",
	}, t.getCatalogProduct)
	mcp.AddTool(s, &mcp.Tool{
		Name: "list_local_rules", Annotations: readOnly("List private product rules"),
		Description: "Read private rules and local products in pages of five each. Follow page up to total_pages. " +
			"For bundled products use list_catalog_products. Never publish private rules.",
	}, t.listLocalRules)
	mcp.AddTool(s, &mcp.Tool{
		Name: "lookup_local_rules", Annotations: readOnly("Explain rules for a host"),
		Description: "Explain rule suggestions and candidates. Use get_host for the resolved identity.",
	}, t.lookupLocalRules)
	approval := "Preview only. This session cannot save rules."
	if writes {
		approval = "Ask for approval before confirming the change."
	}
	mcp.AddTool(s, &mcp.Tool{
		Name: "preview_local_rule", Annotations: readOnly("Preview a private catalog rule"),
		Description: "Preview a local rule change using the revision from list_local_rules. " +
			"For upsert give rule.id starting with local- and rule.yaml with product (kind hardware, os or " +
			"software, id, name, vendor), target, platform or generic. Example YAML: " +
			"target: apple-iphone-6\nrules: [{signal: http_title, operator: exact, pattern: Example}]\n" +
			"Supply target_host and review changes, diagnostics and impact. Rules only suggest products. " + approval,
		InputSchema: schemaFor[catalogPreviewInput](func(p map[string]*jsonschema.Schema) {
			p["action"].Enum = []any{"upsert", "disable", "disable-all", "enable", "rollback"}
			p["revision"].MinLength = intPtr(1)
		}),
	}, t.previewLocalRule)
	if writes {
		mcp.AddTool(s, &mcp.Tool{
			Name: "confirm_local_rule",
			Annotations: &mcp.ToolAnnotations{
				Title: "Save a private catalog change", DestructiveHint: destructive, OpenWorldHint: closedWorld,
			},
			Description: "Apply only the exact preview the user approved. Ask first. Never submit rules to GitHub. " +
				"If expired or changed, preview again and obtain new approval.",
		}, t.confirmLocalRule)
	}
}

// Keep the entire server document under user_supplied. YAML must round-trip
// through the preview exactly, including indentation and line breaks.
func (t *tools) catalogRequest(ctx context.Context, path string, body any) (*mcp.CallToolResult, any, error) {
	var out map[string]any
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	if err := t.c.send(ctx, method, localRulesPath+path, body, &out); err != nil {
		return nil, nil, err
	}
	return userResult(out)
}

func (t *tools) listLocalRules(
	ctx context.Context, _ *mcp.CallToolRequest, in localRulesInput,
) (*mcp.CallToolResult, any, error) {
	var list services.LocalRuleList
	if err := t.c.get(ctx, localRulesPath, nil, &list); err != nil {
		return nil, nil, err
	}
	totalProducts := len(list.Products)
	list.Products = slices.DeleteFunc(list.Products, func(p evidencerules.ProductEntry) bool {
		return p.Source == evidencerules.SourceBundled
	})
	// Page both lists independently within one revision. A rule can target an
	// existing product, and administrator products have no private rule.
	const size = 5
	rules, products := len(list.Rules), len(list.Products)
	pages := (max(rules, products) + size - 1) / size
	page := max(1, in.Page)
	start := min(page-1, pages) * size
	list.Rules = list.Rules[min(start, rules):min(start+size, rules)]
	list.Products = list.Products[min(start, products):min(start+size, products)]
	return userResult(struct {
		services.LocalRuleList
		Page                   int `json:"page"`
		TotalPages             int `json:"total_pages"`
		RulesOmitted           int `json:"rules_omitted"`
		LocalProductsOmitted   int `json:"local_products_omitted"`
		BundledProductsOmitted int `json:"bundled_products_omitted"`
	}{
		LocalRuleList: list, Page: page, TotalPages: pages,
		RulesOmitted: rules - len(list.Rules), LocalProductsOmitted: products - len(list.Products),
		BundledProductsOmitted: totalProducts - products,
	})
}

func (t *tools) lookupLocalRules(
	ctx context.Context, _ *mcp.CallToolRequest, in HostIDInput,
) (*mcp.CallToolResult, any, error) {
	if err := validHostID(in.HostID); err != nil {
		return nil, nil, err
	}
	return t.catalogRequest(ctx, "/hosts/"+in.HostID, nil)
}

func (t *tools) previewLocalRule(
	ctx context.Context, _ *mcp.CallToolRequest, in catalogPreviewInput,
) (*mcp.CallToolResult, any, error) {
	if in.TargetHost != "" {
		if err := validHostID(in.TargetHost); err != nil {
			return nil, nil, err
		}
	}
	return t.catalogRequest(ctx, "/preview", in)
}

func (t *tools) confirmLocalRule(
	ctx context.Context, _ *mcp.CallToolRequest, in catalogConfirmInput,
) (*mcp.CallToolResult, any, error) {
	if strings.TrimSpace(in.Handle) == "" {
		return nil, nil, errors.New("an approved preview handle is required")
	}
	if err := t.requireAuth(ctx); err != nil {
		return nil, nil, err
	}
	return t.catalogRequest(ctx, "/confirm", in)
}

func (t *tools) listCatalogProducts(ctx context.Context, _ *mcp.CallToolRequest, in catalogPageInput) (
	*mcp.CallToolResult, any, error,
) {
	const size = 25
	var list services.CatalogList
	if err := t.c.get(ctx, productsPath, nil, &list); err != nil {
		return nil, nil, err
	}
	total := len(list.Products)
	pages := (total + size - 1) / size
	page := max(1, in.Page)
	start := min(min(page-1, pages)*size, total)
	list.Products = list.Products[start:min(start+size, total)]
	return userResult(struct {
		services.CatalogList
		Page       int `json:"page"`
		TotalPages int `json:"total_pages"`
	}{list, page, pages})
}

var productIDPattern = regexp.MustCompile("^[a-z0-9]+(-[a-z0-9]+)*$")

func (t *tools) getCatalogProduct(ctx context.Context, _ *mcp.CallToolRequest, in catalogProductInput) (
	*mcp.CallToolResult, any, error,
) {
	if !productIDPattern.MatchString(in.ProductID) {
		return nil, nil, errors.New("provide a canonical product ID")
	}
	var detail services.CatalogDetail
	if err := t.c.get(ctx, productsPath+"/"+in.ProductID, nil, &detail); err != nil {
		return nil, nil, err
	}
	return userResult(detail)
}
