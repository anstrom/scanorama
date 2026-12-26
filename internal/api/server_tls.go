package api

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"log"
	"log/slog"
	"net"
	"os"
	"time"

	"github.com/anstrom/scanorama/internal/config"
)

// minTLSVersion is the oldest TLS version the API server accepts.
const minTLSVersion = tls.VersionTLS12

// keyFileOtherAccess are the read and write permissions of users who are
// neither the key file's owner nor in its group. The service's group may
// need to read the key.
const keyFileOtherAccess = 0o006

// Option adjusts how New builds a server.
type Option func(*serverOptions)

type serverOptions struct {
	certificate *tls.Certificate
}

// WithCertificate makes an HTTPS server present cert instead of reading the
// configured files. A nil cert, or a configuration without TLS, changes
// nothing.
func WithCertificate(cert *tls.Certificate) Option {
	return func(o *serverOptions) { o.certificate = cert }
}

// serverCertificate returns the certificate for a server on cfg, or nil when
// TLS is disabled.
func serverCertificate(cfg *config.TLSConfig, opts []Option, logger *slog.Logger) (*tls.Certificate, error) {
	if !cfg.Enabled {
		return nil, nil
	}
	var o serverOptions
	for _, opt := range opts {
		opt(&o)
	}
	cert := o.certificate
	if cert == nil {
		var err error
		if cert, err = cfg.LoadCertificate(); err != nil {
			return nil, err
		}
	}
	logCertificate(logger, cfg, cert)
	return cert, nil
}

// checkDates returns an error when clients refuse cert because of its dates.
func checkDates(cert *tls.Certificate) error {
	leaf, now := cert.Leaf, time.Now()
	if now.Before(leaf.NotBefore) || now.After(leaf.NotAfter) {
		return fmt.Errorf("the TLS certificate is valid only from %s to %s",
			leaf.NotBefore.Format(time.RFC3339), leaf.NotAfter.Format(time.RFC3339))
	}
	return nil
}

// CheckReplacement returns an error when a running server should keep current
// rather than switch to next: next is outside its validity period and current
// is not. Either may be nil, for a server without TLS.
func CheckReplacement(current, next *tls.Certificate) error {
	if current == nil || next == nil || checkDates(current) != nil {
		return nil
	}
	return checkDates(next)
}

// logCertificate logs the certificate a server starts to use, and warns about
// dates clients will refuse and a key file open to other users.
func logCertificate(logger *slog.Logger, cfg *config.TLSConfig, cert *tls.Certificate) {
	if err := checkDates(cert); err != nil {
		logger.Warn("Clients will refuse the TLS certificate", "error", err)
	} else {
		logger.Info("TLS certificate loaded", "not_after", cert.Leaf.NotAfter)
	}
	info, err := os.Stat(cfg.KeyFile)
	if err == nil && info.Mode().Perm()&keyFileOtherAccess != 0 {
		logger.Warn("The TLS key file is readable or writable by other users; chmod o-rw it", "path", cfg.KeyFile)
	}
}

// useCertificate makes the HTTP server serve HTTPS with cert. Each handshake
// reads the current certificate, so ReloadCertificate can replace it while
// the server runs.
func (s *Server) useCertificate(cert *tls.Certificate) {
	s.certificate.Store(cert)
	s.httpServer.TLSConfig = &tls.Config{
		MinVersion: minTLSVersion,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			return s.certificate.Load(), nil
		},
	}
}

// Certificate returns the certificate the server presents, or nil when it
// serves plain HTTP.
func (s *Server) Certificate() *tls.Certificate {
	return s.certificate.Load()
}

// ReloadCertificate reads the configured certificate files again and uses
// them for new connections. Open connections and running jobs are left alone.
// It reports whether the certificate changed; on an error, such as a new
// certificate that has expired while the current one is valid, the server
// keeps the certificate it has. Without TLS it does nothing.
func (s *Server) ReloadCertificate() (bool, error) {
	current := s.certificate.Load()
	if current == nil {
		return false, nil
	}
	cert, err := s.config.API.TLS.LoadCertificate()
	if err != nil {
		return false, err
	}
	if sameChain(current, cert) {
		return false, nil
	}
	if err := CheckReplacement(current, cert); err != nil {
		return false, err
	}
	logCertificate(s.logger, &s.config.API.TLS, cert)
	s.certificate.Store(cert)
	return true, nil
}

// sameChain reports whether a and b hold the same certificates.
func sameChain(a, b *tls.Certificate) bool {
	if len(a.Certificate) != len(b.Certificate) {
		return false
	}
	for i := range a.Certificate {
		if !bytes.Equal(a.Certificate[i], b.Certificate[i]) {
			return false
		}
	}
	return true
}

// serve serves on ln, or binds the configured address when ln is nil, over
// HTTPS when the server has a certificate.
func (s *Server) serve(ln net.Listener) error {
	if ln == nil {
		var err error
		if ln, err = net.Listen("tcp", s.httpServer.Addr); err != nil {
			return err
		}
		s.mu.Lock()
		s.boundAddr = ln.Addr().String()
		s.mu.Unlock()
	}
	if s.httpServer.TLSConfig != nil {
		return s.httpServer.ServeTLS(ln, "", "")
	}
	return s.httpServer.Serve(ln)
}

// httpErrorWriter passes the messages of an http.Server's ErrorLog on to a
// structured logger.
type httpErrorWriter struct {
	logger *slog.Logger
}

// newHTTPErrorLog returns an ErrorLog that writes to logger.
func newHTTPErrorLog(logger *slog.Logger) *log.Logger {
	return log.New(httpErrorWriter{logger}, "", 0)
}

// Write logs one message: at debug for a failed TLS handshake, which any
// client can cause, and as a warning for everything else.
func (w httpErrorWriter) Write(p []byte) (int, error) {
	level := slog.LevelWarn
	if bytes.HasPrefix(p, []byte("http: TLS handshake error")) {
		level = slog.LevelDebug
	}
	w.logger.Log(context.Background(), level, "HTTP server error", "error", string(bytes.TrimSpace(p)))
	return len(p), nil
}
