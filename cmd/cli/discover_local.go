package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"syscall"
	"time"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/discovery"
)

const (
	// discoveryImportEndpoint takes the report of a sweep run on this machine.
	discoveryImportEndpoint = discoveryEndpoint + "/import"

	// discoveryImportTimeout is how long sending a sweep may take. The server
	// stores the sweep before it answers: two minutes to receive the report,
	// then the time it gives the storing.
	discoveryImportTimeout = 2*time.Minute + discovery.ImportStoreTimeout + 30*time.Second

	// localSweepMaxHosts is how many addresses of a network one sweep probes,
	// as in a discovery the server runs.
	localSweepMaxHosts = 10000

	// busyDiscoveryWait is how long the server's own discovery of a network
	// is waited out before its sweep is sent, and busyDiscoveryInterval how
	// often it is looked at. The server gives a discovery five minutes.
	busyDiscoveryWait     = 6 * time.Minute
	busyDiscoveryInterval = 10 * time.Second

	// runningDiscoveriesPageSize is how many running discovery jobs are read
	// to see whether one is of a given network: the most the API returns.
	runningDiscoveriesPageSize = 100
)

// errDiscoveryInterrupted ends a discovery of several networks that was
// interrupted while nmap ran.
var errDiscoveryInterrupted = errors.New("discovery interrupted")

// sweepFunc runs a host-discovery sweep of cfg's network with this machine's
// nmap, without probing the excluded addresses.
type sweepFunc func(
	ctx context.Context, cfg *discovery.Config, excluded db.ExclusionList,
) (*discovery.SweepReport, error)

// localSweep says how discoveries from this machine are run.
type localSweep struct {
	// ctx ends the nmap runs when it is done.
	ctx context.Context
	// sweep runs nmap on this machine.
	sweep sweepFunc
	// busy is how the server's own discovery of a network is waited out
	// before the sweep is sent again.
	busy scanWait
}

// newLocalSweep runs sweeps with the discovery engine the server uses, so a
// sweep from this machine probes as one of the server's does.
func newLocalSweep(ctx context.Context) *localSweep {
	return &localSweep{
		ctx:   ctx,
		sweep: discovery.NewEngine(nil).SweepReport,
		busy:  scanWait{interval: busyDiscoveryInterval, timeout: busyDiscoveryWait},
	}
}

// discoverOneLocal sweeps one target with this machine's nmap and sends
// nmap's report to the server, which stores it as a remote discovery. The
// server's exclusions are read first; nothing is swept when they cannot be.
func discoverOneLocal(client *APIClient, out io.Writer, target *discoveryTarget, opts *discoverOptions) error {
	local := opts.Local
	// The server takes no sweep of such a network: say so before nmap runs.
	if target.Disabled {
		return fmt.Errorf("network '%s' has discovery disabled; enable it with 'scanorama networks enable %s'",
			target.Name, shellQuote(target.Name))
	}
	method, err := localSweepMethod(target, opts)
	if err != nil {
		return err
	}
	excluded, err := fetchApplicableExclusions(client, []string{target.CIDR}, true)
	if err != nil {
		return fmt.Errorf("could not read the server's exclusions, so nothing was swept: %w", err)
	}

	outf(out, "Sweeping %s from this machine using %s method...\n", target.CIDR, method)
	cfg := &discovery.Config{Network: target.CIDR, Method: method, MaxHosts: localSweepMaxHosts}
	// An interrupt stops nmap. The signals are handed back as soon as nmap
	// has returned: nothing after it looks at the context, so holding on to
	// them would leave Ctrl-C without effect while the report is sent.
	nmapCtx, handBack := signal.NotifyContext(local.ctx, os.Interrupt, syscall.SIGTERM)
	report, err := local.sweep(nmapCtx, cfg, db.ParseExclusionList(excluded))
	interrupted := nmapCtx.Err() != nil
	handBack()
	if interrupted {
		return errDiscoveryInterrupted
	}
	if err != nil {
		return err
	}
	if report.XML == nil {
		outf(out, "Every address of %s is covered by an exclusion on the server; nothing to sweep.\n", target.CIDR)
		return nil
	}
	describeSweep(out, target.CIDR, report)

	outln(out, "Sending the report to the server...")
	job, err := importSweep(client, out, target.CIDR, method, report, local.busy)
	if err != nil {
		return err
	}
	if job.Status != scanStatusCompleted {
		return fmt.Errorf("the server took the sweep but its job %s is %s: %s", job.ID, job.Status, job.LastError)
	}
	outf(out, "Discovery of %s stored (job ID: %s): ", target.CIDR, job.ID)
	if job.HostsReported != nil && job.HostsSkipped != nil {
		outf(out, "%d reported, %d saved, %d skipped because the server has newer state\n",
			*job.HostsReported, job.HostsFound, *job.HostsSkipped)
	} else {
		// Older servers do not say which sightings they saved.
		outf(out, "%d host(s) found\n", job.HostsFound)
	}
	showDiscoveryChanges(client, out, job.ID)
	return nil
}

