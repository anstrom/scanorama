package services

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/capability"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
	"github.com/anstrom/scanorama/internal/evidencerules"
	"github.com/anstrom/scanorama/internal/identity"
)

func TestOverkizServiceSuggestsOnlyFamily(t *testing.T) {
	catalog, err := BundledIdentityCatalog(t.Context())
	require.NoError(t, err)
	output, ok := capability.Lookup("mdns.service.type")
	require.True(t, ok)
	host := &db.HostEvidence{}
	host.Replies = []probe.Observation{{
		Source: mdnsServiceSource, ObservedAt: sampleNow,
		Target: probe.Target{Endpoint: netip.MustParseAddrPort("192.0.2.32:0")},
		Facts: []capability.StoredFact{
			{Source: "mdns.service.type", ParserRef: output.ParserRef, Value: "_kizboxdev._tcp"},
		},
	}}
	reports, err := catalog.Rules.Match(sampleHost(1), host)
	require.NoError(t, err)
	require.Len(t, reports, 1)
	assert.Equal(t, identity.StrengthHint, reports[0].Strength)
	assert.Equal(t, identity.Target{ProductID: "overkiz-gateway"}, reports[0].Target)
	assert.Equal(t, mdnsServiceSource, reports[0].Source)
}

func TestUniFiTitleOnlySuggestsOS(t *testing.T) {
	catalog, err := BundledIdentityCatalog(t.Context())
	require.NoError(t, err)
	endpoint := db.EvidenceEndpoint{
		Source: db.SourceBannerGrab, Address: "192.0.2.31", Transport: "tcp", Port: 443, ObservedAt: sampleNow,
	}
	host := &db.HostEvidence{}
	host.Reads = []db.PortRead{{EvidenceEndpoint: endpoint, HTTPTitle: "UniFi OS"}}
	reports, err := catalog.Rules.Match(sampleHost(1), host)
	require.NoError(t, err)
	in := identity.ResolverInput{Host: identity.HostFacts{Address: endpoint.Address}, Reports: reports}
	resolver := identity.Resolver{Products: catalog.Products}
	got := resolver.Resolve(&in, sampleNow).Identity
	require.Equal(t, identity.AnswerUnidentified, got.OS.State)
	assert.Nil(t, got.OS.ProductID)
	assert.Nil(t, got.OS.Version)
	require.Len(t, got.OS.Suggestions, 1)
	assert.Equal(t, "unifi-os", *got.OS.Suggestions[0].ProductID)
	assert.Equal(t, identity.AnswerUnidentified, got.Hardware.State)
	assert.Empty(t, got.Software)
}

// stubRuleInventory is an inventory of one host.
type stubRuleInventory struct {
	evidence             db.HostEvidence
	host                 *db.Host
	listErr, evidenceErr error
}

func (s *stubRuleInventory) ListHostIDsAfter(context.Context, uuid.UUID, int) ([]uuid.UUID, error) {
	return []uuid.UUID{sampleHost(1)}, s.listErr
}

func (s *stubRuleInventory) NamedEvidence(
	context.Context, []uuid.UUID, time.Time,
) (map[uuid.UUID]*db.NamedEvidence, error) {
	if s.host == nil {
		return nil, s.evidenceErr
	}
	return map[uuid.UUID]*db.NamedEvidence{s.host.ID: {HostEvidence: &s.evidence, Host: s.host}}, s.evidenceErr
}

func stubbedHost() *db.Host {
	return &db.Host{ID: sampleHost(1), IPAddress: db.IPAddr{IP: net.ParseIP("192.0.2.1")}}
}

func TestRuleEvidenceReaderFailures(t *testing.T) {
	failure := errors.New("stored")
	hosts, err := NewRuleEvidenceReader(&stubRuleInventory{evidenceErr: failure}).RuleEvidence(
		t.Context(), []uuid.UUID{sampleHost(1)}, sampleNow)
	require.ErrorIs(t, err, failure)
	assert.Nil(t, hosts)
	_, err = NewRuleEvidenceReader(&stubRuleInventory{listErr: failure}).HostIDs(t.Context(), uuid.Nil, 1)
	require.ErrorIs(t, err, failure)
}

