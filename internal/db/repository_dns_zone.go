// Package db — DNS zone persistence. A zone's provider secret is encrypted
// with internal/crypto; only GetWithSecret returns it to callers.
package db

import (
	"context"
	"database/sql"
	stderrors "errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/lib/pq"

	appcrypto "github.com/anstrom/scanorama/internal/crypto"
	"github.com/anstrom/scanorama/internal/errors"
)

const dnsZoneEntity = "dns_zone"

// ErrDNSZoneConfigChanged is wrapped by the conflict a sync's write returns
// when the zone was updated after the sync read it: the result came from the
// zone's old settings and is not stored.
var ErrDNSZoneConfigChanged = stderrors.New("dns zone settings changed during the sync")

// ErrDNSZoneSecretDecrypt is wrapped by the error for a stored secret that
// cannot be decrypted, e.g. after the encryption key changed.
var ErrDNSZoneSecretDecrypt = stderrors.New(
	"cannot decrypt the stored zone credential. Restore the original SCANORAMA_SECRET_KEY or re-enter the secret")

// configChanged is the conflict a sync's write returns for a stale version.
func configChanged() error {
	return errors.WrapScanError(errors.CodeConflict,
		"the zone's settings changed during the sync; its result was discarded",
		ErrDNSZoneConfigChanged)
}

// Read the ciphertext to check for key loss even before the next sync.
const dnsZoneColumns = `id, name, zone_name, provider, network_id, config,
	secret_enc, enabled, sync_interval_minutes,
	last_synced_at, last_attempted_at, last_serial, last_record_count,
	last_matched_hosts, last_error, config_version, created_at, updated_at`

// dnsZoneRecordOwner is the condition under which host h currently holds the
// address of record r in zone z: h's address is the record's, h was not
// vacated, and h is inside the zone's network when it has one. At most one
// host qualifies, as non-vacated hosts have distinct addresses.
//
// Every read resolves a record's host through it instead of
// dns_zone_records.host_id, which holds the match as of the last sync and
// goes stale when DHCP moves an address to another host.
const dnsZoneRecordOwner = `h.ip_address = r.resolved_ip
	AND NOT h.ip_vacated
	AND (z.network_id IS NULL
	     OR EXISTS (SELECT 1 FROM networks n WHERE n.id = z.network_id AND h.ip_address <<= n.cidr))`

// dnsZoneRecordTables joins records (r) to their zones (z) and to the hosts
// (h) now holding their addresses; h is NULL for an unmatched record.
const dnsZoneRecordTables = `dns_zone_records r
	JOIN dns_zones z ON z.id = r.zone_id
	LEFT JOIN hosts h ON ` + dnsZoneRecordOwner

// dnsZoneRecordColumns selects a record from dnsZoneRecordTables.
const dnsZoneRecordColumns = `r.id, r.zone_id, r.fqdn, r.record_type, r.value,
	host(r.resolved_ip), r.ttl, h.id, r.last_seen`

// DNSZoneRepository handles DNS zones and their synced records.
type DNSZoneRepository struct {
	db *DB
}

// NewDNSZoneRepository creates a DNSZoneRepository.
func NewDNSZoneRepository(db *DB) *DNSZoneRepository {
	return &DNSZoneRepository{db: db}
}

func scanDNSZone(s rowScanner) (*DNSZone, error) {
	z, _, err := scanDNSZoneWithSecret(s)
	if z == nil {
		return nil, err
	}
	return z, nil
}

