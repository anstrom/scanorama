package db

import (
	"context"
	"database/sql"
	"encoding/json"
	stderrors "errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/anstrom/scanorama/internal/errors"
)

// DeviceRepository handles all device-related DB operations.
type DeviceRepository struct {
	db *DB
}

// NewDeviceRepository creates a new DeviceRepository.
func NewDeviceRepository(db *DB) *DeviceRepository {
	return &DeviceRepository{db: db}
}

// ListDevices returns a summary list with per-device MAC and host counts.
func (r *DeviceRepository) ListDevices(ctx context.Context) ([]DeviceSummary, error) {
	q := `
		SELECT d.id, d.name,
		       (SELECT count(*) FROM device_known_macs WHERE device_id=d.id) AS mac_count,
               count(h.id) AS host_count, d.tags, d.manual_device_type, d.manual_os_family,
               COALESCE(json_agg(json_build_object(
                   'address', CASE WHEN masklen(h.ip_address)=CASE family(h.ip_address) WHEN 4 THEN 32 ELSE 128 END
                                   THEN host(h.ip_address) ELSE h.ip_address::text END,
                   'mac', h.mac_address, 'vendor', h.vendor, 'device_type', NULLIF(h.device_type,'unknown')
               ) ORDER BY h.ip_address) FILTER (WHERE h.id IS NOT NULL), '[]')
        FROM devices d
        LEFT JOIN hosts h ON h.device_id=d.id AND h.retired_at IS NULL
        WHERE NOT EXISTS (SELECT 1 FROM device_merges WHERE source_device_id=d.id)
        GROUP BY d.id
        ORDER BY lower(d.name),d.name,d.id`

	rows, err := r.db.QueryContext(ctx, q)
	if err != nil {
		return nil, sanitizeDBError("list devices", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			fmt.Printf("repository_device: close rows: %v\n", closeErr)
		}
	}()

	result := make([]DeviceSummary, 0)
	for rows.Next() {
		var s DeviceSummary
		var addresses []byte
		if err := rows.Scan(&s.ID, &s.Name, &s.MACCount, &s.HostCount,
			pq.Array(&s.Tags), &s.ManualDeviceType, &s.ManualOSFamily, &addresses); err != nil {
			return nil, fmt.Errorf("scan device summary: %w", err)
		}
		if err := json.Unmarshal(addresses, &s.Addresses); err != nil {
			return nil, fmt.Errorf("decode device addresses: %w", err)
		}
		result = append(result, s)
	}
	return result, rows.Err()
}

const deviceColumns = `d.id, d.name, d.notes, d.created_at, d.updated_at, d.tags,
    d.manual_device_type, d.manual_device_type_reason,
    d.manual_os_family, d.manual_os_name, d.manual_os_version, d.manual_os_reason,
    (SELECT target_device_id FROM device_merges WHERE source_device_id=d.id),
    EXISTS (SELECT 1 FROM device_merges WHERE target_device_id=d.id)`

func (d *Device) scanTargets() []any {
	return []any{&d.ID, &d.Name, &d.Notes, &d.CreatedAt, &d.UpdatedAt, pq.Array(&d.Tags),
		&d.ManualDeviceType, &d.ManualDeviceTypeReason,
		&d.ManualOSFamily, &d.ManualOSName, &d.ManualOSVersion, &d.ManualOSReason,
		&d.MergedIntoDeviceID, &d.HoldsMergedHistory}
}

// CreateDevice inserts a new device record.
func (r *DeviceRepository) CreateDevice(ctx context.Context, input CreateDeviceInput) (*Device, error) {
	q := `INSERT INTO devices AS d (name, notes) VALUES ($1, $2)
	      RETURNING ` + deviceColumns
	d := &Device{}
	err := r.db.QueryRowContext(ctx, q, input.Name, input.Notes).
		Scan(d.scanTargets()...)
	if err != nil {
		return nil, sanitizeDBError("create device", err)
	}
	return d, nil
}

