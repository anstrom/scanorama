package cli

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/discovery"
)

// fakeSweep stands in for the nmap sweep on this machine.
type fakeSweep struct {
	configs  []discovery.Config
	excluded []db.ExclusionList
	report   *discovery.SweepReport
	err      error
}

func (f *fakeSweep) run(
	_ context.Context, cfg *discovery.Config, excluded db.ExclusionList,
) (*discovery.SweepReport, error) {
	f.configs = append(f.configs, *cfg)
	f.excluded = append(f.excluded, excluded)
	if f.err != nil {
		return nil, f.err
	}
	return f.report, nil
}

// newFakeSweep is a sweep that two hosts answered, both with a MAC address.
func newFakeSweep() *fakeSweep {
	return &fakeSweep{report: &discovery.SweepReport{XML: []byte("<nmaprun/>"), Hosts: 2, MACs: 2}}
}

// localOpts are the options of a discovery from this machine that sweeps
// with sweep.
func localOpts(sweep *fakeSweep, o discoverOptions) *discoverOptions {
	o.Local = &localSweep{
		ctx: context.Background(), sweep: sweep.run,
		busy: scanWait{interval: time.Millisecond, timeout: time.Minute},
	}
	return discoverOpts(o)
}

func TestDiscoverLocal_SweepsHereAndSendsTheReport(t *testing.T) {
	api, client := newFakeDiscoveryAPI(t)
	api.exclusions = []string{"10.5.0.7/32"}
	sweep := newFakeSweep()

	var out bytes.Buffer
	opts := localOpts(sweep, discoverOptions{CIDR: "10.5.0.9/24", Method: "arp", MethodSet: true})
	require.NoError(t, discoverRun(client, &out, &out, opts, time.Millisecond))

	assert.Equal(t, "GET /exclusions/applicable", api.calls[0], "exclusions are read before anything is swept")
	assert.Equal(t, []string{"10.5.0.0/24"}, api.exclusionTargets)
	require.Len(t, sweep.configs, 1)
	assert.Equal(t, discovery.Config{Network: "10.5.0.0/24", Method: "arp", MaxHosts: 10000}, sweep.configs[0])
	assert.True(t, sweep.excluded[0].Contains(net.ParseIP("10.5.0.7")), "nmap is told what the server excludes")
	assert.False(t, sweep.excluded[0].Contains(net.ParseIP("10.5.0.8")))

	assert.Equal(t, map[string]any{
		"network": "10.5.0.0/24", "method": "arp", "unprivileged": false, "partial": false, "nmap_xml": "<nmaprun/>",
	}, api.bodies["POST /discovery/import"])
	assert.NotContains(t, api.calls, "POST /discovery", "the server is not asked to run the discovery")

	got := out.String()
	assert.Contains(t, got, "Sweeping 10.5.0.0/24 from this machine using arp method")
	assert.Contains(t, got, "Sweep finished: 2 host(s) answered, 2 with a MAC address.")
	assert.NotContains(t, got, "raw sockets")
	assert.NotContains(t, got, "No MAC addresses")
	assert.Contains(t, got, "Discovery of 10.5.0.0/24 stored (job ID: job-1): 2 host(s) found")
	assert.Contains(t, got, "1 new, 0 gone, 0 changed")
	assert.Contains(t, got, "Discovery complete!")
	assert.Contains(t, got, "scanorama scan --local --targets <network>")
	assert.NotContains(t, got, "scan --live-hosts", "the server may not reach what was found from here")
}

