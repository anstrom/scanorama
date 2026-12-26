package config

import (
	"crypto/tls"
	"fmt"
)

// LoadCertificate reads the server certificate and its private key from
// CertFile and KeyFile. The error names the files and the reason, never
// their contents.
func (c *TLSConfig) LoadCertificate() (*tls.Certificate, error) {
	cert, err := tls.LoadX509KeyPair(c.CertFile, c.KeyFile)
	if err != nil {
		return nil, fmt.Errorf("api.tls: load cert_file %q and key_file %q: %w", c.CertFile, c.KeyFile, err)
	}
	return &cert, nil
}