// A scan error returns no zone. A decryption failure returns the zone with
// a safe message, plus the underlying error for operations needing the secret.
func scanDNSZoneWithSecret(s rowScanner) (*DNSZone, string, error) {
	z := &DNSZone{}
	var enc sql.NullString
	err := s.Scan(
		&z.ID, &z.Name, &z.ZoneName, &z.Provider, &z.NetworkID, &z.Config,
		&enc, &z.Enabled, &z.SyncIntervalMinutes,
		&z.LastSyncedAt, &z.LastAttemptedAt, &z.LastSerial, &z.LastRecordCount,
		&z.LastMatchedHosts, &z.LastError, &z.ConfigVersion, &z.CreatedAt, &z.UpdatedAt,
	)
	if err != nil {
		return nil, "", err
	}
	z.HasSecret = enc.Valid
	secret, err := appcrypto.Decrypt(enc.String)
	switch {
	case stderrors.Is(err, appcrypto.ErrMissingKey):
		z.CredentialError = appcrypto.ErrMissingKey.Error()
	case err != nil:
		z.CredentialError = ErrDNSZoneSecretDecrypt.Error()
		err = fmt.Errorf("%w: %w", ErrDNSZoneSecretDecrypt, err)
	}
	// Current status supersedes a decryption error recorded by a past sync,
	// including older versions that stored the cipher error.
	if z.LastError != nil && (*z.LastError == ErrDNSZoneSecretDecrypt.Error() ||
		*z.LastError == appcrypto.ErrMissingKey.Error() ||
		strings.HasPrefix(*z.LastError, "failed to decrypt stored zone credential")) {
		z.LastError = nil
	}
	return z, secret, err
}

// zoneError maps a missing row to a not-found error and sanitizes the rest.
func zoneError(operation string, err error) error {
	if stderrors.Is(err, sql.ErrNoRows) {
		return errors.ErrNotFound(dnsZoneEntity)
	}
	return sanitizeDBError(operation, err)
}

