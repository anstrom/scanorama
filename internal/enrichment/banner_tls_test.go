package enrichment

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"syscall"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	zgrabhttp_lib "github.com/zmap/zgrab2/lib/http"
	zgrabhttp "github.com/zmap/zgrab2/modules/http"

	"github.com/anstrom/scanorama/internal/db"
)

// expectGrabStart expects grabOne to begin its read and then to look up the port's
// stored TLS data.
func expectGrabStart(mock sqlmock.Sqlmock, certificate, httpsBanner bool) {
	mock.ExpectQuery("pg_current_snapshot").
		WillReturnRows(sqlmock.NewRows([]string{"snapshot"}).AddRow("1:1:"))
	mock.ExpectQuery("SELECT EXISTS .*certificates").
		WillReturnRows(sqlmock.NewRows([]string{"certificate", "https_banner"}).AddRow(certificate, httpsBanner))
}

func expectExtendedProbe(mock sqlmock.Sqlmock, done bool) {
	mock.ExpectQuery("SELECT b.extended_probe_done").
		WillReturnRows(sqlmock.NewRows([]string{"done", "reopened", "service"}).AddRow(done, false, ""))
}

// Only an answer that is not TLS counts as one; every other failure leaves open
// whether the port serves TLS.
func TestHandshakeFailure(t *testing.T) {
	conn, _ := net.Pipe()
	t.Cleanup(func() { _ = conn.Close() })
	badHeader := tls.RecordHeaderError{Conn: conn}
	for name, tc := range map[string]struct {
		err   error
		first string
		want  tlsOutcome
	}{
		"HTTP answer":              {badHeader, "HTTP/", tlsNotSpoken},
		"wrapped":                  {fmt.Errorf("wrap: %w", badHeader), "SSH-2", tlsNotSpoken},
		"unknown content type":     {badHeader, "\x18\x03\x03\x00\x01", tlsNotSpoken},
		"not a TLS version":        {badHeader, "\x16\x7f\x03\x00\x01", tlsNotSpoken},
		"garbage after a record":   {badHeader, "\x16\x03\x03\x00\x04", tlsInconclusive},
		"change_cipher_spec first": {badHeader, "\x14\x03\x03\x00\x01", tlsInconclusive},
		"application data first":   {badHeader, "\x17\x03\x03\x00\x01", tlsInconclusive},
		"fewer than five bytes":    {badHeader, "HTTP", tlsInconclusive},
		"nothing received":         {badHeader, "", tlsInconclusive},
		"SSL 2.0":                  {tls.RecordHeaderError{}, "\x80\x03\x00\x00\x01", tlsInconclusive},
		"alert": {
			&net.OpError{Op: "remote error", Err: tls.AlertError(40)}, "\x15\x03\x03\x00\x02", tlsInconclusive},
		"timeout":                {&net.OpError{Op: "read", Err: os.ErrDeadlineExceeded}, "", tlsInconclusive},
		"reset":                  {&net.OpError{Op: "read", Err: syscall.ECONNRESET}, "", tlsInconclusive},
		"closed":                 {io.EOF, "", tlsInconclusive},
		"closed within a record": {io.ErrUnexpectedEOF, "\x16\x03\x03\x00\x40", tlsInconclusive},
	} {
		assert.Equal(t, tc.want, handshakeFailure(tc.err, []byte(tc.first)), name)
	}
}

// The first bytes are kept however the reads split them.
func TestFirstBytesConn(t *testing.T) {
	client, server := net.Pipe()
	t.Cleanup(func() { _ = client.Close() })
	go func() {
		_, _ = server.Write([]byte("HTTP/1.1 400"))
		_ = server.Close()
	}()
	conn := &firstBytesConn{Conn: client}

	var received []byte
	for buf := make([]byte, 3); ; {
		n, err := conn.Read(buf)
		received = append(received, buf[:n]...)
		if err != nil {
			break
		}
	}

	assert.Equal(t, "HTTP/", string(conn.first))
	assert.Equal(t, "HTTP/1.1 400", string(received))
}

