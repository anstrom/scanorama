//go:build integration && !race

package enrichment

import (
	"context"
	"crypto/tls"
	"encoding/asn1"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

const (
	oldCertCN     = "old.example.com"
	oldTLSTitle   = "Old TLS page"
	oldTLSBanner  = "HTTP 200 https - " + oldTLSTitle
	oldRedirect   = "https://192.0.2.10/login"
	oldSSHKey     = "SHA256:old"
	certLifeHours = 24
	sshPort       = 22

	plainPage = "HTTP/1.1 200 OK\r\nContent-Length: 23\r\nConnection: close\r\n\r\n<title>New page</title>"
)

// tlsHost is a host with an address of its own, whose ports are listeners on
// loopback.
type tlsHost struct {
	database *db.DB
	repo     *db.BannerRepository
	target   BannerTarget
}

func newTLSHost(t *testing.T) *tlsHost {
	t.Helper()
	database, target := bannerHostFixture(t)
	return &tlsHost{database: database, repo: db.NewBannerRepository(database), target: target}
}

// grab grabs a port whose listener has the same number.
func (h *tlsHost) grab(pi PortInfo) {
	h.grabFrom(pi, pi.Number)
}

// grabFrom grabs a port that is served by the listener on another one.
func (h *tlsHost) grabFrom(pi PortInfo, listener int) {
	g := NewBannerGrabber(h.repo, newTestLogger(), "")
	g.mapAddr = func(addr string) string {
		_, port, err := net.SplitHostPort(addr)
		if err != nil {
			return addr
		}
		if port == strconv.Itoa(pi.Number) {
			port = strconv.Itoa(listener)
		}
		return net.JoinHostPort("127.0.0.1", port)
	}
	g.grabOne(context.Background(), h.target, pi)
}

// treatAsTLSPort adds a listener's random port to tlsPorts for one test.
func treatAsTLSPort(t *testing.T, port int) {
	t.Helper()
	require.False(t, tlsPorts[port])
	tlsPorts[port] = true
	t.Cleanup(func() { delete(tlsPorts, port) })
}

// forEachPortKind runs grab in parallel subtests, for a listener on a TLS port
// and for one on another port. The ports are registered before any subtest
// starts, so the grabs only read tlsPorts.
func forEachPortKind(
	t *testing.T, name string, start func(*testing.T) string, grab func(t *testing.T, port int),
) {
	t.Helper()
	for kind, isTLSPort := range map[string]bool{"TLS port": true, "other port": false} {
		_, port := splitAddr(t, start(t))
		if isTLSPort {
			treatAsTLSPort(t, port)
		}
		t.Run(name+"/"+kind, func(t *testing.T) {
			t.Parallel()
			grab(t, port)
		})
	}
}

// startConnServer calls handle for each connection to a loopback listener.
func startConnServer(handle func(net.Conn)) func(*testing.T) string {
	return func(t *testing.T) string {
		t.Helper()
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		t.Cleanup(func() { _ = ln.Close() })
		go func() {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				go func() {
					defer func() { _ = conn.Close() }()
					handle(conn)
				}()
			}
		}()
		return ln.Addr().String()
	}
}

// startPlainHTTP serves plain HTTP. Go's server answers a TLS handshake with a
// plain 400, so it shows that it does not speak TLS.
func startPlainHTTP(handler http.HandlerFunc) func(*testing.T) string {
	return func(t *testing.T) string {
		t.Helper()
		srv := httptest.NewServer(handler)
		t.Cleanup(srv.Close)
		return srv.Listener.Addr().String()
	}
}

// startHTTPUnlessTLS serves a plain HTTP page, but hands a connection that
// starts a TLS handshake to onHello.
func startHTTPUnlessTLS(onHello func(net.Conn)) func(*testing.T) string {
	return startConnServer(func(conn net.Conn) {
		first := make([]byte, 1)
		if _, err := conn.Read(first); err != nil {
			return
		}
		if first[0] == 0x16 { // a TLS handshake record
			onHello(&prependByteConn{Conn: conn, b: first[0]})
			return
		}
		_, _ = conn.Read(make([]byte, bannerReadBytes))
		_, _ = io.WriteString(conn, plainPage)
	})
}