// List returns the configured zones, ordered by name.
func (r *DNSZoneRepository) List(ctx context.Context, filter DNSZoneFilter) ([]*DNSZone, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT `+dnsZoneColumns+` FROM dns_zones
		WHERE $1::uuid IS NULL OR network_id = $1
		ORDER BY lower(name)`, filter.NetworkID)
	if err != nil {
		return nil, sanitizeDBError("list dns zones", err)
	}
	defer rows.Close() //nolint:errcheck

	zones := make([]*DNSZone, 0)
	for rows.Next() {
		z, err := scanDNSZone(rows)
		if err != nil {
			return nil, sanitizeDBError("scan dns zone", err)
		}
		zones = append(zones, z)
	}
	if err := rows.Err(); err != nil {
		return nil, sanitizeDBError("iterate dns zones", err)
	}
	return zones, nil
}

// Get returns a zone without its secret.
func (r *DNSZoneRepository) Get(ctx context.Context, id uuid.UUID) (*DNSZone, error) {
	z, err := scanDNSZone(r.db.QueryRowContext(ctx,
		`SELECT `+dnsZoneColumns+` FROM dns_zones WHERE id = $1`, id))
	if err != nil {
		return nil, zoneError("get dns zone", err)
	}
	return z, nil
}

// GetWithSecret returns a zone with its secret decrypted, for syncing it.
// When the secret cannot be decrypted it returns the zone without its secret
// and either ErrMissingKey or an error wrapping ErrDNSZoneSecretDecrypt,
// so the caller can still record the failure on the zone.
func (r *DNSZoneRepository) GetWithSecret(ctx context.Context, id uuid.UUID) (*DNSZoneWithSecret, error) {
	z, secret, err := scanDNSZoneWithSecret(r.db.QueryRowContext(ctx,
		`SELECT `+dnsZoneColumns+` FROM dns_zones WHERE id = $1`, id))
	if z == nil {
		return nil, zoneError("get dns zone", err)
	}
	return &DNSZoneWithSecret{DNSZone: *z, Secret: secret}, err
}

// encryptSecret encrypts a plaintext secret; nil stands for none.
func encryptSecret(secret string) (*string, error) {
	if secret == "" {
		return nil, nil
	}
	enc, err := appcrypto.Encrypt(secret)
	if err != nil {
		return nil, fmt.Errorf("encrypt dns zone secret: %w", err)
	}
	return &enc, nil
}

// Create stores a new zone, encrypting its secret.
func (r *DNSZoneRepository) Create(ctx context.Context, in DNSZoneInput) (*DNSZone, error) {
	enc, err := encryptSecret(in.Secret)
	if err != nil {
		return nil, err
	}
	z, err := scanDNSZone(r.db.QueryRowContext(ctx, `
		INSERT INTO dns_zones
			(name, zone_name, provider, network_id, config, secret_enc, enabled, sync_interval_minutes)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING `+dnsZoneColumns,
		in.Name, in.ZoneName, in.Provider, in.NetworkID, in.Config, enc, in.Enabled, in.SyncIntervalMinutes))
	if err != nil {
		return nil, sanitizeDBError("create dns zone", err)
	}
	return z, nil
}

// Update replaces a zone's settings with those prepare returns. The zone's
// row stays locked from reading its current settings until the new ones are
// stored, so concurrent updates apply one after another, each prepared from
// the settings the one before stored. prepare's error is returned as is.
//
// An empty Secret keeps the stored one unless ClearSecret removes it. Every
// update bumps the zone's config version, so a sync already running stores
// nothing, and makes the zone due for the periodic sync again right away.
// Records the new settings no longer describe are dropped or matched anew in
// the same transaction; see refreshZoneRecords.
func (r *DNSZoneRepository) Update(ctx context.Context, id uuid.UUID, prepare DNSZoneUpdateFunc) (*DNSZone, error) {
	tx, err := r.db.BeginTx(ctx)
	if err != nil {
		return nil, sanitizeDBError("begin dns zone update", err)
	}
	defer rollbackTx(tx)

	owners, err := lockZoneRecordOwners(ctx, tx, id, nil)
	if err != nil {
		return nil, err
	}

	current, stored, readErr := scanDNSZoneWithSecret(tx.QueryRowContext(ctx,
		`SELECT `+dnsZoneColumns+` FROM dns_zones WHERE id = $1 FOR UPDATE`, id))
	if current == nil {
		return nil, zoneError("lock dns zone", readErr)
	}
	in, err := prepare(current, func() (string, error) { return stored, readErr })
	if err != nil {
		return nil, err
	}
	enc, err := encryptSecret(in.Secret)
	if err != nil {
		return nil, err
	}
	z, err := scanDNSZone(tx.QueryRowContext(ctx, `
		UPDATE dns_zones SET
			name                  = $2,
			zone_name             = $3,
			provider              = $4,
			network_id            = $5,
			config                = $6,
			secret_enc            = CASE WHEN $7 THEN NULL ELSE COALESCE($8, secret_enc) END,
			enabled               = $9,
			sync_interval_minutes = $10,
			last_attempted_at     = NULL,
			config_version        = config_version + 1,
			updated_at            = NOW()
		WHERE id = $1
		RETURNING `+dnsZoneColumns,
		id, in.Name, in.ZoneName, in.Provider, in.NetworkID, in.Config,
		in.ClearSecret, enc, in.Enabled, in.SyncIntervalMinutes))
	if err != nil {
		return nil, zoneError("dns zone update", err)
	}
	if z, err = refreshZoneRecords(ctx, tx, current, z, owners); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, sanitizeDBError("commit dns zone update", err)
	}
	return z, nil
}

// refreshZoneRecords brings a zone's records in line with an update from
// before to after, and returns the zone as it is then. Another zone name or
// provider makes the synced records another zone's: they and the sync state
// describing them are cleared, as for a zone never synced. Another network
// keeps the records and matches them to hosts in the new scope.
func refreshZoneRecords(
	ctx context.Context, tx queryExecer, before, after *DNSZone, owners pq.StringArray,
) (*DNSZone, error) {
	switch {
	case before.ZoneName != after.ZoneName || before.Provider != after.Provider:
		return clearZoneRecords(ctx, tx, after.ID)
	case !sameNetwork(before.NetworkID, after.NetworkID):
		return rematchZoneRecords(ctx, tx, after.ID, owners)
	default:
		return after, nil
	}
}

func sameNetwork(a, b *uuid.UUID) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// clearZoneRecords drops a zone's records and resets its sync state.
func clearZoneRecords(ctx context.Context, tx queryExecer, zoneID uuid.UUID) (*DNSZone, error) {
	if _, err := tx.ExecContext(ctx, `DELETE FROM dns_zone_records WHERE zone_id = $1`, zoneID); err != nil {
		return nil, sanitizeDBError("clear dns zone records", err)
	}
	z, err := scanDNSZone(tx.QueryRowContext(ctx, `
		UPDATE dns_zones SET
			last_synced_at     = NULL,
			last_attempted_at  = NULL,
			last_serial        = NULL,
			last_record_count  = 0,
			last_matched_hosts = 0,
			last_error         = NULL
		WHERE id = $1
		RETURNING `+dnsZoneColumns, zoneID))
	if err != nil {
		return nil, zoneError("dns zone sync state reset", err)
	}
	return z, nil
}

// rematchZoneRecords matches a zone's records to hosts anew, within the
// zone's current network, and updates its matched host count.
func rematchZoneRecords(
	ctx context.Context, tx queryExecer, zoneID uuid.UUID, owners pq.StringArray,
) (*DNSZone, error) {
	if _, err := tx.ExecContext(ctx,
		`UPDATE dns_zone_records SET host_id = NULL WHERE zone_id = $1 AND host_id IS NOT NULL`,
		zoneID); err != nil {
		return nil, sanitizeDBError("clear dns zone record matches", err)
	}
	if err := matchZoneRecords(ctx, tx, zoneID, owners); err != nil {
		return nil, err
	}
	z, err := scanDNSZone(tx.QueryRowContext(ctx, `
		UPDATE dns_zones SET last_matched_hosts = `+matchedHostCount+`
		WHERE id = $1
		RETURNING `+dnsZoneColumns, zoneID))
	if err != nil {
		return nil, zoneError("dns zone matched hosts update", err)
	}
	return z, nil
}

// Delete removes a zone and, by cascade, its records.
func (r *DNSZoneRepository) Delete(ctx context.Context, id uuid.UUID) error {
	result, err := r.db.ExecContext(ctx, `DELETE FROM dns_zones WHERE id = $1`, id)
	if err != nil {
		return sanitizeDBError("dns zone delete", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return sanitizeDBError("dns zone delete rows affected", err)
	}
	if n == 0 {
		return errors.ErrNotFound(dnsZoneEntity)
	}
	return nil
}

// ListDueForSync returns the enabled zones with a sync interval whose last
// sync attempt is at least that interval ago, or that were never synced.
func (r *DNSZoneRepository) ListDueForSync(ctx context.Context) ([]uuid.UUID, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id FROM dns_zones
		WHERE enabled AND sync_interval_minutes > 0
		  AND (last_attempted_at IS NULL
		       OR last_attempted_at <= NOW() - make_interval(mins => sync_interval_minutes))
		ORDER BY last_attempted_at NULLS FIRST`)
	if err != nil {
		return nil, sanitizeDBError("list dns zones due for sync", err)
	}
	defer rows.Close() //nolint:errcheck

	ids := make([]uuid.UUID, 0)
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, sanitizeDBError("scan dns zone id", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, sanitizeDBError("iterate dns zones due for sync", err)
	}
	return ids, nil
}

