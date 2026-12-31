package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/structured"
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

// A sighting follows the current address period and adapter. Callers
// additionally apply their observation window to adapter.observed_at.
const currentAdapterJoin = `
	LEFT JOIN address_periods held ON held.ip_address = hosts.ip_address
	LEFT JOIN adapter_sightings adapter ON adapter.host_id = hosts.id AND adapter.address = held.ip_address
		AND adapter.period = held.period AND adapter.mac = hosts.mac_address
		AND NOT hosts.ip_vacated AND NOT hosts.is_vip AND (` + noMACConflictSQL + `)`

// deviceTypeHostQuery loads each host's scalar signals and saved classification.
// SNMP data, the mDNS name and a detected OS count only while eligible. Only a
// typed hostname counts on its own. Reverse DNS evidence is loaded separately
// with the lookup time and address period from the observation.
//
// Each per-host lookup stays LATERAL so PostgreSQL always uses host_id indexes
// even before ANALYZE (when a set-based CTE's low row estimate can flip an
// outer LEFT JOIN into an O(N^2) nested loop). Reusing held.period avoids
// repeating address_periods scans on every row.
var deviceTypeHostQuery = `
	SELECT
		hosts.id,
		COALESCE(hosts.vendor, ''),
		COALESCE(` + currentFamilySQL + `, ''),
		COALESCE(` + currentNameSQL + `, ''),
		COALESCE(os.accuracy, 0),
		COALESCE(os.device_class, ''),
		COALESCE(os.open_and_closed_tcp, ''),
		COALESCE(hosts.os_source, ''),
		COALESCE(hosts.device_type, ''),
		COALESCE(hosts.device_type_source, ''),
		hosts.device_type_confidence,
		hosts.device_type_evidence,
		CASE WHEN hosts.hostname_source = 'manual' THEN COALESCE(hosts.hostname, '') ELSE '' END,
		COALESCE(mdns.name, ''),
		COALESCE(hosts.custom_name, ''),
		COALESCE(sd.sys_descr, ''),
		COALESCE(sd.sys_object_id, ''),
		COALESCE(sd.sys_name, ''),
		COALESCE(held.period, 0), host(hosts.ip_address),
		mdns.observed_at, (sd.origin).observed_at, os.observed_at,
		COALESCE(os.name, ''), COALESCE(os.family, ''), adapter.observed_at,
		COALESCE(adapter.mac::text, ''), COALESCE(adapter.vendor, ''),
		COALESCE((` + osCandidateCondition + `), false),
		CASE WHEN os.fingerprint IS NOT NULL THEN
			jsonb_build_object('at', os.checked_at, 'guess', os.fingerprint) END, hosts.kubernetes_role,
		COALESCE(hosts.mac_address::text, ''), hosts.is_vip, hosts.ip_vacated, COALESCE(hosts.hardware_override, ''),
		CASE WHEN hosts.hostname_source IN ('mdns', 'snmp', 'ptr') THEN '' ELSE COALESCE(hosts.hostname, '') END,
		COALESCE(os.smb, false)
	FROM hosts
	` + currentAdapterJoin + `
	LEFT JOIN LATERAL (
		SELECT sd.sys_descr, sd.sys_object_id, sd.sys_name, sd.origin
		FROM host_snmp_data sd
		WHERE sd.host_id = hosts.id
		  AND ` + originAt("sd.origin", "'udp'", "161").inPeriod("held.period").eligible() + `
	) sd ON true
	` + currentMDNSNameInPeriod("held.period") + `
	` + currentOSInPeriod("$2", "$3", "held.period") + `
	WHERE hosts.id = ANY($1::uuid[])`

// The classifier needs the cluster's names only. A pod that listens on a Cilium
// port instead doesn't change what the node is.
var classifiedListener = kubernetesService("cp", "cp.transport", "cp.port", "''")

