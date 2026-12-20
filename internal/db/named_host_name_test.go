package db

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMeaningfulDeviceName(t *testing.T) {
	const ip4 = "192.0.2.10"
	const ip6 = "2001:db8::10"

	tests := []struct {
		name string
		in   string
		ip   string
		want string
	}{
		// Preserved names, original case.
		{"plain hostname", "nas01", ip4, "nas01"},
		{"fqdn keeps case", "Web-Server.Example.com", ip4, "Web-Server.Example.com"},
		{"custom name with spaces", "Kitchen Printer", ip4, "Kitchen Printer"},
		{"mdns name", "Living-Room-TV.local", ip4, "Living-Room-TV.local"},
		{"mdns service instance", "Andreas's MacBook Pro", ip4, "Andreas's MacBook Pro"},
		{"unicode name", "Café Router", ip4, "Café Router"},
		{"trims and collapses whitespace", "  Office \t  Switch \n", ip4, "Office Switch"},
		{"digits not an address", "printer-2", ip4, "printer-2"},
		{"other host's partial number", "rack-192-0", ip4, "rack-192-0"},
		{"empty ip still allows names", "nas01", "", "nas01"},
		{"exactly max runes", strings.Repeat("a", maxDeviceNameRunes), ip4, strings.Repeat("a", maxDeviceNameRunes)},

		// Empty.
		{"empty", "", ip4, ""},
		{"whitespace only", " \t\n ", ip4, ""},
		{"lone dot", ".", ip4, ""},

		// IP literals.
		{"same ipv4", ip4, ip4, ""},
		{"other ipv4", "198.51.100.7", ip4, ""},
		{"ipv4 trailing dot", "192.0.2.10.", ip4, ""},
		{"ipv6", ip6, ip6, ""},
		{"bracketed ipv6", "[2001:db8::10]", ip6, ""},
		{"ipv6 with zone", "fe80::1%eth0", ip6, ""},
		{"ipv4-mapped ipv6", "::ffff:192.0.2.10", ip4, ""},

		// IP-derived names.
		{"cloud ip label", "ip-192-0-2-10.cloud", ip4, ""},
		{"ec2 internal", "ip-10-0-0-5.ec2.internal", ip4, ""},
		{"bare dashed label", "192-0-2-10.example.net", ip4, ""},
		{"dashed label other address", "203-0-113-9", ip4, ""},
		{"host prefix", "host-198-51-100-7.isp.example", ip4, ""},
		{"isp label containing ip", "c-192-0-2-10.hsd1.ca.example.net", ip4, ""},
		{"reversed ip in label", "10-2-0-192.dyn.example.net", ip4, ""},
		{"wildcard dns service", "192.0.2.10.nip.io", ip4, ""},
		{"ipv6 dashed label", "2001-db8--10.example.net", ip6, ""},
		{"uppercase derived", "IP-192-0-2-10.Cloud", ip4, ""},

		// Reverse DNS zones.
		{"ipv4 ptr name", "10.2.0.192.in-addr.arpa", ip4, ""},
		{"ipv4 ptr trailing dot", "10.2.0.192.in-addr.arpa.", ip4, ""},
		{"ipv6 ptr name", "0.1.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.8.b.d.0.1.0.0.2.ip6.arpa", ip6, ""},
		{"bare reverse zone", "in-addr.arpa", ip4, ""},

		// Loopback.
		{"localhost", "localhost", ip4, ""},
		{"localhost case", "LocalHost", ip4, ""},
		{"localhost.localdomain", "localhost.localdomain", ip4, ""},
		{"localhost subdomain", "app.localhost", ip4, ""},
		{"ip6-localhost", "ip6-localhost", ip6, ""},

		// Placeholders.
		{"unknown", "unknown", ip4, ""},
		{"unknown upper", "UNKNOWN", ip4, ""},
		{"parenthesized unknown", "(unknown)", ip4, ""},
		{"unresolved", "unresolved", ip4, ""},
		{"n/a", "N/A", ip4, ""},
		{"dash", "-", ip4, ""},

		// Unsafe characters.
		{"newline inside", "nas\n01", ip4, "nas 01"},
		{"nul byte", "nas\x0001", ip4, ""},
		{"escape sequence", "nas\x1b[31m", ip4, ""},
		{"bidi override", "nas\u202e10", ip4, ""},
		{"zero width space", "nas\u200b01", ip4, ""},
		{"invalid utf8", "nas\xff", ip4, ""},

		// Oversize.
		{"over max runes", strings.Repeat("a", maxDeviceNameRunes+1), ip4, ""},
		{"over max multibyte runes", strings.Repeat("é", maxDeviceNameRunes+1), ip4, ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, meaningfulDeviceName(tc.in, tc.ip))
		})
	}
}
