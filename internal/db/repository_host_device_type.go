package db

import (
	"context"
	"database/sql"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"log/slog"

	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/errors"
)

// hosts.os_source for an OS a user decided on, which scans keep: set by hand,
// or detected and confirmed.
const (
	osSourceManual    = "manual"
	osSourceConfirmed = "confirmed"
)

// maxBannerChars bounds how much of each raw banner is fed to the device
// type classifier; HTTP banners can run to kilobytes of HTML.
const maxBannerChars = 512

// maxTitleChars bounds each HTTP page title fed to the classifier.
const maxTitleChars = 200

// deviceTypeHostQuery loads the per-host scalar signals. The current
// device_type_source comes back too so callers can skip manual hosts.
const deviceTypeHostQuery = `
	SELECT
		COALESCE(h.vendor, ''),
		COALESCE(h.os_family, ''),
		COALESCE(h.os_name, ''),
		COALESCE(h.os_confidence, 0),
		COALESCE(h.os_details->>'device_class', ''),
		COALESCE(h.os_details->>'open_and_closed_tcp', ''),
		COALESCE(h.os_source, ''),
		COALESCE(h.device_type_source, ''),
		COALESCE(h.hostname, ''),
		COALESCE(h.mdns_name, ''),
		COALESCE(h.mdns_model, ''),
		COALESCE(h.custom_name, ''),
		COALESCE(sd.sys_descr, ''),
		COALESCE(sd.sys_object_id, ''),
		COALESCE(sd.sys_name, ''), ` + ubiquitiColumns + `
	FROM hosts h
	LEFT JOIN host_snmp_data sd ON sd.host_id = h.id ` + ubiquitiJoin + `
	WHERE h.id = $1`

// deviceTypePortsQuery returns ports whose latest observation is open or
// closed, with their port catalog category when the catalog knows the port
// and the service that identified it, if any. Open ports are signals, and so
// are closed ones: a port probed and found shut rules a device out (an Apple
// guess without lockdownd is a Mac). For hosts whose scan did not record
// os_details.open_and_closed_tcp, a stored closed TCP port is also the
// fallback evidence that nmap could fingerprint the OS reliably.
//
// The service is the latest scan's service name unless nmap left it empty
// or "unknown", else the banner enrichment's service unless that is only a
// port catalog guess (service_guessed). The scan's name is not always an
// identification either: without version detection, or when it fails, nmap
// names an open port after its own port table (7000/tcp is
// "afs3-fileserver"), and port_scans does not keep nmap's method that would
// tell the two apart (#1435).
const deviceTypePortsQuery = `
	SELECT cps.port, cps.protocol, cps.state, COALESCE(pd.category, ''),
	       COALESCE(
	           NULLIF(NULLIF(LOWER(BTRIM(cps.service_name)), 'unknown'), ''),
	           CASE WHEN NOT COALESCE(pb.service_guessed, false) THEN NULLIF(BTRIM(pb.service), '') END,
	           '')
	FROM ` + currentPortScans + ` cps
	LEFT JOIN port_definitions pd
		ON pd.port = cps.port AND pd.protocol = cps.protocol
	LEFT JOIN port_banners pb
		ON pb.host_id = cps.host_id AND pb.port = cps.port AND pb.protocol = cps.protocol
	WHERE cps.host_id = $1
	  AND cps.state IN ('open', 'closed')`

const deviceTypeBannersQuery = `
	SELECT concat_ws(' ', service, version, LEFT(raw_banner, $2))
	FROM port_banners
	WHERE host_id = $1
	  AND NOT (port = 10001 AND protocol = 'udp' AND COALESCE(service,'') = 'ubiquiti-discovery')`

// deviceTypeTitlesQuery returns the host's distinct HTTP page titles.
const deviceTypeTitlesQuery = `
	SELECT DISTINCT LEFT(BTRIM(http_title), $2)
	FROM port_banners
	WHERE host_id = $1 AND BTRIM(COALESCE(http_title, '')) <> ''
	ORDER BY 1`

