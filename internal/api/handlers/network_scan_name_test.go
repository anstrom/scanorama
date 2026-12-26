package handlers

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"

	"github.com/anstrom/scanorama/internal/services"
)

func TestNetworkScanName(t *testing.T) {
	assert.Equal(t, "Network scan: Lab (10.0.0.0/23, 12 active hosts)",
		networkScanName("Lab", "10.0.0.0/23", 12))
	assert.Equal(t, "Network scan: Lab (10.0.0.0/23, 1 active host)",
		networkScanName("Lab", "10.0.0.0/23", 1))
}

func TestNetworkScanName_FitsScanNameLimit(t *testing.T) {
	const ipv6CIDR = "2001:db8:abcd:1234:5678:9abc:def0:1234/128"
	for _, tc := range []struct{ name, network string }{
		{name: "ascii", network: strings.Repeat("n", 100)},
		{name: "multibyte", network: strings.Repeat("ø", 100)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := networkScanName(tc.network, ipv6CIDR, 500)
			assert.Equal(t, services.MaxScanNameLength, utf8.RuneCountInString(got))
			assert.True(t, utf8.ValidString(got))
			assert.Contains(t, got, "...")
			assert.True(t, strings.HasSuffix(got, "("+ipv6CIDR+", 500 active hosts)"))
		})
	}
}

func TestTruncateRunes(t *testing.T) {
	assert.Equal(t, "short", truncateRunes("short", 10))
	assert.Equal(t, "abcd...", truncateRunes("abcdefghij", 7))
	// "ø" is two bytes and one character.
	assert.Equal(t, "øøøø", truncateRunes("øøøø", 4))
	assert.Equal(t, "øøø...", truncateRunes("øøøøøøø", 6))
	assert.Equal(t, "", truncateRunes("abcdef", 2))
}
