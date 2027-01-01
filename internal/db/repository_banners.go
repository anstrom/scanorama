// Package db provides typed repositories for banner and certificate records.
package db

import (
	"context"
	"database/sql"
	stderrors "errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

// BannerRepository handles port banner and TLS certificate operations.
type BannerRepository struct {
	db *DB
}

// NewBannerRepository creates a new BannerRepository.
func NewBannerRepository(db *DB) *BannerRepository {
	return &BannerRepository{db: db}
}

// serviceNameHTTPS is the service the banner grabber stores for a TLS port.
const serviceNameHTTPS = "https"

// bannerText normalizes network bytes for PostgreSQL text columns after the
// original bytes have been matched by the service fingerprinter.
func bannerText(value *string) *string {
	if value == nil {
		return nil
	}
	clean := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\t' && r != '\r' && r != '\n' {
			return -1
		}
		return r
	}, *value)
	if clean == "" {
		return nil
	}
	return &clean
}

// Keep a visible replacement when stripping a control character would turn
// untrusted text into a different SSH greeting that could match a catalog rule.
func grabBannerText(raw *string) *string {
	clean := bannerText(raw)
	if clean == nil || *clean == *raw || !strings.HasPrefix(*clean, "SSH-") {
		return clean
	}
	return new(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return unicode.ReplacementChar
		}
		return r
	}, *raw))
}

// bannerTexts is bannerText for a list. It leaves out values with no text
// left, and keeps a nil list nil.
func bannerTexts(values []string) []string {
	if values == nil {
		return nil
	}
	clean := make([]string, 0, len(values))
	for i := range values {
		if text := bannerText(&values[i]); text != nil {
			clean = append(clean, *text)
		}
	}
	return clean
}

const portBannerVersionLimit = 100 // varchar(100) in port_banners

// bannerVersion keeps a version within the column's character limit without
// cutting a multibyte rune. The raw banner and HTTP headers keep their text.
func bannerVersion(value *string) *string {
	clean := bannerText(value)
	if clean == nil {
		return nil
	}
	characters := 0
	for offset := range *clean {
		if characters == portBannerVersionLimit {
			short := (*clean)[:offset]
			return &short
		}
		characters++
	}
	return clean
}

// upsertGrabSQL replaces the banner grabber's record of a port with a later one,
// as a whole. A port whose service is only named after its number has no banner;
// that says less than a stored banner that still counts ($19 is the start of the
// observation window), so it does not replace one. The SSH key identifies the
// host for merge suggestions, and only an SSH grab ($20) reads it. nmap's record
// is separate, see UpsertNSEPortData.
var upsertGrabSQL = withEvidence + `
	INSERT INTO port_banners
		(id, host_id, port, protocol, raw_banner, service, service_guessed, version,
		 http_status_code, http_redirect, http_response_headers, http_title,
		 ssh_key_fingerprint, scanned_at, origin)
	SELECT $6, held.id, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, held.origin FROM held
	ON CONFLICT (host_id, port, protocol) DO UPDATE SET
		raw_banner            = EXCLUDED.raw_banner,
		service               = EXCLUDED.service,
		service_guessed       = EXCLUDED.service_guessed,
		version               = EXCLUDED.version,
		http_status_code      = EXCLUDED.http_status_code,
		http_redirect         = EXCLUDED.http_redirect,
		http_response_headers = EXCLUDED.http_response_headers,
		http_title            = EXCLUDED.http_title,
		ssh_key_fingerprint   = CASE WHEN $20::boolean
			THEN EXCLUDED.ssh_key_fingerprint ELSE port_banners.ssh_key_fingerprint END,
		scanned_at            = EXCLUDED.scanned_at,
		origin                = EXCLUDED.origin
	WHERE ` + notOlder("port_banners", "origin") + `
	  AND (EXCLUDED.raw_banner IS NOT NULL OR port_banners.raw_banner IS NULL
	       OR NOT EXISTS (SELECT 1 FROM hosts WHERE hosts.id = port_banners.host_id AND ` +
	originAt("port_banners.origin", "port_banners.protocol", "port_banners.port").
		eligibleWithin("$19", "'infinity'") + `))`

