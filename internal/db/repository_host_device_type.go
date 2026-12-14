package db

import (
	"context"
	"database/sql"
	stderrors "errors"
	"fmt"
	"log/slog"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/errors"
)

// maxBannerChars bounds how much of each raw banner is fed to the device
// type classifier; HTTP banners can run to kilobytes of HTML.
const maxBannerChars = 512

// deviceTypeHostQuery loads the per-host scalar signals. The current
// device_type_source comes back too so callers can skip manual hosts.
const deviceTypeHostQuery = `
	SELECT
		COALESCE(h.vendor, ''),
		COALESCE(h.os_family, ''),
		COALESCE(h.os_name, ''),
		COALESCE(h.device_type_source, ''),
		COALESCE(h.hostname, ''),
		COALESCE(h.mdns_name, ''),
		COALESCE(h.custom_name, ''),
		COALESCE(sd.sys_descr, ''),
		COALESCE(sd.sys_name, '')
	FROM hosts h
	LEFT JOIN host_snmp_data sd ON sd.host_id = h.id
	WHERE h.id = $1`

// deviceTypePortsQuery returns ports whose latest observation is open,
// with their port catalog category when the catalog knows the port.
const deviceTypePortsQuery = `
	SELECT latest.port, latest.protocol, COALESCE(pd.category, '')
	FROM (
		SELECT DISTINCT ON (port, protocol) port, COALESCE(protocol, 'tcp') AS protocol, state
		FROM port_scans
		WHERE host_id = $1
		ORDER BY port, protocol, scanned_at DESC NULLS LAST
	) latest
	LEFT JOIN port_definitions pd
		ON pd.port = latest.port AND pd.protocol = latest.protocol
	WHERE latest.state = 'open'`

const deviceTypeBannersQuery = `
	SELECT concat_ws(' ', service, version, LEFT(raw_banner, $2))
	FROM port_banners
	WHERE host_id = $1`

// LoadDeviceTypeSignals gathers the classifier inputs stored for a host and
// returns them with the host's current device_type_source ("" when unset).
//
// mDNS service types and SNMP sysObjectID are not collected yet (#1207,
// #1208), so those Signals fields stay empty.
func (r *HostRepository) LoadDeviceTypeSignals(
	ctx context.Context, hostID uuid.UUID,
) (sig devicetype.Signals, currentSource string, err error) {
	var hostname, mdnsName, customName, sysName string
	err = r.db.QueryRowContext(ctx, deviceTypeHostQuery, hostID).Scan(
		&sig.Vendor, &sig.OSFamily, &sig.OSName, &currentSource,
		&hostname, &mdnsName, &customName, &sig.SNMPSysDescr, &sysName,
	)
	if err != nil {
		if stderrors.Is(err, sql.ErrNoRows) {
			return sig, "", errors.ErrNotFoundWithID("host", hostID.String())
		}
		return sig, "", sanitizeDBError("load device type signals", err)
	}
	for _, n := range []string{hostname, mdnsName, customName, sysName} {
		if n != "" {
			sig.Hostnames = append(sig.Hostnames, n)
		}
	}

	if sig.OpenPorts, err = r.loadOpenPortsWithCategory(ctx, hostID); err != nil {
		return sig, "", err
	}
	if sig.Banners, err = r.loadBannerTexts(ctx, hostID); err != nil {
		return sig, "", err
	}
	return sig, currentSource, nil
}

func (r *HostRepository) loadOpenPortsWithCategory(
	ctx context.Context, hostID uuid.UUID,
) ([]devicetype.Port, error) {
	rows, err := r.db.QueryContext(ctx, deviceTypePortsQuery, hostID)
	if err != nil {
		return nil, sanitizeDBError("load open ports for device type", err)
	}
	defer closeRows(rows)

	var out []devicetype.Port
	for rows.Next() {
		var p devicetype.Port
		if err := rows.Scan(&p.Number, &p.Protocol, &p.Category); err != nil {
			return nil, fmt.Errorf("scan open port row: %w", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate open port rows: %w", err)
	}
	return out, nil
}

func (r *HostRepository) loadBannerTexts(ctx context.Context, hostID uuid.UUID) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, deviceTypeBannersQuery, hostID, maxBannerChars)
	if err != nil {
		return nil, sanitizeDBError("load banners for device type", err)
	}
	defer closeRows(rows)

	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, fmt.Errorf("scan banner row: %w", err)
		}
		if s != "" {
			out = append(out, s)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate banner rows: %w", err)
	}
	return out, nil
}

func closeRows(rows *sql.Rows) {
	if err := rows.Close(); err != nil {
		slog.Warn("failed to close rows", "error", err)
	}
}

// RefreshDeviceType re-runs the device type classifier for a host and stores
// the result as an inferred type. A manual type is never overwritten: the
// check happens both before classifying and in the UPDATE itself, so a user
// override saved while classification runs still wins.
func (r *HostRepository) RefreshDeviceType(ctx context.Context, hostID uuid.UUID) error {
	sig, source, err := r.LoadDeviceTypeSignals(ctx, hostID)
	if err != nil {
		return err
	}
	if !devicetype.ShouldApply(source) {
		return nil
	}
	res := devicetype.Classify(sig)
	_, err = r.db.ExecContext(ctx, `
		UPDATE hosts
		SET device_type = $2,
		    device_type_source = 'inferred',
		    device_type_confidence = $3
		WHERE id = $1
		  AND device_type_source IS DISTINCT FROM 'manual'`,
		hostID, string(res.Type), res.Confidence)
	if err != nil {
		return sanitizeDBError("update inferred device type", err)
	}
	return nil
}

// SetManualDeviceType sets a user-chosen device type, or clears the
// override when t is nil. Clearing hands the host back to the classifier,
// which re-infers a type straight away; if that fails the clear still
// stands (the host reads as unknown until the next scan or backfill), so the
// error is logged rather than returned. Returns the updated host.
func (r *HostRepository) SetManualDeviceType(
	ctx context.Context, hostID uuid.UUID, t *devicetype.Type,
) (*Host, error) {
	var (
		res sql.Result
		err error
	)
	if t != nil {
		res, err = r.db.ExecContext(ctx, `
			UPDATE hosts
			SET device_type = $2, device_type_source = 'manual', device_type_confidence = NULL
			WHERE id = $1`, hostID, string(*t))
	} else {
		res, err = r.db.ExecContext(ctx, `
			UPDATE hosts
			SET device_type = NULL, device_type_source = NULL, device_type_confidence = NULL
			WHERE id = $1`, hostID)
	}
	if err != nil {
		return nil, sanitizeDBError("set manual device type", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("set manual device type: rows affected: %w", err)
	}
	if n == 0 {
		return nil, errors.ErrNotFoundWithID("host", hostID.String())
	}
	if t == nil {
		if err := r.RefreshDeviceType(ctx, hostID); err != nil {
			slog.Warn("device type re-inference after clearing override failed",
				"host_id", hostID, "error", err)
		}
	}
	return r.GetHost(ctx, hostID)
}

// ListUnclassifiedHostIDs returns up to limit hosts that have never been
// classified, most recently seen first. Used to backfill existing hosts.
func (r *HostRepository) ListUnclassifiedHostIDs(ctx context.Context, limit int) ([]uuid.UUID, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id FROM hosts
		WHERE device_type_source IS NULL
		ORDER BY last_seen DESC
		LIMIT $1`, limit)
	if err != nil {
		return nil, sanitizeDBError("list unclassified hosts", err)
	}
	defer closeRows(rows)

	ids := make([]uuid.UUID, 0)
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan host id: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate host ids: %w", err)
	}
	return ids, nil
}
