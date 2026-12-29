//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRefreshDeviceTypeCertificateIssuer(t *testing.T) {
	f := newRefreshFixture(t)
	f.listener(f.id, 8291, "open", f.read)
	f.listener(f.id, 443, "open", f.read)
	f.certificate(f.id, f.ip, "Overkiz", "Example CA")
	require.True(t, f.pass(time.Now()))
	require.Equal(t, "router", f.inferred().Type, "the subject does not count")

	f.certificate(f.id, f.ip, "hub.example.test", "Overkiz")
	require.True(t, f.pass(time.Now()))
	require.Equal(t, "smart_home", f.inferred().Type)
	require.Contains(t, f.inferred().Evidence, "cert_issuer")
	require.False(t, f.pass(time.Now()))

	f.exec(`UPDATE hosts SET is_vip = true WHERE id = $1`, f.id)
	require.NoError(t, f.hosts.RefreshDeviceType(f.ctx, f.id))
	require.Equal(t, "router", f.inferred().Type)
	f.exec(`UPDATE hosts SET is_vip = false WHERE id = $1`, f.id)
	require.True(t, f.pass(time.Now()))
	f.listener(f.id, 443, "closed", time.Now())
	require.True(t, f.pass(time.Now()))
	require.Equal(t, "router", f.inferred().Type)
}