func servePage(w http.ResponseWriter, _ *http.Request) {
	_, _ = w.Write([]byte("<title>New page</title>"))
}

// serveUpgrade serves a page with an Upgrade header.
func serveUpgrade(status int, protocols string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Connection", "upgrade")
		w.Header().Set("Upgrade", protocols)
		w.WriteHeader(status)
	}
}

func serveStatus(status int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }
}

// greet sends text at once and then waits for the client to leave.
func greet(text string) func(net.Conn) {
	return func(conn net.Conn) {
		_, _ = io.WriteString(conn, text)
		_, _ = io.Copy(io.Discard, conn)
	}
}

// firstRecordConn sends only the first TLS record written to it.
type firstRecordConn struct {
	net.Conn
	sent bool
}

func (c *firstRecordConn) Write(b []byte) (int, error) {
	if !c.sent {
		c.sent = true
		const header = 5
		if _, err := c.Conn.Write(b[:header+int(b[3])<<8+int(b[4])]); err != nil {
			return 0, err
		}
	}
	return len(b), nil
}

func (h *tlsHost) storeCertificate(t *testing.T, port int, cn string) {
	t.Helper()
	raw, version := "TLS 1.3 CN="+cn, tlsVersion13
	notAfter := time.Now().Add(certLifeHours * time.Hour)
	held, err := h.repo.UpsertCertificate(context.Background(), h.target.IP, &db.Certificate{
		HostID: h.target.HostID, Port: port, SubjectCN: &cn, SANs: []string{cn},
		NotAfter: &notAfter, TLSVersion: &version, RawBanner: &raw,
	})
	assert.NoError(t, err)
	assert.True(t, held)
}

// storeOldTLSData stores what a banner grab left behind when the port served
// HTTPS: the certificate and the https banner with its HTTP fields.
func (h *tlsHost) storeOldTLSData(t *testing.T, port int) {
	t.Helper()
	h.storeCertificate(t, port, oldCertCN)
	banner, service, title, redirect, status := oldTLSBanner, serviceHTTPS, oldTLSTitle, oldRedirect, int16(200)
	requireHeld(t)(h.repo.UpsertPortBanner(context.Background(), h.target.IP, &db.PortBanner{
		HostID: h.target.HostID, Port: port, Protocol: db.ProtocolTCP, RawBanner: &banner, Service: &service,
		HTTPTitle: &title, HTTPRedirect: &redirect, HTTPStatusCode: &status,
	}))
}

// storeNSECertificate stores a certificate the way nmap's ssl-cert script
// does: without the grabber's TLS version and banner.
func (h *tlsHost) storeNSECertificate(t *testing.T, port int) {
	t.Helper()
	cn := oldCertCN
	requireHeld(t)(h.repo.UpsertCertificate(context.Background(), h.target.IP, &db.Certificate{
		HostID: h.target.HostID, Port: port, SubjectCN: &cn,
	}))
}

// storedPort returns the port's certificate and banner, nil when missing.
func (h *tlsHost) storedPort(t *testing.T, port int) (cert *db.Certificate, banner *db.PortBanner) {
	t.Helper()
	ctx := context.Background()
	certs, err := h.repo.ListCertificates(ctx, h.target.HostID)
	require.NoError(t, err)
	for _, c := range certs {
		if c.Port == port {
			cert = c
		}
	}
	banners, err := h.repo.ListPortBanners(ctx, h.target.HostID)
	require.NoError(t, err)
	for _, b := range banners {
		if b.Port == port {
			banner = b
		}
	}
	return cert, banner
}

func (h *tlsHost) requireCertificate(t *testing.T, port int, cn string) {
	t.Helper()
	cert, _ := h.storedPort(t, port)
	require.NotNil(t, cert, "the certificate must stay")
	require.NotNil(t, cert.SubjectCN)
	assert.Equal(t, cn, *cert.SubjectCN)
}

