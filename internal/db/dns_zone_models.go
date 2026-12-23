// Package db — DNS zone models.
package db

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// DNS zone providers, as stored in dns_zones.provider.
const (
	DNSZoneProviderAXFR            = "axfr"
	DNSZoneProviderAzureDNS        = "azure_dns"
	DNSZoneProviderAzurePrivateDNS = "azure_private_dns"
)

// DNSZoneConfig holds a zone's non-secret provider settings, stored as JSONB.
// Each provider reads the fields it needs; the secret is kept apart, in
// dns_zones.secret_enc.
type DNSZoneConfig struct {
	// Server is the AXFR primary, as host or host:port (port 53 when omitted).
	Server string `json:"server,omitempty"`
	// TSIGName is the TSIG key name. When set, the zone needs a secret: the
	// base64 TSIG key.
	TSIGName string `json:"tsig_name,omitempty"`
	// TSIGAlgorithm is the TSIG HMAC: hmac-sha1, hmac-sha224, hmac-sha256
	// (when omitted), hmac-sha384 or hmac-sha512.
	TSIGAlgorithm string `json:"tsig_algorithm,omitempty"`

	// TenantID identifies the Azure tenant of the service principal.
	TenantID string `json:"tenant_id,omitempty"`
	// ClientID is the Azure application ID. Supply its client secret separately.
	ClientID string `json:"client_id,omitempty"`
	// SubscriptionID identifies the Azure subscription containing the zone.
	SubscriptionID string `json:"subscription_id,omitempty"`
	// ResourceGroup is the Azure resource group containing the zone.
	ResourceGroup string `json:"resource_group,omitempty"`
}

// Value encodes the config for a JSONB column.
func (c DNSZoneConfig) Value() (driver.Value, error) {
	b, err := json.Marshal(c)
	if err != nil {
		return nil, fmt.Errorf("encode dns zone config: %w", err)
	}
	return b, nil
}

// Scan decodes the config from a JSONB column.
func (c *DNSZoneConfig) Scan(src any) error {
	var b []byte
	switch v := src.(type) {
	case nil:
		*c = DNSZoneConfig{}
		return nil
	case []byte:
		b = v
	case string:
		b = []byte(v)
	default:
		return fmt.Errorf("scan dns zone config: unsupported type %T", src)
	}
	*c = DNSZoneConfig{}
	if err := json.Unmarshal(b, c); err != nil {
		return fmt.Errorf("decode dns zone config: %w", err)
	}
	return nil
}

// DNSZone is a configured DNS zone as the API shows it: its secret is never
// included, only whether it has one and whether it is usable.
type DNSZone struct {
	ID       uuid.UUID `json:"id"`
	Name     string    `json:"name"`
	ZoneName string    `json:"zone_name"`
	Provider string    `json:"provider" enums:"axfr,azure_dns,azure_private_dns"`
	// NetworkID scopes host matching to one network; nil matches hosts in any.
	NetworkID *uuid.UUID    `json:"network_id,omitempty"`
	Config    DNSZoneConfig `json:"config"`
	HasSecret bool          `json:"has_secret"`
	// CredentialError tells the operator when a stored secret needs re-entry.
	CredentialError string `json:"credential_error,omitempty"`
	// Enabled controls the periodic sync; a sync on request runs either way.
	Enabled bool `json:"enabled"`
	// SyncIntervalMinutes is the periodic sync interval; 0 syncs only on request.
	SyncIntervalMinutes int        `json:"sync_interval_minutes"`
	LastSyncedAt        *time.Time `json:"last_synced_at,omitempty"`
	LastAttemptedAt     *time.Time `json:"last_attempted_at,omitempty"`
	LastSerial          *int64     `json:"last_serial,omitempty"`
	LastRecordCount     int        `json:"last_record_count"`
	LastMatchedHosts    int        `json:"last_matched_hosts"`
	LastError           *string    `json:"last_error,omitempty"`
	// ConfigVersion is bumped by every update. A sync stores its result only
	// while the zone still has the version it read.
	ConfigVersion int64     `json:"-"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// DNSZoneWithSecret is a zone with its decrypted secret, for the sync path
// only. The secret never serializes.
type DNSZoneWithSecret struct {
	DNSZone
	Secret string `json:"-"`
}

// DNSZoneInput holds the fields of a zone to create or update.
type DNSZoneInput struct {
	Name                string
	ZoneName            string
	Provider            string
	NetworkID           *uuid.UUID
	Config              DNSZoneConfig
	Enabled             bool
	SyncIntervalMinutes int
	// Secret is the plaintext secret to store. Empty on update keeps the
	// stored secret.
	Secret string
	// ClearSecret removes the stored secret on update.
	ClearSecret bool
}

// DNSZoneUpdateFunc returns the settings an update stores, given the zone's
// current settings and a way to read its stored secret, decrypted ("" when it
// has none). It runs while the zone's row is locked.
type DNSZoneUpdateFunc func(current *DNSZone, storedSecret func() (string, error)) (DNSZoneInput, error)

// DNSZoneFilter narrows a zone list.
type DNSZoneFilter struct {
	NetworkID *uuid.UUID
}

// DNSZoneRecord is a record synced from a zone.
type DNSZoneRecord struct {
	ID         uuid.UUID `json:"id"`
	ZoneID     uuid.UUID `json:"zone_id"`
	FQDN       string    `json:"fqdn"`
	RecordType string    `json:"record_type"`
	Value      string    `json:"value"`
	// ResolvedIP is the address an A/AAAA record holds, or the one a CNAME's
	// intra-zone chain ends at.
	ResolvedIP *string `json:"resolved_ip,omitempty"`
	TTL        int     `json:"ttl"`
	// HostID is the host holding ResolvedIP, when one is known.
	HostID   *uuid.UUID `json:"host_id,omitempty"`
	LastSeen time.Time  `json:"last_seen"`
}

// HostDNSRecord is a zone record matched to a host, with the zone it came from.
type HostDNSRecord struct {
	DNSZoneRecord
	ZoneName  string `json:"zone_name"`
	ZoneLabel string `json:"zone_label"`
}

// HostDNSZoneName is a forward name a synced zone gives a host: an A/AAAA
// record holding its address, or a CNAME whose chain ends at it.
type HostDNSZoneName struct {
	FQDN       string
	RecordType string
	ZoneName   string
	LastSeen   time.Time
}

// DNSZoneRecordInput is a record to store for a zone. An empty ResolvedIP
// stores no address.
type DNSZoneRecordInput struct {
	FQDN       string
	RecordType string
	Value      string
	ResolvedIP string
	TTL        int
}

// DNSZoneRecordFilter narrows a zone's record list.
type DNSZoneRecordFilter struct {
	// Matched keeps records matched to a host (true) or not matched (false).
	Matched *bool
	// RecordType keeps records of one type, e.g. "A".
	RecordType string
	// Search keeps records whose name, value or address contains the text.
	Search string
}

// DNSZoneSyncStats is what storing a zone's records produced.
type DNSZoneSyncStats struct {
	RecordCount  int
	MatchedHosts int
}
