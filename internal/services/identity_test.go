package services

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

func defaultRankOrder() []string { return []string{"mdns", "snmp", "ptr", "cert"} }

func TestResolveDisplayName_CustomWinsOverEverything(t *testing.T) {
	in := IdentityInputs{
		IPAddress:    "192.168.1.10",
		CustomName:   strPtr("my-laptop"),
		MDNSName:     strPtr("sams-macbook.local"),
		SNMPSysName:  strPtr("laptop-snmp"),
		PTRRecords:   []PTRObservation{{Name: "laptop.example.com", ObservedAt: time.Now()}},
		CertSubjects: []CertSubject{{Name: "laptop.example.com", ForwardMatchesIP: true}},
	}

	r := ResolveDisplayName(in, defaultRankOrder())

	assert.Equal(t, "my-laptop", r.Name)
	assert.Equal(t, SourceCustom, r.Source)
	assert.InDelta(t, confidenceCustom, r.Confidence, 0.0001)
}

func TestResolveDisplayName_CustomWhitespaceOnlyIsIgnored(t *testing.T) {
	in := IdentityInputs{
		IPAddress:  "192.168.1.10",
		CustomName: strPtr("   "),
		MDNSName:   strPtr("laptop.local"),
	}

	r := ResolveDisplayName(in, defaultRankOrder())

	assert.Equal(t, "laptop", r.Name)
	assert.Equal(t, SourceMDNS, r.Source)
}

func TestResolveDisplayName_CustomTrimmed(t *testing.T) {
	in := IdentityInputs{
		IPAddress:  "192.168.1.10",
		CustomName: strPtr("  hub  "),
	}

	r := ResolveDisplayName(in, defaultRankOrder())

	assert.Equal(t, "hub", r.Name)
	assert.Equal(t, SourceCustom, r.Source)
}

func TestResolveDisplayName_RankOrderRespected(t *testing.T) {
	in := IdentityInputs{
		IPAddress:   "192.168.1.10",
		MDNSName:    strPtr("laptop.local"),
		SNMPSysName: strPtr("laptop-snmp"),
	}

	mdnsFirst := ResolveDisplayName(in, []string{"mdns", "snmp"})
	assert.Equal(t, "laptop", mdnsFirst.Name)
	assert.Equal(t, SourceMDNS, mdnsFirst.Source)

	snmpFirst := ResolveDisplayName(in, []string{"snmp", "mdns"})
	assert.Equal(t, "laptop-snmp", snmpFirst.Name)
	assert.Equal(t, SourceSNMP, snmpFirst.Source)
}

func TestResolveDisplayName_SkipsUnusableMDNS(t *testing.T) {
	in := IdentityInputs{
		IPAddress:   "192.168.1.10",
		MDNSName:    strPtr("laptop"), // missing .local suffix
		SNMPSysName: strPtr("fallback"),
	}

	r := ResolveDisplayName(in, defaultRankOrder())

	assert.Equal(t, "fallback", r.Name)
	assert.Equal(t, SourceSNMP, r.Source)
}

func TestResolveDisplayName_PTRQualityFilterRejects(t *testing.T) {
	in := IdentityInputs{
		IPAddress: "10.1.2.3",
		PTRRecords: []PTRObservation{
			{Name: "dhcp-1-2-3.dynamic.comcast.net", ObservedAt: time.Now()},
		},
	}

	r := ResolveDisplayName(in, []string{"ptr"})

	assert.Equal(t, "10.1.2.3", r.Name, "quality-filtered PTR should fall through to IP")
	assert.Equal(t, SourceIP, r.Source)
}

func TestResolveDisplayName_PTRFirstUsableWins(t *testing.T) {
	now := time.Now()
	in := IdentityInputs{
		IPAddress: "10.1.2.3",
		PTRRecords: []PTRObservation{
			{Name: "dhcp-1-2-3.dynamic.comcast.net", ObservedAt: now},
			{Name: "laptop.example.com", ObservedAt: now},
		},
	}

	r := ResolveDisplayName(in, []string{"ptr"})

	assert.Equal(t, "laptop.example.com", r.Name)
	assert.Equal(t, SourcePTR, r.Source)
}

func TestResolveDisplayName_CertRequiresReverseMatch(t *testing.T) {
	in := IdentityInputs{
		IPAddress: "10.1.2.3",
		CertSubjects: []CertSubject{
			{Name: "unrelated.example.com", Kind: "cn", ForwardMatchesIP: false},
		},
	}

	skipped := ResolveDisplayName(in, []string{"cert"})
	assert.Equal(t, SourceIP, skipped.Source)

	in.CertSubjects[0].ForwardMatchesIP = true
	matched := ResolveDisplayName(in, []string{"cert"})
	assert.Equal(t, "unrelated.example.com", matched.Name)
	assert.Equal(t, SourceCert, matched.Source)
}

