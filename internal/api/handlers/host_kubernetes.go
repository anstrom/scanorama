package handlers

import (
	"context"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/services"
)

type KubernetesCluster struct {
	Name          string           `json:"name,omitempty"`
	Members       []KubernetesLink `json:"members" validate:"required"`
	AnsweringNode *HostLink        `json:"answering_node,omitempty"`
}

type KubernetesLink struct {
	HostLink
	Role string `json:"role" validate:"required" enums:"control_plane,worker,cluster_address,service_address"`
}

func (h *HostHandler) cluster(ctx context.Context, host *db.Host) (*KubernetesCluster, error) {
	if host.KubernetesRole == "" || h.platform == nil {
		return nil, nil
	}
	members, err := h.platform.KubernetesMembers(ctx, host.ID)
	if err != nil {
		return nil, err
	}
	names := make([]db.HostName, len(members))
	rows := make([]services.NamedHost, len(members))
	for i, m := range members {
		rows[i] = services.NamedHost{ID: m.ID, IPAddress: m.IPAddress, Name: &names[i]}
	}
	if err := h.names.SetNames(ctx, rows); err != nil {
		return nil, err
	}
	result := &KubernetesCluster{Members: make([]KubernetesLink, 0, len(members))}
	owners := 0
	for i, m := range members {
		link := HostLink{ID: m.ID.String(), IPAddress: m.IPAddress, DisplayName: names[i].DisplayName}
		if m.Role == "cluster_address" && result.Name == "" && link.DisplayName != link.IPAddress {
			result.Name = link.DisplayName
		}
		if m.Answers {
			owners++
			result.AnsweringNode = &link
		}
		if m.ID != host.ID {
			result.Members = append(result.Members, KubernetesLink{HostLink: link, Role: m.Role})
		}
	}
	if owners != 1 {
		result.AnsweringNode = nil
	}
	return result, nil
}
