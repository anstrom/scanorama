//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/devicetype"
)

func TestRefreshStoredGuest(t *testing.T) {
	f := newRefreshFixture(t)
	f.exec(`UPDATE hosts SET mac_address='bc:24:11:00:53:01', device_type='unknown',
		device_type_source='inferred' WHERE id=$1`, f.id)
	other := f.host("192.0.2.11")
	f.exec(`UPDATE hosts SET mac_address='bc:24:11:00:53:01', is_vip=true WHERE id=$1`, other)
	require.True(t, f.pass(time.Now()))
	require.Equal(t, "virtual_machine", f.inferred().Type)
	require.False(t, f.pass(time.Now()))
	require.Equal(t, 1, f.count("SELECT count(*) FROM hosts WHERE device_type='virtual_machine'"))
	f.exec("UPDATE hosts SET ip_vacated=true WHERE id=$1", f.id)
	require.True(t, f.pass(time.Now()))
	require.Equal(t, "unknown", f.inferred().Type)
}

func TestVirtualMachineMigration(t *testing.T) {
	ctx := t.Context()
	db := baselineDatabase(t)
	require.NoError(t, baselineOnly(t, db).Up(ctx))
	_, err := db.ExecContext(ctx, `INSERT INTO hosts (ip_address, status, device_type, device_type_source)
		VALUES ('192.0.2.71', 'up', 'server', 'confirmed')`)
	require.NoError(t, err)
	const set = "UPDATE hosts SET device_type = $1"
	_, err = db.ExecContext(ctx, set, "virtual_machine")
	require.ErrorContains(t, err, "hosts_device_type_check")

	require.NoError(t, NewMigrator(db.DB).Up(ctx))
	var kept string
	require.NoError(t, db.GetContext(ctx, &kept, "SELECT device_type FROM hosts WHERE device_type_source='confirmed'"))
	require.Equal(t, "server", kept)
	for _, typ := range devicetype.All() {
		_, err = db.ExecContext(ctx, set, typ)
		require.NoError(t, err, typ)
	}
	_, err = db.ExecContext(ctx, set, "invalid")
	require.ErrorContains(t, err, "hosts_device_type_check")
}