// GetDevice retrieves a device by ID.
func (r *DeviceRepository) GetDevice(ctx context.Context, id uuid.UUID) (*Device, error) {
	q := `SELECT ` + deviceColumns + ` FROM devices d WHERE d.id = $1`
	d := &Device{}
	err := r.db.QueryRowContext(ctx, q, id).
		Scan(d.scanTargets()...)
	if stderrors.Is(err, sql.ErrNoRows) {
		return nil, errors.NewScanError(errors.CodeNotFound, "device not found")
	}
	if err != nil {
		return nil, sanitizeDBError("get device", err)
	}
	return d, nil
}

// UpdateDevice changes only the supplied groups, in a single device-row update.
// Replacing a classification also replaces its details, including its reason.
func (r *DeviceRepository) UpdateDevice(ctx context.Context, id uuid.UUID, input UpdateDeviceInput) (*Device, error) {
	const q = `UPDATE devices AS d SET
        name = COALESCE($2, name), notes = COALESCE($3, notes),
        tags = COALESCE($4::text[], tags),
        manual_device_type = CASE WHEN $5::text IS NULL THEN manual_device_type ELSE NULLIF($5,'unset') END,
        manual_device_type_reason = CASE WHEN $5 IS NULL THEN manual_device_type_reason ELSE NULLIF($6,'') END,
        manual_os_family = CASE WHEN $7::text IS NULL THEN manual_os_family ELSE NULLIF($7,'unset') END,
        manual_os_name = CASE WHEN $7 IS NULL THEN manual_os_name ELSE NULLIF($8,'') END,
        manual_os_version = CASE WHEN $7 IS NULL THEN manual_os_version ELSE NULLIF($9,'') END,
        manual_os_reason = CASE WHEN $7 IS NULL THEN manual_os_reason ELSE NULLIF($10,'') END,
        updated_at = NOW()
        WHERE id = $1 RETURNING ` + deviceColumns
	var tags any
	if input.Tags != nil {
		tags = pq.Array(*input.Tags)
	}
	d := &Device{}
	err := r.db.QueryRowContext(ctx, q, id, input.Name, input.Notes, tags,
		input.ManualDeviceType, input.ManualDeviceTypeReason, input.ManualOSFamily,
		input.ManualOSName, input.ManualOSVersion, input.ManualOSReason).Scan(d.scanTargets()...)
	if stderrors.Is(err, sql.ErrNoRows) {
		return nil, errors.NewScanError(errors.CodeNotFound, "device not found")
	}
	if err != nil {
		return nil, sanitizeDBError("update device", err)
	}
	return d, nil
}

