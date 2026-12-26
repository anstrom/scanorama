package services

import (
	"context"
	stderrors "errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	appcrypto "github.com/anstrom/scanorama/internal/crypto"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/enrichment/dnszone"
	"github.com/anstrom/scanorama/internal/errors"
)

const (
	// DNSZoneSyncTimeout bounds one sync of one zone: the provider read and
	// storing its records.
	DNSZoneSyncTimeout = 2 * time.Minute
	// dnsZoneErrorWriteTimeout bounds storing a failed sync's error, which
	// runs even when the sync's own context has ended.
	dnsZoneErrorWriteTimeout = 5 * time.Second
	maxDNSZoneNameLength     = 255
	minDNSZoneSyncInterval   = 5
	maxDNSZoneSyncInterval   = 7 * 24 * 60 // a week, in minutes
)

// ErrDNSZoneSyncFailed wraps a provider failure during a sync: the zone's
// server or API could not be read. The zone keeps its last good records.
var ErrDNSZoneSyncFailed = stderrors.New("dns zone sync failed")

// errDNSZoneNotDue skips a zone the periodic sync listed as due that no
// longer is by the time its turn comes: disabled, made manual-only, or
// synced meanwhile.
var errDNSZoneNotDue = stderrors.New("dns zone is no longer due for sync")

// dnsZoneRepository is the data access DNSZoneService needs.
type dnsZoneRepository interface {
	List(ctx context.Context, filter db.DNSZoneFilter) ([]*db.DNSZone, error)
	Get(ctx context.Context, id uuid.UUID) (*db.DNSZone, error)
	GetWithSecret(ctx context.Context, id uuid.UUID) (*db.DNSZoneWithSecret, error)
	Create(ctx context.Context, in db.DNSZoneInput) (*db.DNSZone, error)
	Update(ctx context.Context, id uuid.UUID, prepare db.DNSZoneUpdateFunc) (*db.DNSZone, error)
	Delete(ctx context.Context, id uuid.UUID) error
	ListDueForSync(ctx context.Context) ([]uuid.UUID, error)
	ReplaceZoneRecords(
		ctx context.Context, zoneID uuid.UUID, configVersion int64, serial *int64, records []db.DNSZoneRecordInput,
	) (*db.DNSZoneSyncStats, error)
	RecordSyncError(ctx context.Context, zoneID uuid.UUID, configVersion int64, errMsg string) error
	ListZoneRecords(
		ctx context.Context, zoneID uuid.UUID, filter db.DNSZoneRecordFilter, offset, limit int,
	) ([]*db.DNSZoneRecord, int64, error)
}

// DNSZoneSyncSummary is the outcome of a successful sync.
type DNSZoneSyncSummary struct {
	ZoneID uuid.UUID `json:"zone_id"`
	// Serial is the zone's SOA serial, when the provider reports one.
	Serial       *int64    `json:"serial,omitempty"`
	RecordCount  int       `json:"record_count"`
	MatchedHosts int       `json:"matched_hosts"`
	DurationMS   int64     `json:"duration_ms"`
	SyncedAt     time.Time `json:"synced_at"`
}

// DNSZoneService manages DNS zones and syncs them from their providers. One
// zone syncs at most once at a time.
type DNSZoneService struct {
	repo        dnsZoneRepository
	syncers     dnszone.Registry
	logger      *slog.Logger
	syncTimeout time.Duration

	mu      sync.Mutex
	syncing map[uuid.UUID]struct{}
}

// NewDNSZoneService creates a DNSZoneService that syncs through syncers.
func NewDNSZoneService(repo dnsZoneRepository, syncers dnszone.Registry, logger *slog.Logger) *DNSZoneService {
	return &DNSZoneService{
		repo:        repo,
		syncers:     syncers,
		logger:      logger.With("service", "dns_zone"),
		syncTimeout: DNSZoneSyncTimeout,
		syncing:     make(map[uuid.UUID]struct{}),
	}
}

func validationError(format string, args ...any) error {
	return errors.NewScanError(errors.CodeValidation, fmt.Sprintf(format, args...))
}

// ListZones returns the configured zones.
func (s *DNSZoneService) ListZones(ctx context.Context, filter db.DNSZoneFilter) ([]*db.DNSZone, error) {
	return s.repo.List(ctx, filter)
}

// GetZone returns one zone.
func (s *DNSZoneService) GetZone(ctx context.Context, id uuid.UUID) (*db.DNSZone, error) {
	return s.repo.Get(ctx, id)
}

// DeleteZone removes a zone and its records.
func (s *DNSZoneService) DeleteZone(ctx context.Context, id uuid.UUID) error {
	return s.repo.Delete(ctx, id)
}

