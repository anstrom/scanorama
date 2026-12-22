package mcpserver

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const catalogPath = "/private-catalog"

type catalogOverride struct {
	TargetID      string `json:"target_id"`
	TargetVersion string `json:"target_version"`
}

type catalogRule struct {
	ID       string           `json:"id" jsonschema:"private storage ID starting with local-"`
	YAML     string           `json:"yaml" jsonschema:"one complete v1 YAML product definition"`
	Override *catalogOverride `json:"override,omitempty" jsonschema:"explicit pinned replacement only"`
}

type catalogPreviewInput struct {
	Revision   string       `json:"revision" jsonschema:"current revision from list_private_rules"`
	Action     string       `json:"action"`
	Rule       *catalogRule `json:"rule,omitempty" jsonschema:"required for upsert only"`
	RuleID     string       `json:"rule_id,omitempty" jsonschema:"required for disable or enable only"`
	TargetHost string       `json:"target_host,omitempty" jsonschema:"UUID of the intended host for impact reporting"`
}

type catalogConfirmInput struct {
	Handle string `json:"handle" jsonschema:"one-time handle from the exact preview approved by the user"`
}

func (t *tools) addCatalogTools(s *mcp.Server, writes bool) {
	mcp.AddTool(s, &mcp.Tool{
		Name: "list_private_rules", Annotations: readOnly("List private product rules"),
		Description: "Read this installation's private rules, versions and diagnostics. Never publish private rules.",
	}, t.listPrivateRules)
	mcp.AddTool(s, &mcp.Tool{
		Name: "get_product_match", Annotations: readOnly("Look up product identification"),
		Description: "Evaluate stored host evidence against the local catalog. Manual device labels stay unchanged.",
	}, t.getProductMatch)
	approval := "Preview only. This session cannot save rules."
	if writes {
		approval = "Ask for approval before confirming the change."
	}
	mcp.AddTool(s, &mcp.Tool{
		Name: "preview_private_rule", Annotations: readOnly("Preview a private catalog rule"),
		Description: "Draft a reusable local product or platform rule without saving. " +
			"For one host only, prefer a manual label. " +
			"Use disable-all to suspend every private rule during recovery. " +
			"Use the listed revision. YAML requires schema_version: 1, kind (product or platform), id, " +
			"name, provenance and rules; kind: product also requires manufacturer. " +
			"A platform rule never establishes a product. " +
			"Set signal, operator (exact, contains, prefix, regex), pattern and strength (weak, moderate, strong). " +
			"A strong hostname or http_title can identify a product. " +
			"tls_product and http_server match only normalized tokens: wiim-pro or linkplay, " +
			"and for http_server also esp-idf. " +
			"For other devices use hostname, http_title, os_text or service_banner. " +
			"For additions use the local- ID in YAML. For overrides use target_id in YAML. " +
			"Supply target_host to distinguish unrelated matches. Show changes and manual-label warnings. " + approval,
		InputSchema: schemaFor[catalogPreviewInput](func(p map[string]*jsonschema.Schema) {
			p["action"].Enum = []any{"upsert", "disable", "disable-all", "enable", "rollback"}
			p["revision"].MinLength = intPtr(1)
		}),
	}, t.previewPrivateRule)
	if writes {
		mcp.AddTool(s, &mcp.Tool{
			Name: "confirm_private_rule",
			Annotations: &mcp.ToolAnnotations{
				Title: "Save a private catalog change", DestructiveHint: destructive, OpenWorldHint: closedWorld,
			},
			Description: "Apply only the exact preview the user approved. Ask first. Never submit rules to GitHub. " +
				"If expired or changed, preview again and obtain new approval.",
		}, t.confirmPrivateRule)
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
	if err := t.c.send(ctx, method, catalogPath+path, body, &out); err != nil {
		return nil, nil, err
	}
	return result(map[string]any{"user_supplied": out}, true)
}

func (t *tools) listPrivateRules(
	ctx context.Context, _ *mcp.CallToolRequest, _ struct{},
) (*mcp.CallToolResult, any, error) {
	return t.catalogRequest(ctx, "", nil)
}

func (t *tools) getProductMatch(
	ctx context.Context, _ *mcp.CallToolRequest, in HostIDInput,
) (*mcp.CallToolResult, any, error) {
	if err := validHostID(in.HostID); err != nil {
		return nil, nil, err
	}
	return t.catalogRequest(ctx, "/hosts/"+in.HostID, nil)
}

func (t *tools) previewPrivateRule(
	ctx context.Context, _ *mcp.CallToolRequest, in catalogPreviewInput,
) (*mcp.CallToolResult, any, error) {
	if in.TargetHost != "" {
		if err := validHostID(in.TargetHost); err != nil {
			return nil, nil, err
		}
	}
	return t.catalogRequest(ctx, "/preview", in)
}

func (t *tools) confirmPrivateRule(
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
