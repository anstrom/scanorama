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

// UpsertPortBanner inserts or replaces a port banner record.
//
// Like every write below that takes ip, the address that was probed, it returns
// false, and writes nothing, when the host has left ip or a pending
// MAC conflict makes the answer unreliable.
func (r *BannerRepository) UpsertPortBanner(ctx context.Context, ip string, b *PortBanner) (bool, error) {
	if b.ID == uuid.Nil {
		b.ID = uuid.New()
	}
	b.ScannedAt = time.Now().UTC()

	result, err := r.db.ExecContext(ctx, withHeldHost("$2", "$10")+`
		INSERT INTO port_banners
			(id, host_id, port, protocol, raw_banner, service, service_guessed, version, scanned_at)
		SELECT $1, held.id, $3, $4, $5, $6, $7, $8, $9 FROM held
		ON CONFLICT (host_id, port, protocol) DO UPDATE SET
			raw_banner      = EXCLUDED.raw_banner,
			service         = EXCLUDED.service,
			service_guessed = EXCLUDED.service_guessed,
			version         = EXCLUDED.version,
			scanned_at      = EXCLUDED.scanned_at`,
		b.ID, b.HostID, b.Port, b.Protocol, bannerText(b.RawBanner), b.Service, b.ServiceGuessed,
		bannerVersion(b.Version), b.ScannedAt, ip)
	return anyRows(result, err, "upsert port banner")
}

// UpsertNSEPortData writes NSE-derived fields (http_title, ssh_key_fingerprint,
// and optionally a raw banner) for a port. On conflict it never overwrites an
// existing raw_banner (ZGrab2 data takes precedence), but updates NSE-specific
// columns with any new non-null value. It writes only while the host holds ip,
// the scanned address (see enrichment_host), and returns whether it did.
func (r *BannerRepository) UpsertNSEPortData(ctx context.Context, ip string, b *PortBanner) (bool, error) {
	if b.ID == uuid.Nil {
		b.ID = uuid.New()
	}
	b.ScannedAt = time.Now().UTC()

	result, err := r.db.ExecContext(ctx, withHeldHost("$2", "$9")+`
		INSERT INTO port_banners
			(id, host_id, port, protocol, raw_banner, http_title, ssh_key_fingerprint, scanned_at)
		SELECT $1, held.id, $3, $4, $5, $6, $7, $8 FROM held
		ON CONFLICT (host_id, port, protocol) DO UPDATE SET
			raw_banner          = COALESCE(port_banners.raw_banner, EXCLUDED.raw_banner),
			http_title          = COALESCE(EXCLUDED.http_title, port_banners.http_title),
			ssh_key_fingerprint = COALESCE(EXCLUDED.ssh_key_fingerprint, port_banners.ssh_key_fingerprint),
			scanned_at          = EXCLUDED.scanned_at`,
		b.ID, b.HostID, b.Port, b.Protocol, bannerText(b.RawBanner), b.HTTPTitle, b.SSHKeyFingerprint,
		b.ScannedAt, ip)
	return anyRows(result, err, "upsert nse port data")
}

// UpsertHTTPPortData writes HTTP-specific banner fields (status code, redirect,
// response headers, raw banner, service, version, title) for a port. The
// service is identified from the response, so service_guessed is cleared. On
// conflict it overwrites all HTTP-related columns. http_title is replaced only
// by a new non-null title, so a title from NSE storage survives a response
// without one; ssh_key_fingerprint is left untouched.
func (r *BannerRepository) UpsertHTTPPortData(ctx context.Context, ip string, b *PortBanner) (bool, error) {
	return upsertHTTPPortData(ctx, r.db, ip, b)
}