// ListRecords returns a page of a zone's synced records.
func (s *DNSZoneService) ListRecords(
	ctx context.Context, id uuid.UUID, filter db.DNSZoneRecordFilter, offset, limit int,
) ([]*db.DNSZoneRecord, int64, error) {
	return s.repo.ListZoneRecords(ctx, id, filter, offset, limit)
}

// CreateZone validates and stores a new zone.
func (s *DNSZoneService) CreateZone(ctx context.Context, in db.DNSZoneInput) (*db.DNSZone, error) {
	in.ClearSecret = false
	if err := normalizeZone(&in); err != nil {
		return nil, err
	}
	if err := s.validateProvider(&in, in.Secret); err != nil {
		return nil, err
	}
	return s.repo.Create(ctx, in)
}

// dnsZoneSecretFamily groups providers whose stored credential is reusable
// across updates: public and private Azure DNS share a service principal
// client secret, while switching between AXFR and Azure drops the old secret.
func dnsZoneSecretFamily(provider string) string {
	switch provider {
	case db.DNSZoneProviderAzureDNS, db.DNSZoneProviderAzurePrivateDNS:
		return "azure"
	default:
		return provider
	}
}

// resolveUpdateSecret decides the secret to validate against for an update and
// sets next.ClearSecret when switching across provider families with no new secret.
func resolveUpdateSecret(
	current *db.DNSZone, next *db.DNSZoneInput, storedSecret func() (string, error),
) (string, error) {
	if next.Secret != "" || next.ClearSecret {
		return next.Secret, nil
	}
	if current != nil && dnsZoneSecretFamily(current.Provider) != dnsZoneSecretFamily(next.Provider) {
		// Never carry one provider family's credential across to another
		// (e.g. a TSIG key into Azure client_secret); drop the old secret
		// so the target provider validates cleanly.
		next.ClearSecret = true
		return "", nil
	}
	// The provider validates the secret the zone will have: the stored one.
	stored, err := storedSecret()
	if stderrors.Is(err, appcrypto.ErrMissingKey) {
		return "", appcrypto.ErrMissingKey
	}
	if stderrors.Is(err, db.ErrDNSZoneSecretDecrypt) {
		return "", validationError("%s", db.ErrDNSZoneSecretDecrypt)
	}
	return stored, err
}

// An unreadable credential can stay in place for edits to the display name,
// schedule or enabled state that do not enable a disabled zone. Never bypass
// provider validation for a new target, scope, credential or configuration.
func canKeepUnreadableSecret(current *db.DNSZone, next db.DNSZoneInput) bool {
	if current == nil || current.CredentialError == "" || !current.HasSecret ||
		next.Secret != "" || next.ClearSecret || (next.Enabled && !current.Enabled) {
		return false
	}
	if current.NetworkID != next.NetworkID &&
		(current.NetworkID == nil || next.NetworkID == nil || *current.NetworkID != *next.NetworkID) {
		return false
	}
	return current.Provider == next.Provider && current.ZoneName == next.ZoneName &&
		effectiveZoneConfig(current.Config) == effectiveZoneConfig(next.Config)
}

// The editor fills in the default algorithm when it was omitted.
func effectiveZoneConfig(config db.DNSZoneConfig) db.DNSZoneConfig {
	if config.TSIGName != "" && config.TSIGAlgorithm == "" {
		config.TSIGAlgorithm = "hmac-sha256"
	}
	return config
}

// UpdateZone validates and stores a zone's new settings. An empty secret
// keeps the stored one unless ClearSecret is set or the zone switches across
// provider families (AXFR <-> Azure), in which case the previous secret is
// dropped. The settings are validated against the stored secret while the zone
// is locked, so concurrent updates cannot each validate against a secret the
// other replaces.
func (s *DNSZoneService) UpdateZone(ctx context.Context, id uuid.UUID, in db.DNSZoneInput) (*db.DNSZone, error) {
	if in.ClearSecret && in.Secret != "" {
		return nil, validationError("send either secret or clear_secret, not both")
	}
	return s.repo.Update(
		ctx, id, func(current *db.DNSZone, storedSecret func() (string, error)) (db.DNSZoneInput, error) {
			next := in
			if err := normalizeZone(&next); err != nil {
				return db.DNSZoneInput{}, err
			}
			if canKeepUnreadableSecret(current, next) {
				return next, nil
			}
			secret, err := resolveUpdateSecret(current, &next, storedSecret)
			if err != nil {
				return db.DNSZoneInput{}, err
			}
			if err := s.validateProvider(&next, secret); err != nil {
				return db.DNSZoneInput{}, err
			}
			return next, nil
		})
}