func (h *tlsHost) requireOldBanner(t *testing.T, port int) {
	t.Helper()
	_, banner := h.storedPort(t, port)
	require.NotNil(t, banner, "the banner must stay")
	require.NotNil(t, banner.RawBanner)
	assert.Equal(t, oldTLSBanner, *banner.RawBanner)
	require.NotNil(t, banner.Service)
	assert.Equal(t, serviceHTTPS, *banner.Service)
}

// requireReplaced checks that nothing of the old TLS data is left and that the
// port has a banner with the given service.
func (h *tlsHost) requireReplaced(t *testing.T, port int, service string) *db.PortBanner {
	t.Helper()
	cert, banner := h.storedPort(t, port)
	assert.Nil(t, cert, "the certificate must be removed")
	require.NotNil(t, banner)
	require.NotNil(t, banner.Service)
	assert.Equal(t, service, *banner.Service)
	if banner.HTTPTitle != nil {
		assert.NotEqual(t, oldTLSTitle, *banner.HTTPTitle)
	}
	if banner.HTTPRedirect != nil {
		assert.NotEqual(t, oldRedirect, *banner.HTTPRedirect)
	}
	return banner
}

// A port that served HTTPS and now serves plain HTTP ends with no certificate
// and an HTTP banner, whichever way the grab reaches it (#1901).
func TestGrabOne_PlainHTTPReplacesTLSData(t *testing.T) {
	for _, tc := range []struct {
		name      string
		tlsPort   bool
		service   string
		extended  bool
		probeDone bool
	}{
		{name: "TLS port", tlsPort: true},
		{name: "HTTP service", service: "http"},
		{name: "extended probe", extended: true},
		{name: "extended probe already done", extended: true, probeDone: true},
		{name: "other service", service: "pcsync-https"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTLSHost(t)
			ctx := context.Background()
			_, port := splitAddr(t, startPlainHTTP(servePage)(t))
			if tc.tlsPort {
				treatAsTLSPort(t, port)
			}
			h.storeOldTLSData(t, port)
			if tc.probeDone {
				requireHeld(t)(h.repo.MarkExtendedProbeDone(ctx, h.target.HostID, h.target.IP, port, db.EvidenceRead{}))
			}

			h.grab(PortInfo{Number: port, Service: tc.service, AllowExtendedProbe: tc.extended})

			banner := h.requireReplaced(t, port, serviceHTTP)
			require.NotNil(t, banner.RawBanner)
			assert.Equal(t, "HTTP 200 http - New page", *banner.RawBanner)
			assert.Nil(t, banner.HTTPRedirect)

			expiring, err := h.repo.ListExpiringCertificatesWithHosts(ctx, 30)
			require.NoError(t, err)
			for _, c := range expiring {
				assert.NotEqual(t, h.target.HostID.String(), c.HostID, "still on the expiring list")
			}
		})
	}
}

