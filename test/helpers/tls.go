package helpers

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const (
	testCertValidity = time.Hour
	testSerialBits   = 64
	testFileMode     = 0o600
)

// TestCA is a private certificate authority generated for one test.
type TestCA struct {
	// CertFile holds the CA certificate in PEM.
	CertFile string

	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

// NewTestCA generates a CA that no system trusts.
func NewTestCA(t *testing.T) *TestCA {
	t.Helper()
	ca := &TestCA{CertFile: filepath.Join(t.TempDir(), "ca.pem")}
	ca.key = newTestKey(t)
	template := newTestCertTemplate(t, "Scanorama Test CA")
	template.IsCA = true
	template.BasicConstraintsValid = true
	template.KeyUsage = x509.KeyUsageCertSign
	der, err := x509.CreateCertificate(rand.Reader, template, template, &ca.key.PublicKey, ca.key)
	if err != nil {
		t.Fatalf("create CA certificate: %v", err)
	}
	if ca.cert, err = x509.ParseCertificate(der); err != nil {
		t.Fatalf("parse CA certificate: %v", err)
	}
	writeTestPEM(t, ca.CertFile, "CERTIFICATE", der)
	return ca
}

// Pool returns a pool holding only the CA.
func (ca *TestCA) Pool() *x509.CertPool {
	pool := x509.NewCertPool()
	pool.AddCert(ca.cert)
	return pool
}

// WriteServerCert writes a new certificate for 127.0.0.1 and localhost, and
// its key, to certFile and keyFile and returns the serial number.
func (ca *TestCA) WriteServerCert(t *testing.T, certFile, keyFile string) *big.Int {
	t.Helper()
	now := time.Now()
	return ca.WriteServerCertValid(t, certFile, keyFile, now.Add(-testCertValidity), now.Add(testCertValidity))
}

// WriteServerCertValid is WriteServerCert with a validity period.
func (ca *TestCA) WriteServerCertValid(
	t *testing.T, certFile, keyFile string, notBefore, notAfter time.Time,
) *big.Int {
	t.Helper()
	key := newTestKey(t)
	template := newTestCertTemplate(t, "localhost")
	template.NotBefore, template.NotAfter = notBefore, notAfter
	template.KeyUsage = x509.KeyUsageDigitalSignature
	template.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
	template.DNSNames = []string{"localhost"}
	template.IPAddresses = []net.IP{net.ParseIP("127.0.0.1")}
	der, err := x509.CreateCertificate(rand.Reader, template, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatalf("create server certificate: %v", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshal server key: %v", err)
	}
	writeTestPEM(t, certFile, "CERTIFICATE", der)
	writeTestPEM(t, keyFile, "PRIVATE KEY", keyDER)
	return template.SerialNumber
}

func newTestKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	return key
}

func newTestCertTemplate(t *testing.T, commonName string) *x509.Certificate {
	t.Helper()
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), testSerialBits))
	if err != nil {
		t.Fatalf("generate serial number: %v", err)
	}
	return &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: commonName},
		NotBefore:    time.Now().Add(-testCertValidity),
		NotAfter:     time.Now().Add(testCertValidity),
	}
}

func writeTestPEM(t *testing.T, path, blockType string, der []byte) {
	t.Helper()
	data := pem.EncodeToMemory(&pem.Block{Type: blockType, Bytes: der})
	if err := os.WriteFile(path, data, testFileMode); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}
