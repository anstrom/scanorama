package services

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestFloatingName(t *testing.T) {
	const a, b, w = "a.k8s.example", "b.k8s.example", "*.k8s.example"
	for _, tc := range []struct {
		names []string
		want  string
	}{
		{[]string{a, b, w}, w}, {[]string{w}, w}, {[]string{a, b}, "k8s.example"},
		{[]string{a}, a}, {[]string{a, "z.other.example"}, a},
		{[]string{"a.co.uk", "b.co.uk"}, "a.co.uk"},
	} {
		in := IdentityInputs{Floating: true}
		for _, name := range tc.names {
			in.DNSZoneRecords = append(in.DNSZoneRecords, DNSZoneObservation{FQDN: name, RecordType: "A"})
		}
		rank := []string{"dns_zone"}
		assert.Equal(t, tc.want, ResolveDisplayName(in, rank).Name)
		custom := "my address"
		in.Hostname, in.HostnameSource = &custom, SourceManual
		assert.Equal(t, custom, ResolveDisplayName(in, rank).Name)
		in.Hostname = nil
		in.CustomName = &custom
		assert.Equal(t, custom, ResolveDisplayName(in, rank).Name)
	}
	ordinary := IdentityInputs{DNSZoneRecords: []DNSZoneObservation{
		{FQDN: w, RecordType: "A"}, {FQDN: a, RecordType: "A"}}}
	assert.Equal(t, a, ResolveDisplayName(ordinary, []string{"dns_zone"}).Name)
}
