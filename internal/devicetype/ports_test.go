package devicetype

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestIdentificationPorts_CoversEveryPortRule is the drift test: every port
// the classifier has a rule for is in the identification set, and the set
// holds nothing else.
func TestIdentificationPorts_CoversEveryPortRule(t *testing.T) {
	got := IdentificationPorts()
	keys := make(map[string]bool, len(got))
	for _, p := range got {
		key := portKey(p)
		assert.False(t, keys[key], "%s listed twice", key)
		keys[key] = true
		_, ok := rules.Port[key]
		assert.True(t, ok, "%s has no port rule", key)
	}
	for key := range rules.Port {
		assert.True(t, keys[key], "port rule %s is missing from IdentificationPorts", key)
	}
	assert.Len(t, got, len(rules.Port))
}

func TestIdentificationPorts_SortedTCPThenUDP(t *testing.T) {
	got := IdentificationPorts()
	require.NotEmpty(t, got)
	seenUDP := false
	for i, p := range got {
		switch p.Protocol {
		case "udp":
			seenUDP = true
		case "tcp":
			assert.False(t, seenUDP, "tcp port %d after a udp port", p.Number)
		default:
			t.Errorf("unexpected protocol %q", p.Protocol)
		}
		if i > 0 && got[i-1].Protocol == p.Protocol {
			assert.Less(t, got[i-1].Number, p.Number)
		}
	}
}

func TestIdentificationPortSpec(t *testing.T) {
	spec := IdentificationPortSpec()
	require.True(t, strings.HasPrefix(spec, "T:"), spec)
	assert.Contains(t, spec, ",U:")
	assert.Contains(t, spec, "7000")
	assert.Contains(t, spec, "8291")
	tcpPart, udpPart, ok := strings.Cut(spec, ",U:")
	require.True(t, ok)
	assert.Contains(t, strings.Split(udpPart, ","), "5683")

	// The web UI ports are probed for their page titles, once each.
	tcpPorts := strings.Split(strings.TrimPrefix(tcpPart, "T:"), ",")
	for _, p := range []string{"80", "443", "8080", "8443"} {
		assert.Contains(t, tcpPorts, p)
	}
	seen := map[string]bool{}
	for _, p := range tcpPorts {
		assert.False(t, seen[p], "tcp port %s listed twice", p)
		seen[p] = true
	}
}

func TestPortSpec(t *testing.T) {
	tests := []struct {
		name string
		in   []Port
		want string
	}{
		{"empty", nil, ""},
		{"tcp only", ports(tcp(22), tcp(80)), "T:22,80"},
		{"udp only", ports(udp(53)), "U:53"},
		{"both", ports(tcp(22), udp(161), tcp(443)), "T:22,443,U:161"},
		{"other protocols dropped", ports(tcp(22), Port{Number: 9, Protocol: "sctp"}), "T:22"},
		{"protocol case ignored", ports(Port{Number: 22, Protocol: "TCP"}), "T:22"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, PortSpec(tt.in))
		})
	}
}