func TestDiscoverLocal_ConfiguredNetworkIsSweptWithItsOwnMethod(t *testing.T) {
	office := testNetwork("net-1", "office", "192.168.1.0/24", true)
	office.DiscoveryMethod = "arp"

	t.Run("unless --method is given", func(t *testing.T) {
		api, client := newFakeDiscoveryAPI(t, office)
		sweep := newFakeSweep()

		var out bytes.Buffer
		opts := localOpts(sweep, discoverOptions{NetworkName: "office"})
		require.NoError(t, discoverRun(client, &out, &out, opts, time.Millisecond))

		require.Len(t, sweep.configs, 1)
		assert.Equal(t, "arp", sweep.configs[0].Method)
		assert.Equal(t, "arp", api.bodies["POST /discovery/import"]["method"])
		assert.NotContains(t, api.calls, "POST /networks/net-1/discover")
	})

	t.Run("and with the given method otherwise", func(t *testing.T) {
		api, client := newFakeDiscoveryAPI(t, office)
		sweep := newFakeSweep()

		var out bytes.Buffer
		opts := localOpts(sweep, discoverOptions{NetworkName: "office", Method: "tcp", MethodSet: true})
		require.NoError(t, discoverRun(client, &out, &out, opts, time.Millisecond))

		assert.Equal(t, "tcp", sweep.configs[0].Method)
		assert.Equal(t, "tcp", api.bodies["POST /discovery/import"]["method"])
		assert.NotContains(t, out.String(), "--method is ignored")
	})
}

func TestDiscoverLocal_AddRegistersTheNetworkBeforeTheSweep(t *testing.T) {
	api, client := newFakeDiscoveryAPI(t)
	sweep := newFakeSweep()

	var out bytes.Buffer
	opts := localOpts(sweep, discoverOptions{CIDR: "10.5.0.0/24", Add: true, AddName: "new"})
	require.NoError(t, discoverRun(client, &out, &out, opts, time.Millisecond))

	assert.Equal(t, "POST /networks", api.calls[0])
	assert.Equal(t, "10.5.0.0/24", api.bodies["POST /discovery/import"]["network"])
}

// A DNS sweep asks the server's resolver: nmap has no part in it.
func TestDiscoverLocal_RefusesTheDNSMethod(t *testing.T) {
	t.Run("given with --method, before a network is added", func(t *testing.T) {
		api, client := newFakeDiscoveryAPI(t)
		sweep := newFakeSweep()

		var out bytes.Buffer
		opts := localOpts(sweep, discoverOptions{CIDR: "10.5.0.0/24", Method: "dns", MethodSet: true, Add: true})
		err := discoverRun(client, &out, &out, opts, time.Millisecond)

		require.ErrorContains(t, err, "the dns method only runs on the server")
		assert.Empty(t, api.calls)
		assert.Empty(t, sweep.configs)
	})

	t.Run("of a configured network", func(t *testing.T) {
		names := testNetwork("net-1", "names", "192.168.1.0/24", true)
		names.DiscoveryMethod = "dns"
		api, client := newFakeDiscoveryAPI(t, names)
		sweep := newFakeSweep()

		var out bytes.Buffer
		err := discoverRun(client, &out, &out, localOpts(sweep, discoverOptions{NetworkName: "names"}),
			time.Millisecond)

		require.Error(t, err)
		assert.Contains(t, out.String(), "network 'names' is discovered with the dns method")
		assert.Contains(t, out.String(), "give --method ping, tcp, arp or icmp")
		assert.Empty(t, sweep.configs)
		assert.NotContains(t, api.calls, "POST /discovery/import")
	})
}

func TestDiscoverLocal_SweepsNothingWhenTheExclusionsCannotBeRead(t *testing.T) {
	api, client := newFakeDiscoveryAPI(t)
	api.fail["GET /exclusions/applicable"] = http.StatusInternalServerError
	sweep := newFakeSweep()

	var out bytes.Buffer
	err := discoverRun(client, &out, &out, localOpts(sweep, discoverOptions{CIDR: "10.5.0.0/24"}), time.Millisecond)

	require.Error(t, err)
	assert.Contains(t, out.String(), "could not read the server's exclusions, so nothing was swept")
	assert.Empty(t, sweep.configs)
	assert.NotContains(t, api.calls, "POST /discovery/import")
}

