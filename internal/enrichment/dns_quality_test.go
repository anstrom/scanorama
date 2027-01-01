package enrichment_test

import (
	"testing"

	"github.com/anstrom/scanorama/internal/enrichment"
)

func TestDNSNameIsUsable(t *testing.T) {
	accept := []string{
		"pihole.local",
		"synology.home",
		"router.lan",
		"myserver.example.com",
		"nas.internal",
		"apple-tv.local",
		"homey-0123456789abcdef.example", // word before a serial number
		"decade.example.com",             // short word of hexadecimal letters
		"0123456789ab.example.com",       // as long as a MAC address
	}
	reject := []string{
		"192-168-1-50.local",          // IP literal with hyphens
		"10.0.0.1",                    // bare IP
		"dhcp-192.example.com",        // dhcp- prefix
		"host-10-0-0-1.isp.net",       // host- prefix
		"ip-172-16-0-5.ec2.internal",  // ip- prefix
		"client-abcd.corp",            // client- prefix
		"1.0.168.192.in-addr.arpa",    // purely numeric labels (reversed IP)
		"broadband.12345.dynamic.net", // .dynamic. fragment
		"pool.dhcp.example.com",       // .dhcp. fragment
		"abc.broadband.isp.com",       // .broadband. fragment
		"",                            // empty
		"0123456789ABCDEF0123456789abcdef01234.id.example.direct", // name made for a device's certificate
		"01234567-89ab-cdef-0123-456789abcdef.local",              // UUID
	}

	for _, name := range accept {
		t.Run("accept/"+name, func(t *testing.T) {
			if !enrichment.DNSNameIsUsable(name) {
				t.Errorf("expected %q to pass quality filter, but it was rejected", name)
			}
		})
	}
	for _, name := range reject {
		t.Run("reject/"+name, func(t *testing.T) {
			if enrichment.DNSNameIsUsable(name) {
				t.Errorf("expected %q to be rejected by quality filter, but it passed", name)
			}
		})
	}
}