// What no rule can match makes no observation, not even one that says the port
// is open: only a port scan does.
func TestEvidenceWithoutSignals(t *testing.T) {
	fact := func(id, value string) capability.StoredFact {
		output, ok := capability.Lookup(id)
		require.True(t, ok)
		return capability.StoredFact{Source: id, ParserRef: output.ParserRef, Value: value}
	}
	endpoint := db.EvidenceEndpoint{
		Source: db.SourceBannerGrab, Address: "192.0.2.1", Transport: "tcp", Port: 443, ObservedAt: sampleNow,
	}
	inventory := &stubRuleInventory{host: stubbedHost(), evidence: db.HostEvidence{
		HostSignals: db.HostSignals{
			ReverseNames: []db.ObservedName{{Name: "undated"}},
			Period:       4,
			Address:      "192.0.2.1",
			MDNS:         db.ObservedName{Name: "copied"},
			Detection:    db.OSDetection{Name: "Unknown", Family: "Other", Class: "printer"},
			Reads:        []db.PortRead{{EvidenceEndpoint: endpoint, Service: "https", ServiceGuessed: true}},
			Replies: []probe.Observation{
				{Source: "ubiquiti.discovery", ObservedAt: sampleNow, Facts: []capability.StoredFact{
					fact("ubiquiti.discovery.platform", "Sample"),
				}, Target: probe.Target{Endpoint: netip.MustParseAddrPort("192.0.2.1:10001")}},
				{Source: mdnsServiceSource, ObservedAt: sampleNow, Facts: []capability.StoredFact{
					{Source: "mdns.service.type", ParserRef: "retired", Value: "_lab._tcp"},
				}, Target: probe.Target{Endpoint: netip.MustParseAddrPort("192.0.2.1:0")}},
			},
		},
		Certificates: []*db.CurrentCertificate{{EvidenceEndpoint: endpoint, SubjectCN: "kitchen.example.test"}},
	}}
	inventory.evidence.Hostnames, inventory.evidence.Vendor = []string{"kitchen"}, "Example Labs"
	inventory.evidence.OSName, inventory.evidence.SNMPSysDescr = "Sample OS", "Sample agent"
	inventory.evidence.SNMPSysObjectID = ".1.3.6"
	read := func() HostRuleEvidence {
		hosts, err := NewRuleEvidenceReader(inventory).RuleEvidence(t.Context(), []uuid.UUID{sampleHost(1)}, sampleNow)
		require.NoError(t, err)
		return hosts[sampleHost(1)]
	}
	host := read()
	assert.EqualValues(t, 4, host.Period)
	assert.Empty(t, host.Observations)

	// A service that the listener reported is evidence.
	inventory.evidence.Reads[0].ServiceGuessed = false
	require.Len(t, read().Observations, 1)
	assert.Equal(t, evidencerules.Signals{evidencerules.SignalServiceBanner: {"https"}}, read().Observations[0].Signals)
}

// A read keeps what the listener sent apart from the names in front of it, and
// tells when the stored value may be longer.
func TestReadObservations(t *testing.T) {
	const greeting = "SSH-2.0-LabShell"
	named := readObservation(db.PortRead{Service: "OpenSSH", Banner: greeting, HTTPTitle: "Lab"})
	assert.Equal(t, evidencerules.Observation{
		Signals: evidencerules.Signals{
			evidencerules.SignalServiceBanner: {"OpenSSH " + greeting}, evidencerules.SignalHTTPTitle: {"Lab"},
		},
		RawBanner: greeting,
	}, named)
	assert.Empty(t, readObservation(db.PortRead{Banner: greeting}).RawBanner, "nothing is in front of it")

	assert.Equal(t, []evidencerules.Signal{evidencerules.SignalServiceBanner, evidencerules.SignalHTTPTitle},
		readObservation(db.PortRead{Banner: strings.Repeat("ø", 512), HTTPTitle: strings.Repeat("ø", 200)}).Cut)
	assert.Empty(t, readObservation(db.PortRead{
		Banner: strings.Repeat("ø", 511), HTTPTitle: strings.Repeat("ø", 199),
	}).Cut)
}

func TestStoredOSRuleSignalRefinesFamily(t *testing.T) {
	host := &db.HostEvidence{}
	host.Address = "192.0.2.1"
	host.Detection = db.OSDetection{
		Name: "AT&T U-Verse set-top box (Windows CE 5.0)", Family: "Windows", ObservedAt: sampleNow,
	}
	observations := ruleObservations(sampleHost(1), host)
	require.Len(t, observations, 1)
	assert.Equal(t, []string{"Embedded"}, observations[0].Signals[evidencerules.SignalOSFamily])
}

func TestOversizedHostSignalDoesNotHideOtherEvidence(t *testing.T) {
	host := &db.HostEvidence{}
	host.Address, host.SNMPObservedAt = "192.0.2.1", sampleNow
	host.SNMPSysDescr, host.SNMPSysObjectID = strings.Repeat("x", 4097), ".1.3.6"
	observations := ruleObservations(sampleHost(1), host)
	require.Len(t, observations, 1)
	assert.Equal(t, evidencerules.Signals{evidencerules.SignalSNMPOID: {".1.3.6"}}, observations[0].Signals)
}

func TestReviewedServiceModelsReachLocalRules(t *testing.T) {
	for _, service := range []string{"_airplay._tcp", "_raop._tcp", "_ipp._tcp"} {
		t.Run(service, func(t *testing.T) {
			fact := func(key, value string) capability.StoredFact {
				field, ok := capability.Lookup(key)
				require.True(t, ok)
				return capability.StoredFact{Source: key, ParserRef: field.ParserRef, Value: value}
			}
			reply := probe.Observation{Source: mdnsServiceSource, Facts: []capability.StoredFact{
				fact("mdns.service.type", service),
				fact("mdns.service.port", "7000"),
				fact("mdns.service.model", "Mac99,1"),
			}}
			signals := replySignals(&reply)
			assert.Equal(t, []string{service}, signals[evidencerules.SignalMDNSService])
			if service == "_ipp._tcp" {
				assert.Empty(t, signals[evidencerules.SignalMDNSModel])
			} else {
				assert.Equal(t, []string{"Mac99,1"}, signals[evidencerules.SignalMDNSModel])
			}
		})
	}
}
