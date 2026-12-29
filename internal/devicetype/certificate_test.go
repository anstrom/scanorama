package devicetype

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCertificateIssuer(t *testing.T) {
	s := Signals{OpenPorts: ports(tcp(8291)), Banners: []string{"issuer=Overkiz"}, HTTPTitles: []string{"Overkiz"}}
	for _, issuer := range []string{"", "Other CA", "NotOverkiz", "overkiz.example.test"} {
		s.CertIssuers = []string{issuer}
		got := Classify(s)
		assert.Equal(t, Router, got.Type)
		assert.Zero(t, got.Scores[SmartHome])
	}
	for _, issuer := range []string{"Overkiz", " Overkiz Device Server CA ", "OVERKIZ"} {
		s.CertIssuers = []string{"Other CA", issuer, issuer}
		got := Classify(s)
		assert.Equal(t, SmartHome, got.Type)
		assert.Equal(t, 55, got.Scores[Router])
		assert.Equal(t, 60, got.Scores[SmartHome])
		assert.Equal(t, []Evidence{{Source: EvidenceCertIssuer, Detail: "Overkiz", Points: 60}}, got.Evidence)
	}
}
