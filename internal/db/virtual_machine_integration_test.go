//go:build integration

package db

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/devicetype"
)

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
	for _, typ := range append(devicetype.All(), "virtual_machine") {
		_, err = db.ExecContext(ctx, set, typ)
		require.NoError(t, err, typ)
	}
	_, err = db.ExecContext(ctx, set, "invalid")
	require.ErrorContains(t, err, "hosts_device_type_check")
}