func TestDiscoverLocal_SendsNothingWhenEveryAddressIsExcluded(t *testing.T) {
	api, client := newFakeDiscoveryAPI(t)
	sweep := &fakeSweep{report: &discovery.SweepReport{}}

	var out bytes.Buffer
	require.NoError(t, discoverRun(client, &out, &out,
		localOpts(sweep, discoverOptions{CIDR: "10.5.0.0/24"}), time.Millisecond))

	assert.Contains(t, out.String(), "Every address of 10.5.0.0/24 is covered by an exclusion on the server")
	assert.NotContains(t, api.calls, "POST /discovery/import")
}

func TestDiscoverLocal_SaysWhatTheSweepCouldNotSee(t *testing.T) {
	tests := []struct {
		name   string
		report discovery.SweepReport
		says   string
		sends  map[string]bool
	}{
		{
			name:   "nmap without raw sockets",
			report: discovery.SweepReport{Hosts: 3, Unprivileged: true},
			says:   "TCP connect probes only, which show no MAC addresses and miss hosts that answer only ARP or ping",
			sends:  map[string]bool{"unprivileged": true, "partial": false},
		},
		{
			name:   "hosts of another segment",
			report: discovery.SweepReport{Hosts: 3},
			says:   "No MAC addresses: nmap sees them only for hosts on a network segment this machine is in.",
			sends:  map[string]bool{"unprivileged": false, "partial": false},
		},
		{
			name:   "a network larger than one sweep",
			report: discovery.SweepReport{Hosts: 3, MACs: 3, Partial: true},
			says:   "Only the first 10000 addresses of 10.5.0.0/16 were probed.",
			sends:  map[string]bool{"unprivileged": false, "partial": true},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api, client := newFakeDiscoveryAPI(t)
			report := tt.report
			report.XML = []byte("<nmaprun/>")

			var out bytes.Buffer
			opts := localOpts(&fakeSweep{report: &report}, discoverOptions{CIDR: "10.5.0.0/16"})
			require.NoError(t, discoverRun(client, &out, &out, opts, time.Millisecond))

			assert.Contains(t, out.String(), tt.says)
			body := api.bodies["POST /discovery/import"]
			assert.Equal(t, tt.sends["unprivileged"], body["unprivileged"])
			assert.Equal(t, tt.sends["partial"], body["partial"])
		})
	}
}

// A sweep nobody answered is sent too: the server records that it ran.
func TestDiscoverLocal_SendsASweepWithoutAnswers(t *testing.T) {
	api, client := newFakeDiscoveryAPI(t)
	sweep := &fakeSweep{report: &discovery.SweepReport{XML: []byte("<nmaprun/>")}}

	var out bytes.Buffer
	require.NoError(t, discoverRun(client, &out, &out,
		localOpts(sweep, discoverOptions{CIDR: "10.5.0.0/24"}), time.Millisecond))

	assert.Contains(t, api.calls, "POST /discovery/import")
	assert.Contains(t, out.String(), "Sweep finished: 0 host(s) answered, 0 with a MAC address.")
	assert.NotContains(t, out.String(), "No MAC addresses")
}

// countCalls is how many times the fake API got the request.
func countCalls(api *fakeDiscoveryAPI, request string) int {
	count := 0
	for _, call := range api.calls {
		if call == request {
			count++
		}
	}
	return count
}

func TestDiscoverLocal_WaitsOutTheServersOwnDiscovery(t *testing.T) {
	api, client := newFakeDiscoveryAPI(t)
	api.busyNetwork, api.busyPolls = "10.5.0.0/24", 3

	var out bytes.Buffer
	require.NoError(t, discoverRun(client, &out, &out,
		localOpts(newFakeSweep(), discoverOptions{CIDR: "10.5.0.0/24"}), time.Millisecond))

	assert.Equal(t, 2, countCalls(api, "POST /discovery/import"),
		"the report is sent again when the discovery has ended, not while it runs")
	assert.Equal(t, 4, countCalls(api, "GET /discovery"))
	got := out.String()
	assert.Equal(t, 1, bytes.Count(out.Bytes(), []byte("The server is running its own discovery of 10.5.0.0/24")))
	assert.Contains(t, got, "Discovery of 10.5.0.0/24 stored")
}