func upsertHTTPPortData(ctx context.Context, ex execer, ip string, b *PortBanner) (bool, error) {
	if b.ID == uuid.Nil {
		b.ID = uuid.New()
	}
	b.ScannedAt = time.Now().UTC()

	result, err := ex.ExecContext(ctx, withHeldHost("$2", "$13")+`
		INSERT INTO port_banners
			(id, host_id, port, protocol, raw_banner, service, version,
			 http_status_code, http_redirect, http_response_headers, http_title, scanned_at)
		SELECT $1, held.id, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12 FROM held
		ON CONFLICT (host_id, port, protocol) DO UPDATE SET
			raw_banner            = EXCLUDED.raw_banner,
			service               = EXCLUDED.service,
			service_guessed       = FALSE,
			version               = EXCLUDED.version,
			http_status_code      = EXCLUDED.http_status_code,
			http_redirect         = EXCLUDED.http_redirect,
			http_response_headers = EXCLUDED.http_response_headers,
			http_title            = COALESCE(EXCLUDED.http_title, port_banners.http_title),
			scanned_at            = EXCLUDED.scanned_at`,
		b.ID, b.HostID, b.Port, b.Protocol, bannerText(b.RawBanner), b.Service, bannerVersion(b.Version),
		b.HTTPStatusCode, bannerText(b.HTTPRedirect), b.HTTPResponseHeaders, b.HTTPTitle, b.ScannedAt, ip)
	return anyRows(result, err, "upsert http port data")
}

// UpsertSSHPortData writes SSH-specific banner fields (server version and host
// key fingerprint) for a port. The service is identified from the handshake, so
// service_guessed is cleared. On conflict it overwrites these columns but
// leaves http_* columns untouched.
func (r *BannerRepository) UpsertSSHPortData(ctx context.Context, ip string, b *PortBanner) (bool, error) {
	return upsertSSHPortData(ctx, r.db, ip, b)
}

func upsertSSHPortData(ctx context.Context, ex execer, ip string, b *PortBanner) (bool, error) {
	if b.ID == uuid.Nil {
		b.ID = uuid.New()
	}
	b.ScannedAt = time.Now().UTC()

	result, err := ex.ExecContext(ctx, withHeldHost("$2", "$10")+`
		INSERT INTO port_banners
			(id, host_id, port, protocol, raw_banner, service, version,
			 ssh_key_fingerprint, scanned_at)
		SELECT $1, held.id, $3, $4, $5, $6, $7, $8, $9 FROM held
		ON CONFLICT (host_id, port, protocol) DO UPDATE SET
			raw_banner          = EXCLUDED.raw_banner,
			service             = EXCLUDED.service,
			service_guessed     = FALSE,
			version             = EXCLUDED.version,
			ssh_key_fingerprint = EXCLUDED.ssh_key_fingerprint,
			scanned_at          = EXCLUDED.scanned_at`,
		b.ID, b.HostID, b.Port, b.Protocol, bannerText(b.RawBanner), b.Service, bannerVersion(b.Version),
		b.SSHKeyFingerprint, b.ScannedAt, ip)
	return anyRows(result, err, "upsert ssh port data")
}

