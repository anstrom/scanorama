//go:build integration && !race

package enrichment

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

const guessedTestService = "example-application"

func TestGuessedWebService(t *testing.T) {
	for _, tc := range []struct {
		name, service, method string
		tls, wantBanner       bool
	}{
		{"guessed HTTPS", guessedTestService, "table", true, true},
		{"guessed HTTP", guessedTestService, "table", false, true},
		{"guessed http on TLS", serviceHTTP, "table", true, true},
		{"detected service", guessedTestService, "probed", false, false},
		{"unspecified method", guessedTestService, "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTLSHost(t)
			handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, "<title>Example console</title>")
			})
			var address string
			if tc.tls {
				address = startTLSSniffingPage(t, "Example console")
			} else {
				address = startPlainHTTP(handler)(t)
			}
			_, port := splitAddr(t, address)
			h.grab(PortInfo{Number: port, Service: tc.service, ServiceMethod: tc.method, AllowExtendedProbe: true})

			cert, banner := h.storedPort(t, port)
			if tc.wantBanner {
				require.NotNil(t, banner)
				require.NotNil(t, banner.HTTPTitle)
				assert.Equal(t, "Example console", *banner.HTTPTitle)
				assert.False(t, banner.ServiceGuessed)
			} else {
				assert.Nil(t, banner)
			}
			assert.Equal(t, tc.tls, cert != nil)
		})
	}
}

func TestPrinterPortIsPassive(t *testing.T) {
	for _, tc := range []struct {
		port            int
		service, method string
	}{
		{9100, "", ""}, {9100, guessedTestService, "table"}, {9100, serviceSSH, "probed"},
		{9101, "", ""}, {9102, "", ""}, {9103, "", ""}, {9104, "", ""}, {9105, "", ""}, {9106, "", ""}, {9107, "", ""},
		{102, serviceHTTP, "probed"}, {502, serviceHTTP, "probed"}, {44818, serviceHTTP, "probed"},
	} {
		t.Run(strconv.Itoa(tc.port)+"/"+tc.method+"/"+tc.service, func(t *testing.T) {
			t.Parallel()
			h := newTLSHost(t)
			received := make(chan []byte, 8)
			addr := startConnServer(func(conn net.Conn) {
				data, _ := io.ReadAll(conn)
				received <- data
			})(t)
			_, listener := splitAddr(t, addr)
			h.storeOldTLSData(t, tc.port)
			h.grabFrom(PortInfo{Number: tc.port, Service: tc.service, ServiceMethod: tc.method,
				AllowExtendedProbe: true}, listener)

			select {
			case payload := <-received:
				assert.Empty(t, payload)
			case <-time.After(time.Second):
				t.Fatal("expected a passive connection")
			}
			done, err := h.repo.IsExtendedProbeDone(t.Context(), h.target.HostID, tc.port)
			require.NoError(t, err)
			assert.False(t, done)
			h.requireOldBanner(t, tc.port)
		})
	}
}

func TestGuessedPortPlainReadDoesNotMarkExtendedProbeDone(t *testing.T) {
	h := newTLSHost(t)
	addr := startConnServer(func(conn net.Conn) {
		_, _ = io.WriteString(conn, "example greeting\r\n")
	})(t)
	_, port := splitAddr(t, addr)
	portInfo := PortInfo{Number: port, Service: guessedTestService, ServiceMethod: "table"}
	h.grab(portInfo)
	done, err := h.repo.IsExtendedProbeDone(context.Background(), h.target.HostID, port)
	require.NoError(t, err)
	assert.False(t, done, "a plain read must leave the extended check pending")

	portInfo.AllowExtendedProbe = true
	h.grab(portInfo)
	done, err = h.repo.IsExtendedProbeDone(context.Background(), h.target.HostID, port)
	require.NoError(t, err)
	assert.True(t, done)
}

