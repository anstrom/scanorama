package services

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/anstrom/scanorama/internal/db"
)

func ptrRecords(names ...string) []PTRObservation {
	out := make([]PTRObservation, 0, len(names))
	for _, n := range names {
		out = append(out, PTRObservation{Name: n})
	}
	return out
}

func TestResolveDisplayName_Hostname(t *testing.T) {
	const ip = "192.0.2.10"
	verified := []CertSubject{{Name: "web.example.com", ForwardMatchesIP: true, Checked: true}}
	tests := map[string]struct {
		in     IdentityInputs
		want   string
		source Source
	}{
		"manual beats every automatic source": {
			in: IdentityInputs{
				Hostname: strPtr("nas"), HostnameSource: SourceManual, MDNSName: strPtr("printer.local"),
				SNMPSysName: strPtr("core-sw"), PTRRecords: ptrRecords("a.example.com"), CertSubjects: verified,
				DNSZoneRecords: []DNSZoneObservation{{FQDN: "zone.example.com", RecordType: "A"}},
			},
			want: "nas", source: SourceManual,
		},
		"custom beats manual": {
			in:   IdentityInputs{CustomName: strPtr("My NAS"), Hostname: strPtr("nas"), HostnameSource: SourceManual},
			want: "My NAS", source: SourceCustom,
		},
		"manual is kept as typed": {
			in:   IdentityInputs{Hostname: strPtr(" host-1.local "), HostnameSource: SourceManual},
			want: "host-1.local", source: SourceManual,
		},
		"a blank manual hostname is no name": {
			in: IdentityInputs{
				Hostname: strPtr("  "), HostnameSource: SourceManual, PTRRecords: ptrRecords("a.example.com"),
			},
			want: "a.example.com", source: SourcePTR,
		},
		"unknown source ranks below a PTR record": {
			in:   IdentityInputs{Hostname: strPtr("old"), PTRRecords: ptrRecords("a.example.com")},
			want: "a.example.com", source: SourcePTR,
		},
		"unknown source picks its own PTR record": {
			in: IdentityInputs{
				Hostname: strPtr("B.example.com"), PTRRecords: ptrRecords("a.example.com", "b.example.com."),
			},
			want: "b.example.com.", source: SourcePTR,
		},
		"unknown source is used when nothing else is usable": {
			in:   IdentityInputs{Hostname: strPtr("old.local"), PTRRecords: ptrRecords("dhcp-10.example.com")},
			want: "old", source: SourceHostname,
		},
		"unknown source that looks generated is no name": {
			in:   IdentityInputs{Hostname: strPtr("dhcp-10.example.com")},
			want: ip, source: SourceIP,
		},
		"a source the resolver does not know counts as unknown": {
			in:   IdentityInputs{Hostname: strPtr("old"), HostnameSource: "guess"},
			want: "old", source: SourceHostname,
		},
		"ptr picks its own record of several": {
			in: IdentityInputs{
				Hostname: strPtr("b.example.com"), HostnameSource: SourcePTR,
				PTRRecords: ptrRecords("a.example.com", "b.example.com"),
			},
			want: "b.example.com", source: SourcePTR,
		},
		"ptr beats older records with other names": {
			in: IdentityInputs{
				Hostname: strPtr("new.example.com"), HostnameSource: SourcePTR,
				PTRRecords: ptrRecords("a.example.com"),
			},
			want: "new.example.com", source: SourcePTR,
		},
		"ptr that looks generated leaves the next record": {
			in: IdentityInputs{
				Hostname: strPtr("dhcp-10.example.com"), HostnameSource: SourcePTR,
				PTRRecords: ptrRecords("a.example.com"),
			},
			want: "a.example.com", source: SourcePTR,
		},
		"mdns ranks as mDNS, after the mDNS name": {
			in: IdentityInputs{
				Hostname: strPtr("stored"), HostnameSource: SourceMDNS, MDNSName: strPtr("printer.local"),
				PTRRecords: ptrRecords("a.example.com"),
			},
			want: "printer", source: SourceMDNS,
		},
		"mdns without an mDNS name": {
			in: IdentityInputs{
				Hostname: strPtr("stored.local"), HostnameSource: SourceMDNS, SNMPSysName: strPtr("core-sw"),
			},
			want: "stored", source: SourceMDNS,
		},
		"a blank PTR record is no name": {
			in:   IdentityInputs{Hostname: strPtr("nas"), PTRRecords: ptrRecords("   ", "\t")},
			want: "nas", source: SourceHostname,
		},
		"a PTR record is trimmed": {
			in:   IdentityInputs{PTRRecords: ptrRecords(" a.example.com ")},
			want: "a.example.com", source: SourcePTR,
		},
		"snmp without an SNMP name": {
			in: IdentityInputs{
				Hostname: strPtr("stored"), HostnameSource: SourceSNMP, PTRRecords: ptrRecords("a.example.com"),
			},
			want: "stored", source: SourceSNMP,
		},
		"cert that DNS confirms": {
			in: IdentityInputs{
				Hostname: strPtr("web.example.com"), HostnameSource: SourceCert, CertSubjects: verified,
			},
			want: "web.example.com", source: SourceCert,
		},
		"cert that DNS does not confirm": {
			in:   IdentityInputs{Hostname: strPtr("web.example.com"), HostnameSource: SourceCert},
			want: ip, source: SourceIP,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			tc.in.IPAddress = ip
			got := ResolveDisplayName(tc.in, DefaultIdentityRankOrder)
			assert.Equal(t, tc.want, got.Name)
			assert.Equal(t, tc.source, got.Source)
		})
	}
}