func TestSSHIdentification(t *testing.T) {
	for line, want := range map[string]bool{
		"SSH-2.0-OpenSSH_9.9":                 true,
		"SSH-2.0-OpenSSH_9.9 Debian-1 custom": true,
		"SSH-2.0-Cisco-1.25":                  true,
		"SSH-2.0-Server_1.0 caf\xe9":          true,
		"SSH-2.0-Server_1.0 a\x00b":           false,
		"SSH-2.0-Server\x00_1.0":              false,
		"SSH-2.0-Server_1.0 a\rb":             false,
		"SSH-1.99-Server_1.0":                 true,
		"SSH-1.5-Server_1.0":                  false,
		"SSH-NOT-AN-IDENTIFICATION":           false,
		"SSH-2.0-":                            false,
		"SSH-2.0- comment":                    false,
		"SSH-2.0":                             false,
		"SSH-":                                false,
		"x SSH-2.0-OpenSSH_9.9":               false,
		"":                                    false,
	} {
		assert.Equal(t, want, sshIdentification.MatchString(line), line)
	}
}

// The text is judged as it was read: one that is cut off is not complete.
func TestMalformedSSH(t *testing.T) {
	for text, want := range map[string]bool{
		"SSH-2.0-Server_1.0\r\n":                     false,
		"SSH-2.0-Server_1.0\n":                       false,
		"SSH-2.0-Server_1.0\r\n\x00\x00\x01\x14\x07": false,
		"\r\nSSH-2.0-Server_1.0\r\n":                 false,
		"SSH-2.0-Server_1.0":                         true,
		"SSH-":                                       true,
		"SSH-NOT-AN-IDENTIFICATION\r\n":              true,
		"SSH-2.0-Server_1.0 a\x00b\r\n":              true,
		"SSH-1.5-Server_1.0\r\n":                     true,
		"ssh-2.0-Server_1.0\r\n":                     true,
		"SSH":                                        false,
		"220 mail.example.com ESMTP\r\n":             false,
		"":                                           false,
	} {
		assert.Equal(t, want, malformedSSH(&text), "%q", text)
	}
	assert.False(t, malformedSSH(nil))
}

func TestShowsPlainHTTP(t *testing.T) {
	const port = 8443
	response := func(requestURL string, status int, location string) *zgrabhttp_lib.Response {
		requested, err := url.Parse(requestURL)
		require.NoError(t, err)
		header := zgrabhttp_lib.Header{}
		if location != "" {
			header.Set("Location", location)
		}
		return &zgrabhttp_lib.Response{
			StatusCode: status, Header: header, Request: &zgrabhttp_lib.Request{URL: requested},
		}
	}
	upgrade := func(protocols ...string) *zgrabhttp_lib.Response {
		r := response("http://192.0.2.1:8443/", http.StatusOK, "")
		r.Header["Upgrade"] = protocols
		return r
	}
	const self, selfTLS, other = "http://192.0.2.1:8443/", "https://192.0.2.1:8443/", "https://192.0.2.1/"
	result := func(chain ...*zgrabhttp_lib.Response) *zgrabhttp.Results {
		return &zgrabhttp.Results{RedirectResponseChain: chain[:len(chain)-1], Response: chain[len(chain)-1]}
	}

	for name, tc := range map[string]struct {
		results *zgrabhttp.Results
		port    int
		want    bool
	}{
		"no response":    {&zgrabhttp.Results{}, port, false},
		"page":           {result(response(self, http.StatusOK, "")), port, true},
		"login required": {result(response(self, http.StatusUnauthorized, "")), port, true},
		"not found":      {result(response(self, http.StatusNotFound, "")), port, true},
		"plain request on a TLS port": {
			result(response(self, http.StatusBadRequest, "")), port, false},
		"plain request on a TLS port after a redirect": {
			result(response(self, http.StatusFound, "/login"), response(self, http.StatusBadRequest, "")), port, false},
		"switching protocols":        {result(response(self, http.StatusSwitchingProtocols, "")), port, false},
		"upgrade required":           {result(response(self, http.StatusUpgradeRequired, "")), port, false},
		"offer of TLS":               {result(upgrade("HTTP/2.0, tls/1.2")), port, false},
		"offer in a second header":   {result(upgrade("h2c", "TLS")), port, false},
		"offer of other protocols":   {result(upgrade("h2,h2c", "websocket")), port, true},
		"redirect within plain HTTP": {result(response(self, http.StatusFound, "/login")), port, true},
		"redirect to another TLS port": {
			result(response(self, http.StatusFound, other), response(other, http.StatusOK, "")), port, true},
		"relative redirect on another TLS port": {
			result(response(self, http.StatusFound, other), response(other, http.StatusFound, "/login")), port, true},
		"redirect to https on the port": {result(response(self, http.StatusFound, selfTLS)), port, false},
		"by another name": {
			result(response(self, http.StatusFound, "HTTPS://www.example.com:8443/")), port, false},
		"zero-padded port": {
			result(response(self, http.StatusFound, "https://www.example.com:08443/")), port, false},
		"port above the range":   {result(response(self, http.StatusFound, "https://[::1]:65536/")), port, false},
		"port 0":                 {result(response(self, http.StatusFound, "https://[::1]:0/")), port, false},
		"negative port":          {result(response(self, http.StatusFound, "https://[::1]:-1/")), port, false},
		"last port of the range": {result(response(self, http.StatusFound, "https://[::1]:65535/")), port, true},
		"port with too many digits": {
			result(response(self, http.StatusFound, "https://[::1]:99999999999999999999/")), port, false},
		"on the default port": {
			result(response("http://192.0.2.1:443/", http.StatusFound, other)), 443, false},
		"on the default port, given": {
			result(response("http://192.0.2.1:443/", http.StatusFound, "https://192.0.2.1:443/")), 443, false},
		"to the default port, given": {
			result(response(self, http.StatusFound, "https://192.0.2.1:0443/")), port, true},
		"followed to https on the port": {
			result(response(self, http.StatusFound, selfTLS), response(selfTLS, http.StatusOK, "")), port, false},
		"later in the chain": {
			result(response(self, http.StatusFound, "/login"), response(self, http.StatusFound, selfTLS)), port, false},
		"through another port": {
			result(response(self, http.StatusFound, other), response(other, http.StatusFound, selfTLS)), port, false},
		"unreadable redirect": {result(response(self, http.StatusFound, "https://[")), port, false},
	} {
		assert.Equal(t, tc.want, showsPlainHTTP(tc.results, tc.port), name)
	}
}