func (r *BannerRepository) upsertGrab(
	ctx context.Context, ex queryExecer, ip string, b *PortBanner, readsSSHKey bool,
) (bool, error) {
	if b.ID == uuid.Nil {
		b.ID = uuid.New()
	}
	b.ScannedAt = time.Now().UTC()
	result, err := ex.ExecContext(ctx, upsertGrabSQL, evidenceArgs(b.HostID, ip, b.Read, b.ScannedAt,
		b.ID, b.Port, b.Protocol, grabBannerText(b.RawBanner), b.Service, b.ServiceGuessed, bannerVersion(b.Version),
		b.HTTPStatusCode, bannerText(b.HTTPRedirect), b.HTTPResponseHeaders, b.HTTPTitle,
		b.SSHKeyFingerprint, b.ScannedAt, r.db.evidenceWindow(b.ScannedAt).since, readsSSHKey)...)
	return evidenceWritten(ctx, ex, result, err, "upsert port banner", b.HostID, ip, b.Read)
}

// UpsertPortBanner stores what a grab of a port returned. It is one record: all
// of it replaces the previous grab, including what this one did not find. A
// record that was read later stays, which counts as written.
//
// Like every write below that takes ip, the address that was probed, it returns
// false, and writes nothing, when the answer may not be the host's: it left ip,
// another device was there since b.Read began, or a MAC conflict is pending.
func (r *BannerRepository) UpsertPortBanner(ctx context.Context, ip string, b *PortBanner) (bool, error) {
	return r.upsertGrab(ctx, r.db, ip, b, false)
}

// UpsertSSHPortData is UpsertPortBanner for an SSH handshake, which also reads
// the host key.
func (r *BannerRepository) UpsertSSHPortData(ctx context.Context, ip string, b *PortBanner) (bool, error) {
	return r.upsertGrab(ctx, r.db, ip, b, true)
}

// upsertScriptsSQL replaces nmap's banner and title with a later pair.
var (
	scriptsReplaced = `(EXCLUDED.script_banner IS NOT NULL OR EXCLUDED.script_title IS NOT NULL)
				AND ` + notOlder("port_banners", "script_origin")
	upsertScriptsSQL = withEvidence + `
		INSERT INTO port_banners
			(id, host_id, port, protocol, script_banner, script_title, script_origin, ssh_key_fingerprint, scanned_at)
		SELECT $6, held.id, $7, $8, $9::text, $10::text,
			CASE WHEN $9::text IS NOT NULL OR $10::text IS NOT NULL THEN held.origin END, $11, $12
		FROM held
		ON CONFLICT (host_id, port, protocol) DO UPDATE SET
			script_banner = CASE WHEN ` + scriptsReplaced + `
				THEN EXCLUDED.script_banner ELSE port_banners.script_banner END,
			script_title = CASE WHEN ` + scriptsReplaced + `
				THEN EXCLUDED.script_title ELSE port_banners.script_title END,
			script_origin = CASE WHEN ` + scriptsReplaced + `
				THEN EXCLUDED.script_origin ELSE port_banners.script_origin END,
			ssh_key_fingerprint = CASE
				WHEN EXCLUDED.ssh_key_fingerprint IS NULL THEN port_banners.ssh_key_fingerprint
				WHEN (port_banners.origin).observed_at > $5::timestamptz
					THEN COALESCE(port_banners.ssh_key_fingerprint, EXCLUDED.ssh_key_fingerprint)
				ELSE EXCLUDED.ssh_key_fingerprint END,
			scanned_at = EXCLUDED.scanned_at`
)