// A stored hostname is no better than the same name reported by its source.
func TestHostnameCandidate_SameChecksAsItsSource(t *testing.T) {
	names := []string{
		"nas", "nas.local", "Office Printer 3", "host-1", "dhcp-10.example.com", "192.0.2.10", "sw\t1",
		strings.Repeat("x", maxSNMPSysNameLen), strings.Repeat("x", maxSNMPSysNameLen+1),
	}
	reported := map[Source]func(name string) IdentityInputs{
		SourceMDNS: func(name string) IdentityInputs { return IdentityInputs{MDNSName: &name} },
		SourceSNMP: func(name string) IdentityInputs { return IdentityInputs{SNMPSysName: &name} },
		SourcePTR:  func(name string) IdentityInputs { return IdentityInputs{PTRRecords: ptrRecords(name)} },
		// Not confirmed by DNS: the certificate names that are, are loaded with the host.
		SourceCert: func(name string) IdentityInputs {
			return IdentityInputs{CertSubjects: []CertSubject{{Name: name}}}
		},
	}
	for source, inputs := range reported {
		for _, name := range names {
			want := ListNameCandidates(inputs(name), DefaultIdentityRankOrder)
			got := ListNameCandidates(IdentityInputs{Hostname: &name, HostnameSource: source}, DefaultIdentityRankOrder)
			if assert.Len(t, got, 1) && assert.Len(t, want, 1) {
				assert.Equal(t, want[0].Usable, got[0].Usable, "%s %q", source, name)
				assert.Equal(t, want[0].Name, got[0].Name, "%s %q", source, name)
				assert.Equal(t, source, got[0].Source)
			}
		}
	}
}

// manual and hostname rank by fixed rules, whatever the rank order says.
func TestResolveDisplayName_RankOrderCannotMoveTheHostname(t *testing.T) {
	order := []string{"hostname", "ptr", "manual"}

	unknown := ResolveDisplayName(
		IdentityInputs{Hostname: strPtr("old"), PTRRecords: ptrRecords("a.example.com")}, order)
	assert.Equal(t, SourcePTR, unknown.Source)

	manual := ResolveDisplayName(IdentityInputs{
		Hostname: strPtr("nas"), HostnameSource: SourceManual, PTRRecords: ptrRecords("a.example.com"),
	}, order)
	assert.Equal(t, SourceManual, manual.Source)
}