// LoadDeviceTypeSignals gathers the classifier inputs stored for a host and
// returns them with the host's current device_type_source ("" when unset).
//
// mDNS service types are not collected yet (#1207), so that Signals field
// stays empty.
func (r *HostRepository) LoadDeviceTypeSignals(
	ctx context.Context, hostID uuid.UUID,
) (sig devicetype.Signals, currentSource string, err error) {
	var hostname, mdnsName, customName, sysName, portEvidence, osSource string
	var discovery ubiquitiObservation
	err = r.db.QueryRowContext(ctx, deviceTypeHostQuery, hostID).Scan(
		&sig.Vendor, &sig.OSFamily, &sig.OSName, &sig.OSAccuracy, &sig.OSDeviceClass, &portEvidence,
		&osSource, &currentSource,
		&hostname, &mdnsName, &sig.MDNSModel, &customName, &sig.SNMPSysDescr, &sig.SNMPSysObjectID, &sysName,
		&discovery.raw, &discovery.ip, &discovery.mac,
	)
	if err != nil {
		if stderrors.Is(err, sql.ErrNoRows) {
			return sig, "", errors.ErrNotFoundWithID("host", hostID.String())
		}
		return sig, "", sanitizeDBError("load device type signals", err)
	}
	sig.OSPortEvidence = osPortEvidenceFromDetails(portEvidence)
	if osSource == osSourceManual || osSource == osSourceConfirmed {
		// A user set or confirmed the OS: it is reliable, and nmap's accuracy
		// and device class may describe a different, later guess.
		sig.OSManual = true
		sig.OSAccuracy = 0
		sig.OSDeviceClass = ""
	}
	for _, n := range []string{hostname, mdnsName, customName, sysName} {
		if n != "" {
			sig.Hostnames = append(sig.Hostnames, n)
		}
	}

	if sig.OpenPorts, sig.ClosedPorts, err = r.loadPortsWithCategory(ctx, hostID); err != nil {
		return sig, "", err
	}
	sig.HasClosedPort = hasTCP(sig.ClosedPorts)
	if sig.Banners, err = r.loadTexts(ctx, "banners", deviceTypeBannersQuery, hostID, maxBannerChars); err != nil {
		return sig, "", err
	}
	// Project only the recognized platform into the existing banner rules.
	// A site-specific device name inside the JSON must not score as a service.
	if d := discovery.device(); d.APBridge() {
		sig.Banners = append(sig.Banners, "UniFi AP bridge")
	}
	if sig.HTTPTitles, err = r.loadTexts(ctx, "HTTP titles", deviceTypeTitlesQuery, hostID, maxTitleChars); err != nil {
		return sig, "", err
	}
	return sig, currentSource, nil
}

// osPortEvidenceFromDetails reads os_details.open_and_closed_tcp, which the
// scanner writes; hosts scanned before it existed have none.
func osPortEvidenceFromDetails(v string) devicetype.OSPortEvidence {
	switch v {
	case "true":
		return devicetype.OSPortsOpenAndClosed
	case "false":
		return devicetype.OSPortsMissing
	default:
		return devicetype.OSPortsNotRecorded
	}
}

// loadPortsWithCategory returns the host's ports whose latest state is open
// and those whose latest state is closed.
func (r *HostRepository) loadPortsWithCategory(
	ctx context.Context, hostID uuid.UUID,
) (open, closed []devicetype.Port, err error) {
	rows, err := r.db.QueryContext(ctx, deviceTypePortsQuery, hostID)
	if err != nil {
		return nil, nil, sanitizeDBError("load ports for device type", err)
	}
	defer closeRows(rows)

	for rows.Next() {
		var p devicetype.Port
		var state string
		if err := rows.Scan(&p.Number, &p.Protocol, &state, &p.Category, &p.Service); err != nil {
			return nil, nil, fmt.Errorf("scan port row: %w", err)
		}
		if state == PortStateOpen {
			open = append(open, p)
		} else {
			closed = append(closed, p) // the query returns only open and closed
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("iterate port rows: %w", err)
	}
	return open, closed, nil
}

// hasTCP reports whether ports holds a TCP port.
func hasTCP(ports []devicetype.Port) bool {
	for _, p := range ports {
		if p.Protocol == ProtocolTCP {
			return true
		}
	}
	return false
}

// loadTexts runs a one-column text query for the host, with maxChars as its
// second argument, and returns the non-empty values. what names the values
// in errors.
func (r *HostRepository) loadTexts(
	ctx context.Context, what, query string, hostID uuid.UUID, maxChars int,
) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, query, hostID, maxChars)
	if err != nil {
		return nil, sanitizeDBError("load "+what+" for device type", err)
	}
	defer closeRows(rows)

	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, fmt.Errorf("scan %s row: %w", what, err)
		}
		if s != "" {
			out = append(out, s)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate %s rows: %w", what, err)
	}
	return out, nil
}

func closeRows(rows *sql.Rows) {
	if err := rows.Close(); err != nil {
		slog.Warn("failed to close rows", "error", err)
	}
}

// RefreshDeviceType re-runs the device type classifier for a host and stores
// the result as an inferred type. A manual or confirmed type is never overwritten: the
// check happens both before classifying and in the UPDATE itself, so a user
// override saved while classification runs still wins.
func (r *HostRepository) RefreshDeviceType(ctx context.Context, hostID uuid.UUID) error {
	_, err := r.refreshDeviceType(ctx, hostID)
	return err
}