func TestGuessedHTTPSRefreshAndReplacement(t *testing.T) {
	h := newTLSHost(t)
	const port = 8006
	pi := PortInfo{Number: port, Service: guessedTestService, ServiceMethod: "table", AllowExtendedProbe: true}
	for _, title := range []string{"first.example.test", "renewed.example.test"} {
		_, listener := splitAddr(t, startTLSSniffingPage(t, title))
		h.grabFrom(pi, listener)
		cert, banner := h.storedPort(t, port)
		require.NotNil(t, cert)
		require.NotNil(t, cert.SubjectCN)
		assert.Equal(t, title, *cert.SubjectCN)
		require.NotNil(t, banner)
		require.NotNil(t, banner.HTTPTitle)
		assert.Equal(t, title, *banner.HTTPTitle)
	}
	_, listener := splitAddr(t, startPlainHTTP(servePage)(t))
	h.grabFrom(pi, listener)
	h.requireReplaced(t, port, serviceHTTP)
}

func TestGuessedFixedTLSPortsKeepLegacyHandling(t *testing.T) {
	tlsGreeting := func(t *testing.T) string {
		t.Helper()
		addr, _ := startTLSServer(t)
		return addr
	}
	for _, tc := range []struct {
		port       int
		want       string
		start      func(*testing.T) string
		replaceTLS bool
	}{
		{443, serviceHTTP, startPlainHTTP(servePage), true},
		{443, serviceSSH, startSSHServer, true},
		{465, serviceHTTPS, tlsGreeting, false},
		{993, serviceHTTPS, tlsGreeting, false},
	} {
		t.Run(strconv.Itoa(tc.port)+"/"+tc.want, func(t *testing.T) {
			h := newTLSHost(t)
			if tc.replaceTLS {
				h.storeOldTLSData(t, tc.port)
			}
			_, listener := splitAddr(t, tc.start(t))
			h.grabFrom(PortInfo{Number: tc.port, Service: guessedTestService, ServiceMethod: "table"}, listener)
			if tc.replaceTLS {
				h.requireReplaced(t, tc.port, tc.want)
				return
			}
			cert, banner := h.storedPort(t, tc.port)
			require.NotNil(t, cert)
			require.NotNil(t, banner)
			assert.Equal(t, tc.want, *banner.Service)
		})
	}
}

func TestGuessedHTTPStoresBadRequest(t *testing.T) {
	h := newTLSHost(t)
	_, port := splitAddr(t, startPlainHTTP(serveStatus(http.StatusBadRequest))(t))
	h.grab(PortInfo{Number: port, Service: serviceHTTP, ServiceMethod: "table", AllowExtendedProbe: true})
	cert, banner := h.storedPort(t, port)
	assert.Nil(t, cert)
	require.NotNil(t, banner)
	require.NotNil(t, banner.HTTPStatusCode)
	assert.EqualValues(t, http.StatusBadRequest, *banner.HTTPStatusCode)
	done, err := h.repo.IsExtendedProbeDone(t.Context(), h.target.HostID, port)
	require.NoError(t, err)
	assert.False(t, done)
}

func TestAmbiguousHTTPResponseFindsTLS(t *testing.T) {
	for _, tc := range []struct {
		name, service string
		refresh       bool
	}{
		{"unnamed", "", false},
		{"table guess", guessedTestService, false},
		{"guessed HTTP", serviceHTTP, false},
		{"recorded HTTP", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTLSHost(t)
			const port = 8006
			pi := PortInfo{Number: port, Service: tc.service, ServiceMethod: "table", AllowExtendedProbe: true}
			if tc.refresh {
				_, listener := splitAddr(t, startPlainHTTP(servePage)(t))
				h.grabFrom(pi, listener)
				h.requireReplaced(t, port, serviceHTTP)
			}
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, "<title>Example console</title>")
			}))
			t.Cleanup(server.Close)
			_, listener := splitAddr(t, server.Listener.Addr().String())
			h.grabFrom(pi, listener)
			assertTLSConsole(t, h, port)
			if tc.service != serviceHTTP {
				status, err := h.repo.ExtendedProbeStatus(t.Context(), h.target.HostID, h.target.IP, port)
				require.NoError(t, err)
				assert.Equal(t, serviceHTTPS, status.Service)
			}
		})
	}
}

