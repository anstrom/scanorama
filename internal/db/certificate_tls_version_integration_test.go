//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestMigration048_NormalizeCertificateTLSVersion seeds certificates as the
// zgrab2 path used to store them, applies 048 and checks that TLS 1.3-only
// cipher suites map to "TLS 1.3" and the other names get the common format
// (#1378).
func TestMigration048_NormalizeCertificateTLSVersion(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}
	ctx := context.Background()

	database, cleanup, err := setupCleanMigrationDatabase(ctx, testDBConfig(), t)
	if err != nil {
		t.Skipf("cannot set up scratch database: %v", err)
	}
	t.Cleanup(cleanup)

	const migration048 = "048_normalize_certificate_tls_version.sql"
	migrator := applyMigrationsBefore(ctx, t, database, migration048)

	seed := []struct {
		port        int
		tlsVersion  any
		cipherSuite any
		want        any
	}{
		{1, "TLSv1.2", "TLS_AES_256_GCM_SHA384", "TLS 1.3"},
		{2, "TLSv1.2", "TLS_CHACHA20_POLY1305_SHA256", "TLS 1.3"},
		{3, "TLSv1.2", "TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256", "TLS 1.2"},
		{4, "TLSv1.0", "TLS_RSA_WITH_AES_128_CBC_SHA", "TLS 1.0"},
		{5, "TLS 1.3", "TLS_CHACHA20_POLY1305_SHA256", "TLS 1.3"},
		{6, "TLS 1.2", "TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256", "TLS 1.2"},
		{7, nil, "TLS_AES_128_GCM_SHA256", "TLS 1.3"},
		{8, nil, nil, nil},
	}
	hostID := uuid.New()
	_, err = database.ExecContext(ctx,
		`INSERT INTO hosts (id, ip_address, status) VALUES ($1, '10.47.0.1', 'up')`, hostID)
	require.NoError(t, err)
	for _, s := range seed {
		_, err = database.ExecContext(ctx,
			`INSERT INTO certificates (id, host_id, port, tls_version, cipher_suite) VALUES ($1, $2, $3, $4, $5)`,
			uuid.New(), hostID, s.port, s.tlsVersion, s.cipherSuite)
		require.NoError(t, err)
	}

	require.NoError(t, migrator.executeMigration(ctx, database.DB, migration048))

	for _, s := range seed {
		var got *string
		require.NoError(t, database.QueryRowContext(ctx,
			`SELECT tls_version FROM certificates WHERE host_id = $1 AND port = $2`, hostID, s.port).Scan(&got))
		if s.want == nil {
			assert.Nil(t, got, "port %d", s.port)
			continue
		}
		require.NotNil(t, got, "port %d", s.port)
		assert.Equal(t, s.want, *got, "port %d", s.port)
	}
}
