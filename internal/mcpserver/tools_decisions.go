package mcpserver

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/anstrom/scanorama/internal/api/handlers"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

const decisionPath = "/identity/decisions"

type historyInput struct {
	HostID   string `json:"host_id"`
	Page     int    `json:"page,omitempty"`
	PageSize int    `json:"page_size,omitempty"`
}

type decisionInput struct {
	HostID   string `json:"host_id"`
	Decision struct {
		Action     identity.DecisionAction `json:"action"`
		Kind       productcatalog.Kind     `json:"kind,omitempty"`
		Scope      *identity.Scope         `json:"scope,omitempty"`
		ProductID  string                  `json:"product_id,omitempty"`
		Label      string                  `json:"label,omitempty"`
		Family     string                  `json:"family,omitempty" jsonschema:"required for OS selection"`
		Version    string                  `json:"version,omitempty"`
		Edition    string                  `json:"edition,omitempty"`
		Build      string                  `json:"build,omitempty"`
		Reason     string                  `json:"reason,omitempty"`
		Supersedes []string                `json:"supersedes"`
	} `json:"decision"`
}

func (t *tools) addDecisionTools(s *mcp.Server, writes bool) {
	mcp.AddTool(s, &mcp.Tool{
		Name: "list_identity_decisions", Annotations: readOnly("Read private decision history"),
		Description: "Read one page of host decisions, newest first, including inactive ones. Keep reasons private.",
		InputSchema: schemaFor[historyInput](func(p map[string]*jsonschema.Schema) {
			hostIDSchema(p)
			p["page"].Minimum = new(float64)
			p[keyPageSize].Minimum, p[keyPageSize].Maximum = bounds(1, maxPageSize)
		}),
	}, t.listDecisions)
	if !writes {
		return
	}
	mcp.AddTool(s, &mcp.Tool{
		Name: "decide_host_identity",
		Annotations: &mcp.ToolAnnotations{
			Title: "Record a host identity decision", DestructiveHint: destructive, OpenWorldHint: closedWorld,
		},
		Description: "Ask the user before recording a decision. Select or reject a product_id or unlisted label. " +
			"Use kind hardware or os with scope type host, or software with type endpoint, address, transport, " +
			"port and optional virtual_host. OS select requires family and optionally takes a product_id or " +
			"label and a version. " +
			"Software select allows version, edition and build. " +
			"Hardware also allows unknown or none. Always supply supersedes with the live IDs replaced, or []. " +
			"For revoke send only action and supersedes. On conflict read the host and ask again before retrying.",
	}, t.decideIdentity)
}

func (t *tools) listDecisions(ctx context.Context, _ *mcp.CallToolRequest, in historyInput) (
	*mcp.CallToolResult, any, error,
) {
	if err := validHostID(in.HostID); err != nil {
		return nil, nil, err
	}
	q := url.Values{}
	pageParams(q, in.Page, in.PageSize)
	var history struct {
		Data       []handlers.HostDecision `json:"data"`
		Pagination handlers.PaginationInfo `json:"pagination"`
	}
	if err := t.c.get(ctx, "/hosts/"+in.HostID+decisionPath, q, &history); err != nil {
		return nil, nil, err
	}
	for i := range history.Data {
		d := &history.Data[i]
		d.Reason = cleanN(d.Reason, maxNotesOutputRunes)
		cleanFields(&d.Label, &d.Family, &d.Version, &d.Edition, &d.Build)
		if d.Scope != nil {
			d.Scope.VirtualHost = clean(d.Scope.VirtualHost)
		}
	}
	return userResult(history)
}

func (t *tools) decideIdentity(ctx context.Context, _ *mcp.CallToolRequest, in decisionInput) (
	*mcp.CallToolResult, any, error,
) {
	d := in.Decision
	if d.Supersedes == nil {
		return nil, nil, errors.New("supersedes must list the live decisions replaced, or []")
	}
	if d.Reason != "" {
		reason, err := assistantReason(d.Reason)
		if err != nil {
			return nil, nil, err
		}
		d.Reason = reason
	}
	return t.put(ctx, http.MethodPost, in.HostID, decisionPath, d)
}