// Any plain HTTP answer but a 400 or a redirect back to TLS, and an SSH
// identification, replace the TLS data after a handshake that was not TLS. It
// does not matter who stored the certificate: neither protocol has STARTTLS.
func TestGrabOne_PlainProtocolReplacesTLSData(t *testing.T) {
	destination := httptest.NewTLSServer(serveStatus(http.StatusBadRequest))
	t.Cleanup(destination.Close)
	_, otherTLSPort := splitAddr(t, destination.Listener.Addr().String())
	redirectToOtherPort := func(w http.ResponseWriter, r *http.Request) {
		host, _, _ := net.SplitHostPort(r.Host)
		http.Redirect(w, r, "https://"+net.JoinHostPort(host, strconv.Itoa(otherTLSPort))+"/",
			http.StatusMovedPermanently)
	}
	// Closes the connection after its identification line.
	const sshGreeting = "SSH-2.0-OpenSSH_99.1p1 Ubuntu-5ubuntu42"
	refusingSSH := startConnServer(func(conn net.Conn) {
		_, _ = io.WriteString(conn, sshGreeting+"\r\n")
		_, _ = conn.Read(make([]byte, 1))
	})
	for _, tc := range []struct {
		name, service string
		start         func(*testing.T) string
		want, wantRaw string
	}{
		{"HTTP 200", serviceHTTP, startPlainHTTP(servePage), serviceHTTP, "HTTP 200 http - New page"},
		{"HTTP 301 to another port", serviceHTTP, startPlainHTTP(redirectToOtherPort), serviceHTTP, "HTTP 301 http"},
		{"HTTP 401", serviceHTTP, startPlainHTTP(serveStatus(http.StatusUnauthorized)), serviceHTTP, "HTTP 401 http"},
		{"HTTP 404", serviceHTTP, startPlainHTTP(serveStatus(http.StatusNotFound)), serviceHTTP, "HTTP 404 http"},
		{"HTTP that offers HTTP/2", serviceHTTP, startPlainHTTP(serveUpgrade(http.StatusOK, "h2,h2c")),
			serviceHTTP, "HTTP 200 http"},
		{"SSH", serviceSSH, startSSHServer, serviceSSH, ""},
		{"SSH without a service name", "", startSSHServer, serviceSSH, ""},
		{"SSH that ends after its identification", serviceSSH, refusingSSH, serviceSSH, sshGreeting},
	} {
		forEachPortKind(t, tc.name, tc.start, func(t *testing.T, port int) {
			for name, store := range map[string]func(*tlsHost){
				"grabber": func(h *tlsHost) { h.storeOldTLSData(t, port) },
				"nmap":    func(h *tlsHost) { h.storeNSECertificate(t, port) },
			} {
				h := newTLSHost(t)
				store(h)

				h.grab(PortInfo{Number: port, Service: tc.service, AllowExtendedProbe: true})

				banner := h.requireReplaced(t, port, tc.want)
				if tc.wantRaw != "" {
					require.NotNil(t, banner.RawBanner, name)
					assert.Equal(t, tc.wantRaw, *banner.RawBanner, name)
				}
				if tc.want == serviceSSH {
					assert.Nil(t, banner.HTTPStatusCode, name)
				}
			}
		})
	}
}

