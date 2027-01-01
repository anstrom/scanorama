//go:build integration

package db

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMigration028_PreservesCertificates(t *testing.T) {
	database := baselineDatabase(t)
	ctx := t.Context()
	require.NoError(t, migratorBefore(t, database, "028_").Up(ctx))
	f := &retentionFixture{t: t, ctx: ctx, db: database}
	const ip = "192.0.2.85"
	const port = 443
	id := f.host(ip)
	f.exec("INSERT INTO certificates(host_id,port,subject_cn) VALUES ($1,$2,'unit.example.test')", id, port)
	require.NoError(t, NewMigrator(database.DB).Up(ctx))

	repo := NewBannerRepository(database)
	read := func() *Certificate {
		t.Helper()
		certs, err := repo.ListCertificates(ctx, id)
		require.NoError(t, err)
		require.Len(t, certs, 1)
		return certs[0]
	}
	assert.Equal(t, new("unit.example.test"), read().SubjectCN)
	assert.Empty(t, read().SubjectOrganizations)
	assert.Empty(t, read().SubjectUnits)

	at := time.Now().Add(-time.Minute)
	fingerprint := strings.Repeat("a", 64)
	requireHeld(t)(repo.UpsertCertificate(ctx, ip, &Certificate{
		HostID: id, Port: port, Fingerprint: fingerprint, Read: f.read(at),
		SubjectOrganizations: []string{"Example Cooperative", "Example Lab"}, SubjectUnits: []string{"Testing"},
	}))
	requireHeld(t)(repo.UpsertCertificate(ctx, ip, &Certificate{
		HostID: id, Port: port, Fingerprint: fingerprint, Read: f.read(at.Add(time.Second)),
	}))
	cert := read()
	assert.Equal(t, []string{"Example Cooperative", "Example Lab"}, cert.SubjectOrganizations)
	assert.Equal(t, []string{"Testing"}, cert.SubjectUnits)

	requireHeld(t)(repo.UpsertCertificate(ctx, ip, &Certificate{
		HostID: id, Port: port, Fingerprint: strings.Repeat("b", 64), Read: f.read(at.Add(2 * time.Second)),
	}))
	assert.Empty(t, read().SubjectOrganizations)
	assert.Empty(t, read().SubjectUnits)
}