func TestDiscoverLocal_GivesUpOnAServerThatStaysBusy(t *testing.T) {
	api, client := newFakeDiscoveryAPI(t)
	api.busyNetwork, api.busyPolls = "10.5.0.0/24", 1_000_000
	opts := localOpts(newFakeSweep(), discoverOptions{CIDR: "10.5.0.0/24"})
	opts.Local.busy = scanWait{interval: time.Millisecond, timeout: 5 * time.Millisecond}

	var out bytes.Buffer
	err := discoverRun(client, &out, &out, opts, time.Millisecond)

	require.Error(t, err)
	assert.Contains(t, out.String(), "the server is still running its own discovery of 10.5.0.0/24 after 5ms")
	assert.Contains(t, out.String(), "run the command again when it has finished")
	assert.Equal(t, 1, countCalls(api, "POST /discovery/import"))
}

// A 409 with no discovery running is not a busy server: the network has
// discovery disabled, for one. The server's reason is shown, without a wait.
func TestDiscoverLocal_AConflictThatIsNotARunningDiscoveryIsNotWaitedOut(t *testing.T) {
	api, client := newFakeDiscoveryAPI(t)
	api.fail["POST /discovery/import"] = http.StatusConflict

	var out bytes.Buffer
	err := discoverRun(client, &out, &out,
		localOpts(newFakeSweep(), discoverOptions{CIDR: "10.5.0.0/24"}), time.Millisecond)

	require.Error(t, err)
	assert.Contains(t, out.String(), "the sweep ran but the server did not take its report")
	assert.Contains(t, out.String(), "rejected", "the server's own reason")
	assert.NotContains(t, out.String(), "The server is running its own discovery")
	assert.Equal(t, 2, countCalls(api, "POST /discovery/import"),
		"sent once more, for a discovery that ended between the refusal and the look")
}

// Another network's running discovery does not hold this one's sweep back.
func TestDiscoverLocal_AnotherNetworksDiscoveryIsNotWaitedOut(t *testing.T) {
	api, client := newFakeDiscoveryAPI(t)
	api.busyNetwork, api.busyPolls = "172.16.0.0/24", 2

	var out bytes.Buffer
	err := discoverRun(client, &out, &out,
		localOpts(newFakeSweep(), discoverOptions{CIDR: "10.5.0.0/24"}), time.Millisecond)

	require.Error(t, err)
	assert.NotContains(t, out.String(), "The server is running its own discovery")
}

// No answer leaves open whether the report arrived: the server stores a
// report it has received whether or not its sender is still there.
func TestDiscoverLocal_NoAnswerMayStillBeAStoredSweep(t *testing.T) {
	api, client := newFakeDiscoveryAPI(t)
	api.drop["POST /discovery/import"] = true

	var out bytes.Buffer
	err := discoverRun(client, &out, &out,
		localOpts(newFakeSweep(), discoverOptions{CIDR: "10.5.0.0/24"}), time.Millisecond)

	require.Error(t, err)
	assert.Contains(t, out.String(), "the server did not answer for its report")
	assert.Contains(t, out.String(), "look at the server's discovery jobs before sweeping again")
}

// The server answers 201 for a job it took even when the job did not end
// completed (a user stopped it while it was stored).
func TestDiscoverLocal_ReportsAJobThatDidNotComplete(t *testing.T) {
	api, client := newFakeDiscoveryAPI(t)
	api.importAnswer = apiDiscoveryJob{Status: "failed", LastError: "stopped by user"}

	var out bytes.Buffer
	err := discoverRun(client, &out, &out,
		localOpts(newFakeSweep(), discoverOptions{CIDR: "10.5.0.0/24"}), time.Millisecond)

	require.Error(t, err)
	assert.Contains(t, out.String(), "the server took the sweep but its job job-1 is failed: stopped by user")
	assert.NotContains(t, out.String(), "Discovery of 10.5.0.0/24 stored")
}