// ReclassifyDeviceType re-runs the classifier for one host now, as
// RefreshDeviceType does, but reports a host with a manual or confirmed
// type as a conflict instead of skipping it silently: the caller asked for this host.
func (r *HostRepository) ReclassifyDeviceType(ctx context.Context, hostID uuid.UUID) error {
	applied, err := r.refreshDeviceType(ctx, hostID)
	if err != nil {
		return err
	}
	if !applied {
		return errors.ErrConflictWithReason("host",
			"its device type is set manually or confirmed; switch it to automatic to reclassify")
	}
	return nil
}

// refreshDeviceType classifies a host and stores the inferred type. It
// reports false, without an error, when the host has a manual or
// confirmed type.
//
// Two refreshes of one host can run at once (a scan finishing while a user
// reclassifies). Neither locks the row: the last UPDATE wins. Both classify
// the signals stored at the time, so the result is at most one refresh
// stale, and the next scan or reclassification corrects it.
func (r *HostRepository) refreshDeviceType(ctx context.Context, hostID uuid.UUID) (bool, error) {
	sig, source, err := r.LoadDeviceTypeSignals(ctx, hostID)
	if err != nil {
		return false, err
	}
	if !devicetype.ShouldApply(source) {
		return false, nil
	}
	res := devicetype.Classify(sig)
	evidence, err := json.Marshal(res.Evidence)
	if err != nil {
		return false, fmt.Errorf("marshal device type evidence: %w", err)
	}
	updated, err := r.db.ExecContext(ctx, `
		UPDATE hosts
		SET device_type = $2,
		    device_type_source = 'inferred',
		    device_type_confidence = $3,
		    device_type_evidence = $4
		WHERE id = $1
		  AND (device_type_source IN ('manual', 'confirmed')) IS NOT TRUE`,
		hostID, string(res.Type), res.Confidence, JSONB(evidence))
	if err != nil {
		return false, sanitizeDBError("update inferred device type", err)
	}
	n, err := updated.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("update inferred device type: rows affected: %w", err)
	}
	// Zero rows: a manual type was saved while the host was classified.
	return n > 0, nil
}

// Device type override statements, shared by the single-host and bulk
// paths. Setting a type makes it manual; clearing hands the host back to
// the classifier.
const (
	setManualDeviceTypeSQL = `
		UPDATE hosts
		SET device_type = $2, device_type_source = 'manual', device_type_confidence = NULL,
		    device_type_evidence = $3
		WHERE id = ANY($1::uuid[])`
	// confirmDeviceTypeSQL confirms the inferred type if it is still the one
	// the user saw ($2), and keeps the evidence for it.
	confirmDeviceTypeSQL = `
		UPDATE hosts
		SET device_type_source = 'confirmed', device_type_confidence = NULL
		WHERE id = $1 AND device_type = $2 AND device_type <> 'unknown'
		  AND device_type_source IN ('inferred', 'confirmed')`
	clearDeviceTypeSQL = `
		UPDATE hosts
		SET device_type = NULL, device_type_source = NULL, device_type_confidence = NULL,
		    device_type_evidence = NULL
		WHERE id = ANY($1::uuid[])`
)

// SetManualDeviceType sets a user-chosen device type, or clears the
// override when t is nil. A non-empty reason is kept with a manual type as
// its only evidence entry (source manual_reason). Clearing hands the host
// back to the classifier, which re-infers a type straight away; if that
// fails the clear still stands (the host reads as unknown until the next
// scan or backfill), so the error is logged rather than returned. Returns
// the updated host.
func (r *HostRepository) SetManualDeviceType(
	ctx context.Context, hostID uuid.UUID, t *devicetype.Type, reason string,
) (*Host, error) {
	evidence, err := manualReasonEvidence(reason)
	if err != nil {
		return nil, err
	}
	n, err := r.setDeviceType(ctx, []uuid.UUID{hostID}, t, evidence)
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, errors.ErrNotFoundWithID("host", hostID.String())
	}
	return r.GetHost(ctx, hostID)
}