// dedupeRecords drops repeated records, keeping the first of each.
func dedupeRecords(records []DNSZoneRecordInput) []DNSZoneRecordInput {
	type key struct{ fqdn, rtype, value, ip string }
	seen := make(map[key]struct{}, len(records))
	out := make([]DNSZoneRecordInput, 0, len(records))
	for _, rec := range records {
		k := key{rec.FQDN, rec.RecordType, rec.Value, rec.ResolvedIP}
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, rec)
	}
	return out
}

// ReplaceZoneRecords stores a successful sync in one transaction: the zone's
// records are replaced by records, each address record is matched to the
// current (non-vacated) host holding its address — within the zone's network
// when it has one — and the zone's sync metadata is updated, clearing
// last_error. configVersion is the zone's config version the sync read: when
// the zone has been updated since, nothing is stored and the error is a
// conflict wrapping ErrDNSZoneConfigChanged.
func (r *DNSZoneRepository) ReplaceZoneRecords(
	ctx context.Context, zoneID uuid.UUID, configVersion int64, serial *int64, records []DNSZoneRecordInput,
) (*DNSZoneSyncStats, error) {
	records = dedupeRecords(records)

	tx, err := r.db.BeginTx(ctx)
	if err != nil {
		return nil, sanitizeDBError("begin dns zone sync", err)
	}
	defer rollbackTx(tx)

	ips := make([]string, 0, len(records))
	for _, record := range records {
		if record.ResolvedIP != "" {
			ips = append(ips, record.ResolvedIP)
		}
	}
	owners, err := lockZoneRecordOwners(ctx, tx, zoneID, ips)
	if err != nil {
		return nil, err
	}

	// Lock the zone so a concurrent update or delete waits, or makes this a
	// conflict or a not-found.
	var version int64
	if err := tx.QueryRowContext(ctx,
		`SELECT config_version FROM dns_zones WHERE id = $1 FOR UPDATE`,
		zoneID).Scan(&version); err != nil {
		return nil, zoneError("lock dns zone", err)
	}
	if version != configVersion {
		return nil, configChanged()
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM dns_zone_records WHERE zone_id = $1`, zoneID); err != nil {
		return nil, sanitizeDBError("clear dns zone records", err)
	}
	if err := insertZoneRecords(ctx, tx, zoneID, records); err != nil {
		return nil, err
	}

	if err := matchZoneRecords(ctx, tx, zoneID, owners); err != nil {
		return nil, err
	}

	stats := &DNSZoneSyncStats{}
	if err := tx.QueryRowContext(ctx, `
		UPDATE dns_zones SET
			last_synced_at     = NOW(),
			last_attempted_at  = NOW(),
			last_serial        = $2,
			last_record_count  = (SELECT COUNT(*) FROM dns_zone_records WHERE zone_id = $1),
			last_matched_hosts = `+matchedHostCount+`,
			last_error         = NULL
		WHERE id = $1
		RETURNING last_record_count, last_matched_hosts`,
		zoneID, serial).Scan(&stats.RecordCount, &stats.MatchedHosts); err != nil {
		return nil, zoneError("dns zone sync state update", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, sanitizeDBError("commit dns zone sync", err)
	}
	return stats, nil
}

// matchedHostCount counts the hosts matched to the records of zone $1.
const matchedHostCount = `(SELECT COUNT(DISTINCT h.id) FROM dns_zone_records r
	JOIN dns_zones z ON z.id = r.zone_id
	JOIN hosts h ON ` + dnsZoneRecordOwner + `
	WHERE r.zone_id = $1)`

// Serialize zone edits and syncs before taking row locks. A zone's record
// addresses must stay stable while an edit locks their candidate host rows.
func lockZoneRecordOwners(ctx context.Context, tx queryExecer, zoneID uuid.UUID, ips []string) (pq.StringArray, error) {
	const zoneLock = `SELECT pg_advisory_xact_lock(hashtextextended('dns-zone:' || $1::uuid::text, 0))`
	if _, err := tx.ExecContext(ctx, zoneLock, zoneID); err != nil {
		return nil, sanitizeDBError("serialize DNS zone record changes", err)
	}

	// Use key-share locks, the same mode the host foreign key needs. Take
	// every candidate before any DNS rows, so a host delete can clear those
	// rows without waiting on a rematch. NULL ips means an edit of existing records.
	const lock = `SELECT ARRAY(
		SELECT h.id FROM hosts h WHERE NOT h.ip_vacated AND h.ip_address IN (
			SELECT resolved_ip FROM dns_zone_records WHERE zone_id = $1 AND $2::inet[] IS NULL
			UNION ALL SELECT unnest($2::inet[])
		)
		ORDER BY h.id FOR KEY SHARE
	)::text[]`
	var owners pq.StringArray
	err := tx.QueryRowContext(ctx, lock, zoneID, pq.Array(ips)).Scan(&owners)
	return owners, sanitizeDBError("lock DNS record owners", err)
}

// matchZoneRecords stores, on each of a zone's records without a host, the
// host now holding its address.
func matchZoneRecords(ctx context.Context, tx execer, zoneID uuid.UUID, owners pq.StringArray) error {
	if _, err := tx.ExecContext(ctx, `
		UPDATE dns_zone_records r SET host_id = h.id
		FROM dns_zones z, hosts h
		WHERE r.zone_id = $1 AND z.id = r.zone_id AND r.host_id IS NULL
		  AND h.id = ANY($2::uuid[]) AND `+dnsZoneRecordOwner, zoneID, owners); err != nil {
		return sanitizeDBError("match dns zone records to hosts", err)
	}
	return nil
}

// insertZoneRecords bulk-inserts records in one statement.
func insertZoneRecords(ctx context.Context, tx execer, zoneID uuid.UUID, records []DNSZoneRecordInput) error {
	if len(records) == 0 {
		return nil
	}
	fqdns := make([]string, len(records))
	types := make([]string, len(records))
	values := make([]string, len(records))
	ips := make([]string, len(records))
	ttls := make([]int64, len(records))
	for i, rec := range records {
		fqdns[i] = rec.FQDN
		types[i] = rec.RecordType
		values[i] = rec.Value
		ips[i] = rec.ResolvedIP
		ttls[i] = int64(rec.TTL)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO dns_zone_records (zone_id, fqdn, record_type, value, resolved_ip, ttl)
		SELECT $1, u.fqdn, u.rtype, u.value, NULLIF(u.ip, '')::inet, u.ttl
		FROM unnest($2::text[], $3::text[], $4::text[], $5::text[], $6::int[])
			AS u(fqdn, rtype, value, ip, ttl)
		ON CONFLICT DO NOTHING`,
		zoneID, pq.Array(fqdns), pq.Array(types), pq.Array(values), pq.Array(ips), pq.Array(ttls)); err != nil {
		return sanitizeDBError("dns zone record insert", err)
	}
	return nil
}

