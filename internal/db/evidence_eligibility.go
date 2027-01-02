package db

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
	"github.com/anstrom/scanorama/internal/identity"
)

// evidenceAt names the SQL expressions for one observed value: the endpoint it
// was read from, the period of that address (see address_periods in migration 102),
// the MAC its host had then (NULL when unknown), and the time.
//
// Leave transport and port empty only for evidence that never belongs to a port
// (reverse DNS, mDNS names, and OS/SMB detections). When heldPeriod is set, the
// caller has already joined address_periods on hosts.ip_address and current()
// reuses that period instead of repeating the lookup per row.
type evidenceAt struct {
	address, mac, observed, period, transport, port string
	heldPeriod                                      string
}

func (e evidenceAt) inPeriod(periodExpr string) evidenceAt {
	e.heldPeriod = periodExpr
	return e
}

// originAt is the evidence whose origin (migration 102) is in column.
func originAt(column, transport, port string) evidenceAt {
	return evidenceAt{
		address: "(" + column + ").address", mac: "(" + column + ").mac",
		observed: "(" + column + ").observed_at", period: "(" + column + ").period",
		transport: transport, port: port,
	}
}

// latestObservation is the evidence of the row latest of identity_observations.
func latestObservation(transport, port string) evidenceAt {
	return evidenceAt{
		address: "latest.address", mac: "latest.observed_mac",
		observed: "latest.observed_at", period: "latest.period",
		transport: transport, port: port,
	}
}

// eligible is the one rule for what may identify a host, for replies, banners,
// titles, headers and certificates alike. It holds for a value of the row in
// hosts that
//   - was observed after the window opens and not after it ends;
//   - comes from the address the host holds now, and from the same device: no MAC
//     conflict is pending and the MAC did not change (a floating address may);
//   - was read in the current period of that address, which ends when the address
//     changes hands or is retired, even if the host or its MAC comes back;
//   - was read after the last time its port was found closed in that period.
//
// A filtered port, a scan that missed the port and events at the host's other
// addresses change nothing. An unknown origin or period is never eligible. What is
// not eligible stays stored.
//
// Queries that use it take the host IDs as $1 and the evidenceWindow as $2 and $3.
func (e evidenceAt) eligible() string {
	return e.eligibleWithin("$2", "$3")
}

// eligibleWithin is eligible for a window given by two SQL expressions.
func (e evidenceAt) eligibleWithin(since, until string) string {
	return e.sql(`(@observed > ` + since + ` AND @observed <= ` + until + `
	AND hosts.ip_address = @address AND NOT hosts.ip_vacated AND (` + noMACConflictSQL + `)
	AND (hosts.is_vip OR @mac IS NULL OR hosts.mac_address IS NULL OR @mac = hosts.mac_address)
	AND ` + e.current() + `)`)
}

// eligibleForCurrentPort uses a current_ports row for ownership, MAC
// conflicts, periods and closures. The view's MAC is NULL for a VIP.
func (e evidenceAt) eligibleForCurrentPort(since, until, port string) string {
	return e.sql(`(@observed > ` + since + ` AND @observed <= ` + until + `
		AND ` + port + `.ip_address = @address AND (@mac <> ` + port + `.mac) IS NOT TRUE
		AND @period = ` + port + `.period AND (` + port + `.closed_at >= @observed) IS NOT TRUE)`)
}

// current is true for a value of the current period of its address whose port was
// not found closed in it since. A closure later than the evaluation also ends it: only
// a clock that runs ahead gives one, and then to withhold the value is the safe side.
// Host-scoped evidence with empty transport and port has no port to close.
func (e evidenceAt) current() string {
	periodCheck := `@period = (SELECT held.period FROM address_periods held WHERE held.ip_address = @address)`
	if e.heldPeriod != "" {
		periodCheck = `@period = ` + e.heldPeriod
	}
	if e.port == "" && e.transport == "" {
		return e.sql(periodCheck)
	}
	return e.sql(periodCheck + `
	AND NOT EXISTS (SELECT 1 FROM address_ports closed
		WHERE closed.ip_address = @address AND closed.port = @port AND closed.transport = @transport
		AND closed.period = @period AND closed.closed_at >= @observed)`)
}

