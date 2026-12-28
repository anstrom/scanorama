package db

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/identity"
)

// evidenceAt names the SQL expressions for one observed value: the endpoint it
// was read from, the MAC its host had then (NULL when unknown), and the time.
type evidenceAt struct {
	address, mac, observed, transport, port string
}

// originAt is the evidence whose origin (migration 102) is in column.
func originAt(column, transport, port string) evidenceAt {
	return evidenceAt{
		address: "(" + column + ").address", mac: "(" + column + ").mac",
		observed: "(" + column + ").observed_at", transport: transport, port: port,
	}
}

// eligible is the one rule for what may identify a host, for replies, banners,
// titles, headers and certificates alike. It holds for a value of the row in
// hosts that
//   - was observed after the window opens and not after it ends;
//   - comes from the address the host holds now, and from the same device: no MAC
//     conflict is pending and the MAC did not change (a floating address may);
//   - was read after the last time that address changed hands or was retired from
//     the host, even if the host or its MAC came back, and after the last time
//     its port was found closed there.
//
// A filtered port, a scan that missed the port and events at the host's other
// addresses change nothing. An unknown origin is never eligible. What is not
// eligible stays stored.
//
// Queries that use it take the host IDs as $1 and the evidenceWindow as $2 and $3.
func (e evidenceAt) eligible() string {
	return e.eligibleWithin("$2", "$3")
}

// eligibleWithin is eligible for a window given by two SQL expressions.
func (e evidenceAt) eligibleWithin(since, until string) string {
	return strings.NewReplacer(
		"@address", e.address, "@mac", e.mac, "@observed", e.observed,
		"@transport", e.transport, "@port", e.port, "@since", since, "@until", until,
	).Replace(`(@observed > @since AND @observed <= @until
	AND hosts.ip_address = @address AND NOT hosts.ip_vacated AND (` + noMACConflictSQL + `)
	AND (hosts.is_vip OR @mac IS NULL OR hosts.mac_address IS NULL OR @mac = hosts.mac_address)
	AND NOT EXISTS (SELECT 1 FROM address_device_changes changed
		WHERE changed.ip_address = @address AND changed.changed_at >= @observed)
	AND NOT EXISTS (SELECT 1 FROM identity_observations retired
		WHERE retired.host_id = hosts.id AND retired.address = @address
		AND retired.state = 'retired' AND retired.observed_at >= @observed)
	AND NOT EXISTS (SELECT 1 FROM identity_observations closed
		WHERE closed.host_id = hosts.id AND closed.address = @address AND closed.port = @port
		AND closed.transport = @transport AND closed.state = 'closed' AND closed.virtual_host = ''
		AND closed.observed_at >= @observed)
	AND NOT EXISTS (SELECT 1 FROM identity_port_closures closure
		WHERE closure.host_id = hosts.id AND closure.address = @address AND closure.port = @port
		AND closure.transport = @transport AND closure.observed_at >= @observed))`)
}

// evidenceWindow bounds what a read may use. Every query of one read, and every
// batch of one evaluation, shares it, so all hosts are judged at the same time.
type evidenceWindow struct{ since, until time.Time }

func newEvidenceWindow(at time.Time, policy identity.Policy) evidenceWindow {
	at = at.UTC().Truncate(time.Microsecond)
	return evidenceWindow{since: at.Add(-policy.ObservationWindow()), until: at}
}

// evidenceWindow uses the observation age the database is configured with.
func (db *DB) evidenceWindow(at time.Time) evidenceWindow {
	return newEvidenceWindow(at, NewIdentityRepository(db).Policy)
}

// beginSnapshot starts a read whose queries all see the same data.
func (db *DB) beginSnapshot(ctx context.Context) (*sql.Tx, error) {
	return db.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
}

// CurrentCertificate holds the names of a certificate that may identify a host.
type CurrentCertificate struct {
	Port      int
	SubjectCN string
	SANs      []string
	DNSNames  []string // the names above that resolve to the host's address
	Issuer    string
}

var currentCertificatesSQL = `
	SELECT cert.host_id, cert.port, COALESCE(cert.subject_cn, ''), COALESCE(cert.issuer, ''),
	       cert.sans, cert.dns_names, hosts.is_vip
	FROM certificates cert
	JOIN hosts ON hosts.id = cert.host_id
	WHERE cert.host_id = ANY($1::uuid[])
	  AND ` + originAt("cert.origin", "'tcp'", "cert.port").eligible() + `
	ORDER BY cert.host_id, cert.port`

// readCurrentCertificates calls emit for every eligible certificate of the
// hosts, by host and port.
func readCurrentCertificates(ctx context.Context, q rowsQueryer, ids []uuid.UUID, window evidenceWindow,
	emit func(host uuid.UUID, vip bool, cert *CurrentCertificate),
) error {
	rows, err := q.QueryContext(ctx, currentCertificatesSQL, pq.Array(ids), window.since, window.until)
	if err != nil {
		return sanitizeDBError("read current certificates", err)
	}
	defer closeRows(rows)
	for rows.Next() {
		var id uuid.UUID
		var vip bool
		cert := &CurrentCertificate{}
		if err := rows.Scan(&id, &cert.Port, &cert.SubjectCN, &cert.Issuer,
			pq.Array(&cert.SANs), pq.Array(&cert.DNSNames), &vip); err != nil {
			return fmt.Errorf("scan current certificate: %w", err)
		}
		emit(id, vip, cert)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate current certificates: %w", err)
	}
	return nil
}