// Without both a handshake that was not TLS and an answer in a protocol that
// has no TLS upgrade, the stored certificate and banner stay.
func TestGrabOne_KeepsTLSDataWithoutEvidence(t *testing.T) {
	// failingTLS serves TLS that never completes a handshake.
	failingTLS := func(config *tls.Config) func(*testing.T) string {
		return startConnServer(func(conn net.Conn) { _ = tls.Server(conn, config).Handshake() })
	}
	redirectToSelf := func(path string) func(*testing.T) string {
		return startPlainHTTP(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != path {
				http.Redirect(w, r, path, http.StatusFound)
				return
			}
			http.Redirect(w, r, "https://"+r.Host+"/", http.StatusMovedPermanently)
		})
	}
	redirectTo := func(location string) func(*testing.T) string {
		return startPlainHTTP(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", location)
			w.WriteHeader(http.StatusFound)
		})
	}
	silent := func(conn net.Conn) { _, _ = io.Copy(io.Discard, conn) }
	// answer sends data once the client has sent its ClientHello.
	answer := func(data string) func(net.Conn) {
		return func(conn net.Conn) {
			_, _ = conn.Read(make([]byte, 1))
			_, _ = conn.Read(make([]byte, bannerReadBytes))
			greet(data)(conn)
		}
	}
	cert := certWithCN(t, asn1.TagUTF8String, oldCertCN, oldCertCN)
	for _, tc := range []struct {
		name  string
		start func(*testing.T) string
	}{
		// The handshake is answered in plain text, but nothing rules out TLS.
		{"HTTP 400", startPlainHTTP(serveStatus(http.StatusBadRequest))},
		{"redirect to https on the port", redirectToSelf("/")},
		{"redirect chain to https on the port", redirectToSelf("/login")},
		{"redirect to https on the zero-padded port", startPlainHTTP(func(w http.ResponseWriter, r *http.Request) {
			_, port, _ := net.SplitHostPort(r.Host)
			http.Redirect(w, r, "https://www.example.com:0"+port+"/", http.StatusFound)
		})},
		{"redirect to https on port 65536", redirectTo("https://[::1]:65536/")},
		{"redirect to https on port 0", redirectTo("https://[::1]:0/")},
		{"redirect to https on a negative port", redirectTo("https://[::1]:-1/")},
		{"HTTP 426", startPlainHTTP(serveStatus(http.StatusUpgradeRequired))},
		{"HTTP 101", startPlainHTTP(serveUpgrade(http.StatusSwitchingProtocols, "websocket"))},
		{"HTTP 200 that offers TLS", startPlainHTTP(serveUpgrade(http.StatusOK, "TLS/1.2, HTTP/1.1"))},
		{"unidentified greeting", startConnServer(greet("custom protocol 1.0\r\n"))},
		{"binary answer", startConnServer(func(conn net.Conn) {
			if _, err := conn.Read(make([]byte, 1)); err == nil {
				greet("\x00\x01\x02\x03\x04\x05\x06\x07")(conn)
			}
		})},

		// The handshake proves nothing, so a plain page does not count.
		{"handshake timeout, then HTTP 200", startHTTPUnlessTLS(silent)},
		{"handshake reset, then HTTP 200", startHTTPUnlessTLS(func(conn net.Conn) {
			if tcp, ok := conn.(*prependByteConn).Conn.(*net.TCPConn); ok {
				_ = tcp.SetLinger(0)
			}
		})},
		{"handshake closed, then HTTP 200", startHTTPUnlessTLS(func(net.Conn) {})},
		{"stall after ServerHello, then HTTP 200", startHTTPUnlessTLS(func(conn net.Conn) {
			_ = tls.Server(&firstRecordConn{Conn: conn}, &tls.Config{Certificates: []tls.Certificate{cert}}).Handshake()
		})},
		{"garbage after a TLS record, then HTTP 200", startHTTPUnlessTLS(
			// The first four bytes of a ServerHello in a record of their own.
			answer("\x16\x03\x03\x00\x04\x02\x00\x00\x50" + "not a TLS record"))},
		{"SSL 2.0 error, then HTTP 200", startHTTPUnlessTLS(answer("\x80\x03\x00\x00\x01"))},
		{"cut within the first record, then HTTP 200", startHTTPUnlessTLS(func(conn net.Conn) {
			_, _ = io.WriteString(conn, "HTT")
		})},

		// Nothing to go by at all.
		{"connection refused", func(t *testing.T) string {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			defer func() { _ = ln.Close() }()
			return ln.Addr().String()
		}},
		{"timeout", startConnServer(silent)},

		// The handshake fails within TLS.
		{"TLS alert", failingTLS(&tls.Config{
			GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
				return nil, errors.New("no certificate for this name")
			},
		})},
		{"unsupported cipher", failingTLS(&tls.Config{
			Certificates: []tls.Certificate{cert}, MaxVersion: tls.VersionTLS12,
			CipherSuites: []uint16{tls.TLS_RSA_WITH_AES_128_CBC_SHA},
		})},
		{"client certificate required", failingTLS(&tls.Config{
			Certificates: []tls.Certificate{cert}, MaxVersion: tls.VersionTLS12,
			ClientAuth: tls.RequireAnyClientCert,
		})},
	} {
		forEachPortKind(t, tc.name, tc.start, func(t *testing.T, port int) {
			h := newTLSHost(t)
			h.storeOldTLSData(t, port)

			h.grab(PortInfo{Number: port, Service: serviceHTTP})

			h.requireCertificate(t, port, oldCertCN)
			h.requireOldBanner(t, port)
		})
	}
}