func (e evidenceAt) sql(template string) string {
	return strings.NewReplacer(
		"@address", e.address, "@mac", e.mac, "@observed", e.observed, "@period", e.period,
		"@transport", e.transport, "@port", e.port,
	).Replace(template)
}

// evidenceWindow bounds what a read may use. Every query of one read, and every
// batch of one evaluation, shares it, so all hosts are judged at the same time.
type evidenceWindow struct{ since, until time.Time }

func (w evidenceWindow) contains(at time.Time) bool { return at.After(w.since) && !at.After(w.until) }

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

// The sources of an EvidenceEndpoint. A stored certificate does not tell which of
// the first two read it.
const (
	SourceBannerGrab  = "banner-grab"
	SourceNmapScript  = "nmap-script"
	SourceCertificate = "certificate"
	SourcePortScan    = "port-scan"
	SourceAdapter     = identity.AdapterSource // of a hint, not of a read
)

// EvidenceEndpoint says where, when and by what one eligible read was made. The
// virtual host is not known: ports are read by address, and none is stored.
type EvidenceEndpoint struct {
	Source     string
	Address    string
	Transport  string
	Port       int
	ObservedAt time.Time // when the read began
}

// CurrentCertificate holds the names of a certificate that may identify a host.
type CurrentCertificate struct {
	EvidenceEndpoint
	Fingerprint string
	NotAfter    *time.Time
	IPSANs      []string
	SubjectCN   string
	SANs        []string
	DNSNames    []string // the names above that resolved to the host's address in the window
	Issuer      string
}

func currentCertificateSource(since, until string) string {
	return `
	FROM certificates cert
	JOIN hosts ON hosts.id = cert.host_id
	JOIN address_periods held ON held.ip_address = hosts.ip_address
	WHERE ` + originAt("cert.origin", "'tcp'", "cert.port").inPeriod("held.period").eligibleWithin(since, until)
}