// UpsertNSEPortData stores what nmap's scripts read from a port: RawBanner,
// HTTPTitle and SSHKeyFingerprint of b. The banner and title are one record,
// next to the banner grabber's, so that each source renews its own. A record
// that was read later stays, and so does one when b has neither value.
func (r *BannerRepository) UpsertNSEPortData(ctx context.Context, ip string, b *PortBanner) (bool, error) {
	if b.ID == uuid.Nil {
		b.ID = uuid.New()
	}
	b.ScannedAt = time.Now().UTC()
	result, err := r.db.ExecContext(ctx, upsertScriptsSQL, evidenceArgs(b.HostID, ip, b.Read, b.ScannedAt,
		b.ID, b.Port, b.Protocol, grabBannerText(b.RawBanner), bannerText(b.HTTPTitle), b.SSHKeyFingerprint,
		b.ScannedAt)...)
	return anyRows(result, err, "upsert nse port data")
}

// ListPortBanners returns all port banner records for a host, whether or not they
// still count as evidence. Where the banner grabber got no banner or title, they
// have nmap's.
func (r *BannerRepository) ListPortBanners(ctx context.Context, hostID uuid.UUID) ([]*PortBanner, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, host_id, port, protocol, COALESCE(raw_banner, script_banner), service, version,
		       COALESCE(http_title, script_title), ssh_key_fingerprint,
		       http_status_code, http_redirect, http_response_headers,
		       scanned_at
		FROM port_banners
		WHERE host_id = $1
		ORDER BY port ASC`,
		hostID)
	if err != nil {
		return nil, sanitizeDBError("list port banners", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			slog.Warn("error closing banner rows", "error", err)
		}
	}()

	banners := make([]*PortBanner, 0)
	for rows.Next() {
		b := &PortBanner{}
		if err := rows.Scan(
			&b.ID, &b.HostID, &b.Port, &b.Protocol,
			&b.RawBanner, &b.Service, &b.Version,
			&b.HTTPTitle, &b.SSHKeyFingerprint,
			&b.HTTPStatusCode, &b.HTTPRedirect, &b.HTTPResponseHeaders,
			&b.ScannedAt,
		); err != nil {
			return nil, fmt.Errorf("failed to scan banner row: %w", err)
		}
		banners = append(banners, b)
	}
	return banners, rows.Err()
}

// sameCertificate is true in upsertCertificateSQL's conflict update when both
// records are of one certificate. Equal names do not prove that.
const sameCertificate = `(certificates.fingerprint = EXCLUDED.fingerprint) IS TRUE`

// certField keeps a field that a read of the same certificate did not return.
func certField(name string) string {
	return name + " = CASE WHEN " + sameCertificate + " THEN COALESCE(EXCLUDED." + name + ", certificates." + name +
		") ELSE EXCLUDED." + name + " END"
}

const (
	// newCertSANs are the SANs after the conflict update. nmap's ssl-cert script
	// often parses only some of them, or none.
	newCertSANs = `CASE WHEN ` + sameCertificate + `
				AND cardinality(certificates.sans) > COALESCE(cardinality(EXCLUDED.sans), 0)
			THEN certificates.sans ELSE EXCLUDED.sans END`

	// certNamesKept is true when the DNS lookup of the stored names still holds:
	// the names after the update are the same, and so are the address and its period.
	certNamesKept = `((CASE WHEN ` + sameCertificate + ` THEN COALESCE(EXCLUDED.subject_cn, certificates.subject_cn)
				ELSE EXCLUDED.subject_cn END) IS NOT DISTINCT FROM certificates.subject_cn
			AND COALESCE(` + newCertSANs + `, '{}') @> COALESCE(certificates.sans, '{}')
			AND COALESCE(` + newCertSANs + `, '{}') <@ COALESCE(certificates.sans, '{}')
			AND ((certificates.origin).address, (certificates.origin).period)
				IS NOT DISTINCT FROM ((EXCLUDED.origin).address, (EXCLUDED.origin).period))`
)

var upsertCertificateSQL = withEvidence + `
	INSERT INTO certificates
		(id, host_id, port, subject_cn, sans, issuer, not_before, not_after, key_type, fingerprint,
		 tls_version, cipher_suite, raw_banner, scanned_at, origin, ip_sans, authority_key_id,
		 subject_organizations, subject_units)
	SELECT $6, held.id, $7, $8, $9, $10, $11, $12, $13, NULLIF($14, ''), $15, $16, $17, $18, held.origin,
		NULLIF($19::inet[], '{}'), NULLIF($20, ''), NULLIF($21::text[], '{}'), NULLIF($22::text[], '{}') FROM held
	ON CONFLICT (host_id, port) DO UPDATE SET
		` + certField("subject_cn") + `,
		` + certField("subject_organizations") + `,
		` + certField("subject_units") + `,
		sans = ` + newCertSANs + `,
		` + certField("ip_sans") + `,
		` + certField("authority_key_id") + `,
		` + certField("issuer") + `,
		` + certField("not_before") + `,
		` + certField("not_after") + `,
		` + certField("key_type") + `,
		fingerprint    = EXCLUDED.fingerprint,
		tls_version    = EXCLUDED.tls_version,
		cipher_suite   = EXCLUDED.cipher_suite,
		raw_banner     = EXCLUDED.raw_banner,
		scanned_at     = EXCLUDED.scanned_at,
		origin         = EXCLUDED.origin,
		dns_names      = CASE WHEN ` + certNamesKept + ` THEN certificates.dns_names ELSE '{}' END,
		dns_checked_at = CASE WHEN ` + certNamesKept + ` THEN certificates.dns_checked_at END
	WHERE ` + notOlder("certificates", "origin")

// UpsertCertificate stores the certificate a TLS port presented. It replaces the
// stored one as a whole. Only a read of the very same certificate, by fingerprint,
// keeps the certificate's fields it did not return itself. A certificate whose
// names, address or period change loses its DNS lookup result. The text comes from the
// network, so it is stored without NUL and other control characters, and with
// invalid UTF-8 replaced. A certificate that was read later stays, which counts as written.
func (r *BannerRepository) UpsertCertificate(ctx context.Context, ip string, c *Certificate) (bool, error) {
	if c.ID == uuid.Nil {
		c.ID = uuid.New()
	}
	c.ScannedAt = time.Now().UTC()
	addresses := make([]string, 0, len(c.IPSANs))
	for _, ip := range c.IPSANs {
		addresses = append(addresses, ip.String())
	}
	result, err := r.db.ExecContext(ctx, upsertCertificateSQL, evidenceArgs(c.HostID, ip, c.Read, c.ScannedAt,
		c.ID, c.Port, bannerText(c.SubjectCN), pq.Array(bannerTexts(c.SANs)), bannerText(c.Issuer),
		c.NotBefore, c.NotAfter, bannerText(c.KeyType), c.Fingerprint, bannerText(c.TLSVersion),
		bannerText(c.CipherSuite), bannerText(c.RawBanner), c.ScannedAt, pq.Array(addresses), c.AuthorityKeyID,
		pq.Array(bannerTexts(c.SubjectOrganizations)), pq.Array(bannerTexts(c.SubjectUnits)))...)
	return evidenceWritten(ctx, r.db, result, err, "upsert certificate", c.HostID, ip, c.Read)
}

// scanCertRows iterates cert query rows and returns the Certificate slice.
func scanCertRows(rows *sql.Rows) ([]*Certificate, error) {
	certs := make([]*Certificate, 0)
	for rows.Next() {
		c := &Certificate{}
		var sans, dnsNames any
		if err := rows.Scan(
			&c.ID, &c.HostID, &c.Port, &c.SubjectCN, &sans, &c.Issuer,
			&c.NotBefore, &c.NotAfter, &c.KeyType, &c.TLSVersion,
			&c.CipherSuite, &c.RawBanner, &c.ScannedAt, &dnsNames, &c.DNSCheckedAt,
			pq.Array(&c.SubjectOrganizations), pq.Array(&c.SubjectUnits),
		); err != nil {
			return nil, fmt.Errorf("failed to scan cert row: %w", err)
		}
		c.SANs = parsePostgreSQLArray(sans)
		c.DNSNames = parsePostgreSQLArray(dnsNames)
		certs = append(certs, c)
	}
	return certs, rows.Err()
}

// ListCertificates returns all TLS certificate records for a host.
func (r *BannerRepository) ListCertificates(ctx context.Context, hostID uuid.UUID) ([]*Certificate, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, host_id, port, subject_cn, sans, issuer, not_before, not_after,
		       key_type, tls_version, cipher_suite, raw_banner, scanned_at,
		       dns_names, dns_checked_at, subject_organizations, subject_units
		FROM certificates
		WHERE host_id = $1
		ORDER BY port ASC`,
		hostID)
	if err != nil {
		return nil, sanitizeDBError("list certificates", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			slog.Warn("error closing cert rows", "error", err)
		}
	}()
	return scanCertRows(rows)
}