func TestHTTPRedirectDistinguishesTLSOnSameAndOtherPort(t *testing.T) {
	const port = 8006
	for _, samePort := range []bool{true, false} {
		t.Run("same-port="+strconv.FormatBool(samePort), func(t *testing.T) {
			h := newTLSHost(t)
			var plainRequests atomic.Int32
			destination := port
			if !samePort {
				_, destination = splitAddr(t, startHTTPSServer(t))
			}
			address := startMixedTLSPage(t, "Example console", func(conn net.Conn) {
				req, err := http.ReadRequest(bufio.NewReader(conn))
				if err != nil {
					return
				}
				_ = req.Body.Close()
				plainRequests.Add(1)
				_, _ = fmt.Fprintf(conn, "HTTP/1.1 301 Moved Permanently\r\n"+
					"Location: https://%s/\r\nContent-Length: 0\r\nConnection: close\r\n\r\n",
					net.JoinHostPort(h.target.IP, strconv.Itoa(destination)))
			})
			_, listener := splitAddr(t, address)
			h.grabFrom(PortInfo{Number: port, AllowExtendedProbe: true}, listener)
			assert.EqualValues(t, 1, plainRequests.Load())
			if samePort {
				assertTLSConsole(t, h, port)
				return
			}
			banner := h.requireReplaced(t, port, serviceHTTP)
			require.NotNil(t, banner.HTTPStatusCode)
			assert.EqualValues(t, http.StatusMovedPermanently, *banner.HTTPStatusCode)
		})
	}
}

func assertTLSConsole(t *testing.T, h *tlsHost, port int) {
	t.Helper()
	cert, banner := h.storedPort(t, port)
	require.NotNil(t, cert)
	require.NotNil(t, banner)
	require.NotNil(t, banner.Service)
	require.NotNil(t, banner.HTTPTitle)
	assert.Equal(t, serviceHTTPS, *banner.Service)
	assert.Equal(t, "Example console", *banner.HTTPTitle)
}

func TestTransientFailureKeepsDiscoveredWebProtocol(t *testing.T) {
	for _, tc := range []struct {
		port    int
		service string
	}{
		{8006, serviceHTTPS},
		{3000, serviceHTTP},
	} {
		t.Run(tc.service, func(t *testing.T) {
			h := newTLSHost(t)
			pi := PortInfo{
				Number: tc.port, ServiceMethod: "table", Service: guessedTestService, AllowExtendedProbe: true,
			}
			readPage := func(title string) (*db.Certificate, *db.PortBanner) {
				server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					_, _ = io.WriteString(w, "<title>"+title+"</title>")
				}))
				if tc.service == serviceHTTPS {
					server.StartTLS()
				} else {
					server.Start()
				}
				t.Cleanup(server.Close)
				_, listener := splitAddr(t, server.Listener.Addr().String())
				h.grabFrom(pi, listener)
				cert, banner := h.storedPort(t, tc.port)
				require.NotNil(t, banner)
				require.NotNil(t, banner.HTTPTitle)
				assert.Equal(t, title, *banner.HTTPTitle)
				assert.Equal(t, tc.service == serviceHTTPS, cert != nil)
				return cert, banner
			}
			cert, banner := readPage("First page")
			address := startConnServer(func(conn net.Conn) {
				if tc.service == serviceHTTPS {
					replyBadRequestToPlainClient(conn)
				}
			})(t)
			_, listener := splitAddr(t, address)
			h.grabFrom(pi, listener)
			keptCert, keptBanner := h.storedPort(t, tc.port)
			assert.Equal(t, cert, keptCert)
			assert.Equal(t, banner, keptBanner)
			status, err := h.repo.ExtendedProbeStatus(t.Context(), h.target.HostID, h.target.IP, tc.port)
			require.NoError(t, err)
			assert.True(t, status.Done)
			assert.Equal(t, tc.service, status.Service)
			readPage("Refreshed page")
		})
	}
}