func TestListNameCandidates_Hostname(t *testing.T) {
	type row struct {
		name   string
		source Source
		usable bool
	}
	tests := map[string]struct {
		in   IdentityInputs
		want []row
	}{
		"manual comes first, beside the same name from another source": {
			in: IdentityInputs{
				Hostname: strPtr("a.example.com"), HostnameSource: SourceManual, MDNSName: strPtr("nas.local"),
				PTRRecords: ptrRecords("a.example.com"),
			},
			want: []row{
				{"a.example.com", SourceManual, true}, {"nas", SourceMDNS, true}, {"a.example.com", SourcePTR, true},
			},
		},
		"unknown source comes last": {
			in:   IdentityInputs{Hostname: strPtr("old"), PTRRecords: ptrRecords("a.example.com")},
			want: []row{{"a.example.com", SourcePTR, true}, {"old", SourceHostname, true}},
		},
		"unknown source is not repeated beside its PTR record": {
			in:   IdentityInputs{Hostname: strPtr("nas"), PTRRecords: ptrRecords("a.example.com", "nas.local")},
			want: []row{{"nas", SourcePTR, true}, {"a.example.com", SourcePTR, true}},
		},
		"ptr is not repeated": {
			in: IdentityInputs{
				Hostname: strPtr("b.example.com"), HostnameSource: SourcePTR,
				PTRRecords: ptrRecords("a.example.com", "b.example.com", "c.example.com"),
			},
			want: []row{
				{"b.example.com", SourcePTR, true},
				{"a.example.com", SourcePTR, true},
				{"c.example.com", SourcePTR, true},
			},
		},
		"mdns is not repeated": {
			in:   IdentityInputs{Hostname: strPtr("nas"), HostnameSource: SourceMDNS, MDNSName: strPtr("NAS.local")},
			want: []row{{"NAS", SourceMDNS, true}},
		},
		"snmp is not repeated": {
			in:   IdentityInputs{Hostname: strPtr("sw1"), HostnameSource: SourceSNMP, SNMPSysName: strPtr("sw1")},
			want: []row{{"sw1", SourceSNMP, true}},
		},
		"cert is not repeated": {
			in: IdentityInputs{
				Hostname: strPtr("web.example.com"), HostnameSource: SourceCert,
				CertSubjects: []CertSubject{{Name: "web.example.com", ForwardMatchesIP: true}},
			},
			want: []row{{"web.example.com", SourceCert, true}},
		},
		"cert without a certificate is unusable": {
			in:   IdentityInputs{Hostname: strPtr("web.example.com"), HostnameSource: SourceCert},
			want: []row{{"web.example.com", SourceCert, false}},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got := make([]row, 0, len(tc.want))
			for _, c := range ListNameCandidates(tc.in, DefaultIdentityRankOrder) {
				got = append(got, row{c.Name, c.Source, c.Usable})
				assert.Equal(t, c.Usable, c.NotUsableReason == "", "an unusable name says why")
			}
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestHostIdentityInputs_Hostname(t *testing.T) {
	seen := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	host := &db.Host{
		Hostname: strPtr("nas"), HostnameSource: strPtr(db.HostnameSourceManual), LastSeen: seen,
		PTRNames: []string{"a.example.com"},
	}

	in := HostIdentityInputs(host)

	assert.Equal(t, "nas", *in.Hostname)
	assert.Equal(t, SourceManual, in.HostnameSource)
	assert.Equal(t, seen, in.HostnameSeenAt)
	assert.Equal(t, []PTRObservation{{Name: "a.example.com", ObservedAt: seen}}, in.PTRRecords)

	host.HostnameSource = nil
	assert.Empty(t, HostIdentityInputs(host).HostnameSource)
}