var currentCertificatesSQL = `
	SELECT cert.host_id, host((cert.origin).address), cert.port, (cert.origin).observed_at,
	       COALESCE(cert.subject_cn, ''), COALESCE(cert.issuer, ''),
	       cert.sans,
	       CASE WHEN cert.dns_checked_at > $2 AND cert.dns_checked_at <= $3 THEN cert.dns_names ELSE '{}' END,
	       hosts.is_vip, COALESCE(cert.fingerprint,''), cert.not_after, cert.ip_sans
	` + currentCertificateSource("$2", "$3") + `
	  AND cert.host_id = ANY($1::uuid[])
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
		cert := &CurrentCertificate{EvidenceEndpoint: EvidenceEndpoint{
			Source: SourceCertificate, Transport: ProtocolTCP,
		}}
		if err := rows.Scan(&id, &cert.Address, &cert.Port, &cert.ObservedAt, &cert.SubjectCN, &cert.Issuer,
			pq.Array(&cert.SANs), pq.Array(&cert.DNSNames), &vip,
			&cert.Fingerprint, &cert.NotAfter, pq.Array(&cert.IPSANs)); err != nil {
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
	Certificates        []*CurrentCertificate
	ScanServiceProducts map[probe.Endpoint]scanProbeProduct
}

// HostEvidence reads all evidence that may identify the hosts at the given time
// (see evidenceAt.eligible): the classifier inputs with the reads and replies they
// come from, certificates and reverse DNS. It takes six queries for any number of hosts,
// which all see the same data. A host that does not exist is left out.
func (r *HostRepository) HostEvidence(
	ctx context.Context, ids []uuid.UUID, at time.Time,
) (map[uuid.UUID]*HostEvidence, error) {
	if len(ids) == 0 {
		return make(map[uuid.UUID]*HostEvidence), nil
	}
	window := r.db.evidenceWindow(at)
	tx, err := r.db.beginSnapshot(ctx)
	if err != nil {
		return nil, sanitizeDBError("begin host evidence read", err)
	}
	defer func() { _ = tx.Rollback() }()
	return readHostEvidence(ctx, tx, ids, window)
}

func readHostEvidence(
	ctx context.Context, q rowsQueryer, ids []uuid.UUID, window evidenceWindow,
) (map[uuid.UUID]*HostEvidence, error) {
	certs := make(map[uuid.UUID][]*CurrentCertificate)
	signals, err := readDeviceTypeSignals(ctx, q, ids, window, certs)
	if err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]*HostEvidence, len(signals))
	for id, host := range signals {
		out[id] = &HostEvidence{HostSignals: *host, Certificates: certs[id]}
	}
	return out, nil
}

// ObservedName retains the time of the lookup, independent of later uses of the name.
type ObservedName struct {
	Name       string
	ObservedAt time.Time
}

// OSDetection is a scan's answer, even when the classifier uses a pinned OS.
type OSDetection struct {
	Name, Family, Class string
	ObservedAt          time.Time
	smb                 bool
}

// HostSignals are the classifier inputs of a host. Listeners, Reads and Replies
// are the eligible observations behind them, each with the endpoint it came from.
type HostSignals struct {
	role *devicetype.Result // final role when OS resolution was needed
	devicetype.Signals
	// Period is the current one of the host's address. All eligible evidence is of
	// this period.
	Period         int64
	Address        string
	MDNS           ObservedName
	ReverseNames   []ObservedName
	Detection      OSDetection
	fingerprint    OSDetection // eligible fingerprint when an SMB report takes precedence
	hasOSReport    bool        // includes direct reports without a fingerprint
	SNMPObservedAt time.Time
	Adapter        AdapterSighting
	Listeners      []Listener
	Reads          []PortRead
	Replies        []probe.Observation
	Type           devicetype.Type // the current device_type, "" when unset
	Source         string          // the current device_type_source, "" when unset

	// What is stored with Type.
	confidence sql.NullInt64
	evidence   JSONB
}

// Listener is a port that is open now and was found so in the window.
type Listener struct {
	EvidenceEndpoint
	Category string       // of the port in the port catalog, "" when unknown
	ClosedAt sql.NullTime // when the port was last found closed in this address period
}

// PortRead is what one eligible read of a port returned, together.
type PortRead struct {
	EvidenceEndpoint
	Service        string
	ServiceGuessed bool // Service is only the usual one of the port
	Version        string
	Banner         string
	HTTPTitle      string
	HTTPHeaders    JSONB
	HTTPRedirect   string // set only when the port's last response was a redirect

	// What the banner names, independent of any service inferred from the port.
	product, productVersion string
}

// currentReadsSQL has a row for each eligible record of a port. The banner grabber
// and nmap both read a port, and each record counts as a whole. Prefer the
// explicit SSH identification token or HTTP Server field to a fingerprint
// that may have kept just a number. Never parse the title or a TLS summary.
// OFFSET 0 evaluates the token once before the length check and release parsing.
var currentReadsSQL = `
	SELECT pb.host_id, r.source, host((r.origin).address), pb.protocol, pb.port, (r.origin).observed_at,
	       COALESCE(r.service, ''), COALESCE(r.guessed, false), COALESCE(r.version, ''),
	       COALESCE(LEFT(r.banner, $4), ''), COALESCE(LEFT(BTRIM(r.title), $5), ''), r.headers,
	       named.product, named.version,
	       CASE WHEN r.status BETWEEN 300 AND 399
	            THEN COALESCE(NULLIF(r.redirect, ''), r.headers->>'Location', '') ELSE '' END
	FROM port_banners pb
	JOIN hosts ON hosts.id = pb.host_id
	JOIN address_periods held ON held.ip_address = hosts.ip_address
	CROSS JOIN LATERAL (VALUES
	    ('` + SourceBannerGrab + `', pb.origin, pb.service, pb.service_guessed, pb.version,
	     pb.raw_banner, pb.http_title, pb.http_response_headers, pb.http_redirect, pb.http_status_code),
	    ('` + SourceNmapScript + `', pb.script_origin, NULL, false, NULL,
	     pb.script_banner, pb.script_title, NULL::jsonb, NULL, NULL)
	) r(source, origin, service, guessed, version, banner, title, headers, redirect, status)
	CROSS JOIN LATERAL (
		SELECT COALESCE(r.headers->>'Server',
			SUBSTRING(LEFT(r.banner, $4) FROM '^SSH-(?:2\.0|1\.99)-([^[:space:]]+)'),
			r.version) AS token
		OFFSET 0
	) field
	CROSS JOIN LATERAL (
		SELECT CASE WHEN NOT r.guessed AND length(field.token) <= $6 THEN field.token END AS version
	) b
	` + splitServiceProductSQL("b.version", "named") + `
	WHERE pb.host_id = ANY($1::uuid[])
	  AND ` + originAt("r.origin", "pb.protocol", "pb.port").inPeriod("held.period").eligible() + `
	ORDER BY pb.host_id, pb.port, pb.protocol, r.source`

// readCurrentReads adds the eligible reads of ports, and the banners and titles
// the classifier uses of them.
func readCurrentReads(ctx context.Context, q rowsQueryer, ids []uuid.UUID, window evidenceWindow,
	out map[uuid.UUID]*HostSignals,
) error {
	rows, err := q.QueryContext(ctx, currentReadsSQL,
		pq.Array(ids), window.since, window.until, maxBannerChars, maxTitleChars, portBannerVersionLimit)
	if err != nil {
		return sanitizeDBError("load banners for device type", err)
	}
	defer closeRows(rows)
	for rows.Next() {
		var host uuid.UUID
		var read PortRead
		if err := rows.Scan(&host, &read.Source, &read.Address, &read.Transport, &read.Port, &read.ObservedAt,
			&read.Service, &read.ServiceGuessed, &read.Version, &read.Banner, &read.HTTPTitle, &read.HTTPHeaders,
			&read.product, &read.productVersion, &read.HTTPRedirect,
		); err != nil {
			return fmt.Errorf("scan banner row: %w", err)
		}
		if sig := out[host]; sig != nil {
			sig.Reads = append(sig.Reads, read)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate banner rows: %w", err)
	}
	for _, sig := range out {
		sig.addReads()
	}
	return nil
}

// BannerCut is true when Banner may be only the start of the stored one.
func (r *PortRead) BannerCut() bool { return utf8.RuneCountInString(r.Banner) == maxBannerChars }

// TitleCut is BannerCut for HTTPTitle.
func (r *PortRead) TitleCut() bool { return utf8.RuneCountInString(r.HTTPTitle) == maxTitleChars }

// Text is what the classifier matches of a read.
func (r *PortRead) Text() string {
	parts := slices.DeleteFunc([]string{r.Service, r.Version, r.Banner}, func(s string) bool { return s == "" })
	return strings.Join(parts, " ")
}

func (r *PortRead) samePort(other *PortRead) bool {
	return r.Port == other.Port && r.Transport == other.Transport
}

// addReads takes one banner and one title per port from Reads, which has the
// reads of a port together and the banner grabber's first. Its banner goes first
// too, since it names the service. The title is the latest one read, which can be
// from the other read: the classifier scores banners and titles each on their own.
// What needs both from one answer must use Reads.
func (s *HostSignals) addReads() {
	for i := 0; i < len(s.Reads); {
		var banner, title string
		var titleAt time.Time
		first := &s.Reads[i]
		for ; i < len(s.Reads) && s.Reads[i].samePort(first); i++ {
			read := &s.Reads[i]
			banner = cmp.Or(banner, read.Text())
			if read.HTTPTitle != "" && (title == "" || read.ObservedAt.After(titleAt)) {
				title, titleAt = read.HTTPTitle, read.ObservedAt
			}
		}
		if banner != "" {
			s.Banners = append(s.Banners, banner)
		}
		if title != "" && !slices.Contains(s.HTTPTitles, title) {
			s.HTTPTitles = append(s.HTTPTitles, title)
		}
	}
}

// Reverse DNS evidence follows the address period and the time of the last
// positive lookup. All names from that answer share its lookup time.
const reverseNameObservationsJoin = `
	FROM hosts
	JOIN address_periods ownership ON ownership.ip_address = hosts.ip_address
	JOIN reverse_name_observations dns ON dns.ip_address = ownership.ip_address`

var eligibleReverseName = (evidenceAt{
	address: "dns.ip_address", mac: "NULL::macaddr", observed: "dns.observed_at",
	period: "dns.period",
}).inPeriod("ownership.period").eligible()

var reverseNamesSQL = `
	SELECT hosts.id, names.name, dns.observed_at` + reverseNameObservationsJoin + `
	CROSS JOIN LATERAL unnest(dns.names) AS names(name)
	WHERE hosts.id = ANY($1::uuid[]) AND ` + eligibleReverseName + `
	ORDER BY hosts.id, names.name`

var eligibleReverseNamesSQL = `SELECT dns.names` + reverseNameObservationsJoin + `
	WHERE hosts.id = $1 AND hosts.ip_address = $4 AND ` + eligibleReverseName

// EligibleReverseNames returns the current host's usable PTR answer for ip.
func (r *HostRepository) EligibleReverseNames(ctx context.Context, id uuid.UUID, ip IPAddr) ([]string, error) {
	window := r.db.evidenceWindow(time.Now())
	var names pq.StringArray
	err := r.db.QueryRowContext(ctx, eligibleReverseNamesSQL, id, window.since, window.until, ip.String()).Scan(&names)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, sanitizeDBError("read retained reverse names", err)
	}
	return names, nil
}

var unnamedHostsWithReverseNamesSQL = `SELECT hosts.id, hosts.ip_address, hosts.hostname, hosts.hostname_source` +
	reverseNameObservationsJoin + `
	WHERE hosts.id > $1 AND hosts.status = 'up' AND NULLIF(hosts.hostname, '') IS NULL
	  AND ` + eligibleReverseName + `
	ORDER BY hosts.id LIMIT $4`

// ListUnnamedHostsWithReverseNames returns a page of hosts ready for PTR enrichment.
func (r *HostRepository) ListUnnamedHostsWithReverseNames(
	ctx context.Context, after uuid.UUID, limit int,
) ([]*Host, error) {
	window := r.db.evidenceWindow(time.Now())
	hosts := make([]*Host, 0)
	err := r.db.SelectContext(ctx, &hosts, unnamedHostsWithReverseNamesSQL, after, window.since, window.until, limit)
	if err != nil {
		return nil, sanitizeDBError("list unnamed hosts with reverse names", err)
	}
	return hosts, nil
}

func readReverseNames(ctx context.Context, q rowsQueryer, ids []uuid.UUID, window evidenceWindow,
	out map[uuid.UUID]*HostSignals,
) error {
	rows, err := q.QueryContext(ctx, reverseNamesSQL, pq.Array(ids), window.since, window.until)
	if err != nil {
		return sanitizeDBError("read reverse names", err)
	}
	defer closeRows(rows)
	for rows.Next() {
		var id uuid.UUID
		var name ObservedName
		if err := rows.Scan(&id, &name.Name, &name.ObservedAt); err != nil {
			return sanitizeDBError("scan reverse name", err)
		}
		if h := out[id]; h != nil {
			h.ReverseNames = append(h.ReverseNames, name)
			h.HardwareReverseNames = append(h.HardwareReverseNames, name.Name)
			h.Hostnames = append(h.Hostnames, name.Name)
		}
	}
	return sanitizeDBError("iterate reverse names", rows.Err())
}

// AdapterSighting is one direct observation in the current address period.
// The vendor saved for display may have a different origin.
type AdapterSighting struct {
	MAC, Vendor string
	ObservedAt  time.Time
}
