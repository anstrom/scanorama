package services

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func zoneRecord(fqdn, rtype string) DNSZoneObservation {
	return DNSZoneObservation{FQDN: fqdn, RecordType: rtype, ZoneName: "lab.local"}
}

func TestDefaultIdentityRankOrder_DNSZoneBetweenSNMPAndPTR(t *testing.T) {
	assert.Equal(t, []string{"cert", "mdns", "snmp", "dns_zone", "ptr"}, DefaultIdentityRankOrder)
	assert.Greater(t, confidenceCert, confidenceMDNS, "a DNS-verified cert name ranks first")
	assert.Less(t, confidenceDNSZone, confidenceSNMP)
	assert.Greater(t, confidenceDNSZone, confidencePTR)
}

func TestResolveDisplayName_DNSZoneRanking(t *testing.T) {
	zone := []DNSZoneObservation{zoneRecord("k8s-node-1.lab.local", "A")}
	ptr := []PTRObservation{{Name: "node1.example.net"}}

	tests := []struct {
		name       string
		in         IdentityInputs
		wantName   string
		wantSource Source
	}{
		{
			name:       "beats PTR",
			in:         IdentityInputs{IPAddress: "10.0.0.5", DNSZoneRecords: zone, PTRRecords: ptr},
			wantName:   "k8s-node-1.lab.local",
			wantSource: SourceDNSZone,
		},
		{
			name: "loses to SNMP",
			in: IdentityInputs{
				IPAddress: "10.0.0.5", SNMPSysName: strPtr("node1-snmp"), DNSZoneRecords: zone,
			},
			wantName:   "node1-snmp",
			wantSource: SourceSNMP,
		},
		{
			name: "loses to mDNS",
			in: IdentityInputs{
				IPAddress: "10.0.0.5", MDNSName: strPtr("node1.local"), DNSZoneRecords: zone,
			},
			wantName:   "node1",
			wantSource: SourceMDNS,
		},
		{
			name: "loses to custom",
			in: IdentityInputs{
				IPAddress: "10.0.0.5", CustomName: strPtr("my-node"), DNSZoneRecords: zone,
			},
			wantName:   "my-node",
			wantSource: SourceCustom,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := ResolveDisplayName(tc.in, DefaultIdentityRankOrder)
			assert.Equal(t, tc.wantName, r.Name)
			assert.Equal(t, tc.wantSource, r.Source)
		})
	}

	r := ResolveDisplayName(IdentityInputs{IPAddress: "10.0.0.5", DNSZoneRecords: zone}, DefaultIdentityRankOrder)
	assert.InDelta(t, confidenceDNSZone, r.Confidence, 0.0001)
}

// A host's address record names the host; a CNAME usually names a service on
// it, so the A record wins even when the alias sorts first.
func TestResolveDisplayName_DNSZoneAddressRecordBeatsCNAME(t *testing.T) {
	in := IdentityInputs{
		IPAddress: "10.0.0.5",
		DNSZoneRecords: []DNSZoneObservation{
			zoneRecord("grafana.lab.local", "CNAME"),
			zoneRecord("k8s-node-1.lab.local", "A"),
		},
	}

	r := ResolveDisplayName(in, DefaultIdentityRankOrder)

	assert.Equal(t, "k8s-node-1.lab.local", r.Name)
	assert.Equal(t, SourceDNSZone, r.Source)
}

func TestResolveDisplayName_DNSZoneCNAMEOnlyIsUsed(t *testing.T) {
	in := IdentityInputs{
		IPAddress:      "10.0.0.5",
		DNSZoneRecords: []DNSZoneObservation{zoneRecord("grafana.lab.local", "CNAME")},
	}

	r := ResolveDisplayName(in, DefaultIdentityRankOrder)

	assert.Equal(t, "grafana.lab.local", r.Name)
	assert.Equal(t, SourceDNSZone, r.Source)
}

func TestResolveDisplayName_DNSZoneWildcardFallsThrough(t *testing.T) {
	in := IdentityInputs{
		IPAddress:      "10.0.0.5",
		DNSZoneRecords: []DNSZoneObservation{zoneRecord("*.apps.lab.local", "A")},
		PTRRecords:     []PTRObservation{{Name: "node1.example.net"}},
	}

	r := ResolveDisplayName(in, DefaultIdentityRankOrder)

	assert.Equal(t, "node1.example.net", r.Name)
	assert.Equal(t, SourcePTR, r.Source)
}