func replyBadRequestToPlainClient(conn net.Conn) {
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	reader := bufio.NewReader(conn)
	if prefix, err := reader.Peek(4); err == nil && string(prefix) == "GET " {
		req, err := http.ReadRequest(reader)
		if err != nil {
			return
		}
		_ = req.Body.Close()
		_, _ = io.WriteString(conn, "HTTP/1.1 400 Bad Request\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
	}
}

func TestGuessedSSHCanFallThroughToHTTP(t *testing.T) {
	h := newTLSHost(t)
	addr := startConnServer(func(conn net.Conn) {
		buf := make([]byte, 4)
		if _, err := io.ReadFull(conn, buf); err == nil && string(buf) == "GET " {
			_, _ = conn.Read(make([]byte, bannerReadBytes))
			_, _ = io.WriteString(conn, plainPage)
		}
	})(t)
	_, port := splitAddr(t, addr)
	h.grab(PortInfo{Number: port, Service: serviceSSH, ServiceMethod: "table", AllowExtendedProbe: true})
	h.requireReplaced(t, port, serviceHTTP)
}

func TestGuessedSSLTunnelAndDetectedHTTPSUseTLS(t *testing.T) {
	for _, pi := range []PortInfo{
		{Number: 8006, Service: guessedTestService, ServiceMethod: "table", ServiceTLS: true},
		{Number: 8006, Service: serviceHTTPS, ServiceMethod: "probed"},
	} {
		h := newTLSHost(t)
		_, listener := splitAddr(t, startHTTPSServer(t))
		h.grabFrom(pi, listener)
		cert, banner := h.storedPort(t, pi.Number)
		require.NotNil(t, cert)
		require.NotNil(t, banner)
		assert.Equal(t, serviceHTTPS, *banner.Service)
	}
}

func TestBannerRedirectDoesNotDialPrinter(t *testing.T) {
	h := newTLSHost(t)
	const port = 8006
	var blockedDials atomic.Int32
	address := startPlainHTTP(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://"+net.JoinHostPort(h.target.IP, "9100")+"/", http.StatusFound)
	})(t)
	g := NewBannerGrabber(db.NewBannerRepository(h.database), newTestLogger(), "")
	g.mapAddr = func(addr string) string {
		if addr == net.JoinHostPort(h.target.IP, "9100") {
			blockedDials.Add(1)
		}
		return address
	}
	g.grabOne(t.Context(), h.target, PortInfo{Number: port, Service: serviceHTTP})
	assert.Zero(t, blockedDials.Load())
	_, banner := h.storedPort(t, port)
	require.NotNil(t, banner)
	require.NotNil(t, banner.HTTPStatusCode)
	assert.EqualValues(t, http.StatusFound, *banner.HTTPStatusCode)
}

func TestDoneSilentPortWaitsForReopening(t *testing.T) {
	h := newTLSHost(t)
	received := make(chan []byte, 8)
	addr := startConnServer(func(conn net.Conn) {
		_ = conn.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
		data, _ := io.ReadAll(conn)
		received <- data
	})(t)
	_, port := splitAddr(t, addr)
	pi := PortInfo{Number: port, AllowExtendedProbe: true}
	h.grab(pi)
	require.Len(t, received, 4, "HTTP, HTTPS, SSH and passive")
	for range 4 {
		<-received
	}
	h.grab(pi)
	require.Len(t, received, 1)
	assert.Empty(t, <-received)

	h.reopenPort(t, port)
	_, web := splitAddr(t, startPlainHTTP(servePage)(t))
	h.grabFrom(pi, web)
	h.requireReplaced(t, port, serviceHTTP)
}

func (h *tlsHost) reopenPort(t *testing.T, port int) {
	t.Helper()
	_, err := h.database.ExecContext(t.Context(), `
		INSERT INTO address_ports (ip_address, port, transport, period, state, observed_at, report_id, closed_at)
		VALUES ($1, $2, 'tcp', address_period($1), 'closed', clock_timestamp(), $3, clock_timestamp())`,
		h.target.IP, port, uuid.New())
	require.NoError(t, err)
	t.Cleanup(func() {
		_, cleanupErr := h.database.ExecContext(context.Background(),
			"DELETE FROM address_ports WHERE ip_address = $1", h.target.IP)
		assert.NoError(t, cleanupErr)
	})
	_, err = h.database.ExecContext(t.Context(), `
		UPDATE address_ports SET state = 'open', opened_at = clock_timestamp(), observed_at = clock_timestamp()
		WHERE ip_address = $1 AND port = $2`, h.target.IP, port)
	require.NoError(t, err)
}

