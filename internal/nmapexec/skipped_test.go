package nmapexec

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Ullaakut/nmap/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Lines as nmap prints them, from libnetutil/NetBlock.cc and output.cc in its
// source.
const (
	stderrUnresolved = `Failed to resolve "nosuch.example".`
	stderrNoIPv4     = "Warning: Hostname v6only.example resolves, but not to any IPv4 address. " +
		"Try scanning with -6\n" +
		`Failed to resolve "v6only.example".`
	stderrIPv6      = "2001:db8::1 looks like an IPv6 target specification -- you have to use the -6 option."
	stderrBadMask   = `Unable to split netmask from target expression: "example.com/abc"`
	stderrNoTargets = "WARNING: No targets were specified, so 0 hosts scanned."
)

// reportXML is an nmap report that counts total scanned hosts, all down.
func reportXML(total int) []byte {
	return fmt.Appendf(nil, `<?xml version="1.0"?><nmaprun scanner="nmap" version="7.95"><runstats>`+
		`<finished time="1" exit="success"/><hosts up="0" down="%d" total="%d"/></runstats></nmaprun>`, total, total)
}

func parse(total int, stderrLines ...string) (*nmap.Run, []string, error) {
	return parseResult(context.Background(), reportXML(total), []byte(strings.Join(stderrLines, "\n")+"\n"), nil)
}

func TestParseResult_EveryTargetRejectedFails(t *testing.T) {
	for name, tc := range map[string]struct {
		stderr  string
		skipped SkippedTarget
	}{
		"name does not resolve": {stderrUnresolved, SkippedTarget{"nosuch.example", reasonUnresolved}},
		"name without IPv4":     {stderrNoIPv4, SkippedTarget{"v6only.example", reasonNoIPv4}},
		"IPv6 literal, no -6":   {stderrIPv6, SkippedTarget{"2001:db8::1", reasonIPv6}},
		"netmask is no number":  {stderrBadMask, SkippedTarget{"example.com/abc", reasonBadNetmask}},
		"windows line ending":   {stderrUnresolved + "\r", SkippedTarget{"nosuch.example", reasonUnresolved}},
		"repeated target is one": {
			stderrUnresolved + "\n" + stderrUnresolved, SkippedTarget{"nosuch.example", reasonUnresolved},
		},
	} {
		t.Run(name, func(t *testing.T) {
			result, warnings, err := parse(0, tc.stderr, stderrNoTargets)

			assert.Nil(t, result)
			assert.Contains(t, warnings, stderrNoTargets)
			var noTargets *NoTargetsError
			require.ErrorAs(t, err, &noTargets)
			assert.Equal(t, Skipped{Targets: []SkippedTarget{tc.skipped}, Total: 1}, noTargets.Skipped)
			assert.Contains(t, err.Error(), tc.skipped.Target)
			assert.Contains(t, err.Error(), tc.skipped.Reason)
		})
	}
}

func TestParseResult_SomeTargetsRejectedSucceeds(t *testing.T) {
	result, warnings, err := parse(1, stderrUnresolved, stderrIPv6)

	require.NoError(t, err)
	assert.Equal(t, 1, result.Stats.Hosts.Total)
	assert.Equal(t, Skipped{
		Targets: []SkippedTarget{{"nosuch.example", reasonUnresolved}, {"2001:db8::1", reasonIPv6}},
		Total:   2,
	}, SkippedTargets(warnings))
}

func TestParseResult_NoRejectedTargetSucceeds(t *testing.T) {
	for name, tc := range map[string]struct {
		total  int
		stderr string
	}{
		"nothing up":           {1, ""},
		"all excluded by nmap": {0, stderrNoTargets},
		"unrelated warnings": {0, `Failed to resolve decoy host "decoy.example": unknown` + "\n" +
			"Warning: Hostname example.com resolves to 2 IPs. Using 192.0.2.1."},
	} {
		t.Run(name, func(t *testing.T) {
			result, warnings, err := parse(tc.total, tc.stderr)

			require.NoError(t, err)
			assert.NotNil(t, result)
			assert.Equal(t, Skipped{Targets: []SkippedTarget{}}, SkippedTargets(warnings))
		})
	}
}

func TestSkippedTargets_BoundsUntrustedText(t *testing.T) {
	t.Run("number", func(t *testing.T) {
		lines := make([]string, 0, maxSkippedTargets+5)
		for i := range maxSkippedTargets + 5 {
			lines = append(lines, fmt.Sprintf(`Failed to resolve "h%d.example".`, i))
		}
		got := SkippedTargets(lines)
		assert.Len(t, got.Targets, maxSkippedTargets)
		assert.Equal(t, maxSkippedTargets+5, got.Total)

		msg := (&NoTargetsError{Skipped: got}).Error()
		assert.Contains(t, msg, "h0.example")
		assert.NotContains(t, msg, fmt.Sprintf("h%d.example", maxNamedTargets))
		assert.Contains(t, msg, fmt.Sprintf("and %d more", maxSkippedTargets+5-maxNamedTargets))
	})

	t.Run("length and characters", func(t *testing.T) {
		name := "a\x00\x1b\xff" + strings.Repeat("é", maxTargetLength)
		got := SkippedTargets([]string{`Failed to resolve "` + name + `".`})
		require.Len(t, got.Targets, 1)
		target := got.Targets[0].Target
		assert.True(t, utf8.ValidString(target))
		assert.Equal(t, maxTargetLength+1, utf8.RuneCountInString(target), "cut to the limit plus an ellipsis")
		assert.True(t, strings.HasPrefix(target, "a\uFFFD\uFFFD\uFFFDé"), "got %q", target)
	})
}

func TestRunBinary_EveryTargetRejected(t *testing.T) {
	installFakeNmap(t, "echo '"+stderrIPv6+"' >&2\necho '"+stderrNoTargets+"' >&2\ncat <<'EOF'\n"+
		string(reportXML(0))+"\nEOF\n")

	result, _, err := Run(context.Background(), nmap.WithTargets("2001:db8::1"))

	assert.Nil(t, result)
	assert.EqualError(t, err, "nmap scanned no targets: 2001:db8::1 (IPv6 target requires IPv6 scanning)")
}

func TestRejectZoneID(t *testing.T) {
	for _, target := range []string{"fe80::1%eth0", "[fe80::1%eth0]", "fe80::1%eth0/128"} {
		require.ErrorContains(t, RejectZoneID(target), "IPv6 zone IDs")
	}
	require.NoError(t, RejectZoneID("2001:db8::1/128"))
}