func TestResolveDisplayName_UnknownSourceSilentlySkipped(t *testing.T) {
	in := IdentityInputs{
		IPAddress: "192.168.1.10",
		MDNSName:  strPtr("laptop.local"),
	}

	r := ResolveDisplayName(in, []string{"made-up-source", "", "mdns"})

	assert.Equal(t, "laptop", r.Name)
	assert.Equal(t, SourceMDNS, r.Source)
}

func TestResolveDisplayName_FallbackToIP(t *testing.T) {
	in := IdentityInputs{IPAddress: "10.1.2.3"}

	r := ResolveDisplayName(in, defaultRankOrder())

	assert.Equal(t, "10.1.2.3", r.Name)
	assert.Equal(t, SourceIP, r.Source)
	assert.InDelta(t, confidenceIP, r.Confidence, 0.0001)
}

func TestResolveDisplayName_EmptyRankOrderFallsThroughToIP(t *testing.T) {
	in := IdentityInputs{
		IPAddress: "10.1.2.3",
		MDNSName:  strPtr("laptop.local"),
	}

	r := ResolveDisplayName(in, nil)

	assert.Equal(t, "10.1.2.3", r.Name)
	assert.Equal(t, SourceIP, r.Source)
}

func TestValidateSNMPSysName(t *testing.T) {
	tests := []struct {
		name       string
		input      string
		wantUsable bool
		wantReason string
	}{
		{"normal", "switch-01", true, ""},
		{"with spaces", "Office Printer 3", true, ""},
		{
			"too long",
			strings.Repeat("a", maxSNMPSysNameLen+1),
			false,
			"sys_name too long",
		},
		{"contains tab", "switch\t01", false, "sys_name contains non-printable characters"},
		{"contains null byte", "switch\x00", false, "sys_name contains non-printable characters"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			usable, reason := validateSNMPSysName(tc.input)
			assert.Equal(t, tc.wantUsable, usable)
			assert.Equal(t, tc.wantReason, reason)
		})
	}
}

func TestListNameCandidates_ExcludesCustomName(t *testing.T) {
	in := IdentityInputs{
		IPAddress:  "10.1.2.3",
		CustomName: strPtr("alias"),
		MDNSName:   strPtr("laptop.local"),
	}

	cs := ListNameCandidates(in, DefaultIdentityRankOrder)

	for _, c := range cs {
		assert.NotEqual(t, SourceCustom, c.Source, "custom_name must not appear in candidate list")
	}
	require.Len(t, cs, 1)
	assert.Equal(t, "laptop", cs[0].Name)
}

func TestListNameCandidates_StableOrderCertMDNSSNMPPTR(t *testing.T) {
	now := time.Now()
	in := IdentityInputs{
		IPAddress:   "10.1.2.3",
		MDNSName:    strPtr("laptop.local"),
		SNMPSysName: strPtr("laptop-snmp"),
		PTRRecords: []PTRObservation{
			{Name: "laptop.example.com", ObservedAt: now},
		},
		CertSubjects: []CertSubject{
			{Name: "laptop.example.com", Kind: "cn", ForwardMatchesIP: true, ObservedAt: now},
		},
	}

	cs := ListNameCandidates(in, DefaultIdentityRankOrder)

	require.Len(t, cs, 4)
	assert.Equal(t, SourceCert, cs[0].Source)
	assert.Equal(t, SourceMDNS, cs[1].Source)
	assert.Equal(t, SourceSNMP, cs[2].Source)
	assert.Equal(t, SourcePTR, cs[3].Source)
}

func TestListNameCandidates_ReturnsEmptySliceNotNil(t *testing.T) {
	in := IdentityInputs{IPAddress: "10.1.2.3"}

	cs := ListNameCandidates(in, DefaultIdentityRankOrder)

	require.NotNil(t, cs, "must be empty slice not nil so JSON encodes as [] not null")
	assert.Len(t, cs, 0)
}

func TestListNameCandidates_IncludesUnusableWithReason(t *testing.T) {
	now := time.Now()
	in := IdentityInputs{
		IPAddress: "10.1.2.3",
		MDNSName:  strPtr("bare-mdns"), // missing .local
		PTRRecords: []PTRObservation{
			{Name: "dhcp-1-2-3.dynamic.comcast.net", ObservedAt: now},
		},
		CertSubjects: []CertSubject{
			{Name: "unrelated.example.com", Kind: "cn", ForwardMatchesIP: false, Checked: true, ObservedAt: now},
			{Name: "new.example.com", Kind: "san", ObservedAt: now},
			{Name: "*.example.com", Kind: "san", Checked: true, ObservedAt: now},
			{Name: "ip-10-1-2-3.ec2.internal", Kind: "san", ForwardMatchesIP: true, Checked: true, ObservedAt: now},
		},
	}

	cs := ListNameCandidates(in, DefaultIdentityRankOrder)

	type row struct {
		source Source
		name   string
		reason string
	}
	got := make([]row, 0, len(cs))
	for _, c := range cs {
		assert.False(t, c.Usable, c.Name)
		got = append(got, row{c.Source, c.Name, c.NotUsableReason})
	}
	// Unusable certificate names come last, after every other source.
	assert.Equal(t, []row{
		{SourceMDNS, "bare-mdns", "mDNS name does not end in .local"},
		{SourcePTR, "dhcp-1-2-3.dynamic.comcast.net", "filtered: unusable PTR pattern"},
		{SourceCert, "unrelated.example.com", "does not resolve to the host's address"},
		{SourceCert, "new.example.com", "not looked up in DNS yet"},
		{SourceCert, "*.example.com", "not a DNS host name"},
		{SourceCert, "ip-10-1-2-3.ec2.internal", "filtered: generated DNS name pattern"},
	}, got)
}