// deviceTypePortsQuery returns the ports that are open or closed now
// (current_ports in migration 102) and were found so in the evidence window. The
// state itself has no age, but a port says as little about a host after the window
// as a banner does. They come with their port catalog category when the catalog knows the port
// and the service that identified it, if any. Open ports are signals, and so
// are closed ones: a port probed and found shut rules a device out (an Apple
// guess without lockdownd is a Mac). For hosts whose scan did not record
// os_details.open_and_closed_tcp, a stored closed TCP port is also the
// fallback evidence that nmap could fingerprint the OS reliably.
//
// The service is the latest scan's service name unless nmap left it empty
// or "unknown", else the banner enrichment's service unless that is only a
// port catalog guess (service_guessed) or its banner is no longer eligible. The scan's name is not always an
// identification either: without version detection, or when it fails, nmap
// names an open port after its own port table (7000/tcp is
// "afs3-fileserver"), and port_scans does not keep nmap's method that would
// tell the two apart (#1435).
//
// OFFSET 0 keeps the port lookup correlated with each selected address.
// Before ANALYZE, PostgreSQL can otherwise expect one matching port and
// compare every port with the entire host list.
var deviceTypePortsQuery = `
	WITH selected AS MATERIALIZED (
		SELECT id, ip_address, mac_address, is_vip, kubernetes_role, kubernetes_platform
		FROM hosts
		WHERE id = ANY($1::uuid[]) AND NOT ip_vacated AND (` + noMACConflictSQL + `)
	), current_ports AS (
		SELECT h.id AS host_id, h.ip_address, h.mac_address, h.is_vip,
		       h.kubernetes_role, h.kubernetes_platform, held.period,
		       p.port, p.transport, p.state, p.service, p.observed_at, p.closed_at
		FROM selected h
		JOIN address_periods held ON held.ip_address = h.ip_address
		JOIN LATERAL (
			SELECT port, transport, state, service, observed_at, closed_at
			FROM address_ports
			WHERE ip_address = h.ip_address AND period = held.period
			  AND state IN ('open', 'closed') AND observed_at > $2 AND observed_at <= $3
			OFFSET 0
		) p ON true
	)
	SELECT cp.host_id, cp.port, cp.transport, cp.state,
	       CASE WHEN ` + classifiedListener + ` IS NOT NULL
	            THEN 'container' ELSE COALESCE(pd.category, '') END,
	       COALESCE(
	           ` + classifiedListener + `,
	           NULLIF(NULLIF(LOWER(BTRIM(cp.service)), 'unknown'), ''),
	           CASE WHEN NOT COALESCE(pb.service_guessed, false) THEN NULLIF(BTRIM(pb.service), '') END,
	           ''),
	       host(cp.ip_address), cp.observed_at
	FROM current_ports cp
	LEFT JOIN port_definitions pd
		ON pd.port = cp.port AND pd.protocol = cp.transport
	LEFT JOIN port_banners pb
		ON pb.host_id = cp.host_id AND pb.port = cp.port AND pb.protocol = cp.transport
		AND ` + originAt("pb.origin", "pb.protocol", "pb.port").
	eligibleForJoinedPort("$2", "$3", "cp", "cp.period", "cp.closed_at") + `
	ORDER BY cp.host_id, cp.port, cp.transport`

// LoadDeviceTypeSignals gathers the classifier inputs stored for a host and
// returns them with the host's current device_type_source ("" when unset).
func (r *HostRepository) LoadDeviceTypeSignals(
	ctx context.Context, hostID uuid.UUID,
) (sig devicetype.Signals, currentSource string, err error) {
	signals, err := r.DeviceTypeSignals(ctx, []uuid.UUID{hostID}, time.Now())
	if err != nil {
		return sig, "", err
	}
	host := signals[hostID]
	if host == nil {
		return sig, "", errors.ErrNotFoundWithID("host", hostID.String())
	}
	return host.Signals, host.Source, nil
}

// DeviceTypeSignals gathers the classifier inputs of any number of hosts in
// batches. What was read from a host counts only when it is
// eligible at the given time (see evidenceAt.eligible). A host that does not
// exist is left out.
func (r *HostRepository) DeviceTypeSignals(
	ctx context.Context, ids []uuid.UUID, at time.Time,
) (map[uuid.UUID]*HostSignals, error) {
	if len(ids) == 0 {
		return map[uuid.UUID]*HostSignals{}, nil
	}
	window := r.db.evidenceWindow(at)
	tx, err := r.db.beginSnapshot(ctx)
	if err != nil {
		return nil, sanitizeDBError("begin device type signals read", err)
	}
	defer func() { _ = tx.Rollback() }()
	return r.db.classifierSignals(ctx, tx, ids, window)
}