// The server takes no sweep of a network with discovery disabled, so none
// is run.
func TestDiscoverLocal_RefusesANetworkWithDiscoveryDisabled(t *testing.T) {
	api, client := newFakeDiscoveryAPI(t, testNetwork("net-2", "lab", "10.9.0.0/24", false))
	sweep := newFakeSweep()

	var out bytes.Buffer
	err := discoverRun(client, &out, &out, localOpts(sweep, discoverOptions{NetworkName: "lab"}), time.Millisecond)

	require.Error(t, err)
	assert.Contains(t, out.String(), "network 'lab' has discovery disabled")
	assert.Contains(t, out.String(), "scanorama networks enable lab")
	assert.Empty(t, sweep.configs)
	assert.NotContains(t, api.calls, "POST /discovery/import")
}

func TestDiscoverLocal_AddOfAnExistingNetworkSaysWhichMethodIsUsed(t *testing.T) {
	existing := testNetwork("net-1", "office", "10.5.0.0/24", true)
	existing.DiscoveryMethod = "arp"
	for name, tt := range map[string]struct {
		opts       discoverOptions
		wantMethod string
		wantNote   bool
	}{
		"its own without --method": {discoverOptions{CIDR: "10.5.0.0/24", Add: true}, "arp", true},
		"--method when given": {
			discoverOptions{CIDR: "10.5.0.0/24", Add: true, Method: "tcp", MethodSet: true}, "tcp", false,
		},
	} {
		t.Run(name, func(t *testing.T) {
			api, client := newFakeDiscoveryAPI(t, existing)
			api.fail["POST /networks"] = http.StatusConflict
			sweep := newFakeSweep()

			var out bytes.Buffer
			require.NoError(t, discoverRun(client, &out, &out, localOpts(sweep, tt.opts), time.Millisecond))

			assert.Equal(t, tt.wantMethod, sweep.configs[0].Method)
			assert.Equal(t, tt.wantNote, bytes.Contains(out.Bytes(), []byte("uses its own discovery method")))
			assert.Contains(t, out.String(), "Network 'office' (10.5.0.0/24) is already configured")
		})
	}
}

func TestDiscoverLocal_ServerDoesNotTakeTheReport(t *testing.T) {
	for name, tt := range map[string]struct {
		status int
		says   string
	}{
		"refused":   {http.StatusBadRequest, "the sweep ran but the server did not take its report"},
		"too large": {http.StatusRequestEntityTooLarge, "is larger than the server takes; sweep a smaller network"},
	} {
		t.Run(name, func(t *testing.T) {
			api, client := newFakeDiscoveryAPI(t)
			api.fail["POST /discovery/import"] = tt.status

			var out bytes.Buffer
			err := discoverRun(client, &out, &out,
				localOpts(newFakeSweep(), discoverOptions{CIDR: "10.5.0.0/24"}), time.Millisecond)

			require.Error(t, err)
			assert.Contains(t, out.String(), tt.says)
			assert.NotContains(t, out.String(), "Discovery of 10.5.0.0/24 stored")
		})
	}
}

func TestDiscoverLocal_HostLookupFailure(t *testing.T) {
	api, client := newFakeImportAPI(t)
	const reason = "could not check for newer host state, so no hosts were saved"
	api.overrides["POST /discovery/import"] = func(w http.ResponseWriter, _ *http.Request) {
		writeTestError(w, http.StatusInternalServerError, reason)
	}

	var out, errOut bytes.Buffer
	opts := localOpts(newFakeSweep(), discoverOptions{CIDR: "192.0.2.0/29"})
	err := discoverRun(client, &out, &errOut, opts, time.Millisecond)

	require.Error(t, err)
	assert.Contains(t, errOut.String(), reason)
	assert.NotContains(t, out.String(), "Discovery complete")
	assert.Equal(t, []string{"GET /exclusions/applicable", "POST /discovery/import"}, api.calls)
}