// ConfirmDeviceType marks a host's inferred device type as confirmed by a user.
// The classifier leaves it alone from then on; SetManualDeviceType with a nil
// type hands it back. Returns the updated host, or a conflict when the host has
// no inferred type or no longer the one the user saw.
func (r *HostRepository) ConfirmDeviceType(
	ctx context.Context, hostID uuid.UUID, seen devicetype.Type,
) (*Host, error) {
	res, err := r.db.ExecContext(ctx, confirmDeviceTypeSQL, hostID, string(seen))
	if err != nil {
		return nil, sanitizeDBError("confirm device type", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("confirm device type: rows affected: %w", err)
	}
	host, err := r.GetHost(ctx, hostID)
	if err != nil {
		return nil, err
	}
	if n > 0 {
		return host, nil
	}
	if host.DeviceType == nil || *host.DeviceType == string(devicetype.Unknown) ||
		host.DeviceTypeSource == nil || *host.DeviceTypeSource == string(devicetype.SourceManual) {
		return nil, errors.ErrConflictWithReason("host", "it has no inferred device type to confirm")
	}
	return nil, errors.ErrConflictWithReason("host",
		"its device type has changed; check the new one before confirming it")
}

// BulkSetDeviceType sets a manual device type on every listed host, or
// clears their overrides when t is nil and reclassifies each of them.
// A failed reclassification leaves that host unclassified (it reads as
// unknown until the next scan or backfill) and is logged, not returned.
// A non-empty reason is kept with a manual type, as in SetManualDeviceType.
// Returns how many of the hosts exist.
func (r *HostRepository) BulkSetDeviceType(
	ctx context.Context, ids []uuid.UUID, t *devicetype.Type, reason string,
) (int64, error) {
	evidence, err := manualReasonEvidence(reason)
	if err != nil {
		return 0, err
	}
	return r.setDeviceType(ctx, ids, t, evidence)
}

// manualReasonEvidence is the evidence JSON stored with a manual type: one
// manual_reason entry, or NULL without a reason.
func manualReasonEvidence(reason string) (JSONB, error) {
	if reason == "" {
		return nil, nil
	}
	b, err := json.Marshal([]devicetype.Evidence{{Source: devicetype.EvidenceManualReason, Detail: reason}})
	if err != nil {
		return nil, fmt.Errorf("marshal manual device type reason: %w", err)
	}
	return JSONB(b), nil
}

// setDeviceType is BulkSetDeviceType with the evidence a manual type keeps.
func (r *HostRepository) setDeviceType(
	ctx context.Context, ids []uuid.UUID, t *devicetype.Type, evidence JSONB,
) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	var (
		res sql.Result
		err error
	)
	if t != nil {
		res, err = r.db.ExecContext(ctx, setManualDeviceTypeSQL, pq.Array(ids), string(*t), evidence)
	} else {
		res, err = r.db.ExecContext(ctx, clearDeviceTypeSQL, pq.Array(ids))
	}
	if err != nil {
		return 0, sanitizeDBError("set manual device type", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("set manual device type: rows affected: %w", err)
	}
	if t == nil && n > 0 {
		for _, id := range ids {
			if err := r.RefreshDeviceType(ctx, id); err != nil && !errors.IsNotFound(err) {
				slog.Warn("device type re-inference after clearing override failed",
					"host_id", id, "error", err)
			}
		}
	}
	return n, nil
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

// ListReclassifiableHostIDs returns every host matching filters whose device
// type no user decided on (inferred or never classified), most recently seen
// first. filters takes the same fields as ListHosts; sorting and paging
// are ignored.
func (r *HostRepository) ListReclassifiableHostIDs(ctx context.Context, filters *HostFilters) ([]uuid.UUID, error) {
	return r.listHostIDs(ctx, filters, "(h.device_type_source IN ('manual', 'confirmed')) IS NOT TRUE", 0)
}

// ListHostIDs returns up to limit hosts matching filters (the ListHosts
// fields; sorting and paging are ignored), most recently seen first. Bulk
// actions use it to act on every host a list filter selects.
func (r *HostRepository) ListHostIDs(ctx context.Context, filters *HostFilters, limit int) ([]uuid.UUID, error) {
	return r.listHostIDs(ctx, filters, "", limit)
}

// listHostIDs selects the IDs of hosts matching filters and the extra
// condition (none when ""), at most limit of them (no limit when 0).
func (r *HostRepository) listHostIDs(
	ctx context.Context, filters *HostFilters, extra string, limit int,
) ([]uuid.UUID, error) {
	if filters == nil {
		filters = &HostFilters{}
	}
	whereClause, args, none, err := r.hostListWhere(ctx, filters)
	if err != nil {
		return nil, err
	}
	if none {
		return []uuid.UUID{}, nil
	}
	if extra != "" {
		whereClause = appendWhere(whereClause, extra)
	}
	// The join matches getHostCount, so expressions on port data still work.
	query := `SELECT h.id FROM hosts h
		LEFT JOIN port_scans ps ON h.id = ps.host_id
		` + whereClause + `
		GROUP BY h.id, h.last_seen
		ORDER BY h.last_seen DESC`
	if limit > 0 {
		args = append(args, limit)
		query += fmt.Sprintf(" LIMIT $%d", len(args))
	}
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, sanitizeDBError("list host ids", err)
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