func TestReopenedHTTPSReplacesTLSDataAfterInconclusiveHandshake(t *testing.T) {
	for _, service := range []string{serviceHTTP, serviceSSH} {
		t.Run(service, func(t *testing.T) {
			h := newTLSHost(t)
			pi := PortInfo{Number: 8006, ServiceMethod: "table", AllowExtendedProbe: true}
			_, initial := splitAddr(t, startTLSSniffingPage(t, "Old page"))
			h.grabFrom(pi, initial)
			cert, _ := h.storedPort(t, pi.Number)
			require.NotNil(t, cert)
			h.reopenPort(t, pi.Number)

			address := startHTTPUnlessTLS(func(net.Conn) {})(t)
			if service == serviceSSH {
				address = startSSHWithoutTLS(t)
			}
			_, listener := splitAddr(t, address)
			h.grabFrom(pi, listener)
			h.requireReplaced(t, pi.Number, service)
		})
	}
}

func TestReopenedHTTPSRefreshesAfterAmbiguousHTTPResponse(t *testing.T) {
	h := newTLSHost(t)
	pi := PortInfo{Number: 8006, ServiceMethod: "table", Service: guessedTestService, AllowExtendedProbe: true}
	_, initial := splitAddr(t, startTLSSniffingPage(t, "old.example.test"))
	h.grabFrom(pi, initial)
	cert, banner := h.storedPort(t, pi.Number)
	require.NotNil(t, cert)
	require.NotNil(t, banner)
	h.reopenPort(t, pi.Number)

	_, ambiguous := splitAddr(t, startConnServer(replyBadRequestToPlainClient)(t))
	h.grabFrom(pi, ambiguous)
	keptCert, keptBanner := h.storedPort(t, pi.Number)
	assert.Equal(t, cert, keptCert)
	assert.Equal(t, banner, keptBanner)
	status, err := h.repo.ExtendedProbeStatus(t.Context(), h.target.HostID, h.target.IP, pi.Number)
	require.NoError(t, err)
	assert.True(t, status.Reopened)
	assert.Equal(t, serviceHTTPS, status.Service)

	const renewed = "renewed.example.test"
	_, listener := splitAddr(t, startTLSSniffingPage(t, renewed))
	h.grabFrom(pi, listener)
	cert, banner = h.storedPort(t, pi.Number)
	require.NotNil(t, cert)
	require.NotNil(t, cert.SubjectCN)
	assert.Equal(t, renewed, *cert.SubjectCN)
	require.NotNil(t, banner)
	require.NotNil(t, banner.HTTPTitle)
	assert.Equal(t, renewed, *banner.HTTPTitle)
	status, err = h.repo.ExtendedProbeStatus(t.Context(), h.target.HostID, h.target.IP, pi.Number)
	require.NoError(t, err)
	assert.Equal(t, db.ExtendedProbe{Done: true, Service: serviceHTTPS}, status)
}

