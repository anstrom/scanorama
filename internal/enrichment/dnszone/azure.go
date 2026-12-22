package dnszone

import (
	"context"
	stderrors "errors"
	"fmt"
	"math"
	"net/netip"
	"time"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/enrichment/azuredns"
)

const defaultAzureSyncTimeout = 2 * time.Minute

// AzureSyncer reads public and private Azure DNS zones through ARM.
type AzureSyncer struct {
	newClient   func(azuredns.Config) (*azuredns.Client, error)
	maxRecords  int
	syncTimeout time.Duration
}

// NewAzureSyncer returns a syncer using Azure's default endpoints.
func NewAzureSyncer() *AzureSyncer {
	return &AzureSyncer{
		newClient:   azuredns.NewClient,
		maxRecords:  MaxZoneRecords,
		syncTimeout: defaultAzureSyncTimeout,
	}
}

func azureConfig(zone *db.DNSZoneWithSecret) (azuredns.Config, error) {
	cfg := zone.Config
	if cfg.Server != "" || cfg.TSIGName != "" || cfg.TSIGAlgorithm != "" {
		return azuredns.Config{}, fmt.Errorf("AXFR server and TSIG settings are not valid for Azure DNS")
	}
	var zoneType string
	switch zone.Provider {
	case db.DNSZoneProviderAzureDNS:
		zoneType = azuredns.ZoneTypePublic
	case db.DNSZoneProviderAzurePrivateDNS:
		zoneType = azuredns.ZoneTypePrivate
	default:
		return azuredns.Config{}, ErrUnsupportedProvider
	}
	return azuredns.Config{
		TenantID: cfg.TenantID, ClientID: cfg.ClientID, ClientSecret: zone.Secret,
		SubscriptionID: cfg.SubscriptionID, ResourceGroup: cfg.ResourceGroup,
		ZoneName: zone.ZoneName, ZoneType: zoneType,
	}, nil
}

// Validate checks the provider settings and required client secret before storage.
func (s *AzureSyncer) Validate(zone *db.DNSZoneWithSecret) error {
	cfg, err := azureConfig(zone)
	if err != nil {
		return err
	}
	return cfg.Validate()
}

// Sync always reads the full zone. Azure record edits can leave the SOA serial unchanged.
func (s *AzureSyncer) Sync(ctx context.Context, zone *db.DNSZoneWithSecret) (*SyncResult, error) {
	if s.syncTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, s.syncTimeout)
		defer cancel()
	}
	cfg, err := azureConfig(zone)
	if err != nil {
		return nil, err
	}
	cfg.MaxRecords = s.maxRecords
	client, err := s.newClient(cfg)
	if err != nil {
		return nil, err
	}
	result, err := client.Sync(ctx)
	if stderrors.Is(err, azuredns.ErrTooManyRecords) {
		return nil, fmt.Errorf("%w: more than %d", ErrTooManyRecords, s.maxRecords)
	}
	if err != nil {
		return nil, err
	}

	name := NormalizeName(zone.ZoneName)
	records := make([]Record, 0, len(result.Records))
	for _, rec := range result.Records {
		if r, ok := azureRecord(rec, name); ok {
			records = append(records, r)
		}
	}
	records, err = ResolveCNAMEs(ctx, records, s.maxRecords)
	if err != nil {
		return nil, err
	}
	return &SyncResult{Serial: result.Serial, Records: records}, nil
}

func azureRecord(rec azuredns.Record, zone string) (Record, bool) {
	if !InZone(rec.FQDN, zone) {
		return Record{}, false
	}
	r := Record{FQDN: rec.FQDN, Type: rec.Type, Value: rec.Value, TTL: int(min(rec.TTL, math.MaxInt32))}
	if rec.Type == TypeA || rec.Type == TypeAAAA {
		ip, err := netip.ParseAddr(rec.Value)
		if err != nil || ip.Zone() != "" || (rec.Type == TypeA && !ip.Is4()) || (rec.Type == TypeAAAA && !ip.Is6()) {
			return Record{}, false
		}
		r.ResolvedIP = ip.Unmap()
	}
	return r, true
}
