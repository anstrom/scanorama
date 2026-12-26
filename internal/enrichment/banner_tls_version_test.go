//go:build !race

package enrichment

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql/driver"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	zcrypto_tls "github.com/zmap/zcrypto/tls"

	"github.com/anstrom/scanorama/internal/db"
)

// argRecorder is a sqlmock argument matcher that accepts any value and keeps it.
type argRecorder struct {
	mu  sync.Mutex
	val driver.Value
}

func (a *argRecorder) Match(v driver.Value) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.val = v
	return true
}

func (a *argRecorder) String() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if s, ok := a.val.(string); ok {
		return s
	}
	return ""
}

func (a *argRecorder) IsNull() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.val == nil
}

func splitAddr(t *testing.T, addr string) (host string, port int) {
	t.Helper()
	host, portStr, err := net.SplitHostPort(addr)
	require.NoError(t, err)
	parsePort(portStr, &port)
	return host, port
}

func selfSignedCert(t *testing.T, pub crypto.PublicKey, priv crypto.Signer) tls.Certificate {
	t.Helper()
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "test.local"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, priv)
	require.NoError(t, err)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}
}

type keyCase struct {
	name string
	want string
	cert func(t *testing.T) tls.Certificate
}

func keyCases() []keyCase {
	return []keyCase{
		{"rsa-2048", "RSA-2048", func(t *testing.T) tls.Certificate {
			k, err := rsa.GenerateKey(rand.Reader, 2048)
			require.NoError(t, err)
			return selfSignedCert(t, &k.PublicKey, k)
		}},
		{"ecdsa-p256", "ECDSA P-256", func(t *testing.T) tls.Certificate {
			k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			require.NoError(t, err)
			return selfSignedCert(t, &k.PublicKey, k)
		}},
		{"ecdsa-p384", "ECDSA P-384", func(t *testing.T) tls.Certificate {
			k, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
			require.NoError(t, err)
			return selfSignedCert(t, &k.PublicKey, k)
		}},
		{"ed25519", "Ed25519", func(t *testing.T) tls.Certificate {
			pub, priv, err := ed25519.GenerateKey(rand.Reader)
			require.NoError(t, err)
			return selfSignedCert(t, pub, priv)
		}},
	}
}

// startTLSServerWith serves "OK" over TLS with the given certificate and a
// fixed negotiable version range.
func startTLSServerWith(t *testing.T, cert tls.Certificate, minV, maxV uint16) string {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("<title>TLS page</title>"))
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: minV, MaxVersion: maxV}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().String()
}

// grabCertRow runs grabZGrabHTTPS against addr and returns the tls_version,
// key_type and cipher_suite values passed to the certificate upsert.
func grabCertRow(t *testing.T, addr string) (version, keyType, cipher *argRecorder) {
	t.Helper()
	host, port := splitAddr(t, addr)
	database, mock := newBannerMockDB(t)
	g := NewBannerGrabber(db.NewBannerRepository(database), newTestLogger(), "")

	version, keyType, cipher = &argRecorder{}, &argRecorder{}, &argRecorder{}
	anyArg := sqlmock.AnyArg()
	mock.ExpectExec("INSERT INTO certificates").
		WithArgs(
			anyArg, anyArg, anyArg, anyArg, anyArg, anyArg, anyArg, anyArg,
			keyType, version, cipher, anyArg, anyArg, anyArg,
		).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec("INSERT INTO port_banners").WillReturnResult(sqlmock.NewResult(1, 1))

	target := BannerTarget{HostID: uuid.New(), IP: host, Ports: []PortInfo{{Number: port}}}
	require.NoError(t, g.grabZGrabHTTPS(context.Background(), target, port))
	require.NoError(t, mock.ExpectationsWereMet())
	return version, keyType, cipher
}

func TestGrabZGrabHTTPS_TLSVersionAndKeyType(t *testing.T) {
	versions := []struct {
		name string
		v    uint16
		want string
	}{
		{"tls12", tls.VersionTLS12, "TLS 1.2"},
		{"tls13", tls.VersionTLS13, "TLS 1.3"},
	}
	for _, kc := range keyCases() {
		cert := kc.cert(t)
		for _, ver := range versions {
			t.Run(kc.name+"/"+ver.name, func(t *testing.T) {
				addr := startTLSServerWith(t, cert, ver.v, ver.v)
				version, keyType, cipher := grabCertRow(t, addr)
				assert.Equal(t, ver.want, version.String())
				assert.Equal(t, kc.want, keyType.String())
				assert.NotEmpty(t, cipher.String())
			})
		}
	}
}

// TestGrabZGrabHTTPS_TLS13CipherSuite guards the cause of
// #1378: the stored version must agree with the cipher suite.
func TestGrabZGrabHTTPS_TLS13CipherSuite(t *testing.T) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	addr := startTLSServerWith(t, selfSignedCert(t, &k.PublicKey, k), tls.VersionTLS12, tls.VersionTLS13)
	version, _, cipher := grabCertRow(t, addr)
	assert.Equal(t, "TLS 1.3", version.String())
	suite := cipher.String()
	assert.True(t, strings.HasPrefix(suite, "TLS_AES_") || strings.HasPrefix(suite, "TLS_CHACHA20_"),
		"cipher %q is not a TLS 1.3 suite", suite)
}

func TestZgrabTLSVersion(t *testing.T) {
	assert.Equal(t, "", zgrabTLSVersion(nil))
	assert.Equal(t, "", zgrabTLSVersion(&zcrypto_tls.ServerHello{}))
	hello := func(v uint16) *zcrypto_tls.ServerHello {
		return &zcrypto_tls.ServerHello{Version: zcrypto_tls.TLSVersion(v)}
	}
	assert.Equal(t, "TLS 1.2", zgrabTLSVersion(hello(tls.VersionTLS12)))
	// TLS 1.3 ServerHello: legacy version 1.2, real version in supported_versions.
	assert.Equal(t, "TLS 1.3", zgrabTLSVersion(&zcrypto_tls.ServerHello{
		Version: zcrypto_tls.TLSVersion(tls.VersionTLS12),
		SupportedVersions: &zcrypto_tls.SupportedVersionsExt{
			SelectedVersion: zcrypto_tls.TLSVersion(tls.VersionTLS13),
		},
	}))
	assert.Equal(t, "TLS 1.0", zgrabTLSVersion(hello(tls.VersionTLS10)))
}

func TestKeyTypeFromPublicKey_Formats(t *testing.T) {
	rsa4096, err := rsa.GenerateKey(rand.Reader, 4096)
	require.NoError(t, err)
	p521, err := ecdsa.GenerateKey(elliptic.P521(), rand.Reader)
	require.NoError(t, err)
	edPub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)

	assert.Equal(t, "RSA-4096", keyTypeFromPublicKey(&rsa4096.PublicKey))
	assert.Equal(t, "ECDSA P-521", keyTypeFromPublicKey(&p521.PublicKey))
	assert.Equal(t, "Ed25519", keyTypeFromPublicKey(edPub))
	assert.Equal(t, "ECDSA", keyTypeFromPublicKey(&ecdsa.PublicKey{}))
	assert.Equal(t, "", keyTypeFromPublicKey(nil))
}
