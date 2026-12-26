package cli

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/config"
	"github.com/anstrom/scanorama/internal/logging"
	"github.com/anstrom/scanorama/test/helpers"
)

// newPrivateCAServer starts an HTTPS server with a certificate from a private
// CA and returns it with the CA's file and its certificate files.
func newPrivateCAServer(t *testing.T, h http.HandlerFunc) (srv *httptest.Server, caFile, certFile, keyFile string) {
	t.Helper()
	dir := t.TempDir()
	certFile, keyFile = filepath.Join(dir, "server.crt"), filepath.Join(dir, "server.key")
	ca := helpers.NewTestCA(t)
	ca.WriteServerCert(t, certFile, keyFile)
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	require.NoError(t, err)

	srv = httptest.NewUnstartedServer(h)
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv, ca.CertFile, certFile, keyFile
}

// useServerEnv sets the client environment for the duration of the test.
func useServerEnv(t *testing.T, serverURL, caFile string) {
	t.Helper()
	t.Setenv("SCANORAMA_API_KEY", "sk_test")
	t.Setenv(serverURLEnv, serverURL)
	t.Setenv(caFileEnv, caFile)
}

func okHandler(w http.ResponseWriter, _ *http.Request) {
	stdJSONResponse(w, http.StatusOK, &APIResponse{Message: "ok"})
}

func TestAPIClient_PrivateCA(t *testing.T) {
	srv, caFile, _, _ := newPrivateCAServer(t, okHandler)

	useServerEnv(t, srv.URL, caFile)
	client, err := NewAPIClient()
	require.NoError(t, err)
	resp, err := client.Get("/health")
	require.NoError(t, err)
	assert.Equal(t, "ok", resp.Message)

	t.Setenv(caFileEnv, "")
	client, err = NewAPIClient()
	require.NoError(t, err)
	_, err = client.Get("/health")
	require.ErrorContains(t, err, "certificate", "an unknown CA must be rejected")
	require.ErrorContains(t, err, caFileEnv)
}

// The certificate must also be for the host the client connects to.
func TestAPIClient_PrivateCA_ChecksHostName(t *testing.T) {
	srv, caFile, _, _ := newPrivateCAServer(t, okHandler)
	useServerEnv(t, srv.URL, caFile)
	client, err := NewAPIClient()
	require.NoError(t, err)

	transport := client.httpClient.Transport.(*http.Transport)
	transport.TLSClientConfig.ServerName = "scanorama.example.com"
	_, err = client.Get("/health")
	require.ErrorContains(t, err, "scanorama.example.com")
	require.ErrorContains(t, err, serverURLEnv)
}

// Without SCANORAMA_SERVER_URL the address and scheme come from the config
// file.
func TestAPIClient_TLSServerFromConfigFile(t *testing.T) {
	srv, caFile, certFile, keyFile := newPrivateCAServer(t, okHandler)
	useServerEnv(t, "", caFile)
	path := filepath.Join(t.TempDir(), "config.yaml")
	body := fmt.Sprintf("database: {database: test, username: test}\napi:\n  host: 127.0.0.1\n  port: %d\n"+
		"  tls: {enabled: true, cert_file: %s, key_file: %s}\n",
		srv.Listener.Addr().(*net.TCPAddr).Port, certFile, keyFile)
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	viper.SetConfigFile(path)
	t.Cleanup(viper.Reset)

	client, err := NewAPIClient()
	require.NoError(t, err)
	_, err = client.Get("/health")
	require.NoError(t, err)

	server, err := mcpServerAddress()
	require.NoError(t, err)
	assert.Equal(t, srv.URL, server)
}