// Only the classifier consumes this projection. The resolver reads evidence
// directly and checks guesses against independent evidence first.
// A rejected guess supplies no class or name to the next classification.
func (db *DB) classifierSignals(ctx context.Context, tx rowsQueryer, ids []uuid.UUID, window evidenceWindow,
) (map[uuid.UUID]*HostSignals, error) {
	evidence, err := readHostEvidence(ctx, tx, ids, window)
	if err != nil {
		return nil, err
	}
	signals := make(map[uuid.UUID]*HostSignals, len(evidence))
	var detected []uuid.UUID
	for id, s := range evidence {
		signals[id] = &s.HostSignals
		if s.hasOSReport {
			detected = append(detected, id)
		}
	}
	if len(detected) == 0 {
		return signals, nil
	}
	catalog, err := identity.DefaultCatalog()
	if err != nil {
		return nil, err
	}
	systems, err := db.resolveDetections(ctx, tx, catalog, detected, window, detectionOptions{
		evidence: evidence, classifying: true, includePins: true,
	})
	if err != nil {
		return nil, err
	}
	for id := range systems {
		systems[id].facts.OS.ApplyRoleEvidence(&signals[id].Signals)
		signals[id].role = systems[id].facts.Role
	}
	return signals, nil
}

// Keep the full certificates only for callers that need the underlying evidence.
func readDeviceTypeSignals(ctx context.Context, tx rowsQueryer, ids []uuid.UUID, window evidenceWindow,
	certs map[uuid.UUID][]*CurrentCertificate,
) (map[uuid.UUID]*HostSignals, error) {
	out, err := readHostSignals(ctx, tx, ids, window)
	if err != nil {
		return nil, err
	}
	if err := readPortSignals(ctx, tx, ids, window, out); err != nil {
		return nil, err
	}
	if err := readCurrentReads(ctx, tx, ids, window, out); err != nil {
		return nil, err
	}
	observations, err := currentPluginObservations(ctx, tx, ids, window)
	if err != nil {
		return nil, err
	}
	for id, batch := range observations {
		if sig := out[id]; sig != nil {
			sig.Replies = batch
			sig.addStructured(structuredReplies(batch))
		}
	}
	if err := readReverseNames(ctx, tx, ids, window, out); err != nil {
		return nil, err
	}
	err = readCurrentCertificates(ctx, tx, ids, window, func(id uuid.UUID, vip bool, cert *CurrentCertificate) {
		// A floating address can present another host's certificate.
		if sig := out[id]; sig != nil && !vip && cert.Issuer != "" {
			sig.CertIssuers = append(sig.CertIssuers, cert.Issuer)
		}
		if certs != nil {
			certs[id] = append(certs[id], cert)
		}
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *HostSignals) addStructured(replies []structured.Reply) {
	s.Structured = replies
	s.MDNSModel = CurrentMDNSModel(replies)
	for _, reply := range replies {
		if reply.Source == mdnsServiceSource {
			s.MDNSServices = append(s.MDNSServices, reply.Fields["type"])
		}
	}
}

// readHostSignals reads the signals stored on the hosts themselves.
func readHostSignals(ctx context.Context, q rowsQueryer, ids []uuid.UUID, window evidenceWindow,
) (map[uuid.UUID]*HostSignals, error) {
	rows, err := q.QueryContext(ctx, deviceTypeHostQuery, pq.Array(ids), window.since, window.until)
	if err != nil {
		return nil, sanitizeDBError("load device type signals", err)
	}
	defer closeRows(rows)
	out := make(map[uuid.UUID]*HostSignals, len(ids))
	for rows.Next() {
		var id uuid.UUID
		var hostname, customName, sysName, portEvidence, osSource string
		var newer []byte
		var mdnsAt, snmpAt, detectedAt, adapterSeen sql.NullTime
		sig := &HostSignals{}
		if err := rows.Scan(
			&id, &sig.Vendor, &sig.OSFamily, &sig.OSName, &sig.OSAccuracy, &sig.OSDeviceClass, &portEvidence,
			&osSource, &sig.Type, &sig.Source, &sig.confidence, &sig.evidence,
			&hostname, &sig.MDNS.Name, &customName, &sig.SNMPSysDescr, &sig.SNMPSysObjectID, &sysName,
			&sig.Period, &sig.Address, &mdnsAt, &snmpAt, &detectedAt, &sig.Detection.Name, &sig.Detection.Family,
			&adapterSeen, &sig.Adapter.MAC, &sig.Adapter.Vendor, &sig.hasOSReport, &newer, &sig.KubernetesRole,
			&sig.MAC, &sig.VIP, &sig.Vacated, &sig.HardwareOverride, &sig.HardwareHostname, &sig.Detection.smb,
		); err != nil {
			return nil, fmt.Errorf("scan device type signals: %w", err)
		}
		if window.contains(adapterSeen.Time) {
			sig.Adapter.ObservedAt = adapterSeen.Time
		} else {
			sig.Adapter = AdapterSighting{}
		}
		sig.MDNSName = sig.MDNS.Name
		sig.MDNS.ObservedAt, sig.SNMPObservedAt = mdnsAt.Time, snmpAt.Time
		sig.Detection.ObservedAt, sig.Detection.Class = detectedAt.Time, sig.OSDeviceClass
		sig.OSPortEvidence = osPortEvidenceFromDetails(portEvidence)
		sig.OSManual = osSource == osSourceManual || osSource == osSourceConfirmed
		if len(newer) > 0 {
			if err := sig.checkNewerFingerprint(newer); err != nil {
				return nil, err
			}
		}
		if sig.OSManual {
			// A user set or confirmed the OS: it is reliable, and nmap's accuracy
			// and device class may describe a different, later guess.
			sig.OSAccuracy = 0
			sig.OSDeviceClass = ""
		}
		for _, n := range []string{hostname, sig.MDNS.Name, customName, sysName} {
			if n != "" {
				sig.Hostnames = append(sig.Hostnames, n)
			}
		}
		out[id] = sig
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate device type signals: %w", err)
	}
	return out, nil
}

// When both sources reported, rules and the resolver must agree on whether
// the newer fingerprint supersedes the SMB reply.
func (s *HostSignals) checkNewerFingerprint(data []byte) error {
	var next struct {
		At    time.Time
		Guess identity.ObservedItem
	}
	if err := json.Unmarshal(data, &next); err != nil {
		return fmt.Errorf("read newer fingerprint: %w", err)
	}
	g := &next.Guess
	if g.ReplacesSMB(next.At, s.Detection.ObservedAt, s.Detection.Family) {
		s.Detection = OSDetection{Name: g.Name, Family: g.Family, Class: g.DeviceClass, ObservedAt: next.At}
		if !s.OSManual {
			s.OSName, s.OSFamily, s.OSDeviceClass = g.Name, g.Family, g.DeviceClass
			s.OSAccuracy, s.OSPortEvidence = g.Accuracy, g.PortEvidence()
		}
	}
	return nil
}

// osPortEvidenceFromDetails reads the open_and_closed_tcp of a detection. A scanner
// that does not tell it leaves it out.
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

// readPortSignals adds the ports whose latest state is open or closed.
func readPortSignals(ctx context.Context, q rowsQueryer, ids []uuid.UUID, window evidenceWindow,
	out map[uuid.UUID]*HostSignals,
) error {
	rows, err := q.QueryContext(ctx, deviceTypePortsQuery, pq.Array(ids), window.since, window.until)
	if err != nil {
		return sanitizeDBError("load ports for device type", err)
	}
	defer closeRows(rows)
	for rows.Next() {
		var id uuid.UUID
		var p devicetype.Port
		var state string
		found := EvidenceEndpoint{Source: SourcePortScan}
		if err := rows.Scan(&id, &p.Number, &p.Protocol, &state, &p.Category, &p.Service,
			&found.Address, &found.ObservedAt); err != nil {
			return fmt.Errorf("scan port row: %w", err)
		}
		sig := out[id]
		if sig == nil {
			continue
		}
		if state == PortStateOpen {
			sig.OpenPorts = append(sig.OpenPorts, p)
			found.Transport, found.Port = p.Protocol, p.Number
			sig.Listeners = append(sig.Listeners, Listener{EvidenceEndpoint: found, Category: p.Category})
			continue
		}
		sig.ClosedPorts = append(sig.ClosedPorts, p) // the query returns only open and closed
		sig.HasClosedPort = sig.HasClosedPort || p.Protocol == ProtocolTCP
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate port rows: %w", err)
	}
	return nil
}

func closeRows(rows *sql.Rows) {
	if err := rows.Close(); err != nil {
		slog.Warn("failed to close rows", "error", err)
	}
}

// RefreshDeviceType re-runs the device type classifier for a host and stores
// the result as an inferred type, if it differs. A manual or confirmed type is never
// overwritten, also when a user saves it while classification runs.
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

// refreshDeviceType classifies a host and stores the inferred type (see
// refreshDeviceTypes). It reports false, without an error, when the host has a
// manual or confirmed type.
func (r *HostRepository) refreshDeviceType(ctx context.Context, hostID uuid.UUID) (bool, error) {
	done, err := r.refreshDeviceTypes(ctx, []uuid.UUID{hostID}, time.Now, lockForDeviceTypeSQL)
	if err != nil {
		return false, err
	}
	if len(done.found) == 0 {
		return false, errors.ErrNotFoundWithID("host", hostID.String())
	}
	return done.inferred > 0, nil
}

// Device type override statements, shared by the single-host and bulk
// paths. Setting a type makes it manual; clearing hands the host back to
// the classifier.
const (
	setManualDeviceTypeSQL = `
		UPDATE hosts
		SET device_type = $2, device_type_source = 'manual', device_type_confidence = NULL,
		    device_type_evidence = $3
		WHERE id IN (` + orderedHostIDsForUpdateSQL + `)`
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
		WHERE id IN (` + orderedHostIDsForUpdateSQL + `)`
)

// SetManualDeviceType sets a user-chosen device type, or clears the
// override when t is nil. A non-empty reason is kept with a manual type as
// its only evidence entry (source manual_reason). Clearing hands the host
// back to the classifier, which re-infers a type straight away; if that
// fails the clear still stands (the host reads as unknown until the next
// refresh), so the error is logged rather than returned. Returns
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
	return r.hostAfterEdit(ctx, hostID)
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
	host, err := r.hostAfterEdit(ctx, hostID)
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
// unknown until the next refresh) and is logged, not returned.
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
	if filters.Expr.needsKnowledgeScore() {
		read, release, err := r.db.knowledgeInventory(ctx)
		if err != nil {
			return nil, err
		}
		defer release()
		ctx = read
	}

	return r.queryHostIDs(ctx, filters, extra, limit)
}

func (r *HostRepository) queryHostIDs(
	ctx context.Context, filters *HostFilters, extra string, limit int,
) ([]uuid.UUID, error) {
	index, err := r.db.devicesFor(ctx)
	if err != nil {
		return nil, err
	}
	whereClause, args, none, err := r.hostListWhere(ctx, filters)
	if err != nil {
		return nil, err
	}
	if none {
		return []uuid.UUID{}, nil
	}
	params := &sqlArgs{values: args}
	if len(index) > 0 && !filters.AddressesOnly {
		d, err := index.bind(params)
		if err != nil {
			return nil, err
		}
		whereClause = "WHERE " + d.id("h.id") + " IN (SELECT h.id FROM hosts h " + d.selectRows(whereClause) + ")"
	}
	whereClause, err = r.db.bindScore(ctx, whereClause, params, !filters.AddressesOnly)
	if err != nil {
		return nil, err
	}
	args = params.values
	if extra != "" {
		whereClause = appendWhere(whereClause, extra)
	}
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
