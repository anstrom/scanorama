// Package db — unit tests for BannerRepository using sqlmock.
// These run without a live database.
package db

import (
	"context"
	"fmt"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// bannerCols is the column list returned by port_banners SELECT queries.
var bannerCols = []string{
	"id", "host_id", "port", "protocol",
	"raw_banner", "service", "version",
	"http_title", "ssh_key_fingerprint",
	"http_status_code", "http_redirect", "http_response_headers",
	"scanned_at",
}

// certCols is the column list returned by certificates SELECT queries.
var certCols = []string{
	"id", "host_id", "port", "subject_cn", "sans", "issuer",
	"not_before", "not_after", "key_type", "tls_version", "cipher_suite", "raw_banner", "scanned_at",
	"dns_names", "dns_checked_at",
}

// ── NewBannerRepository ─────────────────────────────────────────────────────

func TestBannerRepository_New(t *testing.T) {
	db, _ := newMockDB(t)
	repo := NewBannerRepository(db)
	require.NotNil(t, repo)
}

// probedIP is the address the stored answers came from.
const probedIP = "192.0.2.7"

// ── UpsertPortBanner ────────────────────────────────────────────────────────

func TestBannerRepository_UpsertPortBanner_OK(t *testing.T) {
	db, mock := newMockDB(t)
	repo := NewBannerRepository(db)

	hostID := uuid.New()
	raw := "SSH-2.0-OpenSSH_8.9"
	svc := "ssh"
	b := &PortBanner{
		ID:        uuid.New(),
		HostID:    hostID,
		Port:      22,
		Protocol:  ProtocolTCP,
		RawBanner: &raw,
		Service:   &svc,
	}

	mock.ExpectExec("INSERT INTO port_banners").
		WithArgs(b.ID, b.HostID, b.Port, b.Protocol, b.RawBanner, b.Service, false, b.Version,
			sqlmock.AnyArg(), probedIP).
		WillReturnResult(sqlmock.NewResult(1, 1))

	_, err := repo.UpsertPortBanner(context.Background(), probedIP, b)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestBannerRepository_UpsertPortBanner_StoresGuessedFlag(t *testing.T) {
	db, mock := newMockDB(t)
	repo := NewBannerRepository(db)

	svc := "home-assistant"
	b := &PortBanner{ID: uuid.New(), HostID: uuid.New(), Port: 8123, Protocol: ProtocolTCP,
		Service: &svc, ServiceGuessed: true}

	mock.ExpectExec(`INSERT INTO port_banners.*service_guessed = EXCLUDED.service_guessed`).
		WithArgs(b.ID, b.HostID, b.Port, b.Protocol, b.RawBanner, b.Service, true, b.Version,
			sqlmock.AnyArg(), probedIP).
		WillReturnResult(sqlmock.NewResult(1, 1))

	_, err := repo.UpsertPortBanner(context.Background(), probedIP, b)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestBannerRepository_UpsertPortBanner_AssignsID(t *testing.T) {
	db, mock := newMockDB(t)
	repo := NewBannerRepository(db)

	b := &PortBanner{
		HostID:   uuid.New(),
		Port:     80,
		Protocol: ProtocolTCP,
	}
	// ID is zero before the call.
	assert.Equal(t, uuid.Nil, b.ID)

	mock.ExpectExec("INSERT INTO port_banners").
		WithArgs(sqlmock.AnyArg(), b.HostID, b.Port, b.Protocol,
			b.RawBanner, b.Service, false, b.Version, sqlmock.AnyArg(), probedIP).
		WillReturnResult(sqlmock.NewResult(1, 1))

	_, err := repo.UpsertPortBanner(context.Background(), probedIP, b)
	require.NoError(t, err)
	assert.NotEqual(t, uuid.Nil, b.ID, "UpsertPortBanner should assign a UUID")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestBannerRepository_UpsertPortBanner_DBError(t *testing.T) {
	db, mock := newMockDB(t)
	repo := NewBannerRepository(db)

	b := &PortBanner{
		ID:       uuid.New(),
		HostID:   uuid.New(),
		Port:     22,
		Protocol: ProtocolTCP,
	}

	mock.ExpectExec("INSERT INTO port_banners").
		WillReturnError(fmt.Errorf("connection refused"))

	_, err := repo.UpsertPortBanner(context.Background(), probedIP, b)
	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── UpsertNSEPortData ───────────────────────────────────────────────────────

func TestBannerRepository_UpsertNSEPortData_OK(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewBannerRepository(database)

	hostID := uuid.New()
	title := "Admin Console"
	fingerprint := "2048 SHA256:abc123 (RSA)"

	b := &PortBanner{
		HostID:            hostID,
		Port:              443,
		Protocol:          ProtocolTCP,
		HTTPTitle:         &title,
		SSHKeyFingerprint: &fingerprint,
	}

	mock.ExpectExec("INSERT INTO port_banners").
		WithArgs(sqlmock.AnyArg(), hostID, 443, ProtocolTCP,
			b.RawBanner, &title, &fingerprint, sqlmock.AnyArg(), probedIP).
		WillReturnResult(sqlmock.NewResult(1, 1))

	held, err := repo.UpsertNSEPortData(context.Background(), probedIP, b)
	require.NoError(t, err)
	assert.True(t, held)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestBannerRepository_UpsertNSEPortData_DBError(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewBannerRepository(database)

	mock.ExpectExec("INSERT INTO port_banners").
		WillReturnError(fmt.Errorf("deadlock"))

	_, err := repo.UpsertNSEPortData(context.Background(), probedIP, &PortBanner{
		HostID:   uuid.New(),
		Port:     80,
		Protocol: ProtocolTCP,
	})
	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── ListPortBanners ─────────────────────────────────────────────────────────

func TestBannerRepository_ListPortBanners_OK(t *testing.T) {
	db, mock := newMockDB(t)
	repo := NewBannerRepository(db)

	hostID := uuid.New()
	now := time.Now().UTC()
	raw1, svc1 := "SSH-2.0-OpenSSH_8.9", "ssh"
	raw2, svc2 := "220 FTP ready", "ftp"

	rows := sqlmock.NewRows(bannerCols).
		AddRow(uuid.New(), hostID, 22, ProtocolTCP, &raw1, &svc1, nil, nil, nil, nil, nil, nil, now).
		AddRow(uuid.New(), hostID, 21, ProtocolTCP, &raw2, &svc2, nil, nil, nil, nil, nil, nil, now)

	mock.ExpectQuery("SELECT .* FROM port_banners").
		WithArgs(hostID).
		WillReturnRows(rows)

	banners, err := repo.ListPortBanners(context.Background(), hostID)
	require.NoError(t, err)
	assert.Len(t, banners, 2)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestBannerRepository_ListPortBanners_Empty(t *testing.T) {
	db, mock := newMockDB(t)
	repo := NewBannerRepository(db)

	hostID := uuid.New()
	mock.ExpectQuery("SELECT .* FROM port_banners").
		WithArgs(hostID).
		WillReturnRows(sqlmock.NewRows(bannerCols))

	banners, err := repo.ListPortBanners(context.Background(), hostID)
	require.NoError(t, err)
	assert.Empty(t, banners)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestBannerRepository_ListPortBanners_QueryError(t *testing.T) {
	db, mock := newMockDB(t)
	repo := NewBannerRepository(db)

	hostID := uuid.New()
	mock.ExpectQuery("SELECT .* FROM port_banners").
		WithArgs(hostID).
		WillReturnError(fmt.Errorf("query failed"))

	_, err := repo.ListPortBanners(context.Background(), hostID)
	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── UpsertCertificate ───────────────────────────────────────────────────────

func TestBannerRepository_UpsertCertificate_OK(t *testing.T) {
	db, mock := newMockDB(t)
	repo := NewBannerRepository(db)

	hostID := uuid.New()
	cn := "example.com"
	issuer := "Let's Encrypt"
	keyType := "RSA"
	tlsVer := "TLS 1.3"
	raw := "TLS TLS 1.3 CN=example.com"
	notBefore := time.Now().UTC().Add(-24 * time.Hour)
	notAfter := time.Now().UTC().Add(365 * 24 * time.Hour)

	c := &Certificate{
		ID:         uuid.New(),
		HostID:     hostID,
		Port:       443,
		SubjectCN:  &cn,
		SANs:       []string{"www.example.com"},
		Issuer:     &issuer,
		NotBefore:  &notBefore,
		NotAfter:   &notAfter,
		KeyType:    &keyType,
		TLSVersion: &tlsVer,
		RawBanner:  &raw,
	}

	mock.ExpectExec("INSERT INTO certificates").
		WithArgs(
			c.ID, c.HostID, c.Port, c.SubjectCN,
			sqlmock.AnyArg(),
			c.Issuer, c.NotBefore, c.NotAfter,
			c.KeyType, c.TLSVersion, c.CipherSuite, c.RawBanner,
			sqlmock.AnyArg(),
			probedIP,
		).
		WillReturnResult(sqlmock.NewResult(1, 1))

	_, err := repo.UpsertCertificate(context.Background(), probedIP, c)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

// PostgreSQL rejects NUL and invalid UTF-8 in text, which would lose the
// certificate.
func TestBannerRepository_UpsertCertificate_CleansText(t *testing.T) {
	db, mock := newMockDB(t)
	cn, issuer, raw := "a\x00b", "Caf\xe9 CA", "TLS TLS 1.2 CN=a\x00b"
	keyType, tlsVersion, cipher := "RSA\x00", "TLS 1.2\x00", "CIPHER\x00"
	c := &Certificate{
		HostID: uuid.New(), Port: 443, SubjectCN: &cn, Issuer: &issuer, RawBanner: &raw,
		SANs:    []string{"www\x00.example.com", "\x00", "caf\xe9.example.com"},
		KeyType: &keyType, TLSVersion: &tlsVersion, CipherSuite: &cipher,
	}
	mock.ExpectExec("INSERT INTO certificates").
		WithArgs(
			sqlmock.AnyArg(), c.HostID, c.Port, "ab",
			pq.Array([]string{"www.example.com", "caf\uFFFD.example.com"}),
			"Caf\uFFFD CA", nil, nil, "RSA", "TLS 1.2", "CIPHER", "TLS TLS 1.2 CN=ab",
			sqlmock.AnyArg(),
			probedIP,
		).
		WillReturnResult(sqlmock.NewResult(1, 1))

	_, err := NewBannerRepository(db).UpsertCertificate(context.Background(), probedIP, c)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestBannerRepository_UpsertCertificate_AssignsID(t *testing.T) {
	db, mock := newMockDB(t)
	repo := NewBannerRepository(db)

	c := &Certificate{
		HostID: uuid.New(),
		Port:   443,
		SANs:   []string{},
	}
	assert.Equal(t, uuid.Nil, c.ID)

	mock.ExpectExec("INSERT INTO certificates").
		WithArgs(
			sqlmock.AnyArg(), c.HostID, c.Port,
			c.SubjectCN,
			sqlmock.AnyArg(),
			c.Issuer, c.NotBefore, c.NotAfter,
			c.KeyType, c.TLSVersion, c.CipherSuite, c.RawBanner,
			sqlmock.AnyArg(),
			probedIP,
		).
		WillReturnResult(sqlmock.NewResult(1, 1))

	_, err := repo.UpsertCertificate(context.Background(), probedIP, c)
	require.NoError(t, err)
	assert.NotEqual(t, uuid.Nil, c.ID, "UpsertCertificate should assign a UUID")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestBannerRepository_UpsertCertificate_DBError(t *testing.T) {
	db, mock := newMockDB(t)
	repo := NewBannerRepository(db)

	c := &Certificate{
		ID:     uuid.New(),
		HostID: uuid.New(),
		Port:   443,
	}

	mock.ExpectExec("INSERT INTO certificates").
		WillReturnError(fmt.Errorf("disk full"))

	_, err := repo.UpsertCertificate(context.Background(), probedIP, c)
	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── ListCertificates ────────────────────────────────────────────────────────

func TestBannerRepository_ListCertificates_OK(t *testing.T) {
	db, mock := newMockDB(t)
	repo := NewBannerRepository(db)

	hostID := uuid.New()
	now := time.Now().UTC()
	notBefore := now.Add(-24 * time.Hour)
	notAfter := now.Add(365 * 24 * time.Hour)
	cn := "example.com"
	issuer := "Let's Encrypt"
	keyType := "RSA"
	tlsVer := "TLS 1.3"
	raw := "TLS TLS 1.3 CN=example.com"

	rows := sqlmock.NewRows(certCols).
		AddRow(
			uuid.New(), hostID, 443, &cn,
			pq.Array([]string{"a.example.com"}),
			&issuer, &notBefore, &notAfter,
			&keyType, &tlsVer, nil, &raw, now,
			pq.Array([]string{"example.com"}), now,
		)

	mock.ExpectQuery("SELECT .* FROM certificates").
		WithArgs(hostID).
		WillReturnRows(rows)

	certs, err := repo.ListCertificates(context.Background(), hostID)
	require.NoError(t, err)
	require.Len(t, certs, 1)
	assert.Equal(t, "example.com", *certs[0].SubjectCN)
	assert.Equal(t, []string{"example.com"}, certs[0].DNSNames)
	require.NotNil(t, certs[0].DNSCheckedAt)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestBannerRepository_ListCertificates_Empty(t *testing.T) {
	db, mock := newMockDB(t)
	repo := NewBannerRepository(db)

	hostID := uuid.New()
	mock.ExpectQuery("SELECT .* FROM certificates").
		WithArgs(hostID).
		WillReturnRows(sqlmock.NewRows(certCols))

	certs, err := repo.ListCertificates(context.Background(), hostID)
	require.NoError(t, err)
	assert.Empty(t, certs)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestBannerRepository_ListCertificates_QueryError(t *testing.T) {
	db, mock := newMockDB(t)
	repo := NewBannerRepository(db)

	hostID := uuid.New()
	mock.ExpectQuery("SELECT .* FROM certificates").
		WithArgs(hostID).
		WillReturnError(fmt.Errorf("query error"))

	_, err := repo.ListCertificates(context.Background(), hostID)
	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── ListExpiringCertificatesWithHosts ────────────────────────────────────────

var expiringWithHostsCols = []string{
	"host_id", "ip_address", "hostname", "port", "subject_cn", "sans", "not_after", "scanned_at",
}

func TestBannerRepository_ListExpiringCertificatesWithHosts_OK(t *testing.T) {
	db, mock := newMockDB(t)
	repo := NewBannerRepository(db)

	notAfter := time.Now().UTC().Add(14 * 24 * time.Hour)
	hostID := uuid.New().String()

	rows := sqlmock.NewRows(expiringWithHostsCols).
		AddRow(hostID, "192.168.1.100", "server01.local", 443, "server01.local",
			`{api.local,web.local}`, notAfter, time.Now().UTC())

	// host() strips the /32 or /128 netmask that ::text would include.
	mock.ExpectQuery(`host\(h\.ip_address\)`).
		WithArgs(30).
		WillReturnRows(rows)

	result, err := repo.ListExpiringCertificatesWithHosts(context.Background(), 30)
	require.NoError(t, err)
	require.Len(t, result, 1)
	assert.Equal(t, hostID, result[0].HostID)
	assert.Equal(t, "192.168.1.100", result[0].HostIP)
	assert.Equal(t, "server01.local", result[0].Hostname)
	assert.Equal(t, 443, result[0].Port)
	assert.Equal(t, "server01.local", result[0].SubjectCN)
	assert.Equal(t, []string{"api.local", "web.local"}, result[0].SANs)
	assert.Equal(t, "tcp", result[0].Protocol)
	// DaysLeft is hours / 24 rounded down; allow ±1 for execution time
	assert.InDelta(t, 14, result[0].DaysLeft, 1)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestBannerRepository_ListExpiringCertificatesWithHosts_Empty(t *testing.T) {
	db, mock := newMockDB(t)
	repo := NewBannerRepository(db)

	mock.ExpectQuery("SELECT").
		WithArgs(30).
		WillReturnRows(sqlmock.NewRows(expiringWithHostsCols))

	result, err := repo.ListExpiringCertificatesWithHosts(context.Background(), 30)
	require.NoError(t, err)
	assert.NotNil(t, result, "should return [] not nil")
	assert.Empty(t, result)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestBannerRepository_ListExpiringCertificatesWithHosts_QueryError(t *testing.T) {
	db, mock := newMockDB(t)
	repo := NewBannerRepository(db)

	mock.ExpectQuery("SELECT").
		WithArgs(30).
		WillReturnError(fmt.Errorf("join failed"))

	_, err := repo.ListExpiringCertificatesWithHosts(context.Background(), 30)
	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── UpsertHTTPPortData ───────────────────────────────────────────────────────

func TestBannerRepository_UpsertHTTPPortData_OK(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewBannerRepository(database)

	hostID := uuid.New()
	raw := "HTTP 200 https"
	svc := "https"
	var sc int16 = 200
	redirect := "https://example.com/"
	title := "Example Domain"
	b := &PortBanner{
		ID:             uuid.New(),
		HostID:         hostID,
		Port:           443,
		Protocol:       ProtocolTCP,
		RawBanner:      &raw,
		Service:        &svc,
		HTTPStatusCode: &sc,
		HTTPRedirect:   &redirect,
		HTTPTitle:      &title,
	}

	mock.ExpectExec("INSERT INTO port_banners").
		WithArgs(
			b.ID, b.HostID, b.Port, b.Protocol,
			b.RawBanner, b.Service, b.Version,
			b.HTTPStatusCode, b.HTTPRedirect, b.HTTPResponseHeaders, b.HTTPTitle,
			sqlmock.AnyArg(),
			probedIP,
		).
		WillReturnResult(sqlmock.NewResult(1, 1))

	_, err := repo.UpsertHTTPPortData(context.Background(), probedIP, b)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestBannerRepository_UpsertHTTPPortData_AssignsID(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewBannerRepository(database)

	b := &PortBanner{
		HostID:   uuid.New(),
		Port:     80,
		Protocol: ProtocolTCP,
	}
	assert.Equal(t, uuid.Nil, b.ID)

	mock.ExpectExec("INSERT INTO port_banners").
		WithArgs(
			sqlmock.AnyArg(), b.HostID, b.Port, b.Protocol,
			b.RawBanner, b.Service, b.Version,
			b.HTTPStatusCode, b.HTTPRedirect, b.HTTPResponseHeaders, b.HTTPTitle,
			sqlmock.AnyArg(),
			probedIP,
		).
		WillReturnResult(sqlmock.NewResult(1, 1))

	_, err := repo.UpsertHTTPPortData(context.Background(), probedIP, b)
	require.NoError(t, err)
	assert.NotEqual(t, uuid.Nil, b.ID, "UpsertHTTPPortData should assign a UUID")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestBannerRepository_UpsertHTTPPortData_DBError(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewBannerRepository(database)

	mock.ExpectExec("INSERT INTO port_banners").
		WillReturnError(fmt.Errorf("deadlock"))

	_, err := repo.UpsertHTTPPortData(context.Background(), probedIP, &PortBanner{
		ID:       uuid.New(),
		HostID:   uuid.New(),
		Port:     80,
		Protocol: ProtocolTCP,
	})
	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── UpsertSSHPortData ────────────────────────────────────────────────────────

func TestBannerRepository_UpsertSSHPortData_OK(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewBannerRepository(database)

	hostID := uuid.New()
	raw := "SSH-2.0-OpenSSH_9.0"
	svc := "ssh"
	ver := "OpenSSH_9.0"
	fp := "SHA256:abc123xyz"
	b := &PortBanner{
		ID:                uuid.New(),
		HostID:            hostID,
		Port:              22,
		Protocol:          ProtocolTCP,
		RawBanner:         &raw,
		Service:           &svc,
		Version:           &ver,
		SSHKeyFingerprint: &fp,
	}

	mock.ExpectExec("INSERT INTO port_banners").
		WithArgs(
			b.ID, b.HostID, b.Port, b.Protocol,
			b.RawBanner, b.Service, b.Version, b.SSHKeyFingerprint,
			sqlmock.AnyArg(),
			probedIP,
		).
		WillReturnResult(sqlmock.NewResult(1, 1))

	_, err := repo.UpsertSSHPortData(context.Background(), probedIP, b)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestBannerRepository_UpsertSSHPortData_AssignsID(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewBannerRepository(database)

	b := &PortBanner{
		HostID:   uuid.New(),
		Port:     22,
		Protocol: ProtocolTCP,
	}
	assert.Equal(t, uuid.Nil, b.ID)

	mock.ExpectExec("INSERT INTO port_banners").
		WithArgs(
			sqlmock.AnyArg(), b.HostID, b.Port, b.Protocol,
			b.RawBanner, b.Service, b.Version, b.SSHKeyFingerprint,
			sqlmock.AnyArg(),
			probedIP,
		).
		WillReturnResult(sqlmock.NewResult(1, 1))

	_, err := repo.UpsertSSHPortData(context.Background(), probedIP, b)
	require.NoError(t, err)
	assert.NotEqual(t, uuid.Nil, b.ID, "UpsertSSHPortData should assign a UUID")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestBannerRepository_UpsertSSHPortData_DBError(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewBannerRepository(database)

	mock.ExpectExec("INSERT INTO port_banners").
		WillReturnError(fmt.Errorf("connection reset"))

	_, err := repo.UpsertSSHPortData(context.Background(), probedIP, &PortBanner{
		ID:       uuid.New(),
		HostID:   uuid.New(),
		Port:     22,
		Protocol: ProtocolTCP,
	})
	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── IsExtendedProbeDone ────────────────────────────────────────────────────

func TestBannerRepository_IsExtendedProbeDone_NoRow(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewBannerRepository(database)

	hostID := uuid.New()
	mock.ExpectQuery("SELECT extended_probe_done FROM port_banners").
		WithArgs(hostID, 9999, ProtocolTCP).
		WillReturnRows(sqlmock.NewRows([]string{"extended_probe_done"}))

	done, err := repo.IsExtendedProbeDone(context.Background(), hostID, 9999)
	require.NoError(t, err)
	assert.False(t, done)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestBannerRepository_IsExtendedProbeDone_FalseRow(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewBannerRepository(database)

	hostID := uuid.New()
	mock.ExpectQuery("SELECT extended_probe_done FROM port_banners").
		WithArgs(hostID, 80, ProtocolTCP).
		WillReturnRows(sqlmock.NewRows([]string{"extended_probe_done"}).AddRow(false))

	done, err := repo.IsExtendedProbeDone(context.Background(), hostID, 80)
	require.NoError(t, err)
	assert.False(t, done)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestBannerRepository_IsExtendedProbeDone_TrueRow(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewBannerRepository(database)

	hostID := uuid.New()
	mock.ExpectQuery("SELECT extended_probe_done FROM port_banners").
		WithArgs(hostID, 8080, ProtocolTCP).
		WillReturnRows(sqlmock.NewRows([]string{"extended_probe_done"}).AddRow(true))

	done, err := repo.IsExtendedProbeDone(context.Background(), hostID, 8080)
	require.NoError(t, err)
	assert.True(t, done)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestBannerRepository_IsExtendedProbeDone_DBError(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewBannerRepository(database)

	hostID := uuid.New()
	mock.ExpectQuery("SELECT extended_probe_done FROM port_banners").
		WillReturnError(fmt.Errorf("connection lost"))

	done, err := repo.IsExtendedProbeDone(context.Background(), hostID, 22)
	require.Error(t, err)
	assert.False(t, done)
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── MarkExtendedProbeDone ─────────────────────────────────────────────────

func TestBannerRepository_MarkExtendedProbeDone_OK(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewBannerRepository(database)

	hostID := uuid.New()
	mock.ExpectExec("INSERT INTO port_banners").
		WithArgs(sqlmock.AnyArg(), hostID, 9999, ProtocolTCP, sqlmock.AnyArg(), probedIP).
		WillReturnResult(sqlmock.NewResult(1, 1))

	_, err := repo.MarkExtendedProbeDone(context.Background(), hostID, probedIP, 9999)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestBannerRepository_MarkExtendedProbeDone_DBError(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewBannerRepository(database)

	hostID := uuid.New()
	mock.ExpectExec("INSERT INTO port_banners").
		WillReturnError(fmt.Errorf("disk full"))

	_, err := repo.MarkExtendedProbeDone(context.Background(), hostID, probedIP, 9999)
	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestBannerRepository_SetCertificateDNSNames(t *testing.T) {
	const update = `UPDATE certificates\s+SET dns_names = \$3, dns_checked_at = NOW\(\)\s+FROM held\s+` +
		`WHERE host_id = held\.id AND port = \$2\s+AND subject_cn IS NOT DISTINCT FROM \$4\s+` +
		`AND COALESCE\(sans, '\{\}'\) @> \$5::text\[\] AND COALESCE\(sans, '\{\}'\) <@ \$5::text\[\]`
	cn := "web.example.com"
	tests := map[string]struct {
		names    []string
		sans     []string
		want     string
		wantSANs string
		affected int64
	}{
		"names": {
			names: []string{"web.example.com", "www.example.com"}, sans: []string{"www.example.com"},
			want: `{"web.example.com","www.example.com"}`, wantSANs: `{"www.example.com"}`, affected: 1,
		},
		"none":          {names: nil, sans: nil, want: "{}", wantSANs: "{}", affected: 1},
		"names changed": {names: []string{}, sans: nil, want: "{}", wantSANs: "{}", affected: 0},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			db, mock := newMockDB(t)
			hostID := uuid.New()
			mock.ExpectExec(update).
				WithArgs(hostID, 443, tc.want, &cn, tc.wantSANs, probedIP).
				WillReturnResult(sqlmock.NewResult(0, tc.affected))

			updated, err := NewBannerRepository(db).SetCertificateDNSNames(context.Background(), probedIP,
				&Certificate{HostID: hostID, Port: 443, SubjectCN: &cn, SANs: tc.sans}, tc.names)

			require.NoError(t, err)
			assert.Equal(t, tc.affected == 1, updated)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestBannerRepository_SetCertificateDNSNames_Error(t *testing.T) {
	db, mock := newMockDB(t)
	mock.ExpectExec("UPDATE certificates").WillReturnError(fmt.Errorf("connection reset"))

	_, err := NewBannerRepository(db).SetCertificateDNSNames(context.Background(), probedIP,
		&Certificate{HostID: uuid.New(), Port: 443}, nil)

	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

// A certificate whose names change loses the lookup result for the old ones;
// empty new SANs (nmap's ssl-cert) neither count as a change nor replace the
// stored SANs, unless the CN changed.
func TestBannerRepository_UpsertCertificate_NewNamesResetDNSCheck(t *testing.T) {
	db, mock := newMockDB(t)
	mock.ExpectExec(`sans\s+= CASE WHEN certificates\.subject_cn IS DISTINCT FROM EXCLUDED\.subject_cn ` +
		`OR cardinality\(EXCLUDED\.sans\) > 0\s+THEN EXCLUDED\.sans ELSE certificates\.sans END,` +
		`(?s).*dns_names = CASE WHEN \(certificates\.subject_cn IS DISTINCT FROM EXCLUDED\.subject_cn\s+` +
		`OR \(cardinality\(EXCLUDED\.sans\) > 0 ` +
		`AND NOT \(COALESCE\(certificates\.sans, '\{\}'\) @> EXCLUDED\.sans\s+` +
		`AND COALESCE\(certificates\.sans, '\{\}'\) <@ EXCLUDED\.sans\)\)\) ` +
		`THEN '\{\}' ELSE certificates\.dns_names END,\s+` +
		`dns_checked_at = CASE WHEN .+ THEN NULL ELSE certificates\.dns_checked_at END`).
		WillReturnResult(sqlmock.NewResult(0, 1))

	cn := "web.example.com"
	_, err := NewBannerRepository(db).UpsertCertificate(context.Background(), probedIP,
		&Certificate{HostID: uuid.New(), Port: 443, SubjectCN: &cn})

	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── TLSDataStored, ReplaceTLSWithHTTP, ReplaceTLSWithSSH ───────────────────

func TestBannerRepository_TLSDataStored(t *testing.T) {
	db, mock := newMockDB(t)
	hostID := uuid.New()
	mock.ExpectQuery("SELECT EXISTS").WithArgs(hostID, 443, ProtocolTCP, "https").
		WillReturnRows(sqlmock.NewRows([]string{"certificate", "https_banner"}).AddRow(true, false))
	mock.ExpectQuery("SELECT EXISTS").WillReturnError(fmt.Errorf("connection lost"))
	repo := NewBannerRepository(db)

	certificate, httpsBanner, err := repo.TLSDataStored(context.Background(), hostID, 443)
	require.NoError(t, err)
	assert.True(t, certificate)
	assert.False(t, httpsBanner)

	_, _, err = repo.TLSDataStored(context.Background(), hostID, 443)
	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

// A replacement that fails at any step is rolled back.
func TestBannerRepository_ReplaceTLSData_DBErrors(t *testing.T) {
	lost := fmt.Errorf("connection lost")
	one := func(value any) *sqlmock.Rows { return sqlmock.NewRows([]string{"value"}).AddRow(value) }
	done := sqlmock.NewResult(0, 1)
	steps := []struct {
		name string
		ok   func(sqlmock.Sqlmock)
		fail func(sqlmock.Sqlmock)
	}{
		{"begin", func(m sqlmock.Sqlmock) { m.ExpectBegin() },
			func(m sqlmock.Sqlmock) { m.ExpectBegin().WillReturnError(lost) }},
		{"host lock", func(m sqlmock.Sqlmock) { m.ExpectQuery("FROM enrichment_host").WillReturnRows(one(1)) },
			func(m sqlmock.Sqlmock) { m.ExpectQuery("FROM enrichment_host").WillReturnError(lost) }},
		{"certificate delete",
			func(m sqlmock.Sqlmock) { m.ExpectExec("DELETE FROM certificates").WillReturnResult(done) },
			func(m sqlmock.Sqlmock) { m.ExpectExec("DELETE FROM certificates").WillReturnError(lost) }},
		{"newer certificate", func(m sqlmock.Sqlmock) { m.ExpectQuery("FROM certificates").WillReturnRows(one(false)) },
			func(m sqlmock.Sqlmock) { m.ExpectQuery("FROM certificates").WillReturnError(lost) }},
		{"https banner", func(m sqlmock.Sqlmock) { m.ExpectExec("UPDATE port_banners").WillReturnResult(done) },
			func(m sqlmock.Sqlmock) { m.ExpectExec("UPDATE port_banners").WillReturnError(lost) }},
		{"new banner", func(m sqlmock.Sqlmock) { m.ExpectExec("INSERT INTO port_banners").WillReturnResult(done) },
			func(m sqlmock.Sqlmock) { m.ExpectExec("INSERT INTO port_banners").WillReturnError(lost) }},
		{"commit", nil,
			func(m sqlmock.Sqlmock) { m.ExpectCommit().WillReturnError(lost) }},
	}
	for i, step := range steps {
		t.Run(step.name, func(t *testing.T) {
			db, mock := newMockDB(t)
			for _, before := range steps[:i] {
				before.ok(mock)
			}
			step.fail(mock)
			if step.name != "begin" && step.name != "commit" {
				mock.ExpectRollback()
			}
			http := "http"

			_, err := NewBannerRepository(db).ReplaceTLSWithHTTP(context.Background(), "192.0.2.1", time.Now(),
				&PortBanner{HostID: uuid.New(), Port: 443, Protocol: ProtocolTCP, Service: &http})

			require.Error(t, err)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
