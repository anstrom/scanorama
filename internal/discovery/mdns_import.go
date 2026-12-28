package discovery

import (
	"context"
	"maps"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/anstrom/scanorama/internal/db"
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
	Port    uint16 `json:"port" validate:"required"`
	Model   string `json:"model,omitempty"`
}

// MDNSResult counts unique addresses, not service advertisements.
type MDNSResult struct {
	Saved   int `json:"saved" validate:"required"`
	Skipped int `json:"skipped" validate:"required"`
}

const (
	maxMDNSEndpoints  = 1024
	maxMDNSModelBytes = 128
)

func (s MDNSEndpoint) valid(c *productrules.Catalog) bool {
	if _, ok := c.MDNS[s.Type]; !ok || s.Port == 0 {
		return false
	}
	return s.Model == "" || (len(c.MDNSModelKeys[s.Type]) > 0 && len(s.Model) <= maxMDNSModelBytes &&
		strings.TrimSpace(s.Model) == s.Model && utf8.ValidString(s.Model) &&
		strings.IndexFunc(s.Model, func(r rune) bool { return !unicode.IsPrint(r) }) < 0)
}

func (in *MDNSReport) group(network *net.IPNet, now time.Time) (map[netip.Addr][]db.MDNSService, error) {
	if len(in.Services) == 0 || len(in.Services) > maxMDNSEndpoints || in.ObservedAt.Before(now.Add(-maxSweepAge)) ||
		in.ObservedAt.After(now.Add(time.Minute)) {
		return nil, errors.NewScanError(errors.CodeValidation, "expected a recent mDNS report with 1 to 1024 services")
	}
	catalog := productrules.Builtin()
	hosts := make(map[netip.Addr][]db.MDNSService)
	for _, s := range in.Services {
		ip, err := netip.ParseAddr(s.Address)
		if err != nil || !ip.Is4() || !network.Contains(ip.AsSlice()) || !s.valid(&catalog) {
			return nil, errors.NewScanError(errors.CodeValidation, "invalid mDNS service or out-of-network address")
		}
		endpoint := db.MDNSService{Type: s.Type, Port: s.Port, Model: s.Model}
		if !slices.Contains(hosts[ip], endpoint) {
			hosts[ip] = append(hosts[ip], endpoint)
		}
	}
	return hosts, nil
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
	now := time.Now().UTC()
	hosts, err := in.group(network, now)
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
	repo := db.NewDeviceRepository(e.db)
	for _, ip := range slices.SortedFunc(maps.Keys(hosts), netip.Addr.Compare) {
		if excluded.Contains(ip.AsSlice()) {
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