func TestDiscoverLocal_ShowsImportCounts(t *testing.T) {
	for _, tc := range []struct {
		name  string
		saved int
		want  string
	}{
		{"mixed", 1, "2 reported, 1 saved, 1 skipped"},
		{"all skipped", 0, "2 reported, 0 saved, 2 skipped"},
		{"none skipped", 2, "2 reported, 2 saved, 0 skipped"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api, client := newFakeImportAPI(t)
			api.overrides["POST /discovery/import"] = func(w http.ResponseWriter, _ *http.Request) {
				writeTestJSON(w, http.StatusCreated, map[string]any{
					"id": "job-1", "status": "completed", "hosts_found": tc.saved,
					"hosts_reported": 2, "hosts_skipped": 2 - tc.saved,
				})
			}
			var out bytes.Buffer
			opts := localOpts(newFakeSweep(), discoverOptions{CIDR: "192.0.2.0/29"})
			require.NoError(t, discoverRun(client, &out, &out, opts, time.Millisecond))
			assert.Contains(t, out.String(), tc.want+" because the server has newer state")
			assert.Contains(t, out.String(), "Discovery complete!")
		})
	}
}

func TestDiscoverLocal_AFailedSweepDoesNotStopTheOtherNetworks(t *testing.T) {
	api, client := newFakeDiscoveryAPI(t,
		testNetwork("net-1", "office", "192.168.1.0/24", true),
		testNetwork("net-3", "dmz", "172.16.0.0/24", true))
	sweep := &fakeSweep{err: fmt.Errorf("nmap executable not found")}

	var out bytes.Buffer
	err := discoverRun(client, &out, &out, localOpts(sweep, discoverOptions{Configured: true}), time.Millisecond)

	require.ErrorContains(t, err, "discovery failed for 2 of 2 network(s)")
	assert.Len(t, sweep.configs, 2)
	assert.Contains(t, out.String(), "discovery of 192.168.1.0/24 failed: nmap executable not found")
	assert.NotContains(t, api.calls, "POST /discovery/import")
}

// Ctrl-C during a sweep ends the command: the networks after it are not swept.
func TestDiscoverLocal_AnInterruptStopsTheRemainingNetworks(t *testing.T) {
	api, client := newFakeDiscoveryAPI(t,
		testNetwork("net-1", "office", "192.168.1.0/24", true),
		testNetwork("net-3", "dmz", "172.16.0.0/24", true))
	sweep := newFakeSweep()
	opts := localOpts(sweep, discoverOptions{Configured: true})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	opts.Local.ctx = ctx

	var out bytes.Buffer
	err := discoverRun(client, &out, &out, opts, time.Millisecond)

	require.ErrorContains(t, err, "interrupted during the sweep of 192.168.1.0/24")
	assert.Len(t, sweep.configs, 1)
	assert.NotContains(t, api.calls, "POST /discovery/import", "an interrupted sweep is not sent")
}

// The command's own sweep is the discovery engine's, run through this
// machine's nmap, and what it sends is nmap's report.
func TestDiscoverLocal_SweepsWithNmap(t *testing.T) {
	nmapRuns := useFakeNmap(t)
	api, client := newFakeDiscoveryAPI(t)
	api.exclusions = []string{"10.0.5.7/32"}
	opts := discoverOpts(discoverOptions{CIDR: "10.0.5.0/29", Method: "tcp", MethodSet: true})
	opts.Local = newLocalSweep(context.Background())

	var out bytes.Buffer
	require.NoError(t, discoverRun(client, &out, &out, opts, time.Millisecond))

	require.NotEmpty(t, nmapRuns.runs)
	args := nmapRuns.runs[len(nmapRuns.runs)-1]
	assert.Contains(t, args, "-sn", "a sweep finds hosts and scans no ports")
	assert.Contains(t, args, "10.0.5.1")
	assert.NotContains(t, args, "10.0.5.7", "an excluded address is not probed")
	body := api.bodies["POST /discovery/import"]
	assert.Equal(t, "10.0.5.0/29", body["network"])
	assert.Equal(t, "tcp", body["method"])
	assert.Equal(t, localReport, body["nmap_xml"])
	assert.Contains(t, out.String(), "Sweep finished: 1 host(s) answered, 0 with a MAC address.")
}
