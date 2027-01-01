package handlers

import (
	"cmp"
	"context"
	"slices"
	"strconv"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/services"
)

// HostMDNSService is an advertised endpoint, not a verified open port.
type HostMDNSService struct {
	Type  string `json:"type" validate:"required"`
	Port  uint16 `json:"port" validate:"required"`
	Model string `json:"model,omitempty"`
}

func advertisedServices(item db.HostPlatform) []HostMDNSService {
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

type hostPlatformReader interface {
	HostPlatform(context.Context, []uuid.UUID) (map[uuid.UUID]db.HostPlatform, error)
	LinkedHosts(context.Context, uuid.UUID) ([]db.LinkedHost, error)
	KubernetesMembers(context.Context, uuid.UUID) ([]db.KubernetesMember, error)
}

// HostLink names another host without copying its identity to this one.
type HostLink struct {
	ID          string `json:"id" validate:"required"`
	IPAddress   string `json:"ip_address" validate:"required"`
	DisplayName string `json:"display_name" validate:"required"`
}

func (h *HostHandler) linkedHosts(ctx context.Context, id uuid.UUID) ([]HostLink, error) {
	if h.platform == nil {
		return []HostLink{}, nil
	}
	peers, err := h.platform.LinkedHosts(ctx, id)
	if err != nil {
		return nil, err
	}
	names := make([]db.HostName, len(peers))
	rows := make([]services.NamedHost, len(peers))
	for i, peer := range peers {
		rows[i] = services.NamedHost{ID: peer.ID, IPAddress: peer.IPAddress, Name: &names[i]}
	}
	if err := h.names.SetNames(ctx, rows); err != nil {
		return nil, err
	}
	links := make([]HostLink, 0, len(peers))
	for i, peer := range peers {
		if !db.InventoryFrom(ctx).SameDevice(id, peer.ID) {
			links = append(links,
				HostLink{ID: peer.ID.String(), IPAddress: peer.IPAddress, DisplayName: names[i].DisplayName})
		}
	}
	return links, nil
}

// WithHostPlatform loads evidence for hardware form, platform hints and advertised services.
func (h *HostHandler) WithHostPlatform(reader hostPlatformReader) *HostHandler {
	h.platform = reader
	return h
}

type hostPlatformPage struct {
	items map[uuid.UUID]db.HostPlatform
}

// currentHost supplies the same live evidence to hardware inference,
// model matching and display. Never mutate the repository's display cache.
func (page *hostPlatformPage) currentHost(host *db.Host) *db.Host {
	var item db.HostPlatform
	if page != nil {
		item = page.items[host.ID]
	}
	current := db.CurrentMDNSModel(item.Structured)
	if current == "" && host.MDNSModel == nil && item.MDNSName == "" && item.DeviceName.Name == "" &&
		len(item.PlatformCertificates) == 0 {
		return host
	}
	copyHost := *host
	copyHost.PlatformCertificates, copyHost.CurrentMDNSName = item.PlatformCertificates, item.MDNSName
	if !host.IsVIP && !host.IsClusterAddress() {
		copyHost.DeviceReportedName = item.DeviceName
	}
	copyHost.MDNSModel = nil
	if current != "" {
		copyHost.MDNSModel = &current
	}
	return &copyHost
}

func (page *hostPlatformPage) apply(resp *HostResponse, host *db.Host) {
	if page == nil {
		return
	}
	item := page.items[host.ID]
	resp.MDNSServices = advertisedServices(item)
	resp.UnrecognizedMDNSTypes = item.UnrecognizedMDNSTypes
	if host.Device == nil && len(item.CertIssuers) != 0 {
		if rules, err := identity.DefaultDeviceRecognition(); err == nil {
			company := rules.CorporationFor(stringValue(host.DeviceType), item.CertIssuers)
			resp.IssuerOrganization, resp.RelatedBrands = company.Name, company.Brands
		}
	}
}

func (h *HostHandler) loadHostPlatform(ctx context.Context, hosts []*db.Host) *hostPlatformPage {
	if h.platform == nil || len(hosts) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(hosts))
	for i, host := range hosts {
		ids[i] = host.ID
	}
	items, err := h.platform.HostPlatform(ctx, ids)
	if err != nil {
		h.logger.WarnContext(ctx, "failed to load host platform evidence", "error", err)
		return nil
	}
	return &hostPlatformPage{items: items}
}
