package scanning

import (
	"context"
	"encoding/json"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/enrichment"
	"github.com/anstrom/scanorama/internal/logging"
	"github.com/anstrom/scanorama/internal/ubnt"
)

// Limit unicast follow-ups to the actual local scan's UDP observations.
// Nmap can summarize open|filtered ports instead of listing them individually.
func wantsUbiquiti(h *Host) bool {
	if h.remote || h.Status != db.HostStatusUp {
		return false
	}
	for _, p := range h.Ports {
		if p.Protocol == scanTypeUDP && p.Number == ubnt.Port {
			return p.State == portStateOpen || p.openOrFiltered
		}
	}
	for _, f := range h.folded {
		if f.contains(scanTypeUDP, ubnt.Port) {
			return f.openOrFiltered || f.State == portStateOpen
		}
	}
	return false
}

func runUbiquitiEnrichment(database *db.DB, stored []*db.Host, hosts []Host) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	banners, repo := db.NewBannerRepository(database), db.NewHostRepository(database)
	workers := make(chan struct{}, maxConcurrency)
	var wg sync.WaitGroup
	defer wg.Wait()
	// storeHostResults appends the host and observation together on success.
	for i, h := range stored {
		if !wantsUbiquiti(&hosts[i]) {
			continue
		}
		select {
		case workers <- struct{}{}:
		case <-ctx.Done():
			return
		}
		wg.Go(func() {
			defer func() { <-workers }()
			if enrichUbiquiti(ctx, banners, h, &hosts[i], enrichment.ProbeUbiquiti) {
				refreshDeviceTypes(ctx, repo, h.ID)
			}
		})
	}
}

type discoveryWriter interface {
	UpsertPortBanner(context.Context, string, *db.PortBanner) (bool, error)
}

func enrichUbiquiti(ctx context.Context, writer discoveryWriter, h *db.Host, obs *Host,
	probe func(context.Context, netip.Addr) (ubnt.Device, bool)) bool {
	ip, err := netip.ParseAddr(obs.Address)
	if err != nil || ip.String() != h.IPAddress.String() {
		return false
	}
	device, ok := probe(ctx, ip)
	if !ok || device.Address != ip ||
		(h.MACAddress != nil && h.MACAddress.String() != device.MAC) ||
		(obs.MACAddress != "" && !strings.EqualFold(obs.MACAddress, device.MAC)) {
		return false
	}
	// Keep self-reported names and MACs as evidence only. They cannot change
	// host ownership, DNS names, or operator choices.
	data, err := json.Marshal(device)
	if err != nil {
		return false
	}
	raw, service := string(data), ubnt.Service
	held, err := writer.UpsertPortBanner(ctx, obs.Address, &db.PortBanner{
		HostID: h.ID, Port: ubnt.Port, Protocol: scanTypeUDP, Service: &service, RawBanner: &raw,
	})
	if err != nil {
		logging.Warn("Ubiquiti discovery storage failed", "host_id", h.ID, "error", err)
	}
	return held && err == nil
}