// normalizeZone validates the common fields independently of credential availability.
func normalizeZone(in *db.DNSZoneInput) error {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return validationError("name is required")
	}
	if utf8.RuneCountInString(in.Name) > maxDNSZoneNameLength {
		return validationError("name must be at most %d characters", maxDNSZoneNameLength)
	}
	in.ZoneName = dnszone.NormalizeName(in.ZoneName)
	if err := dnszone.ValidateZoneName(in.ZoneName); err != nil {
		return validationError("%s", err.Error())
	}
	if in.SyncIntervalMinutes != 0 &&
		(in.SyncIntervalMinutes < minDNSZoneSyncInterval || in.SyncIntervalMinutes > maxDNSZoneSyncInterval) {
		return validationError("sync_interval_minutes must be 0 (sync on request only) or between %d and %d",
			minDNSZoneSyncInterval, maxDNSZoneSyncInterval)
	}
	in.Config.Server = strings.TrimSpace(in.Config.Server)
	in.Config.TSIGName = strings.TrimSpace(in.Config.TSIGName)
	in.Config.TSIGAlgorithm = strings.ToLower(strings.TrimSpace(in.Config.TSIGAlgorithm))
	in.Config.TenantID = strings.TrimSpace(in.Config.TenantID)
	in.Config.ClientID = strings.TrimSpace(in.Config.ClientID)
	in.Config.SubscriptionID = strings.TrimSpace(in.Config.SubscriptionID)
	in.Config.ResourceGroup = strings.TrimSpace(in.Config.ResourceGroup)
	return nil
}

func (s *DNSZoneService) validateProvider(in *db.DNSZoneInput, secret string) error {
	syncer, err := s.syncers.Get(in.Provider)
	if err != nil {
		return validationError("provider %q is not supported", in.Provider)
	}
	zone := &db.DNSZoneWithSecret{
		DNSZone: db.DNSZone{ZoneName: in.ZoneName, Provider: in.Provider, Config: in.Config},
		Secret:  secret,
	}
	if err := syncer.Validate(zone); err != nil {
		return validationError("%s", err.Error())
	}
	return nil
}

// begin marks id as syncing; false when it already is.
func (s *DNSZoneService) begin(id uuid.UUID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, busy := s.syncing[id]; busy {
		return false
	}
	s.syncing[id] = struct{}{}
	return true
}

func (s *DNSZoneService) end(id uuid.UUID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.syncing, id)
}

// SyncZone reads a zone from its provider and stores its records. A zone
// already syncing is a conflict, and so is a zone updated while the sync ran:
// its result, read with the old settings, is not stored. A provider failure is
// stored as the zone's last error and returned wrapping ErrDNSZoneSyncFailed;
// the zone keeps its last good records. A sync on request runs whether or not
// the zone is enabled: enabled governs only the periodic sync.
func (s *DNSZoneService) SyncZone(ctx context.Context, id uuid.UUID) (*DNSZoneSyncSummary, error) {
	return s.syncZone(ctx, id, false)
}

// syncZone syncs a zone; periodic syncs it only if it is still due once its
// turn comes, returning errDNSZoneNotDue otherwise.
func (s *DNSZoneService) syncZone(ctx context.Context, id uuid.UUID, periodic bool) (*DNSZoneSyncSummary, error) {
	if !s.begin(id) {
		return nil, errors.ErrConflictWithReason("dns_zone", "a sync of this zone is already running")
	}
	defer s.end(id)

	ctx, cancel := context.WithTimeout(ctx, s.syncTimeout)
	defer cancel()
	start := time.Now()

	zone, err := s.loadZone(ctx, id, periodic)
	if err != nil {
		return nil, err
	}
	syncer, err := s.syncers.Get(zone.Provider)
	if err != nil {
		return nil, s.syncFailed(ctx, zone, err)
	}
	result, err := syncer.Sync(ctx, zone)
	if err != nil {
		return nil, s.syncFailed(ctx, zone, err)
	}
	stats, err := s.repo.ReplaceZoneRecords(ctx, id, zone.ConfigVersion, result.Serial, recordInputs(result.Records))
	if err != nil {
		if stderrors.Is(err, db.ErrDNSZoneConfigChanged) {
			return nil, err
		}
		if !errors.IsNotFound(err) {
			if recErr := s.recordError(ctx, zone, "storing the synced records failed"); recErr != nil {
				return nil, recErr
			}
		}
		return nil, fmt.Errorf("store dns zone records: %w", err)
	}

	summary := &DNSZoneSyncSummary{
		ZoneID:       id,
		Serial:       result.Serial,
		RecordCount:  stats.RecordCount,
		MatchedHosts: stats.MatchedHosts,
		DurationMS:   time.Since(start).Milliseconds(),
		SyncedAt:     time.Now().UTC(),
	}
	s.logger.Info("DNS zone synced", "zone_id", id, "zone", zone.ZoneName,
		"records", summary.RecordCount, "matched_hosts", summary.MatchedHosts, "duration_ms", summary.DurationMS)
	return summary, nil
}

