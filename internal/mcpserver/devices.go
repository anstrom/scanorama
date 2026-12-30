package mcpserver

import (
	"context"
	"net/http"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/anstrom/scanorama/internal/api/handlers"
)

type SeparateInput struct {
	HostID string `json:"host_id" jsonschema:"UUID of the address to separate"`
	All    bool   `json:"all,omitempty" jsonschema:"separate all addresses on this device"`
}

func (t *tools) addDeviceTools(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{
		Name: "join_hosts", Description: "Join hosts as one device, keeping every host record. Ask the user first.",
		Annotations: overwrite("Join hosts"),
		InputSchema: schemaFor[handlers.JoinHostsRequest](func(p map[string]*jsonschema.Schema) {
			const minimum = 2
			p["host_ids"].MinItems = intPtr(minimum)
		}),
	}, t.joinHosts)
	mcp.AddTool(s, &mcp.Tool{
		Name: "separate_host", Description: "Separate one address or all addresses from a device. Ask the user first.",
		Annotations: overwrite("Separate addresses"), InputSchema: schemaFor[SeparateInput](hostIDSchema),
	}, t.separateHost)
}

func (t *tools) joinHosts(ctx context.Context, _ *mcp.CallToolRequest, in handlers.JoinHostsRequest) (
	*mcp.CallToolResult, any, error) {
	for _, id := range in.HostIDs {
		if err := validHostID(id); err != nil {
			return nil, nil, err
		}
	}
	return t.editDevice(ctx, "/hosts/join", in)
}

func (t *tools) separateHost(ctx context.Context, _ *mcp.CallToolRequest, in SeparateInput) (
	*mcp.CallToolResult, any, error) {
	if err := validHostID(in.HostID); err != nil {
		return nil, nil, err
	}
	return t.editDevice(ctx, "/hosts/"+in.HostID+"/separate", handlers.SeparateHostRequest{All: in.All})
}

func (t *tools) editDevice(ctx context.Context, path string, body any) (*mcp.CallToolResult, any, error) {
	if err := t.requireAuth(ctx); err != nil {
		return nil, nil, err
	}
	var out handlers.DeviceEditResult
	if err := t.c.send(ctx, http.MethodPost, path, body, &out); err != nil {
		return nil, nil, err
	}
	return result(out, false)
}

type addressView struct {
	ID        string   `json:"id"`
	IPAddress string   `json:"ip_address"`
	Status    string   `json:"status"`
	Ports     []string `json:"open_ports,omitempty"`
}

func addressViews(h *handlers.HostResponse) []addressView {
	out := make([]addressView, 0, len(h.Addresses))
	for _, m := range h.Addresses {
		a := addressView{ID: m.ID, IPAddress: m.IPAddress, Status: m.Status}
		if m.Ports != nil {
			for _, p := range *m.Ports {
				a.Ports = append(a.Ports, portLabel(p))
			}
		}
		out = append(out, a)
	}
	return out
}
