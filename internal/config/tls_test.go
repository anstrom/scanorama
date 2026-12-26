package config

import (
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/test/helpers"
)

func TestTLSConfig_LoadCertificate(t *testing.T) {
	dir := t.TempDir()
	certFile, keyFile := filepath.Join(dir, "server.crt"), filepath.Join(dir, "server.key")
	ca := helpers.NewTestCA(t)
	serial := ca.WriteServerCert(t, certFile, keyFile)

	cert, err := (&TLSConfig{CertFile: certFile, KeyFile: keyFile}).LoadCertificate()
	require.NoError(t, err)
	assert.Equal(t, serial, cert.Leaf.SerialNumber)

	otherCert, otherKey := filepath.Join(dir, "other.crt"), filepath.Join(dir, "other.key")
	ca.WriteServerCert(t, otherCert, otherKey)
	garbage := filepath.Join(dir, "garbage.pem")
	require.NoError(t, os.WriteFile(garbage, []byte("secret-looking content"), 0o600))
	missing := filepath.Join(dir, "missing.pem")

	tests := []struct {
		name, certFile, keyFile, want string
	}{
		{"missing certificate", missing, keyFile, "no such file"},
		{"missing key", certFile, missing, "no such file"},
		{"invalid certificate", garbage, keyFile, "failed to find any PEM data"},
		{"invalid key", certFile, garbage, "failed to find any PEM data"},
		{"key of another certificate", certFile, otherKey, "private key does not match"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := (&TLSConfig{CertFile: tt.certFile, KeyFile: tt.keyFile}).LoadCertificate()
			require.ErrorContains(t, err, tt.want)
			assert.ErrorContains(t, err, tt.certFile)
			assert.ErrorContains(t, err, tt.keyFile)
			assert.NotContains(t, err.Error(), "secret-looking", "the error must not quote the files")
		})
	}
}

func TestValidateAPIConfig_CAFile(t *testing.T) {
	cfg := validAPIConfig()
	cfg.TLS = TLSConfig{CertFile: "/etc/tls/a.crt", KeyFile: "/etc/tls/a.key", CAFile: "/etc/tls/ca.crt"}
	assertNoError(t, ValidateAPIConfig(cfg), "tls.ca_file")

	cfg.TLS.Enabled = true
	assertHasError(t, ValidateAPIConfig(cfg), "tls.ca_file")
}

func TestConfig_GetAPIURL(t *testing.T) {
	cfg := Default()
	cfg.API.Host, cfg.API.Port = "127.0.0.1", 8080
	assert.Equal(t, "http://127.0.0.1:8080", cfg.GetAPIURL())

	cfg.API.TLS.Enabled = true
	assert.Equal(t, "https://127.0.0.1:8080", cfg.GetAPIURL())

	cfg.API.TLS.Enabled = false
	cases := []struct{ host, address, url string }{
		{"localhost", "localhost:8080", "http://localhost:8080"},
		{"192.0.2.10", "192.0.2.10:8080", "http://192.0.2.10:8080"},
		{"::1", "[::1]:8080", "http://[::1]:8080"},
		{"[::1]", "[::1]:8080", "http://[::1]:8080"},
		{"2001:db8::1", "[2001:db8::1]:8080", "http://[2001:db8::1]:8080"},
		{"fe80::1%eth0", "[fe80::1%eth0]:8080", "http://[fe80::1%25eth0]:8080"},
		// Listen on every interface, connect on loopback.
		{"0.0.0.0", "0.0.0.0:8080", "http://127.0.0.1:8080"},
		{"::", "[::]:8080", "http://[::1]:8080"},
		{"[::]", "[::]:8080", "http://[::1]:8080"},
	}
	for _, tc := range cases {
		cfg.API.Host = tc.host
		assert.Equal(t, tc.address, cfg.GetAPIAddress(), tc.host)
		assert.Equal(t, tc.url, cfg.GetAPIURL(), tc.host)
		parsed, err := url.Parse(cfg.GetAPIURL())
		require.NoError(t, err, tc.host)
		assert.Equal(t, "8080", parsed.Port(), tc.host)
	}
}