// loadZone reads the zone to sync, with its secret. For a periodic sync it
// checks the zone is still due. A secret that cannot be decrypted is stored
// as the zone's last error, so the periodic sync retries it at the zone's
// interval rather than on every check.
func (s *DNSZoneService) loadZone(ctx context.Context, id uuid.UUID, periodic bool) (*db.DNSZoneWithSecret, error) {
	zone, err := s.repo.GetWithSecret(ctx, id)
	undecryptable := zone != nil && (stderrors.Is(err, db.ErrDNSZoneSecretDecrypt) ||
		stderrors.Is(err, appcrypto.ErrMissingKey))
	if err != nil && !undecryptable {
		return nil, err
	}
	if periodic && !dueForSync(&zone.DNSZone, time.Now()) {
		return nil, errDNSZoneNotDue
	}
	if undecryptable {
		s.logger.Error("Failed to decrypt DNS zone secret", "zone_id", id, "error", err)
		publicErr := db.ErrDNSZoneSecretDecrypt
		if stderrors.Is(err, appcrypto.ErrMissingKey) {
			publicErr = appcrypto.ErrMissingKey
		}
		if recErr := s.recordError(ctx, zone, publicErr.Error()); recErr != nil {
			return nil, recErr
		}
		return nil, fmt.Errorf("sync dns zone: %w", publicErr)
	}
	return zone, nil
}

// dueForSync reports whether the periodic sync should sync zone at now: it is
// enabled, has a sync interval, and was not attempted within it.
func dueForSync(zone *db.DNSZone, now time.Time) bool {
	if !zone.Enabled || zone.SyncIntervalMinutes <= 0 {
		return false
	}
	interval := time.Duration(zone.SyncIntervalMinutes) * time.Minute
	return zone.LastAttemptedAt == nil || now.Sub(*zone.LastAttemptedAt) >= interval
}

// syncFailed stores a provider failure as the zone's last error and returns
// it wrapping ErrDNSZoneSyncFailed, or the conflict for a zone updated since
// the sync read it.
func (s *DNSZoneService) syncFailed(ctx context.Context, zone *db.DNSZoneWithSecret, cause error) error {
	if err := s.recordError(ctx, zone, cause.Error()); err != nil {
		return err
	}
	return fmt.Errorf("%w: %w", ErrDNSZoneSyncFailed, cause)
}

// recordError stores msg as the zone's last error, even when ctx has ended.
// It returns only the conflict for a zone updated since the sync read it,
// whose error is then not stored; other failures to store it are logged.
func (s *DNSZoneService) recordError(ctx context.Context, zone *db.DNSZoneWithSecret, msg string) error {
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), dnsZoneErrorWriteTimeout)
	defer cancel()
	err := s.repo.RecordSyncError(wctx, zone.ID, zone.ConfigVersion, msg)
	if stderrors.Is(err, db.ErrDNSZoneConfigChanged) {
		return err
	}
	if err != nil {
		s.logger.Warn("Failed to store DNS zone sync error", "zone_id", zone.ID, "error", err)
	}
	return nil
}

// recordInputs converts synced records for storage.
func recordInputs(records []dnszone.Record) []db.DNSZoneRecordInput {
	out := make([]db.DNSZoneRecordInput, 0, len(records))
	for _, r := range records {
		in := db.DNSZoneRecordInput{FQDN: r.FQDN, RecordType: r.Type, Value: r.Value, TTL: r.TTL}
		if r.ResolvedIP.IsValid() {
			in.ResolvedIP = r.ResolvedIP.String()
		}
		out = append(out, in)
	}
	return out
}

// SyncDue syncs, one after another, every enabled zone whose sync interval
// has passed since its last attempt. Each zone is checked again once its turn
// comes, as it may have been disabled or synced on request meanwhile. A zone's
// failure is stored on the zone and logged; only failing to list the due zones
// is returned.
func (s *DNSZoneService) SyncDue(ctx context.Context) error {
	ids, err := s.repo.ListDueForSync(ctx)
	if err != nil {
		return fmt.Errorf("list dns zones due for sync: %w", err)
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return nil
		}
		_, err := s.syncZone(ctx, id, true)
		switch {
		case err == nil, ctx.Err() != nil, errors.IsNotFound(err):
		case stderrors.Is(err, errDNSZoneNotDue), errors.IsConflict(err):
			s.logger.Debug("Periodic DNS zone sync skipped", "zone_id", id, "reason", err)
		default:
			s.logger.Warn("Periodic DNS zone sync failed", "zone_id", id, "error", err)
		}
	}
	return nil
}
