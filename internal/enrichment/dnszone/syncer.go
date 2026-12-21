// Package dnszone syncs AXFR and Azure DNS zones into normalized forward
// records for host inventory enrichment.
package dnszone

import (
	"context"
	stderrors "errors"
	"fmt"
	"net/netip"

	"github.com/anstrom/scanorama/internal/db"
)

// Record types a sync keeps; others in the zone are skipped.
const (
	TypeA     = "A"
	TypeAAAA  = "AAAA"
	TypeCNAME = "CNAME"
	TypeTXT   = "TXT"
	TypeSRV   = "SRV"
)

// Record is a normalized forward record: FQDN and name values are lowercase
// without the trailing dot.
type Record struct {
	FQDN  string
	Type  string
	Value string
	TTL   int
	// ResolvedIP is the address an A/AAAA record holds, or one a CNAME's
	// intra-zone chain ends at; the zero Addr when there is none.
	ResolvedIP netip.Addr
}

// SyncResult is what a sync read from a zone.
type SyncResult struct {
	// Serial is the zone's SOA serial, when the provider reports one.
	Serial *int64
	// Records are normalized, with CNAMEs resolved (see ResolveCNAMEs).
	Records []Record
}

// ZoneSyncer reads a zone from one provider.
type ZoneSyncer interface {
	// Validate checks the zone's provider config and secret before they are
	// stored. The error text is meant for the API client.
	Validate(zone *db.DNSZoneWithSecret) error
	// Sync reads the zone's records. It honors ctx and bounds its own run time.
	Sync(ctx context.Context, zone *db.DNSZoneWithSecret) (*SyncResult, error)
}

// ErrUnsupportedProvider is returned for a provider no syncer is registered for.
var ErrUnsupportedProvider = stderrors.New("unsupported dns zone provider")

// Registry maps a provider name (db.DNSZoneProvider*) to its syncer.
type Registry map[string]ZoneSyncer

// DefaultRegistry returns the syncers of every implemented provider.
func DefaultRegistry() Registry {
	azure := NewAzureSyncer()
	return Registry{
		db.DNSZoneProviderAXFR:            NewAXFRSyncer(),
		db.DNSZoneProviderAzureDNS:        azure,
		db.DNSZoneProviderAzurePrivateDNS: azure,
	}
}

// Get returns the syncer for provider, or an error wrapping
// ErrUnsupportedProvider.
func (r Registry) Get(provider string) (ZoneSyncer, error) {
	s, ok := r[provider]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnsupportedProvider, provider)
	}
	return s, nil
}
