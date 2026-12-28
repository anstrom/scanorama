package db

import (
	"context"
	"database/sql"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"

	"github.com/anstrom/scanorama/internal/capability"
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
		       COUNT(DISTINCT m.id) AS mac_count,
		       COUNT(DISTINCT h.id) AS host_count
		FROM devices d
		LEFT JOIN device_known_macs m ON m.device_id = d.id
		LEFT JOIN hosts h             ON h.device_id = d.id
		GROUP BY d.id, d.name
		ORDER BY d.name`

	rows, err := r.db.QueryContext(ctx, q)
	if err != nil {
		return nil, sanitizeDBError("list devices", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			slog.Warn("failed to close rows", "error", closeErr)
		}
	}()

	result := make([]DeviceSummary, 0)
	for rows.Next() {
		var s DeviceSummary
		if err := rows.Scan(&s.ID, &s.Name, &s.MACCount, &s.HostCount); err != nil {
			return nil, fmt.Errorf("scan device summary: %w", err)
		}
		result = append(result, s)
	}
	return result, rows.Err()
}

// CreateDevice inserts a new device record.
func (r *DeviceRepository) CreateDevice(ctx context.Context, input CreateDeviceInput) (*Device, error) {
	q := `INSERT INTO devices (name, notes) VALUES ($1, $2)
	      RETURNING id, name, notes, created_at, updated_at`
	d := &Device{}
	err := r.db.QueryRowContext(ctx, q, input.Name, input.Notes).
		Scan(&d.ID, &d.Name, &d.Notes, &d.CreatedAt, &d.UpdatedAt)
	if err != nil {
		return nil, sanitizeDBError("create device", err)
	}
	return d, nil
}

// GetDevice retrieves a device by ID.
func (r *DeviceRepository) GetDevice(ctx context.Context, id uuid.UUID) (*Device, error) {
	q := `SELECT id, name, notes, created_at, updated_at FROM devices WHERE id = $1`
	d := &Device{}
	err := r.db.QueryRowContext(ctx, q, id).
		Scan(&d.ID, &d.Name, &d.Notes, &d.CreatedAt, &d.UpdatedAt)
	if stderrors.Is(err, sql.ErrNoRows) {
		return nil, errors.NewScanError(errors.CodeNotFound, "device not found")
	}
	if err != nil {
		return nil, sanitizeDBError("get device", err)
	}
	return d, nil
}

// UpdateDevice updates name and/or notes (nil fields are left unchanged).
func (r *DeviceRepository) UpdateDevice(ctx context.Context, id uuid.UUID, input UpdateDeviceInput) (*Device, error) {
	q := `
		UPDATE devices SET
		    name       = COALESCE($2, name),
		    notes      = COALESCE($3, notes),
		    updated_at = NOW()
		WHERE id = $1
		RETURNING id, name, notes, created_at, updated_at`
	d := &Device{}
	err := r.db.QueryRowContext(ctx, q, id, input.Name, input.Notes).
		Scan(&d.ID, &d.Name, &d.Notes, &d.CreatedAt, &d.UpdatedAt)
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

// listAttachedHosts returns all hosts with device_id = deviceID.
func (r *DeviceRepository) listAttachedHosts(ctx context.Context, deviceID uuid.UUID) ([]AttachedHostSummary, error) {
	q := `SELECT id, ip_address, mac_address, hostname, status, os_family,
	             vendor, first_seen, last_seen,
	             COALESCE(device_type, 'unknown'), device_type_source
	      FROM hosts WHERE device_id = $1 ORDER BY ip_address`
	rows, err := r.db.QueryContext(ctx, q, deviceID)
	if err != nil {
		return nil, sanitizeDBError("list attached hosts", err)
	}
	defer func() { _ = rows.Close() }()

	result := make([]AttachedHostSummary, 0)
	for rows.Next() {
		var h AttachedHostSummary
		if err := rows.Scan(
			&h.ID, &h.IPAddress, &h.MACAddress, &h.Hostname, &h.Status,
			&h.OSFamily, &h.Vendor, &h.FirstSeen, &h.LastSeen,
			&h.DeviceType, &h.DeviceTypeSource,
		); err != nil {
			return nil, fmt.Errorf("scan attached host: %w", err)
		}
		result = append(result, h)
	}
	return result, rows.Err()
}

// AttachHost sets hosts.device_id = deviceID for the given host. A missing
// host or device is a not-found error saying which.
func (r *DeviceRepository) AttachHost(ctx context.Context, deviceID, hostID uuid.UUID) error {
	res, err := r.db.ExecContext(ctx,
		`UPDATE hosts SET device_id = $1 WHERE id = $2`, deviceID, hostID)
	if err != nil {
		// device_id is the only reference this update writes.
		if pq.As(err, pqerror.ForeignKeyViolation) != nil {
			return errors.NewScanError(errors.CodeNotFound, "device not found")
		}
		return sanitizeDBError("attach host", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return errors.NewScanError(errors.CodeNotFound, "host not found")
	}
	return nil
}

// DetachHost sets hosts.device_id = NULL for a host currently attached to deviceID.
func (r *DeviceRepository) DetachHost(ctx context.Context, deviceID, hostID uuid.UUID) error {
	res, err := r.db.ExecContext(ctx,
		`UPDATE hosts SET device_id = NULL WHERE id = $1 AND device_id = $2`,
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

// FindDeviceByMAC looks up the source host's current MAC. A shared MAC
// must still match for the physical node while returning nil for the VIP.
func (r *DeviceRepository) FindDeviceByMAC(ctx context.Context, hostID uuid.UUID) (*Device, error) {
	q := `SELECT d.id, d.name, d.notes, d.created_at, d.updated_at
	      FROM devices d
	      JOIN device_known_macs m ON m.device_id = d.id
	      JOIN hosts h ON h.mac_address = m.mac_address
	      WHERE h.id = $1 AND NOT h.is_vip`
	d := &Device{}
	err := r.db.QueryRowContext(ctx, q, hostID).
		Scan(&d.ID, &d.Name, &d.Notes, &d.CreatedAt, &d.UpdatedAt)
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
	q := `SELECT d.id, d.name, d.notes, d.created_at, d.updated_at
	      FROM devices d
	      JOIN device_known_names n ON n.device_id = d.id
	      WHERE n.name = $1 AND n.source = $2`
	rows, err := r.db.QueryContext(ctx, q, name, source)
	if err != nil {
		return nil, sanitizeDBError("find devices by name", err)
	}
	defer func() { _ = rows.Close() }()

	result := make([]*Device, 0)
	for rows.Next() {
		d := &Device{}
		if err := rows.Scan(&d.ID, &d.Name, &d.Notes, &d.CreatedAt, &d.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan device by name: %w", err)
		}
		result = append(result, d)
	}
	return result, rows.Err()
}

// MDNSInfo holds the non-empty observations from one mDNS lookup.
type MDNSInfo struct {
	Name, Model, OSXVersion string
	// Snapshot is the ownership boundary before this batch of lookups.
	Snapshot string
}

// MDNSSnapshot guards against moves away and back while the lookup is in flight.
func (r *DeviceRepository) MDNSSnapshot(ctx context.Context) (string, error) {
	return NewHostRepository(r.db).ScanSnapshot(ctx)
}

// UpdateMDNSInfo saves the answer of an mDNS lookup of ip. A partial one keeps
// the fields observed before.
//
// It returns false, and writes nothing, when the host has left ip or a pending
// MAC conflict makes the answer unreliable.
func (r *DeviceRepository) UpdateMDNSInfo(
	ctx context.Context, hostID uuid.UUID, ip IPAddr, info MDNSInfo,
) (bool, error) {
	// Record only the model in this reply. In particular, a name-only lookup
	// keeps the display cache but must not renew its old model as evidence.
	const model = "mdns.device.model"
	output, ok := capability.Lookup(model)
	if !ok {
		return false, ErrInvalidIdentity
	}
	facts, err := json.Marshal([]capability.StoredFact{{Source: model, ParserRef: output.ParserRef, Value: info.Model}})
	if err != nil {
		return false, ErrInvalidIdentity
	}
	// One statement locks the owner, appends host-scoped evidence and updates
	// the display cache atomically. No device MAC is proven by a TXT record.
	result, err := r.db.ExecContext(ctx, `WITH held AS (
		SELECT owner FROM scan_write_owner($2, NULLIF($6,'')::pg_snapshot, $1, NULL)
	), observed AS (
		INSERT INTO identity_observations
			(host_id,address,observed_at,state,source,evidence,observed_mac,probe_state)
		SELECT id,ip_address,$7,'collected','mdns.device',$8,mac_address,0 FROM hosts
		WHERE id = (SELECT owner FROM held) AND $4 <> '' AND family(ip_address) = 4
	)
	UPDATE hosts SET
		mdns_name = COALESCE(NULLIF($3, ''), mdns_name),
		mdns_model = COALESCE(NULLIF($4, ''), mdns_model),
		mdns_osxvers = COALESCE(NULLIF($5, ''), mdns_osxvers)
		WHERE id = (SELECT owner FROM held)`, hostID, ip.String(), info.Name, info.Model, info.OSXVersion,
		info.Snapshot, time.Now().UTC(), string(facts))
	return anyRows(result, err, "set mDNS info")
}
