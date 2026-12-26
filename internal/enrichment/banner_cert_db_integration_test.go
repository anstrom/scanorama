//go:build integration && !race

package enrichment

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"log/slog"
	"math/big"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// certWithCN returns a self-signed certificate whose CN is the bytes cn,
// encoded as the ASN.1 string type tag, and whose only SAN is san.
func certWithCN(t *testing.T, tag int, cn, san string) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	commonName := asn1.ObjectIdentifier{2, 5, 4, 3}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject: pkix.Name{ExtraNames: []pkix.AttributeTypeAndValue{
			{Type: commonName, Value: asn1.RawValue{Tag: tag, Bytes: []byte(cn)}},
		}},
		DNSNames:  []string{san},
		NotBefore: time.Now().Add(-time.Hour),
		NotAfter:  time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func TestBannerGrabber_StoresCertificatesWithBinaryNames(t *testing.T) {
	for _, tc := range []struct {
		name           string
		tag            int
		cn, san        string
		zgrabCN, tlsCN string
		wantSAN        string
	}{
		{"Latin-1 T61String", asn1.TagT61String, "Caf\xe9", "www.example.com",
			"Caf\uFFFD", "Café", "www.example.com"},
		{"NUL in UTF8String and SAN", asn1.TagUTF8String, "a\x00b", "www\x00.example.com",
			"ab", "ab", "www.example.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			addr := startTLSServerWith(t, certWithCN(t, tc.tag, tc.cn, tc.san), tls.VersionTLS12, tls.VersionTLS12)
			_, port := splitAddr(t, addr)
			ctx := context.Background()

			for grabber, wantCN := range map[string]string{"zgrab2": tc.zgrabCN, "stdlib": tc.tlsCN} {
				t.Run(grabber, func(t *testing.T) {
					repo, target := bannerDatabaseFixture(t)
					g := NewBannerGrabber(repo, slog.Default(), "")
					g.mapAddr = onLoopback
					if grabber == "zgrab2" {
						require.NoError(t, g.grabZGrabHTTPS(ctx, target, port))
					} else {
						g.grabTLS(ctx, target, port, addr)
					}

					certs, err := repo.ListCertificates(ctx, target.HostID)
					require.NoError(t, err)
					require.Len(t, certs, 1)
					require.NotNil(t, certs[0].SubjectCN)
					assert.Equal(t, wantCN, *certs[0].SubjectCN)
					require.NotNil(t, certs[0].Issuer)
					assert.Equal(t, wantCN, *certs[0].Issuer)
					assert.Equal(t, []string{tc.wantSAN}, certs[0].SANs)
				})
			}
		})
	}
}