// Text that starts like an SSH identification line but is not one of SSH 2.0
// keeps the stored certificate and https banner, whatever nmap names the port. It
// is not labeled ssh when only a certificate is stored.
func TestGrabOne_KeepsTLSDataWithoutSSHIdentification(t *testing.T) {
	// send sends text and leaves the client a moment to read it.
	send := func(text string) func(*testing.T) string {
		return startConnServer(func(conn net.Conn) {
			_ = conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
			greet(text)(conn)
		})
	}
	for _, tc := range []struct {
		name  string
		start func(*testing.T) string
	}{
		{"malformed", send("SSH-NOT-AN-IDENTIFICATION\r\n")},
		{"SSH 1", send("SSH-1.5-Old_1.0\r\n")},
		{"unterminated", send("SSH-")},
		{"cut", send("SSH-2.0-Open")},
		{"with a NUL", send("SSH-2.0-Open_1.0 a\x00b\r\n")},
	} {
		// A port outside tlsPorts gets no handshake when nmap says smtp.
		for _, service := range []string{"", serviceSSH, serviceSMTP} {
			forEachPortKind(t, tc.name+" "+service, tc.start, func(t *testing.T, port int) {
				// A built-in fingerprint names any "SSH-" text on port 22.
				for _, number := range []int{port, sshPort} {
					h := newTLSHost(t)
					h.storeOldTLSData(t, number)
					h.grabFrom(PortInfo{Number: number, Service: service}, port)
					h.requireCertificate(t, number, oldCertCN)
					h.requireOldBanner(t, number)

					h = newTLSHost(t)
					h.storeNSECertificate(t, number)
					h.grabFrom(PortInfo{Number: number, Service: service}, port)
					h.requireCertificate(t, number, oldCertCN)
					_, banner := h.storedPort(t, number)
					require.NotNil(t, banner)
					assert.Nil(t, banner.Service)
				}
			})
		}
	}
}

// A service that greets in plain text may serve its certificate through
// STARTTLS. The certificate stays, and the banner shows the greeting.
func TestGrabOne_KeepsCertificateOfGreetingService(t *testing.T) {
	for _, tc := range []struct{ name, service, greeting, want string }{
		{"SMTP", "smtp", "220 mail.example.com ESMTP\r\n", "SMTP"},
		{"SMTP without a service name", "", "220 mail.example.com ESMTP\r\n", "SMTP"},
		{"IMAP", "imap", "* OK ready\r\n", serviceIMAP},
		{"POP3", "pop3", "+OK ready\r\n", servicePOP3},
		{"FTP", "ftp", "220 ProFTPD ftp server\r\n", serviceFTP},
	} {
		forEachPortKind(t, tc.name, startConnServer(greet(tc.greeting)), func(t *testing.T, port int) {
			h := newTLSHost(t)
			h.storeOldTLSData(t, port)

			h.grab(PortInfo{Number: port, Service: tc.service})

			h.requireCertificate(t, port, oldCertCN)
			_, banner := h.storedPort(t, port)
			require.NotNil(t, banner)
			require.NotNil(t, banner.Service)
			assert.Equal(t, tc.want, *banner.Service)
		})
	}
}

// A port outside tlsPorts that nmap names after a service with a TLS upgrade is
// grabbed in plain text, without a handshake, also when an https banner is stored.
func TestGrabOne_GrabsUpgradeServiceOverHTTPSBanner(t *testing.T) {
	for _, tc := range []struct{ name, service, greeting, want string }{
		{"mail", serviceSMTP, "220 mail.example.com ESMTP", "SMTP"},
		{"FTP", serviceFTP, "220 ProFTPD ftp server", serviceFTP},
		{"SSH identification", serviceSMTP, "SSH-2.0-Server_1.0", serviceSSH},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			received := make(chan int64, 1)
			_, port := splitAddr(t, startConnServer(func(conn net.Conn) {
				_, _ = io.WriteString(conn, tc.greeting+"\r\n")
				n, _ := io.Copy(io.Discard, conn)
				received <- n
			})(t))
			h := newTLSHost(t)
			h.storeOldTLSData(t, port)

			h.grab(PortInfo{Number: port, Service: tc.service})

			h.requireCertificate(t, port, oldCertCN)
			_, banner := h.storedPort(t, port)
			require.NotNil(t, banner)
			require.NotNil(t, banner.RawBanner)
			assert.Equal(t, tc.greeting, *banner.RawBanner)
			require.NotNil(t, banner.Service)
			assert.Equal(t, tc.want, *banner.Service)
			select {
			case n := <-received:
				assert.Zero(t, n, "the port must not get a handshake")
			case <-time.After(5 * time.Second):
				t.Error("the port was not grabbed")
			}
		})
	}
}