// SetCertificateDNSNames records the result of looking up the names of c,
// as ListCertificates returned it: the ones that resolve to the host's
// address ip, possibly none. The row is left alone when its CN or SANs have
// changed since, since the result belongs to the old names, and when the host no
// longer holds ip (see enrichment_host); updated is false then.
func (r *BannerRepository) SetCertificateDNSNames(
	ctx context.Context, ip string, c *Certificate, names []string,
) (updated bool, err error) {
	if names == nil {
		names = []string{}
	}
	sans := c.SANs
	if sans == nil {
		sans = []string{}
	}
	result, err := r.db.ExecContext(ctx, withHeldHost("$1", "$6")+`
		UPDATE certificates
		SET dns_names = $3, dns_checked_at = NOW()
		FROM held
		WHERE host_id = held.id AND port = $2
		  AND subject_cn IS NOT DISTINCT FROM $4
		  AND COALESCE(sans, '{}') @> $5::text[] AND COALESCE(sans, '{}') <@ $5::text[]`,
		c.HostID, c.Port, pq.Array(names), c.SubjectCN, pq.Array(sans), ip)
	return anyRows(result, err, "set certificate dns names")
}

// TLSDataStored reports what is stored for a TCP port from TLS: a certificate,
// and a banner whose service was identified, not guessed, as https.
func (r *BannerRepository) TLSDataStored(
	ctx context.Context, hostID uuid.UUID, port int,
) (certificate, httpsBanner bool, err error) {
	err = r.db.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM certificates WHERE host_id = $1 AND port = $2),
		       EXISTS (SELECT 1 FROM port_banners
		               WHERE host_id = $1 AND port = $2 AND protocol = $3
		                 AND service = $4 AND NOT service_guessed)`,
		hostID, port, ProtocolTCP, serviceNameHTTPS,
	).Scan(&certificate, &httpsBanner)
	if err != nil {
		return false, false, sanitizeDBError("tls data stored", err)
	}
	return certificate, httpsBanner, nil
}

// TLSReplacement is the outcome of replacing a port's TLS data.
type TLSReplacement int

const (
	// TLSReplaced: the certificate is gone and the new banner is stored.
	TLSReplaced TLSReplacement = iota
	// TLSDataNewer: a certificate was read after the grab began, so TLS was
	// seen since. Nothing changed.
	TLSDataNewer
	// TLSHostMoved: the host left the address, or another device may have
	// answered there. Nothing changed.
	TLSHostMoved
)

// ReplaceTLSWithHTTP removes the certificate stored for b's host and port and
// stores b, the banner of a port found to serve plain HTTP instead of TLS. ip is
// the address that was probed, and grabStarted when the probe of the port began.
// See replaceTLSData.
func (r *BannerRepository) ReplaceTLSWithHTTP(
	ctx context.Context, ip string, grabStarted time.Time, b *PortBanner,
) (TLSReplacement, error) {
	return r.replaceTLSData(ctx, ip, grabStarted, b, false)
}

// ReplaceTLSWithSSH is ReplaceTLSWithHTTP for a port found to serve SSH.
func (r *BannerRepository) ReplaceTLSWithSSH(
	ctx context.Context, ip string, grabStarted time.Time, b *PortBanner,
) (TLSReplacement, error) {
	return r.replaceTLSData(ctx, ip, grabStarted, b, true)
}

// replaceTLSData removes a port's certificate and stores its new banner in one
// transaction, so neither happens without the other. Nothing changes when the
// answer may not be the host's, or a certificate was read since grabStarted.
//
// Only the certificate tells whether TLS was seen since. Every TLS grab writes
// it before the https banner.
func (r *BannerRepository) replaceTLSData(
	ctx context.Context, ip string, grabStarted time.Time, b *PortBanner, readsSSHKey bool,
) (TLSReplacement, error) {
	tx, err := r.db.BeginTx(ctx)
	if err != nil {
		return 0, sanitizeDBError("begin tls data replacement", err)
	}
	defer rollbackTx(tx)

	// The lock keeps the host at this address until the commit.
	if _, _, held, err := lockEvidenceOwner(ctx, tx, b.HostID, ip, b.Read); err != nil || !held {
		return TLSHostMoved, err
	}

	// Stored times have microseconds.
	grabStarted = grabStarted.UTC().Truncate(time.Microsecond)
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM certificates WHERE host_id = $1 AND port = $2
		 AND (`+endedPeriod("origin", "$4::inet", "address_period($4::inet)")+`
		OR COALESCE((origin).observed_at, scanned_at) < $3)`,
		b.HostID, b.Port, grabStarted, ip); err != nil {
		return 0, sanitizeDBError("delete certificate", err)
	}
	var newer bool
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM certificates WHERE host_id = $1 AND port = $2)`,
		b.HostID, b.Port).Scan(&newer); err != nil {
		return 0, sanitizeDBError("check for a newer certificate", err)
	}
	if newer {
		return TLSDataNewer, nil
	}

	if err := clearHTTPSBanner(ctx, tx, ip, b, grabStarted); err != nil {
		return 0, err
	}
	// The lock above answers for the address here too.
	if _, err := r.upsertGrab(ctx, tx, ip, b, readsSSHKey); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, sanitizeDBError("commit tls data replacement", err)
	}
	return TLSReplaced, nil
}

// clearHTTPSBanner empties what the upsert of b keeps from an https port: nmap's
// record and the SSH key, unless they were read or stored since grabStarted.
func clearHTTPSBanner(ctx context.Context, ex execer, ip string, b *PortBanner, grabStarted time.Time) error {
	scriptsCurrent := `(COALESCE((script_origin).observed_at, scanned_at) >= $5 AND ` +
		endedPeriod("script_origin", "$6::inet", "address_period($6::inet)") + ` IS NOT TRUE)`
	_, err := ex.ExecContext(ctx, `
		UPDATE port_banners SET
			script_banner       = CASE WHEN `+scriptsCurrent+` THEN script_banner END,
			script_title        = CASE WHEN `+scriptsCurrent+` THEN script_title END,
			script_origin       = CASE WHEN `+scriptsCurrent+` THEN script_origin END,
			ssh_key_fingerprint = CASE WHEN scanned_at >= $5 THEN ssh_key_fingerprint END
		WHERE host_id = $1 AND port = $2 AND protocol = $3 AND service = $4`,
		b.HostID, b.Port, ProtocolTCP, serviceNameHTTPS, grabStarted, ip)
	if err != nil {
		return sanitizeDBError("clear https banner", err)
	}
	return nil
}

// ExpiringCertificate is a certificate record enriched with host IP and hostname.
type ExpiringCertificate struct {
	SubjectOrganizations []string `json:"subject_organizations,omitempty"`
	SubjectUnits         []string `json:"subject_units,omitempty"`
	HostID               string   `json:"host_id"`
	HostIP               string   `json:"host_ip"`
	HostName
	// Hostname is the stored hostname, which may not be the display name.
	Hostname  string    `json:"hostname"`
	Port      int       `json:"port"`
	Protocol  string    `json:"protocol"`
	SubjectCN string    `json:"subject_cn"`
	SANs      []string  `json:"sans,omitempty"`
	NotAfter  time.Time `json:"not_after"`
	DaysLeft  int       `json:"days_left"`
	ScannedAt time.Time `json:"scanned_at"`
}

// ExpiringCertificatesResponse is the response body for the expiring certs endpoint.
type ExpiringCertificatesResponse struct {
	Certificates []ExpiringCertificate `json:"certificates"`
	Days         int                   `json:"days"`
}

// hoursPerDay is the number of hours in a day, used to convert hours to days.
const hoursPerDay = 24

// ListExpiringCertificatesWithHosts returns certificates expiring within the
// given number of days, and expired ones, joined with the hosts table to include
// host IP and hostname. A certificate, expired or not, is left out once its host
// is gone or the latest port scan found its port closed, since nothing serves it
// then.
func (r *BannerRepository) ListExpiringCertificatesWithHosts(
	ctx context.Context, days int,
) ([]ExpiringCertificate, error) {
	// currentPortScans is fixed text; days is a bound parameter.
	rows, err := r.db.QueryContext(ctx, `
		SELECT
			c.host_id::text,
			host(h.ip_address),
			COALESCE(h.hostname, '') AS hostname,
			c.port,
			COALESCE(c.subject_cn, '') AS subject_cn,
			c.sans,
			c.not_after,
			c.scanned_at, c.subject_organizations, c.subject_units
		FROM certificates c
		JOIN hosts h ON h.id = c.host_id
		WHERE c.not_after <= NOW() + ($1 * INTERVAL '1 day')
		  AND h.status IS DISTINCT FROM 'gone'
		  AND COALESCE((
				SELECT cps.state FROM `+currentPortScans+` cps
				WHERE cps.host_id = c.host_id AND cps.port = c.port AND cps.protocol = 'tcp'
				), '') <> 'closed'
		ORDER BY c.not_after ASC`,
		days)
	if err != nil {
		return nil, sanitizeDBError("list expiring certs with hosts", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			slog.Warn("error closing expiring cert rows", "error", err)
		}
	}()

	var result []ExpiringCertificate
	now := time.Now().UTC()
	for rows.Next() {
		var c ExpiringCertificate
		if err := rows.Scan(
			&c.HostID, &c.HostIP, &c.Hostname,
			&c.Port, &c.SubjectCN, pq.Array(&c.SANs), &c.NotAfter, &c.ScannedAt,
			pq.Array(&c.SubjectOrganizations), pq.Array(&c.SubjectUnits),
		); err != nil {
			return nil, fmt.Errorf("failed to scan expiring cert row: %w", err)
		}
		c.Protocol = DiscoveryMethodTCP
		// Rounded down, so an expired certificate never reads as 0 days left.
		c.DaysLeft = int(math.Floor(c.NotAfter.Sub(now).Hours() / hoursPerDay))
		result = append(result, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if result == nil {
		result = []ExpiringCertificate{}
	}
	return result, nil
}

// IsExtendedProbeDone reports whether extended protocol probing has already
// been attempted for the given host/port pair over TCP.
// Returns false when no banner row exists yet — caller should proceed with probing.
func (r *BannerRepository) IsExtendedProbeDone(ctx context.Context, hostID uuid.UUID, port int) (bool, error) {
	var done bool
	err := r.db.QueryRowContext(ctx,
		`SELECT extended_probe_done FROM port_banners
		 WHERE host_id = $1 AND port = $2 AND protocol = $3`,
		hostID, port, ProtocolTCP,
	).Scan(&done)
	if err != nil {
		if stderrors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, sanitizeDBError("is extended probe done", err)
	}
	return done, nil
}

// ExtendedProbe describes a completed check of the current listener. An
// empty Service means that none of the active protocols answered.
type ExtendedProbe struct {
	Done     bool
	Reopened bool
	Service  string
}

func (r *BannerRepository) ExtendedProbeStatus(
	ctx context.Context, hostID uuid.UUID, ip string, port int,
) (ExtendedProbe, error) {
	var status ExtendedProbe
	// Legacy marks have no probe origin. A later script write may have updated
	// scanned_at, so it cannot establish whether the check predates a closure.
	err := r.db.QueryRowContext(ctx, `
		SELECT b.extended_probe_done AND
		       (p.closed_at >= (b.extended_probe_origin).observed_at) IS NOT TRUE,
		       (b.extended_probe_done AND p.state = 'open' AND
		         p.closed_at >= (b.extended_probe_origin).observed_at) IS TRUE,
		       COALESCE(CASE WHEN b.extended_probe_done THEN b.extended_probe_service END, '')
		FROM port_banners b
		LEFT JOIN current_ports p ON p.host_id = b.host_id AND p.transport = b.protocol AND p.port = b.port
		    AND p.ip_address = $4::inet
		WHERE b.host_id = $1 AND b.port = $2 AND b.protocol = $3
		    AND (b.extended_probe_origin).address = $4::inet
		    AND (b.extended_probe_origin).period = address_period($4::inet)
		    AND (b.extended_probe_origin).observed_at IS NOT NULL`,
		hostID, port, ProtocolTCP, ip).Scan(&status.Done, &status.Reopened, &status.Service)
	if stderrors.Is(err, sql.ErrNoRows) {
		return ExtendedProbe{}, nil
	}
	if err != nil {
		return ExtendedProbe{}, sanitizeDBError("read extended probe status", err)
	}
	return status, nil
}

// MarkExtendedProbeDone records that extended protocol probing has been
// attempted for the given host/port pair at ip, by read. Inserts a minimal row if
// none exists; otherwise sets extended_probe_done = true on the existing row. A new
// period of the address clears it (migration 102).
func (r *BannerRepository) MarkExtendedProbeDone(
	ctx context.Context, hostID uuid.UUID, ip string, port int, read EvidenceRead,
) (bool, error) {
	now := time.Now().UTC()
	result, err := r.db.ExecContext(ctx, withEvidence+`
		INSERT INTO port_banners (id, host_id, port, protocol, extended_probe_done, scanned_at)
		SELECT $6, held.id, $7, $8, true, $9 FROM held
		ON CONFLICT (host_id, port, protocol) DO UPDATE SET
			extended_probe_done = true`,
		evidenceArgs(hostID, ip, read, now, uuid.New(), port, ProtocolTCP, now)...)
	return anyRows(result, err, "mark extended probe done")
}

// RecordExtendedProbe records the protocol found by a full check, or an empty
// service for a completed check with no active response.
func (r *BannerRepository) RecordExtendedProbe(
	ctx context.Context, hostID uuid.UUID, ip string, port int, read EvidenceRead, service string,
) (bool, error) {
	now := time.Now().UTC()
	// A silent completion can only replace an identified protocol after the
	// listener changes. This also covers a concurrent grab that found a service
	// after this grab checked the state.
	existing := originAt("port_banners.extended_probe_origin", "port_banners.protocol", "port_banners.port")
	result, err := r.db.ExecContext(ctx, withEvidence+`
		INSERT INTO port_banners (id, host_id, port, protocol, extended_probe_done, scanned_at,
		                          extended_probe_origin, extended_probe_service)
		SELECT $6, held.id, $7, $8, true, $9, held.origin, $10 FROM held
		ON CONFLICT (host_id, port, protocol) DO UPDATE SET
		    extended_probe_done = true,
		    extended_probe_origin = EXCLUDED.extended_probe_origin,
		    extended_probe_service = EXCLUDED.extended_probe_service
		WHERE `+notOlder("port_banners", "extended_probe_origin")+`
		  AND (EXCLUDED.extended_probe_service <> '' OR COALESCE(port_banners.extended_probe_service, '') = ''
		       OR (`+existing.current()+`) IS NOT TRUE)`,
		evidenceArgs(hostID, ip, read, now, uuid.New(), port, ProtocolTCP, now, service)...)
	return evidenceWritten(ctx, r.db, result, err, "record extended probe", hostID, ip, read)
}