func newTLSMockGrabber(t *testing.T) (*BannerGrabber, sqlmock.Sqlmock) {
	t.Helper()
	sqlDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	repo := db.NewBannerRepository(&db.DB{DB: sqlx.NewDb(sqlDB, "sqlmock")})
	catalog := &fakeCatalog{services: map[int]string{443: "https", 636: "ldaps"}}
	return NewBannerGrabber(repo, slog.New(slog.DiscardHandler), "").WithServiceCatalog(catalog), mock
}

// A port shown not to use TLS is not named after the TLS service that usually
// listens there, by a port-only rule or by the port catalog.
func TestStoreGreeting_NamesServiceByTextOnly(t *testing.T) {
	pop3, smtp := "pop3", "SMTP"
	for _, tc := range []struct {
		name string
		port int
		raw  string
		want *string
	}{
		{"port-only rule", 636, "custom greeting", nil},
		{"port catalog", 443, "custom greeting", nil},
		{"fingerprint rule", 443, "220 mail.example.com ESMTP", &smtp},
		{"banner heuristic after a port-only rule", 636, "+OK ready", &pop3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, mock := newTLSMockGrabber(t)
			hostID, anyArg := uuid.New(), sqlmock.AnyArg()
			mock.ExpectExec("INSERT INTO port_banners").
				WithArgs(
					hostID, anyArg, sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), // the read
					anyArg, tc.port, "tcp", tc.raw, tc.want, false, nil,
					nil, nil, nil, nil, nil, sqlmock.AnyArg(), sqlmock.AnyArg(), false,
				).
				WillReturnResult(sqlmock.NewResult(1, 1))

			g.storeGreeting(context.Background(), &plainGrab{
				target: BannerTarget{HostID: hostID}, port: PortInfo{Number: tc.port},
			}, &tc.raw)

			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

// When the stored TLS data cannot be looked up, the port counts as having some.
func TestStoredTLSData_LookupFails(t *testing.T) {
	g, mock := newTLSMockGrabber(t)
	mock.ExpectQuery("SELECT EXISTS").WillReturnError(errors.New("connection lost"))

	stored := g.storedTLSData(context.Background(), BannerTarget{HostID: uuid.New()}, 443)

	assert.Equal(t, tlsData{certificate: true, httpsBanner: true}, stored)
	require.NoError(t, mock.ExpectationsWereMet())
}