func TestMCPClient_PrivateCA(t *testing.T) {
	srv, caFile, _, _ := newPrivateCAServer(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"auth_enabled": true}`)
	})

	useServerEnv(t, srv.URL, caFile)
	server, err := mcpServerAddress()
	require.NoError(t, err)
	client, err := newMCPClient(server, "sk_test")
	require.NoError(t, err)
	enabled, err := client.AuthEnabled(t.Context())
	require.NoError(t, err)
	assert.True(t, enabled)

	t.Setenv(caFileEnv, "")
	client, err = newMCPClient(server, "sk_test")
	require.NoError(t, err)
	_, err = client.AuthEnabled(t.Context())
	require.ErrorContains(t, err, "certificate", "an unknown CA must be rejected")
}

func TestClientTLSConfig_InvalidCAFile(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.pem")
	empty := filepath.Join(t.TempDir(), "empty.pem")
	require.NoError(t, os.WriteFile(empty, []byte("no certificate here"), 0o600))

	for path, want := range map[string]string{missing: "no such file", empty: "holds no PEM certificate"} {
		useServerEnv(t, "https://scanorama.example.com", path)

		_, err := NewAPIClient()
		require.ErrorContains(t, err, want)
		assert.ErrorContains(t, err, caFileEnv)
		assert.ErrorContains(t, err, path)
		_, err = newMCPClient("https://scanorama.example.com", "sk_test")
		require.ErrorContains(t, err, want)
	}
}

func TestClientTLSConfig_CAFileNeedsHTTPS(t *testing.T) {
	const server = "http://scanorama.example.com:8080"
	useServerEnv(t, server, helpers.NewTestCA(t).CertFile)

	_, err := NewAPIClient()
	require.ErrorContains(t, err, caFileEnv)
	require.ErrorContains(t, err, server)
	_, err = newMCPClient(server, "sk_test")
	require.ErrorContains(t, err, caFileEnv)
}

func TestClientTLSConfig_TrimsCAFile(t *testing.T) {
	useServerEnv(t, "https://scanorama.example.com", "  "+helpers.NewTestCA(t).CertFile+"\n")
	_, err := NewAPIClient()
	require.NoError(t, err)

	useServerEnv(t, "http://scanorama.example.com", "  ")
	_, err = NewAPIClient()
	require.NoError(t, err, "a blank value counts as unset")
}

func TestAPIBaseURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://scanorama.example.com":          "https://scanorama.example.com/api/v1",
		"https://scanorama.example.com:8080/":    "https://scanorama.example.com:8080/api/v1",
		"http://127.0.0.1:8080/api/v1":           "http://127.0.0.1:8080/api/v1",
		"https://example.com/scanorama/api/v1//": "https://example.com/scanorama/api/v1",
	} {
		u, err := parseServerURL(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, apiBaseURL(u))
	}
}

// The CLI and scanorama mcp accept the same URLs, and their errors do not
// repeat the value.
func TestServerURL_Rejected(t *testing.T) {
	for in, want := range map[string]string{
		"scanorama.example.com":       "must be an http or https URL",
		"scanorama.example.com:8080":  "must be an http or https URL",
		"ftp://scanorama.example.com": "must be an http or https URL",
		"https://":                    "must be an http or https URL",
		"https://:8080":               "must be an http or https URL",
		"://":                         "must be an http or https URL",
		"https://alice:s3cret@scanorama.example.com":    "user name or password",
		"https://alice:s3cret%zz@scanorama.example.com": "must be an http or https URL",
		"ftp://alice:s3cret@scanorama.example.com":      "must be an http or https URL",
		"https://alice@scanorama.example.com":           "user name or password",
		"https://scanorama.example.com?key=s3cret":      "query or fragment",
		"https://scanorama.example.com/?":               "query or fragment",
		"https://scanorama.example.com/#s3cret":         "query or fragment",
	} {
		t.Run(in, func(t *testing.T) {
			useServerEnv(t, in, "")
			_, cliErr := NewAPIClient()
			_, mcpErr := newMCPClient(in, "sk_test")
			for _, err := range []error{cliErr, mcpErr} {
				require.ErrorContains(t, err, want)
				assert.NotContains(t, err.Error(), "s3cret")
				assert.NotContains(t, err.Error(), "alice")
			}
		})
	}
}

func TestAPIClient_Transport(t *testing.T) {
	useServerEnv(t, "https://scanorama.example.com", "")
	client, err := NewAPIClient()
	require.NoError(t, err)

	transport := client.httpClient.Transport.(*http.Transport)
	assert.True(t, transport.ForceAttemptHTTP2)
	assert.Equal(t, tlsHandshakeTimeout, transport.TLSHandshakeTimeout)
	assert.Nil(t, transport.Proxy)
}

func TestExplainVerifyError(t *testing.T) {
	verification := func(err error) error { return &tls.CertificateVerificationError{Err: err} }
	for name, tt := range map[string]struct {
		err         error
		want, avoid string
	}{
		"wrong name": {
			verification(x509.HostnameError{Certificate: &x509.Certificate{}, Host: "::"}), serverURLEnv, caFileEnv,
		},
		"unknown authority": {verification(x509.UnknownAuthorityError{}), caFileEnv, serverURLEnv},
		"expired":           {verification(x509.CertificateInvalidError{Reason: x509.Expired}), "", "SCANORAMA"},
		"other":             {io.ErrUnexpectedEOF, "", "SCANORAMA"},
	} {
		t.Run(name, func(t *testing.T) {
			got := explainVerifyError(tt.err)
			require.ErrorIs(t, got, tt.err)
			assert.Contains(t, got.Error(), tt.want)
			assert.NotContains(t, got.Error(), tt.avoid)
		})
	}
}

func TestAPIClient_DoesNotFollowRedirects(t *testing.T) {
	var requests int
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests++ }))
	defer target.Close()
	srv := httptest.NewServer(http.RedirectHandler(target.URL, http.StatusTemporaryRedirect))
	defer srv.Close()
	useServerEnv(t, srv.URL, "")

	client, err := NewAPIClient()
	require.NoError(t, err)
	_, err = client.Get("/health")

	require.ErrorContains(t, err, serverURLEnv)
	assert.Zero(t, requests)
}

func TestAnnounceAPIServer_PrintsServedScheme(t *testing.T) {
	cfg := config.Default()
	cfg.API.Host, cfg.API.Port = "127.0.0.1", 8080
	cfg.Daemon.User, cfg.Daemon.Group = "", ""
	for enabled, want := range map[bool]string{
		false: "Health check: http://127.0.0.1:8080/api/v1/health",
		true:  "Health check: https://127.0.0.1:8080/api/v1/health",
	} {
		cfg.API.TLS.Enabled = enabled
		out := captureStdout(t, func() { require.NoError(t, announceAPIServer(cfg, logging.Default())) })
		assert.Contains(t, out, want)
	}
}
