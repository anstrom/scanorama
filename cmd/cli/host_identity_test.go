package cli

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/identity"
	identityfixture "github.com/anstrom/scanorama/test/fixtures/identity"
)

func TestIdentityScopeIsSafeForTerminal(t *testing.T) {
	answer := identity.Answer{
		State: identity.AnswerAccepted,
		Scope: identity.Scope{Type: identity.ScopeEndpoint, Endpoint: identity.Endpoint{
			Address: "192.0.2.1", Port: 443, Transport: "tcp", VirtualHost: "app\nfoo\x1b[2J\u202e.test",
		}},
	}
	var out bytes.Buffer
	displayAnswer(&out, "Software", &answer, "")
	require.Contains(t, out.String(), "[endpoint 192.0.2.1 443/tcp app foo [2J .test]")
}

func TestUnidentifiedHardwareDescription(t *testing.T) {
	var out bytes.Buffer
	displayAnswer(&out, "Hardware", &identity.Answer{
		State: identity.AnswerUnidentified, Scope: identity.HostScope(), Description: new("Example · Printer"),
		Shown: &identity.Shown{State: "description", Label: "Example", Source: "adapter"},
	}, "")
	require.Contains(t, out.String(), `Hardware [host] unidentified label="Example"`)
	require.NotContains(t, out.String(), "Printer")
}

func TestHostIdentityViews(t *testing.T) {
	set, err := identityfixture.Load()
	require.NoError(t, err)
	cases := map[string][]string{
		"saved-product-is-no-role-evidence": {
			"unknown", "Hardware [host] accepted", "HP Printers", "source=operator",
		},
		"operator-choice-over-fresh-hint": {
			"iPhone 6", "support=ended", "shown=accepted", "source=operator",
		},
		"rejection-hides-one-target": {
			"unidentified", "suggestions=empty",
		},
		"rejection-keeps-to-its-endpoint": {
			"32400/tcp] unidentified", "32401/tcp] accepted", "Plex Media Server",
		},
		"one-entry-per-kind-and-subject": {
			"DiskStation", "OS [host] accepted", "synology-dsm", "plex", "source=port-scan",
		},
		"pinned-os-over-later-detection": {
			`OS [host] accepted label="Ubuntu 22.04"`, `family="Linux" version="22.04" shown=accepted source=operator`,
			"suggestions=available",
		},
		"os-family-without-a-name": {
			`OS [host] accepted label="Linux" family="Linux" shown=accepted`,
		},
		"merge-disputes-os-pins-forward": {
			"OS [host] disputed", "shown=disputed", "source=operator",
		},
		"different-virtual-hosts-are-independent": {
			"app.example.test", "www.example.test",
		},
		"merge-disputes-choices-forward": {
			"disputed", "shown=disputed", "source=operator",
		},
		"undo-rejection-after-expiry": {
			"Hardware [host] unidentified", "OS [host] unidentified", "support=not-assessed",
		},
		"hint-only": {
			"shown=suggested", "support=not-assessed",
		},
	}
	for _, c := range set.Cases {
		want, ok := cases[c.Name]
		if !ok {
			continue
		}
		delete(cases, c.Name)
		t.Run(c.Name, func(t *testing.T) {
			check := c.Checks[0]
			if c.Name == "saved-product-is-no-role-evidence" {
				check = c.Checks[len(c.Checks)-1]
			}
			host := hostSeen("192.0.2.10", "up", 0)
			if check.Role != nil {
				host.DeviceType = check.Role.Type
			}
			data, err := json.Marshal(check.Identity)
			require.NoError(t, err)
			require.NoError(t, json.Unmarshal(data, &host.Identity))
			_, client := newFakeHostsAPI(t, host)
			var out bytes.Buffer
			require.NoError(t, hostsList(client, &out, HostFilters{}, hostsNow))
			for _, part := range want {
				require.Contains(t, out.String(), part)
			}
			if c.Name == "hint-only" || c.Name == "undo-rejection-after-expiry" {
				require.NotContains(t, out.String(), "support=ended")
				require.NotContains(t, out.String(), "accepted")
			}
		})
	}
	require.Empty(t, cases)
}

func TestHostUnsupportedSoftwareRelease(t *testing.T) {
	set, err := identityfixture.Load()
	require.NoError(t, err)
	for _, example := range set.Cases {
		if example.Name != "observation-completes-a-choice" {
			continue
		}
		answer := example.Checks[0].Identity
		// Simulate a later support assessment for the same release.
		answer.Software[0].Support = "ended"
		data, err := json.Marshal(map[string]any{"identity": answer})
		require.NoError(t, err)
		var host hostRecord
		require.NoError(t, json.Unmarshal(data, &host))
		var out bytes.Buffer
		displayIdentity(&out, &host)
		require.Contains(t, out.String(), "Software [endpoint 192.0.2.10 32400/tcp] accepted")
		require.Contains(t, out.String(), `version="1.40" edition="Pass" build="8351"`)
		require.Contains(t, out.String(), "support=ended")
		return
	}
	t.Fatal("missing software release fixture")
}

func TestHardwareEvidenceInCLI(t *testing.T) {
	var out bytes.Buffer
	when := time.Now()
	label := "Example Reader"
	answer := identity.Answer{State: identity.AnswerAccepted, Label: &label,
		Evidence: &identity.AnswerEvidence{Source: "dns.reverse", AdapterObservedAt: &when}}
	displayAnswer(&out, "Hardware", &answer, "")
	require.Contains(t, out.String(), "dns.reverse")
	require.Contains(t, out.String(), "mac-vendor")
	out.Reset()
	answer = identity.Answer{State: identity.AnswerReported, Label: &label, Support: identity.SupportNotAssessed,
		Shown: &identity.Shown{State: "reported", Label: label}}
	displayAnswer(&out, "Hardware", &answer, "")
	require.Contains(t, out.String(), `reported label="Example Reader"`)
	require.NotContains(t, out.String(), "accepted")
}