// DeleteDevice removes a device; attached hosts have device_id set to NULL by the FK.
func (r *DeviceRepository) DeleteDevice(ctx context.Context, id uuid.UUID) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM devices WHERE id = $1`, id)
	if err != nil {
		return sanitizeDBError("delete device", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return errors.NewScanError(errors.CodeNotFound, "device not found")
	}
	return nil
}

// GetDeviceDetail returns the full device view (device + known MACs + known names + attached hosts).
func (r *DeviceRepository) GetDeviceDetail(ctx context.Context, id uuid.UUID) (*DeviceDetail, error) {
	dev, err := r.GetDevice(ctx, id)
	if err != nil {
		return nil, err
	}
	detail := &DeviceDetail{Device: *dev}

	macs, err := r.listKnownMACs(ctx, id)
	if err != nil {
		return nil, err
	}
	detail.KnownMACs = macs

	names, err := r.listKnownNames(ctx, id)
	if err != nil {
		return nil, err
	}
	detail.KnownNames = names

	hosts, err := r.listAttachedHosts(ctx, id)
	if err != nil {
		return nil, err
	}
	detail.Hosts = hosts

	return detail, nil
}

func (r *DeviceRepository) listKnownMACs(ctx context.Context, deviceID uuid.UUID) ([]DeviceKnownMAC, error) {
	q := `SELECT id, device_id, mac_address, first_seen, last_seen
	      FROM device_known_macs WHERE device_id = $1 ORDER BY last_seen DESC`
	rows, err := r.db.QueryContext(ctx, q, deviceID)
	if err != nil {
		return nil, sanitizeDBError("list known macs", err)
	}
	defer func() { _ = rows.Close() }()

	result := make([]DeviceKnownMAC, 0)
	for rows.Next() {
		var m DeviceKnownMAC
		if err := rows.Scan(&m.ID, &m.DeviceID, &m.MACAddress, &m.FirstSeen, &m.LastSeen); err != nil {
			return nil, fmt.Errorf("scan known mac: %w", err)
		}
		// Report times are validated in UTC. The database session offset
		// can move a valid instant beyond the year range allowed by JSON.
		m.FirstSeen, m.LastSeen = m.FirstSeen.UTC(), m.LastSeen.UTC()
		result = append(result, m)
	}
	return result, rows.Err()
}

func (r *DeviceRepository) listKnownNames(ctx context.Context, deviceID uuid.UUID) ([]DeviceKnownName, error) {
	q := `SELECT id, device_id, name, source, first_seen, last_seen
	      FROM device_known_names WHERE device_id = $1 ORDER BY source, name`
	rows, err := r.db.QueryContext(ctx, q, deviceID)
	if err != nil {
		return nil, sanitizeDBError("list known names", err)
	}
	defer func() { _ = rows.Close() }()

	result := make([]DeviceKnownName, 0)
	for rows.Next() {
		var n DeviceKnownName
		if err := rows.Scan(&n.ID, &n.DeviceID, &n.Name, &n.Source, &n.FirstSeen, &n.LastSeen); err != nil {
			return nil, fmt.Errorf("scan known name: %w", err)
		}
		result = append(result, n)
	}
	return result, rows.Err()
}

// listAttachedHosts lists current addresses belonging to the device.
func (r *DeviceRepository) listAttachedHosts(ctx context.Context, deviceID uuid.UUID) ([]AttachedHostSummary, error) {
	q := `SELECT id, ip_address, mac_address, hostname, status, os_family,
	             vendor, first_seen, last_seen,
	             COALESCE(device_type, 'unknown'), device_type_source
	      FROM hosts WHERE device_id = $1 AND retired_at IS NULL ORDER BY ip_address`
	rows, err := r.db.QueryContext(ctx, q, deviceID)
	if err != nil {
		return nil, sanitizeDBError("list attached hosts", err)
	}
	defer func() { _ = rows.Close() }()

	result := make([]AttachedHostSummary, 0)
	for rows.Next() {
		var h AttachedHostSummary
		var address string
		if err := rows.Scan(
			&h.ID, &address, &h.MACAddress, &h.Hostname, &h.Status,
			&h.OSFamily, &h.Vendor, &h.FirstSeen, &h.LastSeen,
			&h.DeviceType, &h.DeviceTypeSource,
		); err != nil {
			return nil, fmt.Errorf("scan attached host: %w", err)
		}
		h.IPAddress, h.StoredIP = inventoryAddress(address)
		result = append(result, h)
	}
	return result, rows.Err()
}

// AttachHost links an unassigned host. Changing owners requires an explicit detach.
func (r *DeviceRepository) AttachHost(ctx context.Context, deviceID, hostID uuid.UUID) error {
	// Lock the device before the host so a merge can finish moving its addresses.
	// Check ownership under the same row lock used to write the link. A retry
	// for the current owner succeeds without firing host update triggers.
	const query = `WITH locked_host AS (
		SELECT id, device_id FROM hosts WHERE id = $2 AND retired_at IS NULL
		  AND EXISTS (SELECT 1 FROM devices WHERE id=$1 FOR KEY SHARE)
		FOR NO KEY UPDATE
	), attached AS (
		UPDATE hosts h SET device_id = $1 FROM locked_host l
		WHERE h.id = l.id AND l.device_id IS NULL
		RETURNING h.id
	)
	SELECT CASE WHEN device_id IS NULL THEN EXISTS (SELECT 1 FROM attached)
	            ELSE device_id = $1 END
	FROM locked_host`
	var linked bool
	err := r.db.QueryRowContext(ctx, query, deviceID, hostID).Scan(&linked)
	if stderrors.Is(err, sql.ErrNoRows) {
		return errors.NewScanError(errors.CodeNotFound, "host not found")
	}
	if err != nil {
		return sanitizeDBError("attach host", err)
	}
	if !linked {
		return errors.ErrConflictWithReason("host", "detach the current device before attaching another")
	}
	return nil
}

// DetachHost sets hosts.device_id = NULL for a host currently attached to deviceID.
func (r *DeviceRepository) DetachHost(ctx context.Context, deviceID, hostID uuid.UUID) error {
	res, err := r.db.ExecContext(ctx,
		`UPDATE hosts SET device_id = NULL WHERE id = $1 AND device_id = $2 AND retired_at IS NULL`,
		hostID, deviceID)
	if err != nil {
		return sanitizeDBError("detach host", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return errors.NewScanError(errors.CodeNotFound, "host not found or not attached to this device")
	}
	return nil
}

// Transaction-scoped lock for MAC claims, including a MAC with no row yet.
// All writers pass the canonical spelling. Hash collisions only serialize
// unrelated decisions and never determine ownership.
const lockDeviceMAC = `pg_advisory_xact_lock(hashtext('scanorama:device-mac'), hashtext(mac))`

// UpsertKnownMAC inserts or touches a known MAC record for a device.
func (r *DeviceRepository) UpsertKnownMAC(ctx context.Context, deviceID uuid.UUID, mac string) error {
	const q = `WITH claim AS (
			SELECT ` + lockDeviceMAC + ` FROM (SELECT $2::macaddr::text AS mac) candidate
		)
		INSERT INTO device_known_macs (device_id, mac_address, first_seen, last_seen)
		SELECT $1, $2::macaddr, NOW(), NOW() FROM claim
		ON CONFLICT (mac_address) DO UPDATE
		    SET last_seen = NOW()`
	_, err := r.db.ExecContext(ctx, q, deviceID, mac)
	return sanitizeDBError("upsert known mac", err)
}

// UpsertKnownName inserts or touches a known name record for a device.
func (r *DeviceRepository) UpsertKnownName(ctx context.Context, deviceID uuid.UUID, name, source string) error {
	q := `
		INSERT INTO device_known_names (device_id, name, source, first_seen, last_seen)
		VALUES ($1, $2, $3, NOW(), NOW())
		ON CONFLICT (name, source) DO UPDATE
		    SET last_seen = NOW()`
	_, err := r.db.ExecContext(ctx, q, deviceID, name, source)
	return sanitizeDBError("upsert known name", err)
}

// UpsertSuggestion keeps a dismissal across score changes. A different reason
// starts a new review with a new ID so stale accept/dismiss requests cannot act on it.
// Hold a shared row lock until the write completes so retirement cannot race it.
func (r *DeviceRepository) UpsertSuggestion(
	ctx context.Context, hostID, deviceID uuid.UUID, score int, reason string,
) error {
	q := `
		INSERT INTO device_suggestions AS s (host_id, device_id, confidence_score, confidence_reason)
		SELECT id, $2, $3, $4 FROM hosts WHERE id = $1 AND retired_at IS NULL FOR SHARE
		ON CONFLICT (host_id, device_id) DO UPDATE
		    SET confidence_score = EXCLUDED.confidence_score,
		        confidence_reason = EXCLUDED.confidence_reason,
		        id = CASE WHEN s.confidence_reason IS DISTINCT FROM EXCLUDED.confidence_reason
		                  THEN EXCLUDED.id ELSE s.id END,
		        created_at = CASE WHEN s.confidence_reason IS DISTINCT FROM EXCLUDED.confidence_reason
		                          THEN EXCLUDED.created_at ELSE s.created_at END,
		        dismissed = CASE WHEN s.confidence_reason IS DISTINCT FROM EXCLUDED.confidence_reason
		                         THEN FALSE ELSE s.dismissed END`
	result, err := r.db.ExecContext(ctx, q, hostID, deviceID, score, reason)
	if err != nil {
		return sanitizeDBError("upsert suggestion", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return sanitizeDBError("count saved suggestions", err)
	}
	if n == 0 {
		return errors.ErrNotFoundWithID("host", hostID.String())
	}
	return nil
}

// FindDeviceByMAC returns the device that owns the given MAC address, or nil when none match.
func (r *DeviceRepository) FindDeviceByMAC(ctx context.Context, mac string) (*Device, error) {
	q := `SELECT ` + deviceColumns + `
	      FROM devices d
	      JOIN device_known_macs m ON m.device_id = d.id
	      WHERE m.mac_address = $1::macaddr
		  AND NOT EXISTS (SELECT 1 FROM device_merges WHERE source_device_id=d.id)`
	d := &Device{}
	err := r.db.QueryRowContext(ctx, q, mac).
		Scan(d.scanTargets()...)
	if stderrors.Is(err, sql.ErrNoRows) {
		return nil, nil //nolint:nilnil // intentional: no match is not an error
	}
	if err != nil {
		return nil, sanitizeDBError("find device by mac", err)
	}
	return d, nil
}

// FindDevicesByName returns all devices that have the given (name, source) pair.
func (r *DeviceRepository) FindDevicesByName(ctx context.Context, name, source string) ([]*Device, error) {
	q := `SELECT ` + deviceColumns + `
	      FROM devices d
	      JOIN device_known_names n ON n.device_id = d.id
	      WHERE n.name = $1 AND n.source = $2
		  AND NOT EXISTS (SELECT 1 FROM device_merges WHERE source_device_id=d.id)`
	rows, err := r.db.QueryContext(ctx, q, name, source)
	if err != nil {
		return nil, sanitizeDBError("find devices by name", err)
	}
	defer func() { _ = rows.Close() }()

	result := make([]*Device, 0)
	for rows.Next() {
		d := &Device{}
		if err := rows.Scan(d.scanTargets()...); err != nil {
			return nil, fmt.Errorf("scan device by name: %w", err)
		}
		result = append(result, d)
	}
	return result, rows.Err()
}

// AllDevicesWithSignals returns every device with its known MACs and names.
// It has no production caller since the device matcher was removed (#1141).
//
// Two separate queries are used — one for MACs and one for names — to avoid a
// cartesian-product multiplication when a device has M MACs and N names.
func (r *DeviceRepository) AllDevicesWithSignals(ctx context.Context) ([]DeviceSignals, error) {
	// ── pass 1: devices + MACs ────────────────────────────────────────────
	macRows, err := r.db.QueryContext(ctx, `
		SELECT `+deviceColumns+`,
		       m.mac_address
		FROM devices d
		LEFT JOIN device_known_macs m ON m.device_id = d.id
		WHERE NOT EXISTS (SELECT 1 FROM device_merges WHERE source_device_id=d.id)
		ORDER BY d.id`)
	if err != nil {
		return nil, sanitizeDBError("all devices with signals (macs)", err)
	}
	defer func() { _ = macRows.Close() }()

	byID := map[uuid.UUID]*DeviceSignals{}
	order := make([]uuid.UUID, 0)

	for macRows.Next() {
		var (
			d   Device
			mac *string
		)
		if err := macRows.Scan(append(d.scanTargets(), &mac)...); err != nil {
			return nil, fmt.Errorf("scan device signals (mac): %w", err)
		}
		if _, ok := byID[d.ID]; !ok {
			byID[d.ID] = &DeviceSignals{
				Device:     d,
				KnownMACs:  make([]string, 0),
				KnownNames: make([]DeviceKnownNameSignal, 0),
			}
			order = append(order, d.ID)
		}
		if mac != nil {
			byID[d.ID].KnownMACs = append(byID[d.ID].KnownMACs, *mac)
		}
	}
	if err := macRows.Err(); err != nil {
		return nil, fmt.Errorf("iterate device signals (mac): %w", err)
	}

	if len(byID) == 0 {
		return make([]DeviceSignals, 0), nil
	}

	// ── pass 2: names ─────────────────────────────────────────────────────
	nameRows, err := r.db.QueryContext(ctx, `
		SELECT device_id, name, source
		FROM device_known_names
		ORDER BY device_id`)
	if err != nil {
		return nil, sanitizeDBError("all devices with signals (names)", err)
	}
	defer func() { _ = nameRows.Close() }()

	for nameRows.Next() {
		var (
			deviceID uuid.UUID
			name     string
			source   string
		)
		if err := nameRows.Scan(&deviceID, &name, &source); err != nil {
			return nil, fmt.Errorf("scan device signals (name): %w", err)
		}
		if sig, ok := byID[deviceID]; ok {
			sig.KnownNames = append(sig.KnownNames, DeviceKnownNameSignal{Name: name, Source: source})
		}
	}
	if err := nameRows.Err(); err != nil {
		return nil, fmt.Errorf("iterate device signals (name): %w", err)
	}

	result := make([]DeviceSignals, 0, len(order))
	for _, id := range order {
		result = append(result, *byID[id])
	}
	return result, nil
}

// GetSuggestionsForDiscovery returns pending suggestions for hosts without a confirmed device.
func (r *DeviceRepository) GetSuggestionsForDiscovery(
	ctx context.Context, hostIDs []uuid.UUID,
) ([]DeviceSuggestion, error) {
	if len(hostIDs) == 0 {
		return make([]DeviceSuggestion, 0), nil
	}

	strs := make([]string, len(hostIDs))
	for i, id := range hostIDs {
		strs[i] = id.String()
	}

	q := `
		SELECT s.id, s.host_id, s.device_id, s.confidence_score, s.confidence_reason,
		       s.dismissed, s.created_at, d.name
		FROM device_suggestions s
		JOIN hosts h ON h.id = s.host_id AND h.retired_at IS NULL
		JOIN devices d ON d.id = s.device_id
		WHERE s.host_id = ANY($1::uuid[]) AND s.dismissed = FALSE AND h.device_id IS NULL
		  AND NOT EXISTS (SELECT 1 FROM device_merges WHERE source_device_id=d.id)
		  AND NOT EXISTS (SELECT 1 FROM (VALUES (s.host_id,s.device_id)) pair(host_id,device_id)
              WHERE ` + inheritedDismissalSQL + `)
		ORDER BY s.confidence_score DESC, s.created_at ASC, s.id`

	rows, err := r.db.QueryContext(ctx, q, pq.Array(strs))
	if err != nil {
		return nil, sanitizeDBError("get suggestions for discovery", err)
	}
	defer func() { _ = rows.Close() }()

	result := make([]DeviceSuggestion, 0)
	for rows.Next() {
		var s DeviceSuggestion
		if err := rows.Scan(
			&s.ID, &s.HostID, &s.DeviceID, &s.ConfidenceScore,
			&s.ConfidenceReason, &s.Dismissed, &s.CreatedAt, &s.DeviceName,
		); err != nil {
			return nil, fmt.Errorf("scan suggestion: %w", err)
		}
		result = append(result, s)
	}
	return result, rows.Err()
}

// UpdateMDNSName writes the most-recently resolved mDNS name to hosts.mdns_name.
func (r *DeviceRepository) UpdateMDNSName(ctx context.Context, hostID uuid.UUID, name string) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE hosts SET mdns_name = $2 WHERE id = $1 AND retired_at IS NULL`, hostID, name)
	return sanitizeDBError("update mdns name", err)
}