func TestTLSProbeTransitions(t *testing.T) {
	const port = 8006
	inconclusive := func(net.Conn) {}
	plain := startPlainHTTP(servePage)
	ambiguous := startConnServer(replyBadRequestToPlainClient)
	for _, tc := range []struct {
		name, stored, previous, guess string
		reopened                      bool
		start                         func(*testing.T) string
		want                          string
	}{
		{name: "reopened HTTPS with no connection", stored: "both", previous: serviceHTTPS, reopened: true,
			start: closedBannerListener},
		{name: "reopened probe record only with ambiguous HTTP", previous: serviceHTTPS, reopened: true,
			start: ambiguous},
		{name: "reopened HTTPS with ambiguous HTTP", stored: "both", previous: serviceHTTPS, reopened: true,
			start: ambiguous},
		{name: "reopened HTTPS with inconclusive TLS and no other response", stored: "both",
			previous: serviceHTTPS, reopened: true, start: startConnServer(inconclusive)},
		{name: "reopened HTTPS confirmed again", stored: "both", previous: serviceHTTPS, reopened: true,
			start: startHTTPSServer, want: serviceHTTPS},
		{name: "live HTTPS with incomplete TLS", stored: "both", previous: serviceHTTPS,
			start: ambiguous},
		{name: "reopened HTTPS now serves HTTP", stored: "both", previous: serviceHTTPS, reopened: true,
			start: startHTTPUnlessTLS(inconclusive), want: serviceHTTP},
		{name: "reopened HTTPS now serves SSH", stored: "both", previous: serviceHTTPS, reopened: true,
			start: startSSHWithoutTLS, want: serviceSSH},
		{name: "live HTTPS listener now gives an SSH greeting", stored: "both", previous: serviceHTTPS,
			start: startSSHServer, want: serviceSSH},
		{name: "certificate only with guessed SSH now serves HTTP", stored: "certificate", guess: serviceSSH,
			start: plain, want: serviceHTTP},
		{name: "HTTPS banner only now serves HTTP", stored: "banner", start: plain, want: serviceHTTP},
		{name: "unclassified listener serves HTTP", start: plain, want: serviceHTTP},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTLSHost(t)
			seedTLSProbeState(t, h, port, tc.stored, tc.previous)
			if tc.reopened {
				h.reopenPort(t, port)
			}
			cert, banner := h.storedPort(t, port)
			address := tc.start(t)
			var dials atomic.Int32
			g := NewBannerGrabber(h.repo, newTestLogger(), "")
			g.mapAddr = func(string) string {
				dials.Add(1)
				return address
			}
			g.grabOne(t.Context(), h.target, PortInfo{
				Number: port, Service: tc.guess, ServiceMethod: "table", AllowExtendedProbe: true,
			})
			assert.Positive(t, dials.Load())
			assert.LessOrEqual(t, dials.Load(), int32(6))
			status, err := h.repo.ExtendedProbeStatus(t.Context(), h.target.HostID, h.target.IP, port)
			require.NoError(t, err)
			switch tc.want {
			case "":
				actualCert, actualBanner := h.storedPort(t, port)
				assert.Equal(t, cert, actualCert)
				assert.Equal(t, banner, actualBanner)
				assert.Equal(t, tc.previous, status.Service)
				assert.Equal(t, tc.reopened, status.Reopened)
			case serviceHTTPS:
				actualCert, actualBanner := h.storedPort(t, port)
				require.NotNil(t, actualCert)
				require.NotNil(t, actualBanner)
				assert.Equal(t, db.ExtendedProbe{Done: true, Service: serviceHTTPS}, status)
				assert.True(t, actualCert.ScannedAt.After(cert.ScannedAt))
			default:
				h.requireReplaced(t, port, tc.want)
				if tc.previous != "" {
					assert.Equal(t, db.ExtendedProbe{Done: true, Service: tc.want}, status)
				}
			}
		})
	}
}

func seedTLSProbeState(t *testing.T, h *tlsHost, port int, stored, previous string) {
	t.Helper()
	switch stored {
	case "both":
		h.storeOldTLSData(t, port)
	case "certificate":
		h.storeNSECertificate(t, port)
	case "banner":
		service := serviceHTTPS
		held, err := h.repo.UpsertPortBanner(t.Context(), h.target.IP, &db.PortBanner{
			HostID: h.target.HostID, Port: port, Protocol: db.ProtocolTCP, Service: &service,
		})
		require.NoError(t, err)
		require.True(t, held)
	}
	if previous != "" {
		read, err := h.repo.BeginRead(t.Context())
		require.NoError(t, err)
		held, err := h.repo.RecordExtendedProbe(t.Context(), h.target.HostID, h.target.IP, port, read, previous)
		require.NoError(t, err)
		require.True(t, held)
	}
}

func closedBannerListener(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	require.NoError(t, ln.Close())
	return ln.Addr().String()
}

func startSSHWithoutTLS(t *testing.T) string {
	t.Helper()
	ssh := startSSHServer(t)
	return startConnServer(func(conn net.Conn) {
		reader := bufio.NewReader(conn)
		prefix, err := reader.Peek(4)
		if err != nil || string(prefix) != "SSH-" {
			return
		}
		upstream, err := net.DialTimeout("tcp", ssh, time.Second)
		if err != nil {
			return
		}
		defer func() { _ = upstream.Close() }()
		go func() { _, _ = io.Copy(upstream, reader) }()
		_, _ = io.Copy(conn, upstream)
	})(t)
}

