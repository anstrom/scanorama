//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCertificateDNSNames_RoundTrip stores a lookup result, reads it back
// through ListCertificates and the host list, and checks that new names on
// the certificate drop it while a rescan of the same names, or nmap's
// ssl-cert write without SANs, keeps it.
func TestCertificateDNSNames_RoundTrip(t *testing.T) {
	database := connectTestDB(t)
	t.Cleanup(func() { _ = database.Close() })
	ctx := context.Background()

	const ip = "192.0.2.60"
	hostID := uuid.New()
	_, err := database.ExecContext(ctx,
		`INSERT INTO hosts (id, ip_address, status) VALUES ($1, $2, 'up')`, hostID, ip)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(), `DELETE FROM certificates WHERE host_id = $1`, hostID)
		_, _ = database.ExecContext(context.Background(), `DELETE FROM hosts WHERE id = $1`, hostID)
	})

	repo := NewBannerRepository(database)
	cn := "web.example.com"
	cert := func() *Certificate {
		return &Certificate{
			HostID: hostID, Port: 443, SubjectCN: &cn, Fingerprint: "aa",
			SANs: []string{"web.example.com", "www.example.com"},
		}
	}
	requireHeld(t)(repo.UpsertCertificate(ctx, ip, cert()))

	certs, err := repo.ListCertificates(ctx, hostID)
	require.NoError(t, err)
	require.Len(t, certs, 1)
	assert.Empty(t, certs[0].DNSNames)
	assert.Nil(t, certs[0].DNSCheckedAt, "a new certificate has not been looked up")

	updated, err := repo.SetCertificateDNSNames(ctx, ip, certs[0], []string{"web.example.com", "www.example.com"})
	require.NoError(t, err)
	require.True(t, updated)
	certs, err = repo.ListCertificates(ctx, hostID)
	require.NoError(t, err)
	assert.Equal(t, []string{"web.example.com", "www.example.com"}, certs[0].DNSNames)
	require.NotNil(t, certs[0].DNSCheckedAt)

	hosts, _, err := NewHostRepository(database).ListHosts(ctx, &HostFilters{Search: ip}, 0, 10)
	require.NoError(t, err)
	require.Len(t, hosts, 1)
	assert.Equal(t, []string{"web.example.com", "www.example.com"}, hosts[0].CertDNSNames)

	// A rescan that sees the same names keeps the result.
	requireHeld(t)(repo.UpsertCertificate(ctx, ip, cert()))
	certs, err = repo.ListCertificates(ctx, hostID)
	require.NoError(t, err)
	assert.Equal(t, []string{"web.example.com", "www.example.com"}, certs[0].DNSNames)
	assert.NotNil(t, certs[0].DNSCheckedAt)

	// So does nmap's ssl-cert write of the same certificate without SANs,
	// which keeps the stored SANs; SANs in another order are the same set.
	requireHeld(t)(repo.UpsertCertificate(ctx, ip, &Certificate{
		HostID: hostID, Port: 443, SubjectCN: &cn, Fingerprint: "aa",
	}))
	reordered := cert()
	reordered.SANs = []string{"www.example.com", "web.example.com"}
	requireHeld(t)(repo.UpsertCertificate(ctx, ip, reordered))
	certs, err = repo.ListCertificates(ctx, hostID)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"web.example.com", "www.example.com"}, certs[0].SANs)
	assert.Equal(t, []string{"web.example.com", "www.example.com"}, certs[0].DNSNames)
	looked := certs[0]

	// A certificate with other names has not been looked up.
	renewed := cert()
	renewed.SANs, renewed.Fingerprint = []string{"web.example.com"}, "bb"
	requireHeld(t)(repo.UpsertCertificate(ctx, ip, renewed))
	certs, err = repo.ListCertificates(ctx, hostID)
	require.NoError(t, err)
	assert.Empty(t, certs[0].DNSNames)
	assert.Nil(t, certs[0].DNSCheckedAt)

	// A lookup of the earlier names does not land on the new ones.
	updated, err = repo.SetCertificateDNSNames(ctx, ip, looked, []string{"web.example.com"})
	require.NoError(t, err)
	assert.False(t, updated)
	certs, err = repo.ListCertificates(ctx, hostID)
	require.NoError(t, err)
	assert.Nil(t, certs[0].DNSCheckedAt)
}
