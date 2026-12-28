package cli

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/netip"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/enrichment/dnssd"
)

type browseFunc func(context.Context, string, func(net.IP) bool) ([]dnssd.Service, error)

func discoverMDNSLocal(client *APIClient, out io.Writer, opts *discoverOptions) error {
	if opts.Local == nil || opts.Add || opts.AddName != "" || opts.MethodSet || opts.Configured || opts.AllNetworks {
		return fmt.Errorf("use --mdns with --local and one CIDR or --network, without --method, --add or --name")
	}
	client = client.forLocalProbe("network lookup and exclusions")
	targets, err := discoveryTargets(client, out, opts)
	if err != nil {
		return err
	}
	target := targets[0]
	if target.Disabled {
		return fmt.Errorf("network %q has discovery disabled", target.Name)
	}
	excluded, err := fetchApplicableExclusions(client, []string{target.CIDR})
	if err != nil {
		return fmt.Errorf("cannot browse without server exclusions: %w", err)
	}
	skip := db.ParseExclusionList(excluded)
	if skip.CoversTarget(target.CIDR) {
		outln(out, "Entire network excluded. Nothing to browse.")
		return nil
	}
	outf(out, "Browsing mDNS on %s (read only)...\n", target.CIDR)
	rows, err := opts.Browse(opts.Local.ctx, target.CIDR, skip.Contains)
	if err != nil {
		return err
	}
	hosts := map[netip.Addr]bool{}
	outf(out, "%-15s  %-25s  %5s  %s\n", "Address", "Service", "Port", "Advertised model")
	for _, row := range rows {
		hosts[row.Address] = true
		outf(out, "%-15s  %-25s  %5d  %s\n", row.Address, row.Type, row.Port, row.Model)
	}
	outf(out, "%d service endpoints on %d hosts. Inventory unchanged.\n", len(rows), len(hosts))
	return nil
}
