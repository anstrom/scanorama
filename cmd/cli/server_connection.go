package cli

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/anstrom/scanorama/internal/config"
)

const (
	// serverURLEnv names the server the client commands talk to, instead of
	// the API address in the config file.
	serverURLEnv = "SCANORAMA_SERVER_URL"
	// caFileEnv names a PEM file of CA certificates that client commands
	// trust in addition to the system's.
	caFileEnv = "SCANORAMA_CA_FILE"

	// apiRequestTimeout bounds one request to the server.
	apiRequestTimeout = 30 * time.Second

	// tlsHandshakeTimeout is the value of Go's default transport.
	tlsHandshakeTimeout = 10 * time.Second

	apiPathPrefix = "/api/v1"
	schemeHTTPS   = "https"
)

// apiServerURL returns SCANORAMA_SERVER_URL, or the API address in the config
// file.
func apiServerURL() (string, error) {
	if server := strings.TrimSpace(os.Getenv(serverURLEnv)); server != "" {
		return server, nil
	}
	cfg, err := config.Load(getConfigFilePath())
	if err != nil {
		return "", fmt.Errorf("failed to load configuration: %w", err)
	}
	return cfg.GetAPIURL(), nil
}

// parseServerURL checks the URL of the server that the CLI or scanorama mcp
// connects to. Its errors do not repeat the URL, which may hold a password.
func parseServerURL(server string) (*url.URL, error) {
	const source = "the server URL (" + serverURLEnv + ", or --server for scanorama mcp)"
	server = strings.TrimSpace(server)
	if strings.ContainsAny(server, "?#") {
		return nil, errors.New(source + " must not have a query or fragment")
	}
	u, err := url.Parse(strings.TrimRight(server, "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != schemeHTTPS) || u.Hostname() == "" {
		return nil, errors.New(source + " must be an http or https URL such as https://scanorama.example.com:8080")
	}
	if u.User != nil {
		return nil, errors.New(source + " must not have a user name or password")
	}
	return u, nil
}

// apiBaseURL returns the REST API's URL on server, which may already have the
// /api/v1 path.
func apiBaseURL(server *url.URL) string {
	base := *server
	if !strings.HasSuffix(base.Path, apiPathPrefix) {
		base.Path += apiPathPrefix
	}
	return base.String()
}

// clientTLSConfig returns the TLS settings for connecting to server. They
// verify it against the system's CA certificates and those in
// SCANORAMA_CA_FILE.
func clientTLSConfig(server *url.URL) (*tls.Config, error) {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	path := strings.TrimSpace(os.Getenv(caFileEnv))
	if path == "" {
		return cfg, nil
	}
	if server.Scheme != schemeHTTPS {
		return nil, fmt.Errorf("%s has no effect on %s: use an https server URL or unset it", caFileEnv, server)
	}
	path = filepath.Clean(path)
	pem, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", caFileEnv, err)
	}
	roots, err := x509.SystemCertPool()
	if err != nil {
		roots = x509.NewCertPool()
	}
	if !roots.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("%s: %s holds no PEM certificate", caFileEnv, path)
	}
	cfg.RootCAs = roots
	return cfg, nil
}

// explainVerifyError adds the setting that helps to an error about the
// server's certificate, and returns any other error as it is.
func explainVerifyError(err error) error {
	var verification *tls.CertificateVerificationError
	if !errors.As(err, &verification) {
		return err
	}
	var wrongName x509.HostnameError
	if errors.As(err, &wrongName) {
		return fmt.Errorf("%w; set %s to a URL with a name the certificate is valid for", err, serverURLEnv)
	}
	var invalid x509.CertificateInvalidError
	if errors.As(err, &invalid) {
		return err // for example expired
	}
	// An unknown authority. macOS reports it without a type of its own.
	return fmt.Errorf("%w; for a private CA, set %s to its PEM file", err, caFileEnv)
}

// refuseRedirect makes client commands talk only to the server the user named.
func refuseRedirect(req *http.Request, _ []*http.Request) error {
	return errors.New("the server redirects to " + req.URL.Host + "; set " + serverURLEnv + " to its final URL")
}