func TestListNameCandidates_SNMPEmptyOrNilProducesNothing(t *testing.T) {
	in := IdentityInputs{IPAddress: "10.1.2.3", SNMPSysName: strPtr("")}

	cs := ListNameCandidates(in, DefaultIdentityRankOrder)

	assert.Empty(t, cs)
}

func TestConfidenceFor(t *testing.T) {
	tests := []struct {
		source Source
		want   float64
	}{
		{SourceCustom, confidenceCustom},
		{SourceMDNS, confidenceMDNS},
		{SourceSNMP, confidenceSNMP},
		{SourceDNSZone, confidenceDNSZone},
		{SourcePTR, confidencePTR},
		{SourceCert, confidenceCert},
		{SourceIP, confidenceIP},
		{Source("unknown"), confidenceIP},
	}
	for _, tc := range tests {
		t.Run(string(tc.source), func(t *testing.T) {
			assert.InDelta(t, tc.want, confidenceFor(tc.source), 0.0001)
		})
	}
}

func TestListNameCandidates_LocalPseudoDomainDropped(t *testing.T) {
	cs := ListNameCandidates(IdentityInputs{
		IPAddress: "10.0.0.60",
		MDNSName:  strPtr("scanorama.local"),
		PTRRecords: []PTRObservation{
			{Name: "scanorama.local"},
			{Name: "srv.corp.local"},
		},
	}, DefaultIdentityRankOrder)
	require.Len(t, cs, 3)
	assert.Equal(t, "scanorama", cs[0].Name)
	assert.Equal(t, SourceMDNS, cs[0].Source)
	assert.Equal(t, "scanorama", cs[1].Name)
	assert.Equal(t, SourcePTR, cs[1].Source)
	assert.Equal(t, "srv.corp.local", cs[2].Name, "an Active Directory name keeps its domain")
}

// A certificate name DNS resolves to the host settles its name: it wins over
// mDNS, SNMP, zone and PTR names; only a custom name beats it.
func TestResolveDisplayName_VerifiedCertNameWins(t *testing.T) {
	in := IdentityInputs{
		IPAddress:      "10.0.0.60",
		MDNSName:       strPtr("scanorama.local"),
		SNMPSysName:    strPtr("scanorama-snmp"),
		DNSZoneRecords: []DNSZoneObservation{{FQDN: "scanorama.lab.example", RecordType: "A"}},
		PTRRecords:     []PTRObservation{{Name: "scanorama"}},
		CertSubjects: []CertSubject{
			{Name: "unchecked.example.com", Kind: "cn"},
			{Name: "scanorama.s6.example.com", Kind: "san", ForwardMatchesIP: true, Checked: true},
		},
	}

	r := ResolveDisplayName(in, DefaultIdentityRankOrder)
	assert.Equal(t, "scanorama.s6.example.com", r.Name)
	assert.Equal(t, SourceCert, r.Source)
	assert.InDelta(t, confidenceCert, r.Confidence, 0.0001)

	in.CustomName = strPtr("Scanner")
	assert.Equal(t, SourceCustom, ResolveDisplayName(in, DefaultIdentityRankOrder).Source)

	// Without a verified name the other sources decide, mDNS first.
	in.CustomName = nil
	in.CertSubjects = in.CertSubjects[:1]
	assert.Equal(t, SourceMDNS, ResolveDisplayName(in, DefaultIdentityRankOrder).Source)
}

func TestDeviceNameUsesIdentityRanking(t *testing.T) {
	in := IdentityInputs{
		IPAddress: "192.0.2.42",
		DeviceReportedName: db.DeviceReportedName{
			Name: "Example Listening Room", Source: string(SourceAirPlay), ObservedAt: time.Now(),
		},
	}
	got := ResolveDisplayName(in, DefaultIdentityRankOrder)
	assert.Equal(t, SourceAirPlay, got.Source)
	assert.Equal(t, "Example Listening Room", got.Name)
	in.MDNSName = new("Example Listening Room.local")
	got = ResolveDisplayName(in, DefaultIdentityRankOrder)
	assert.Equal(t, SourceMDNS, got.Source)
	assert.Len(t, ListNameCandidates(in, DefaultIdentityRankOrder), 1)
	in.CustomName = new("My receiver")
	assert.Equal(t, SourceCustom, ResolveDisplayName(in, DefaultIdentityRankOrder).Source)
}
