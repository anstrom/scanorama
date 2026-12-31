package discovery

import (
	"context"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/anstrom/scanorama/internal/capability"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/enrichment/dnssd"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/productrules"
)

// MDNSReport contains positive observations only, never a reachability sweep.
type MDNSReport struct {
	Network    string         `json:"network" validate:"required"`
	Snapshot   string         `json:"snapshot" validate:"required"`
	ObservedAt time.Time      `json:"observed_at" validate:"required"`
	Services   []MDNSEndpoint `json:"services" validate:"required"`
}

// MDNSEndpoint describes one service advertisement on the reporting link.
type MDNSEndpoint struct {
	Address string `json:"address" validate:"required"`
	Type    string `json:"type" validate:"required"`
	// Port must be present. Zero denotes a DNS-SD listing without a model.
	Port    *uint16 `json:"port" validate:"required"`
	Model   string  `json:"model,omitempty"`
	Version string  `json:"version,omitempty"`
}

// MDNSResult counts hosts separately from entries skipped for catalog differences.
type MDNSResult struct {
	Saved   int `json:"saved" validate:"required"`
	Skipped int `json:"skipped" validate:"required"`
	// UnknownEndpoints counts endpoints the server does not browse.
	UnknownEndpoints int `json:"unknown_endpoints,omitempty"`
	// KnownListings counts bare listings the server requires a resolved endpoint for.
	KnownListings int `json:"known_listings,omitempty"`
}

const maxMDNSModelBytes = 128

func (s MDNSEndpoint) valid(c *productrules.Catalog) bool {
	if s.Port == nil || !productrules.ValidMDNSType(s.Type) {
		return false
	}
	if s.Version != "" && (*s.Port == 0 || capability.MDNSVersionKey(s.Type, s.Version) == "") {
		return false
	}
	if s.Model == "" {
		return true
	}
	_, known := c.MDNS[s.Type]
	return *s.Port != 0 && (!known || len(c.MDNSModelKeys[s.Type]) > 0) && len(s.Model) <= maxMDNSModelBytes &&
		strings.TrimSpace(s.Model) == s.Model && utf8.ValidString(s.Model) &&
		strings.IndexFunc(s.Model, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

// Catalogs can differ across versions. A bare listing never becomes a
// scored endpoint. Never accept an unknown endpoint's TXT or port either.
func (r *MDNSResult) skipService(known, listing bool) bool {
	switch {
	case known && listing:
		r.KnownListings++
	case !known && !listing:
		r.UnknownEndpoints++
	default:
		return false
	}
	return true
}

func (in *MDNSReport) group(network *net.IPNet, now time.Time, result *MDNSResult) (
	map[netip.Addr][]db.MDNSService, error,
) {
	if len(in.Services) == 0 || len(in.Services) > dnssd.MaxServices || in.ObservedAt.Before(now.Add(-maxSweepAge)) ||
		in.ObservedAt.After(now.Add(time.Minute)) {
		return nil, errors.NewScanError(errors.CodeValidation, "expected a recent mDNS report with 1 to 1024 services")
	}
	catalog := productrules.Builtin()
	hosts := make(map[netip.Addr][]db.MDNSService)
	listings := make(map[netip.Addr]int)
	for _, s := range in.Services {
		ip, err := netip.ParseAddr(s.Address)
		if err != nil || !ip.Is4() || !network.Contains(ip.AsSlice()) || !s.valid(&catalog) {
			return nil, errors.NewScanError(errors.CodeValidation, "invalid mDNS service or out-of-network address")
		}
		_, known := catalog.MDNS[s.Type]
		if result.skipService(known, *s.Port == 0) {
			// Keep this address in the host counts, even when every entry was skipped.
			if _, exists := hosts[ip]; !exists {
				hosts[ip] = nil
			}
			continue
		}
		endpoint := db.MDNSService{Type: s.Type, Port: *s.Port, Model: s.Model, Version: s.Version}
		if mergeAdvertisement(hosts[ip], &endpoint) {
			continue
		}
		if endpoint.Port == 0 {
			listings[ip]++
			if listings[ip] > dnssd.MaxUnrecognizedTypes {
				return nil, errors.NewScanError(errors.CodeValidation, "too many unrecognized mDNS types per host")
			}
		}
		hosts[ip] = append(hosts[ip], endpoint)
	}
	return hosts, nil
}

// Keep distinct models as competing claims, but never choose between
// different versions of one endpoint in the same browse.
func mergeAdvertisement(rows []db.MDNSService, incoming *db.MDNSService) bool {
	duplicate := false
	for i := range rows {
		row := &rows[i]
		if row.Type != incoming.Type || row.Port != incoming.Port {
			continue
		}
		if row.Version != incoming.Version || row.Model != incoming.Model {
			row.Version, incoming.Version = "", ""
		}
		duplicate = duplicate || row.Model == incoming.Model
	}
	return duplicate
}

// ImportMDNS checks server policy again because it may have changed during the browse.
func (e *Engine) ImportMDNS(ctx context.Context, in MDNSReport) (MDNSResult, error) {
	var result MDNSResult
	if e.db == nil {
		return result, ErrImportUnavailable
	}
	network, err := sweepNetwork(in.Network)
	if err != nil {
		return result, err
	}
	// Keep the existing scope limit for imports. Unlike an nmap sweep,
	// an mDNS report does not enumerate every address of its network.
	const minMDNSPrefix = 16
	if ones, _ := network.Mask.Size(); ones < minMDNSPrefix {
		return result, errors.NewScanError(errors.CodeValidation,
			fmt.Sprintf("network size too large (/%d), maximum allowed is /%d", ones, minMDNSPrefix))
	}
	now := time.Now().UTC()
	hosts, err := in.group(network, now, &result)
	if err != nil {
		return result, err
	}
	if err := db.NewHostRepository(e.db).CheckScanSnapshot(ctx, in.Snapshot); err != nil {
		return result, err
	}
	if err := e.checkDiscoveryEnabled(ctx, network); err != nil {
		return result, err
	}
	excluded, err := e.loadExclusions(ctx, *network)
	if err != nil {
		return result, err
	}
	if in.ObservedAt.After(now) {
		in.ObservedAt = now
	}
	repo := db.NewHostRepository(e.db)
	for _, ip := range slices.SortedFunc(maps.Keys(hosts), netip.Addr.Compare) {
		if len(hosts[ip]) == 0 || excluded.Contains(ip.AsSlice()) {
			result.Skipped++
			continue
		}
		saved, err := repo.SaveMDNSServices(ctx, ip.String(), in.Snapshot, in.ObservedAt, hosts[ip])
		if err != nil {
			return result, err
		}
		if saved {
			result.Saved++
		} else {
			result.Skipped++
		}
	}
	return result, nil
}
