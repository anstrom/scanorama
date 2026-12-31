package cli

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/netip"
	"time"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/discovery"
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
	excluded, err := fetchApplicableExclusions(client, []string{target.CIDR}, true)
	if err != nil {
		return fmt.Errorf("cannot browse without server exclusions: %w", err)
	}
	skip := db.ParseExclusionList(excluded)
	if skip.CoversTarget(target.CIDR) {
		outln(out, "Entire network excluded. Nothing to browse.")
		return nil
	}
	return browseMDNS(client, out, opts, target.CIDR, skip)
}
func browseMDNS(client *APIClient, out io.Writer, opts *discoverOptions, cidr string, skip db.ExclusionList) error {
	var err error
	report := discovery.MDNSReport{Network: cidr}
	if !opts.DryRun {
		client = client.forLocalProbe("the inventory snapshot and mDNS storage")
		report.Snapshot, err = fetchScanSnapshot(client)
		if err != nil {
			return fmt.Errorf("cannot browse without inventory snapshot: %w", err)
		}
	}
	outf(out, "Browsing mDNS on %s...\n", cidr)
	report.ObservedAt = time.Now().UTC()
	rows, err := opts.Browse(opts.Local.ctx, cidr, skip.Contains)
	if err != nil {
		return err
	}
	hosts := printMDNSRows(out, rows)
	if opts.DryRun || len(rows) == 0 {
		outln(out, "Inventory unchanged.")
		return nil
	}
	for _, row := range rows {
		report.Services = append(report.Services, discovery.MDNSEndpoint{
			Address: row.Address.String(), Type: row.Type, Port: &row.Port, Model: row.Model, Version: row.Version,
		})
	}
	return uploadMDNS(client, out, &report, hosts)
}

func printMDNSRows(out io.Writer, rows []dnssd.Service) int {
	hosts := map[netip.Addr]bool{}
	listings := 0
	outf(out, "%-15s  %-25s  %5s  %s\n", "Address", "Service", "Port", "Advertised model")
	for _, row := range rows {
		hosts[row.Address] = true
		if row.Port == 0 {
			listings++
			outf(out, "%-15s  %-25s  %5s  Unrecognized\n", row.Address, row.Type, "-")
			continue
		}
		outf(out, "%-15s  %-25s  %5d  %s\n", row.Address, row.Type, row.Port, row.Model)
	}
	if listings > 0 {
		outf(out, "Hosts: %d  Service endpoints: %d  Unrecognized types: %d\n",
			len(hosts), len(rows)-listings, listings)
	} else {
		outf(out, "%d service endpoints on %d hosts.\n", len(rows), len(hosts))
	}
	return len(hosts)
}

func uploadMDNS(client *APIClient, out io.Writer, report *discovery.MDNSReport, hosts int) error {
	resp, err := client.withTimeout(discoveryImportTimeout).Post(discoveryEndpoint+"/mdns", report)
	if err != nil {
		return fmt.Errorf("upload mDNS observations: %w", err)
	}
	if err := requireFields(resp, "saved", "skipped"); err != nil {
		return err
	}
	var result discovery.MDNSResult
	if err := decodeBody(resp, &result); err != nil {
		return resp.unusable("has invalid mDNS counts", err)
	}
	if result.Saved < 0 || result.Skipped < 0 || result.Saved != hosts-result.Skipped {
		return resp.unusable("has inconsistent mDNS host counts", nil)
	}
	if result.UnknownEndpoints < 0 || result.KnownListings < 0 ||
		result.UnknownEndpoints > len(report.Services)-result.KnownListings {
		return resp.unusable("has inconsistent mDNS service counts", nil)
	}
	if result.UnknownEndpoints > 0 || result.KnownListings > 0 {
		outln(out, "Server catalog differs. Skipped service entries:")
		outf(out, "Unknown endpoints: %d  Already known listings: %d\n", result.UnknownEndpoints, result.KnownListings)
	}
	outf(out, "mDNS import complete. Hosts saved %d, skipped %d.\n", result.Saved, result.Skipped)
	return nil
}