// ListPortBanners returns all port banner records for a host.
func (r *BannerRepository) ListPortBanners(ctx context.Context, hostID uuid.UUID) ([]*PortBanner, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, host_id, port, protocol, raw_banner, service, version,
		       http_title, ssh_key_fingerprint,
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

// certCNChanged is true in UpsertCertificate's conflict update when the
// stored certificate's CN differs from the new one's: another certificate.
const certCNChanged = `certificates.subject_cn IS DISTINCT FROM EXCLUDED.subject_cn`

// certNamesChanged is true in UpsertCertificate's conflict update when the
// new certificate has other names than the stored one: another CN, or SANs
// that are not the same set. New SANs that are empty do not count, because
// nmap's ssl-cert script, which writes the same row, often parses none.
const certNamesChanged = `(` + certCNChanged + `
				OR (cardinality(EXCLUDED.sans) > 0 AND NOT (COALESCE(certificates.sans, '{}') @> EXCLUDED.sans
					AND COALESCE(certificates.sans, '{}') <@ EXCLUDED.sans)))`

// UpsertCertificate inserts or replaces a TLS certificate record. Empty SANs
// keep the stored ones unless the CN changed. A certificate whose names
// change loses its DNS lookup result. The text comes from the network, so it is
// stored without NUL and other control characters, and with invalid UTF-8
// replaced.
func (r *BannerRepository) UpsertCertificate(ctx context.Context, ip string, c *Certificate) (bool, error) {
	if c.ID == uuid.Nil {
		c.ID = uuid.New()
	}
	c.ScannedAt = time.Now().UTC()

	result, err := r.db.ExecContext(ctx, withHeldHost("$2", "$14")+`
		INSERT INTO certificates
			(id, host_id, port, subject_cn, sans, issuer, not_before, not_after,
			 key_type, tls_version, cipher_suite, raw_banner, scanned_at)
		SELECT $1,held.id,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13 FROM held
		ON CONFLICT (host_id, port) DO UPDATE SET
			subject_cn   = EXCLUDED.subject_cn,
			sans         = CASE WHEN `+certCNChanged+` OR cardinality(EXCLUDED.sans) > 0
				THEN EXCLUDED.sans ELSE certificates.sans END,
			issuer       = EXCLUDED.issuer,
			not_before   = EXCLUDED.not_before,
			not_after    = EXCLUDED.not_after,
			key_type     = EXCLUDED.key_type,
			tls_version  = EXCLUDED.tls_version,
			cipher_suite = EXCLUDED.cipher_suite,
			raw_banner   = EXCLUDED.raw_banner,
			scanned_at   = EXCLUDED.scanned_at,
			-- New names have not been looked up yet.
			dns_names = CASE WHEN `+certNamesChanged+` THEN '{}' ELSE certificates.dns_names END,
			dns_checked_at = CASE WHEN `+certNamesChanged+` THEN NULL ELSE certificates.dns_checked_at END`,
		c.ID, c.HostID, c.Port, bannerText(c.SubjectCN), pq.Array(bannerTexts(c.SANs)), bannerText(c.Issuer),
		c.NotBefore, c.NotAfter, bannerText(c.KeyType), bannerText(c.TLSVersion), bannerText(c.CipherSuite),
		bannerText(c.RawBanner), c.ScannedAt, ip)
	return anyRows(result, err, "upsert certificate")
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
		       dns_names, dns_checked_at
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
	// TLSDataNewer: a certificate was stored after the grab began, so TLS was
	// seen since. Nothing changed.
	TLSDataNewer
	// TLSHostMoved: the host left the address or a MAC conflict prevents
	// identifying the device. Nothing changed.
	TLSHostMoved
)

// ReplaceTLSWithHTTP removes the certificate stored for b's host and port and
// stores b, the banner of a port found to serve plain HTTP instead of TLS. ip is
// the address that was probed, and grabStarted when the probe of the port began.
// See replaceTLSData.
func (r *BannerRepository) ReplaceTLSWithHTTP(
	ctx context.Context, ip string, grabStarted time.Time, b *PortBanner,
) (TLSReplacement, error) {
	return r.replaceTLSData(ctx, ip, grabStarted, b, upsertHTTPPortData)
}

// ReplaceTLSWithSSH is ReplaceTLSWithHTTP for a port found to serve SSH.
func (r *BannerRepository) ReplaceTLSWithSSH(
	ctx context.Context, ip string, grabStarted time.Time, b *PortBanner,
) (TLSReplacement, error) {
	return r.replaceTLSData(ctx, ip, grabStarted, b, upsertSSHPortData)
}

// replaceTLSData removes a port's certificate and stores its new banner in one
// transaction, so neither happens without the other. Nothing changes when the
// host has left ip, a MAC conflict holds it, or a certificate was written since grabStarted.
//
// Only the certificate tells whether TLS was seen since. Every TLS grab writes
// it before the https banner, while the banner's time also moves when a scan
// stores nmap's script output, which happens during the banner grabs.
func (r *BannerRepository) replaceTLSData(
	ctx context.Context, ip string, grabStarted time.Time, b *PortBanner,
	upsert func(context.Context, execer, string, *PortBanner) (bool, error),
) (TLSReplacement, error) {
	tx, err := r.db.BeginTx(ctx)
	if err != nil {
		return 0, sanitizeDBError("begin tls data replacement", err)
	}
	defer rollbackTx(tx)

	// The lock keeps the host at this address until the commit.
	var held int
	err = tx.QueryRowContext(ctx, checkProbeHost, b.HostID, ip).Scan(&held)
	if stderrors.Is(err, sql.ErrNoRows) {
		return TLSHostMoved, nil
	}
	if err != nil {
		return 0, sanitizeDBError("lock host for tls data replacement", err)
	}

	// Stored times have microseconds.
	grabStarted = grabStarted.UTC().Truncate(time.Microsecond)
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM certificates WHERE host_id = $1 AND port = $2 AND scanned_at < $3`,
		b.HostID, b.Port, grabStarted); err != nil {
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

	if err := clearHTTPSBanner(ctx, tx, b, grabStarted); err != nil {
		return 0, err
	}
	// The lock above answers for the address here too.
	if _, err := upsert(ctx, tx, ip, b); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, sanitizeDBError("commit tls data replacement", err)
	}
	return TLSReplaced, nil
}

// clearHTTPSBanner empties the columns of b's port that the upsert of b may keep
// from an https banner. nmap's scripts write the title and the SSH key too, so
// those stay in a row written since grabStarted.
func clearHTTPSBanner(ctx context.Context, ex execer, b *PortBanner, grabStarted time.Time) error {
	_, err := ex.ExecContext(ctx, `
		UPDATE port_banners SET
			http_status_code      = NULL,
			http_redirect         = NULL,
			http_response_headers = NULL,
			http_title            = CASE WHEN scanned_at >= $5 THEN http_title END,
			ssh_key_fingerprint   = CASE WHEN scanned_at >= $5 THEN ssh_key_fingerprint END
		WHERE host_id = $1 AND port = $2 AND protocol = $3 AND service = $4`,
		b.HostID, b.Port, ProtocolTCP, serviceNameHTTPS, grabStarted)
	if err != nil {
		return sanitizeDBError("clear https banner", err)
	}
	return nil
}

// ExpiringCertificate is a certificate record enriched with host IP and hostname.
type ExpiringCertificate struct {
	HostID string `json:"host_id"`
	HostIP string `json:"host_ip"`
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
	// currentPortScans is a compile-time constant; days is a bound parameter.
	rows, err := r.db.QueryContext(ctx, `
		SELECT
			c.host_id::text,
			host(h.ip_address),
			COALESCE(h.hostname, '') AS hostname,
			c.port,
			COALESCE(c.subject_cn, '') AS subject_cn,
			c.sans,
			c.not_after,
			c.scanned_at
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

// MarkExtendedProbeDone records that extended protocol probing has been
// attempted for the given host/port pair at ip. Inserts a minimal row if none
// exists; otherwise sets extended_probe_done = true on the existing row.
func (r *BannerRepository) MarkExtendedProbeDone(
	ctx context.Context, hostID uuid.UUID, ip string, port int,
) (bool, error) {
	result, err := r.db.ExecContext(ctx, withHeldHost("$2", "$6")+`
		INSERT INTO port_banners (id, host_id, port, protocol, extended_probe_done, scanned_at)
		SELECT $1, held.id, $3, $4, true, $5 FROM held
		ON CONFLICT (host_id, port, protocol) DO UPDATE SET
			extended_probe_done = true`,
		uuid.New(), hostID, port, ProtocolTCP, time.Now().UTC(), ip)
	return anyRows(result, err, "mark extended probe done")
}