// A port outside tlsPorts that still serves TLS gets its certificate refreshed,
// although it also answers plain HTTP requests, with a 400.
func TestGrabOne_RefreshesCertificateOfHTTPSServerProbedAsHTTP(t *testing.T) {
	h := newTLSHost(t)
	cert := certWithCN(t, asn1.TagUTF8String, "new.example.com", "new.example.com")
	_, port := splitAddr(t, startTLSServerWith(t, cert, tls.VersionTLS12, tls.VersionTLS13))
	h.storeNSECertificate(t, port)

	h.grab(PortInfo{Number: port, Service: "http"})

	h.requireCertificate(t, port, "new.example.com")
	_, banner := h.storedPort(t, port)
	require.NotNil(t, banner)
	assert.Equal(t, serviceHTTPS, *banner.Service)
}

// What happens to the stored data while a port is grabbed decides whether the
// grab may still replace it.
func TestGrabOne_ChangesDuringTheGrab(t *testing.T) {
	// grabDuring runs change while the port answers a plain HTTP request.
	grabDuring := func(t *testing.T, change func(h *tlsHost, port int)) (*tlsHost, int) {
		h := newTLSHost(t)
		var port int
		_, port = splitAddr(t, startPlainHTTP(func(w http.ResponseWriter, r *http.Request) {
			change(h, port)
			servePage(w, r)
		})(t))
		h.storeOldTLSData(t, port)
		h.grab(PortInfo{Number: port, Service: "http"})
		return h, port
	}
	exec := func(t *testing.T, h *tlsHost, query string) {
		_, err := h.database.ExecContext(context.Background(), query, h.target.HostID)
		assert.NoError(t, err)
	}

	t.Run("a scan stores a certificate", func(t *testing.T) {
		h, port := grabDuring(t, func(h *tlsHost, port int) { h.storeCertificate(t, port, "new.example.com") })
		h.requireCertificate(t, port, "new.example.com")
		h.requireOldBanner(t, port)
	})
	t.Run("nmap's title is stored", func(t *testing.T) {
		title := "Title from nmap"
		h, port := grabDuring(t, func(h *tlsHost, port int) {
			held, err := h.repo.UpsertNSEPortData(context.Background(), h.target.IP, &db.PortBanner{
				HostID: h.target.HostID, Port: port, Protocol: db.ProtocolTCP, HTTPTitle: &title,
			})
			assert.NoError(t, err)
			assert.True(t, held)
		})
		h.requireReplaced(t, port, serviceHTTP)
	})
	t.Run("the host moves to another address", func(t *testing.T) {
		h, port := grabDuring(t, func(h *tlsHost, _ int) {
			exec(t, h, `UPDATE hosts SET ip_address = ip_address + 1 WHERE id = $1`)
		})
		h.requireCertificate(t, port, oldCertCN)
		h.requireOldBanner(t, port)
	})
	t.Run("another device takes the address", func(t *testing.T) {
		h, port := grabDuring(t, func(h *tlsHost, _ int) {
			exec(t, h, `UPDATE hosts SET ip_vacated = TRUE WHERE id = $1`)
		})
		h.requireCertificate(t, port, oldCertCN)
		h.requireOldBanner(t, port)
	})
}