func TestDNSZoneCandidates_OrderDedupeAndTypes(t *testing.T) {
	seen := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	in := IdentityInputs{
		IPAddress: "10.0.0.5",
		DNSZoneRecords: []DNSZoneObservation{
			zoneRecord("grafana.lab.local", "CNAME"),
			zoneRecord("Prometheus.lab.local", "CNAME"),
			zoneRecord("k8s-node-1.lab.local.", "a"),
			{FQDN: "K8S-NODE-1.lab.local", RecordType: "CNAME"},
			zoneRecord("alpha.lab.local", "CNAME"),
			zoneRecord("alpha.lab.local", "AAAA"),
			zoneRecord("v=spf1.lab.local", "TXT"),
			zoneRecord("_sip._tcp.lab.local", "SRV"),
			{FQDN: "grafana.lab.local", RecordType: "CNAME", ObservedAt: seen},
			zoneRecord("  ", "A"),
		},
	}

	cs := dnsZoneCandidates(in)

	names := make([]string, 0, len(cs))
	for _, c := range cs {
		names = append(names, c.Name)
		assert.Equal(t, SourceDNSZone, c.Source)
		assert.True(t, c.Usable, c.Name)
	}
	assert.Equal(t, []string{
		"alpha.lab.local", "k8s-node-1.lab.local", // address records, by name
		"grafana.lab.local", "Prometheus.lab.local", // then CNAME aliases, by name
	}, names)
}

func TestDNSZoneCandidates_EmptyIsNil(t *testing.T) {
	assert.Nil(t, dnsZoneCandidates(IdentityInputs{IPAddress: "10.0.0.5"}))
	assert.Empty(t, dnsZoneCandidates(IdentityInputs{
		DNSZoneRecords: []DNSZoneObservation{zoneRecord("x.lab.local", "TXT")},
	}))
}

func TestValidateDNSZoneName(t *testing.T) {
	long := ""
	for range 64 {
		long += "a"
	}
	tests := []struct {
		name       string
		wantUsable bool
		wantReason string
	}{
		{"nas.home.lan", true, ""},
		{"app-01.corp.internal", true, ""},
		{"host-01.corp.internal", true, ""}, // a PTR-style DHCP prefix is fine in a forward zone
		{"dhcp-pool.lab.local", true, ""},
		{"*.apps.lab.local", false, "wildcard DNS record"},
		{"*", false, "wildcard DNS record"},
		{"10.0.0.5", false, "name is an IP address"},
		{"fe80::1", false, "name is an IP address"},
		{"bad..name.lab", false, "invalid DNS name"},
		{"-lead.lab.local", false, "invalid DNS name"},
		{"spa ce.lab.local", false, "invalid DNS name"},
		{long + ".lab.local", false, "invalid DNS name"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			usable, reason := validateDNSZoneName(tc.name)
			assert.Equal(t, tc.wantUsable, usable)
			assert.Equal(t, tc.wantReason, reason)
		})
	}
}

func TestListNameCandidates_IncludesDNSZoneBetweenSNMPAndPTR(t *testing.T) {
	in := IdentityInputs{
		IPAddress:   "10.0.0.5",
		MDNSName:    strPtr("node1.local"),
		SNMPSysName: strPtr("node1-snmp"),
		DNSZoneRecords: []DNSZoneObservation{
			zoneRecord("grafana.lab.local", "CNAME"),
			zoneRecord("*.apps.lab.local", "A"),
			zoneRecord("k8s-node-1.lab.local", "A"),
		},
		PTRRecords:   []PTRObservation{{Name: "node1.example.net"}},
		CertSubjects: []CertSubject{{Name: "node1.example.net", Kind: "cn"}},
	}

	cs := ListNameCandidates(in, DefaultIdentityRankOrder)

	require.Len(t, cs, 7)
	sources := make([]Source, 0, len(cs))
	for _, c := range cs {
		sources = append(sources, c.Source)
	}
	// The certificate name is not verified, so it is listed last.
	assert.Equal(t, []Source{
		SourceMDNS, SourceSNMP, SourceDNSZone, SourceDNSZone, SourceDNSZone, SourcePTR, SourceCert,
	}, sources)

	// The wildcard is listed, unusable with its reason, between the address
	// records (sorted by name) and the alias.
	assert.Equal(t, "*.apps.lab.local", cs[2].Name)
	assert.False(t, cs[2].Usable)
	assert.Equal(t, "wildcard DNS record", cs[2].NotUsableReason)
	assert.Equal(t, "k8s-node-1.lab.local", cs[3].Name)
	assert.True(t, cs[3].Usable)
	assert.Equal(t, "grafana.lab.local", cs[4].Name)
}
