package enrichment

import (
	"net"
	"testing"

	"github.com/miekg/dns"
	"github.com/stretchr/testify/assert"
)

func TestMDNSOwnerAddressFamily(t *testing.T) {
	host := mdnsOwner{fqdn: "lab.local.", ip: net.ParseIP("2001:db8::1")}
	header := dns.RR_Header{Name: host.fqdn}
	records := []dns.RR{
		&dns.A{Hdr: header, A: net.ParseIP("192.0.2.1")},
		&dns.AAAA{Hdr: header, AAAA: net.ParseIP("2001:db8::2")},
		&dns.AAAA{Hdr: header, AAAA: host.ip},
	}
	assert.True(t, host.addressesAgree(records[:1]))
	assert.False(t, host.addressesAgree(records[:2]))
	assert.True(t, host.addressesAgree(records))
	host.ip = net.ParseIP("192.0.2.2")
	assert.True(t, host.addressesAgree(records[1:]))
	assert.False(t, host.addressesAgree(records))
}