func TestTLSRecheckDoesNotRepeatPlainHTTPRequest(t *testing.T) {
	h := newTLSHost(t)
	pi := PortInfo{Number: 8006, AllowExtendedProbe: true}
	_, initial := splitAddr(t, startTLSSniffingPage(t, "Old page"))
	h.grabFrom(pi, initial)
	var requests atomic.Int32
	addr := startConnServer(func(conn net.Conn) {
		_ = conn.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
		prefix, err := bufio.NewReader(conn).Peek(4)
		if err != nil {
			return
		}
		switch {
		case prefix[0] == 0x16:
			_, _ = io.WriteString(conn, "This listener does not speak TLS\r\n")
		case string(prefix) == "GET ":
			requests.Add(1)
		}
	})(t)
	_, listener := splitAddr(t, addr)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	g := NewBannerGrabber(h.repo, newTestLogger(), "")
	g.mapAddr = func(string) string { return net.JoinHostPort("127.0.0.1", strconv.Itoa(listener)) }
	g.grabOne(ctx, h.target, pi)
	assert.EqualValues(t, 1, requests.Load())
}

func TestDiscoveredHTTPRefreshesAndCanBeRechecked(t *testing.T) {
	h := newTLSHost(t)
	const port = 8006
	pi := PortInfo{Number: port, AllowExtendedProbe: true}
	for _, title := range []string{"First HTTP console", "Current HTTP console"} {
		address := startPlainHTTP(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "<title>"+title+"</title>")
		})(t)
		_, listener := splitAddr(t, address)
		h.grabFrom(pi, listener)
		_, banner := h.storedPort(t, port)
		require.NotNil(t, banner)
		require.NotNil(t, banner.HTTPTitle)
		assert.Equal(t, title, *banner.HTTPTitle)
	}
	_, listener := splitAddr(t, startSSHServer(t))
	h.grabFrom(pi, listener)
	h.requireReplaced(t, port, serviceSSH)
	status, err := h.repo.ExtendedProbeStatus(t.Context(), h.target.HostID, h.target.IP, port)
	require.NoError(t, err)
	assert.True(t, status.Done)
	assert.Equal(t, serviceSSH, status.Service)
}

func TestEnrichHostsReadsKnownPortsBeforeSilentProbes(t *testing.T) {
	hosts := []*tlsHost{newTLSHost(t), newTLSHost(t)}
	const knownPort = 8080
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "<title>Known console</title>")
	}))
	t.Cleanup(web.Close)
	var mu sync.Mutex
	var active, peak int
	listener := startConnServer(func(conn net.Conn) {
		mu.Lock()
		active++
		peak = max(peak, active)
		mu.Unlock()
		_, _ = io.Copy(io.Discard, conn)
		mu.Lock()
		active--
		mu.Unlock()
	})(t)
	g := NewBannerGrabber(hosts[0].repo, newTestLogger(), "")
	g.mapAddr = func(addr string) string {
		_, port, _ := net.SplitHostPort(addr)
		if port == strconv.Itoa(knownPort) {
			return web.Listener.Addr().String()
		}
		return listener
	}
	targets := make([]BannerTarget, 0, len(hosts))
	for _, h := range hosts {
		for i := range maxExtendedProbesPerHost {
			h.target.Ports = append(h.target.Ports, PortInfo{
				Number: 12000 + i, Service: guessedTestService, ServiceMethod: "table",
			})
		}
		h.target.Ports = append(h.target.Ports, PortInfo{
			Number: knownPort, Service: serviceHTTP, ServiceMethod: "probed",
		})
		targets = append(targets, h.target)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	started := time.Now()
	g.EnrichHosts(ctx, targets)

	require.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)
	assert.Less(t, time.Since(started), 2*time.Second)
	mu.Lock()
	assert.Positive(t, peak)
	assert.LessOrEqual(t, peak, bannerConcurrency)
	mu.Unlock()
	for _, h := range hosts {
		_, banner := h.storedPort(t, knownPort)
		require.NotNil(t, banner, h.target.IP)
		require.NotNil(t, banner.HTTPTitle)
		assert.Equal(t, "Known console", *banner.HTTPTitle)
		for _, port := range h.target.Ports {
			done, err := h.repo.IsExtendedProbeDone(t.Context(), h.target.HostID, port.Number)
			require.NoError(t, err)
			assert.False(t, done, "interrupted checks must remain eligible")
		}
	}
}