// execer is satisfied by *sql.Tx, *sqlx.Tx and *DB.
type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// queryExecer is an execer that also reads single rows.
type queryExecer interface {
	execer
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// RecordSyncError stores a failed sync's error on the zone and keeps the
// records the last successful sync stored. configVersion is the zone's config
// version the sync read: when the zone has been updated since, nothing is
// stored and the error is a conflict wrapping ErrDNSZoneConfigChanged.
func (r *DNSZoneRepository) RecordSyncError(
	ctx context.Context, zoneID uuid.UUID, configVersion int64, errMsg string,
) error {
	// One conditional statement: an update committing first makes it match
	// no row, as Postgres re-checks the condition on the row it waited for.
	result, err := r.db.ExecContext(ctx, `
		UPDATE dns_zones SET last_error = $3, last_attempted_at = NOW()
		WHERE id = $1 AND config_version = $2`,
		zoneID, configVersion, errMsg)
	if err != nil {
		return sanitizeDBError("record dns zone sync error", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return sanitizeDBError("record dns zone sync error rows affected", err)
	}
	if n > 0 {
		return nil
	}
	var exists bool
	if err := r.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM dns_zones WHERE id = $1)`, zoneID).Scan(&exists); err != nil {
		return sanitizeDBError("check dns zone", err)
	}
	if !exists {
		return errors.ErrNotFound(dnsZoneEntity)
	}
	return configChanged()
}

// zoneRecordWhere builds the WHERE clause of a zone record list, over
// dnsZoneRecordTables.
func zoneRecordWhere(zoneID uuid.UUID, filter DNSZoneRecordFilter) (clause string, args []any) {
	conds := []string{"r.zone_id = $1"}
	args = []any{zoneID}
	if filter.Matched != nil {
		if *filter.Matched {
			conds = append(conds, "h.id IS NOT NULL")
		} else {
			conds = append(conds, "h.id IS NULL")
		}
	}
	if filter.RecordType != "" {
		args = append(args, strings.ToUpper(filter.RecordType))
		conds = append(conds, fmt.Sprintf("r.record_type = $%d", len(args)))
	}
	if filter.Search != "" {
		args = append(args, containsPattern(filter.Search))
		n := len(args)
		conds = append(conds, fmt.Sprintf(
			"(r.fqdn ILIKE $%d OR r.value ILIKE $%d OR host(r.resolved_ip) ILIKE $%d)", n, n, n))
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

func scanZoneRecord(s rowScanner, extra ...any) (*DNSZoneRecord, error) {
	rec := &DNSZoneRecord{}
	dest := append([]any{
		&rec.ID, &rec.ZoneID, &rec.FQDN, &rec.RecordType, &rec.Value,
		&rec.ResolvedIP, &rec.TTL, &rec.HostID, &rec.LastSeen,
	}, extra...)
	if err := s.Scan(dest...); err != nil {
		return nil, err
	}
	return rec, nil
}

// ListZoneRecords returns a page of a zone's records, ordered by name, and the
// total number matching filter. Each record carries the host holding its
// address now. A zone that does not exist is not found.
func (r *DNSZoneRepository) ListZoneRecords(
	ctx context.Context, zoneID uuid.UUID, filter DNSZoneRecordFilter, offset, limit int,
) ([]*DNSZoneRecord, int64, error) {
	var exists bool
	if err := r.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM dns_zones WHERE id = $1)`, zoneID).Scan(&exists); err != nil {
		return nil, 0, sanitizeDBError("check dns zone", err)
	}
	if !exists {
		return nil, 0, errors.ErrNotFound(dnsZoneEntity)
	}

	where, args := zoneRecordWhere(zoneID, filter)
	var total int64
	if err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM `+dnsZoneRecordTables+where, args...).Scan(&total); err != nil {
		return nil, 0, sanitizeDBError("count dns zone records", err)
	}

	args = append(args, limit, offset)
	rows, err := r.db.QueryContext(ctx, fmt.Sprintf(
		`SELECT `+dnsZoneRecordColumns+` FROM `+dnsZoneRecordTables+`%s
		ORDER BY r.fqdn, r.record_type, r.value, r.resolved_ip NULLS FIRST
		LIMIT $%d OFFSET $%d`, where, len(args)-1, len(args)), args...)
	if err != nil {
		return nil, 0, sanitizeDBError("list dns zone records", err)
	}
	defer rows.Close() //nolint:errcheck

	records := make([]*DNSZoneRecord, 0)
	for rows.Next() {
		rec, err := scanZoneRecord(rows)
		if err != nil {
			return nil, 0, sanitizeDBError("scan dns zone record", err)
		}
		records = append(records, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, sanitizeDBError("iterate dns zone records", err)
	}
	return records, total, nil
}

// ListHostDNSRecords returns the zone records for the address a host holds
// now, with the zones they came from. A vacated host has none.
func (r *DNSZoneRepository) ListHostDNSRecords(ctx context.Context, hostID uuid.UUID) ([]*HostDNSRecord, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT `+dnsZoneRecordColumns+`, z.zone_name, z.name
		FROM `+dnsZoneRecordTables+`
		WHERE h.id = $1
		ORDER BY r.fqdn, r.record_type, z.name`, hostID)
	if err != nil {
		return nil, sanitizeDBError("list host dns records", err)
	}
	defer rows.Close() //nolint:errcheck

	records := make([]*HostDNSRecord, 0)
	for rows.Next() {
		rec := &HostDNSRecord{}
		base, err := scanZoneRecord(rows, &rec.ZoneName, &rec.ZoneLabel)
		if err != nil {
			return nil, sanitizeDBError("scan host dns record", err)
		}
		rec.DNSZoneRecord = *base
		records = append(records, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, sanitizeDBError("iterate host dns records", err)
	}
	return records, nil
}