// HostEvidence is the eligible evidence of one host.
type HostEvidence struct {
	HostSignals
	Certificates []*CurrentCertificate
	HTTPHeaders  []JSONB
}

var currentHeadersSQL = `
	SELECT pb.host_id, pb.http_response_headers
	FROM port_banners pb
	JOIN hosts ON hosts.id = pb.host_id
	WHERE pb.host_id = ANY($1::uuid[]) AND pb.http_response_headers IS NOT NULL
	  AND ` + originAt("pb.origin", "pb.protocol", "pb.port").eligible() + `
	ORDER BY pb.host_id, pb.port, pb.protocol`

// readCurrentHeaders adds the eligible HTTP response headers.
func readCurrentHeaders(ctx context.Context, q rowsQueryer, ids []uuid.UUID, window evidenceWindow,
	out map[uuid.UUID]*HostEvidence,
) error {
	rows, err := q.QueryContext(ctx, currentHeadersSQL, pq.Array(ids), window.since, window.until)
	if err != nil {
		return sanitizeDBError("read current HTTP headers", err)
	}
	defer closeRows(rows)
	for rows.Next() {
		var host uuid.UUID
		var headers JSONB
		if err := rows.Scan(&host, &headers); err != nil {
			return fmt.Errorf("scan current HTTP headers: %w", err)
		}
		if item := out[host]; item != nil {
			item.HTTPHeaders = append(item.HTTPHeaders, headers)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate current HTTP headers: %w", err)
	}
	return nil
}

// HostEvidence reads all evidence that may identify the hosts at the given time
// (see evidenceAt.eligible): the classifier inputs, certificates and headers. It
// takes six queries for any number of hosts, which all see the same data. A
// host that does not exist is left out.
func (r *HostRepository) HostEvidence(
	ctx context.Context, ids []uuid.UUID, at time.Time,
) (map[uuid.UUID]*HostEvidence, error) {
	out := make(map[uuid.UUID]*HostEvidence, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	window := r.db.evidenceWindow(at)
	tx, err := r.db.beginSnapshot(ctx)
	if err != nil {
		return nil, sanitizeDBError("begin host evidence read", err)
	}
	defer func() { _ = tx.Rollback() }()
	signals, err := readDeviceTypeSignals(ctx, tx, ids, window)
	if err != nil {
		return nil, err
	}
	for id, host := range signals {
		out[id] = &HostEvidence{HostSignals: *host}
	}
	err = readCurrentCertificates(ctx, tx, ids, window, func(id uuid.UUID, _ bool, cert *CurrentCertificate) {
		if item := out[id]; item != nil {
			item.Certificates = append(item.Certificates, cert)
		}
	})
	if err != nil {
		return nil, err
	}
	if err := readCurrentHeaders(ctx, tx, ids, window, out); err != nil {
		return nil, err
	}
	return out, nil
}

// currentBannersSQL reads one banner and one title per port. The banner grabber
// and nmap both read a port, and each eligible record counts as a whole: the
// grabber's banner goes first, since it names the service, and the title is the
// latest one read.
var currentBannersSQL = `
	SELECT pb.host_id,
	       CASE WHEN grab.current AND concat(pb.service, pb.version, pb.raw_banner) <> ''
	            THEN concat_ws(' ', pb.service, pb.version, LEFT(pb.raw_banner, $4))
	            WHEN script.current THEN LEFT(COALESCE(pb.script_banner, ''), $4) ELSE '' END,
	       COALESCE((SELECT LEFT(BTRIM(t.title), $5) FROM (VALUES
	            (grab.current, pb.http_title, (pb.origin).observed_at),
	            (script.current, pb.script_title, (pb.script_origin).observed_at)
	       ) t(current, title, observed_at) WHERE t.current AND BTRIM(t.title) <> ''
	       ORDER BY t.observed_at DESC LIMIT 1), '')
	FROM port_banners pb
	JOIN hosts ON hosts.id = pb.host_id
	CROSS JOIN LATERAL (SELECT ` + originAt("pb.origin", "pb.protocol", "pb.port").eligible() + ` AS current) grab
	CROSS JOIN LATERAL (
		SELECT ` + originAt("pb.script_origin", "pb.protocol", "pb.port").eligible() + ` AS current
	) script
	WHERE pb.host_id = ANY($1::uuid[])
	ORDER BY pb.host_id, pb.port, pb.protocol`

// readCurrentBanners adds the eligible banners and the distinct HTTP titles.
func readCurrentBanners(ctx context.Context, q rowsQueryer, ids []uuid.UUID, window evidenceWindow,
	out map[uuid.UUID]*HostSignals,
) error {
	rows, err := q.QueryContext(ctx, currentBannersSQL,
		pq.Array(ids), window.since, window.until, maxBannerChars, maxTitleChars)
	if err != nil {
		return sanitizeDBError("load banners for device type", err)
	}
	defer closeRows(rows)
	for rows.Next() {
		var host uuid.UUID
		var banner, title string
		if err := rows.Scan(&host, &banner, &title); err != nil {
			return fmt.Errorf("scan banner row: %w", err)
		}
		sig := out[host]
		if sig == nil {
			continue
		}
		if banner != "" {
			sig.Banners = append(sig.Banners, banner)
		}
		if title != "" && !slices.Contains(sig.HTTPTitles, title) {
			sig.HTTPTitles = append(sig.HTTPTitles, title)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate banner rows: %w", err)
	}
	return nil
}

// HostSignals are the classifier inputs of a host.
type HostSignals struct {
	devicetype.Signals
	Type   devicetype.Type // the current device_type, "" when unset
	Source string          // the current device_type_source, "" when unset
}