// localSweepMethod is the discovery method of a sweep from this machine:
// --method when given, else a registered network's own method. A DNS sweep
// asks the server's resolver, so it cannot run here.
func localSweepMethod(target *discoveryTarget, opts *discoverOptions) (string, error) {
	if opts.MethodSet || target.Method == "" {
		return opts.Method, nil
	}
	method, err := normalizeDiscoveryMethod(target.Method)
	if err != nil {
		return "", fmt.Errorf("network '%s': %w", target.Name, err)
	}
	if method == db.DiscoveryMethodDNS {
		return "", fmt.Errorf("network '%s' is discovered with the dns method, which only the server runs: "+
			"give --method ping, tcp, arp or icmp", target.Name)
	}
	return method, nil
}

// describeSweep prints what a sweep found and what it could not see.
func describeSweep(out io.Writer, cidr string, report *discovery.SweepReport) {
	outf(out, "Sweep finished: %d host(s) answered, %d with a MAC address.\n", report.Hosts, report.MACs)
	switch {
	case report.Unprivileged:
		outln(out, "nmap had no raw sockets here: it sent TCP connect probes only, which show no MAC addresses "+
			"and miss hosts that answer only ARP or ping. Run the command with sudo for a full sweep.")
	case report.Hosts > 0 && report.MACs == 0:
		outln(out, "No MAC addresses: nmap sees them only for hosts on a network segment this machine is in.")
	}
	if report.Partial {
		outf(out, "Only the first %d addresses of %s were probed.\n", localSweepMaxHosts, cidr)
	}
}

// importSweep sends the report of a sweep of cidr to the server and returns
// the discovery job the server stored it as. While the server runs its own
// discovery of the network it takes no sweep of it (409): that discovery is
// waited out, for up to busy.timeout, and the report is sent again.
func importSweep(
	client *APIClient, out io.Writer, cidr, method string, report *discovery.SweepReport, busy scanWait,
) (*apiDiscoveryJob, error) {
	body := map[string]interface{}{
		"network":        cidr,
		payloadKeyMethod: method,
		"unprivileged":   report.Unprivileged,
		"partial":        report.Partial,
		"nmap_xml":       string(report.XML),
	}
	sender := client.withTimeout(discoveryImportTimeout)
	deadline := time.Now().Add(busy.timeout)
	for resent := false; ; resent = true {
		resp, err := sender.Post(discoveryImportEndpoint, body)
		switch {
		case err == nil:
			var job apiDiscoveryJob
			if err := decodeBody(resp, &job); err != nil {
				return nil, err
			}
			return &job, nil
		case isAPIStatus(err, StatusPayloadTooLarge):
			return nil, fmt.Errorf("the report (%d KB) is larger than the server takes; sweep a smaller network",
				len(report.XML)/bytesPerKB)
		case !isAPIStatus(err, StatusConflict):
			return nil, sweepNotTaken(err)
		}

		waited, waitErr := waitOutServerDiscovery(client, out, cidr, busy, deadline)
		if waitErr != nil {
			return nil, waitErr
		}
		// No discovery is running. One may have ended since the refusal, so
		// the report is sent once more; refused again, the server has
		// another reason (the network has discovery disabled).
		if !waited && resent {
			return nil, sweepNotTaken(err)
		}
	}
}

// sweepNotTaken explains a sweep whose report the server did not store. A
// refusal is the server's answer; anything else (no answer in time, a broken
// connection) leaves open whether the report arrived, and the server stores
// a report it has received whether or not its sender waits.
func sweepNotTaken(err error) error {
	var refused *APIError
	if errors.As(err, &refused) {
		return fmt.Errorf("the sweep ran but the server did not take its report: %w", err)
	}
	return fmt.Errorf("the sweep ran but the server did not answer for its report: %w\n"+
		"It may have stored the sweep all the same: look at the server's discovery jobs before sweeping again", err)
}

// waitOutServerDiscovery waits until the server runs no discovery of cidr,
// and reports whether it had to wait. It gives up at deadline.
func waitOutServerDiscovery(
	client *APIClient, out io.Writer, cidr string, busy scanWait, deadline time.Time,
) (waited bool, err error) {
	query := url.Values{}
	query.Set("status", "running")
	query.Set("page_size", strconv.Itoa(runningDiscoveriesPageSize))
	err = pollUntil(client, discoveryEndpoint+"?"+query.Encode(), deadline, busy.interval,
		func(resp *APIResponse) (bool, error) {
			running, readErr := discoveryRunning(resp, cidr)
			if readErr != nil || !running {
				return !running, readErr
			}
			if !waited {
				outf(out, "The server is running its own discovery of %s; "+
					"the report is sent when that has finished (waiting up to %v)...\n", cidr, busy.timeout)
			}
			waited = true
			return false, nil
		})
	if errors.Is(err, errPollDeadline) && waited {
		return waited, fmt.Errorf("the server is still running its own discovery of %s after %v; "+
			"run the command again when it has finished", cidr, busy.timeout)
	}
	if err != nil {
		return waited, fmt.Errorf("the server refused the report, and its running discoveries "+
			"could not be read: %w", err)
	}
	return waited, nil
}

// discoveryRunning reports whether the server has a running discovery job
// of exactly the network cidr.
func discoveryRunning(resp *APIResponse, cidr string) (bool, error) {
	var page struct {
		Data []struct {
			Networks []string `json:"networks"`
		} `json:"data"`
	}
	if err := decodeBody(resp, &page); err != nil {
		return false, err
	}
	for _, job := range page.Data {
		if slices.Contains(job.Networks, cidr) {
			return true, nil
		}
	}
	return false, nil
}
