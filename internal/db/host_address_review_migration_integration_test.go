//go:build integration

package db

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type prefixReviewRow struct {
	HostID   uuid.UUID  `db:"host_id"`
	DeviceID *uuid.UUID `db:"device_id"`
	Stored   string     `db:"stored"`
	Address  string     `db:"address"`
	Current  int        `db:"current_records"`
}

func TestHostAddressReviewUpgrade(t *testing.T) {
	const migration = "076_host_address_review.sql"
	ctx := t.Context()
	database, migrator := newDiscoveryScratchDB(ctx, t, migration)
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := database.ExecContext(ctx, query, args...)
		require.NoError(t, err)
	}
	insert := func(ip string, device *uuid.UUID) uuid.UUID {
		t.Helper()
		return inventoryExec(t, database, `INSERT INTO hosts(ip_address,device_id,status)
			VALUES ($1,$2,'down') RETURNING id`, ip, device)
	}
	device := inventoryExec(t, database, "INSERT INTO devices(name) VALUES ('Laptop') RETURNING id")
	other := inventoryExec(t, database, "INSERT INTO devices(name) VALUES ('Printer') RETURNING id")
	const ip = "192.0.2.76"
	const v6 = "2001:db8::76"
	full := insert(ip, &device)
	masked := insert(ip+"/24", &other)
	narrow := insert(ip+"/28", nil)
	single := insert("198.51.100.1/24", nil)
	first := insert("2001:0db8:0:0:0:0:0:76/64", &device)
	second := insert(v6+"/96", &device)
	// Neighbors on the same networks and old occupants are not competing claims.
	insert("192.0.2.77/32", nil)
	insert("2001:db8::77/128", &device)
	old := insert("192.0.2.77/24", &other)
	exec("UPDATE hosts SET retired_at=clock_timestamp() WHERE id=$1", old)
	exec(`INSERT INTO host_observations
		(host_id,observed_ip,observation_kind,run_id,observer_kind,observer_id,observer_name,observed_at)
		VALUES ($1,$2,'discovery',$3,`+serverObserverSQL+`,now())`, masked, ip, uuid.New())

	snapshot := func() string {
		t.Helper()
		var result string
		require.NoError(t, database.GetContext(ctx, &result, `SELECT jsonb_build_object(
			'hosts', (SELECT jsonb_agg(h ORDER BY id) FROM hosts h),
			'links', (SELECT jsonb_agg(a ORDER BY id) FROM device_address_assignments a),
			'observations', (SELECT jsonb_agg(o ORDER BY run_id) FROM host_observations o))::text`))
		return result
	}
	before := snapshot()
	require.NoError(t, migrator.executeMigration(ctx, database.DB, migration))
	review := func() []prefixReviewRow {
		t.Helper()
		var rows []prefixReviewRow
		require.NoError(t, database.SelectContext(ctx, &rows, `SELECT host_id,device_id,abbrev(stored_ip) AS stored,
			abbrev(address) AS address,current_records FROM host_address_review`))
		return rows
	}
	lone := prefixReviewRow{single, nil, "198.51.100.1/24", "198.51.100.1", 1}
	want := []prefixReviewRow{
		{full, &device, ip, ip, 3}, {masked, &other, ip + "/24", ip, 3}, {narrow, nil, ip + "/28", ip, 3},
		lone,
		{first, &device, v6 + "/64", v6, 2}, {second, &device, v6 + "/96", v6, 2},
	}
	assert.ElementsMatch(t, want, review())
	script, err := migrationFiles.ReadFile(migration)
	require.NoError(t, err)
	exec(string(script))
	assert.ElementsMatch(t, want, review())
	assert.Equal(t, before, snapshot())

	// A review follows the live rows, even when a full-length address arrives later.
	v6Full := insert(v6, nil)
	var ids []uuid.UUID
	require.NoError(t, database.SelectContext(ctx, &ids,
		"SELECT host_id FROM host_address_review WHERE address=$1 AND current_records=3", v6))
	assert.ElementsMatch(t, []uuid.UUID{first, second, v6Full}, ids)
	exec("UPDATE hosts SET retired_at=clock_timestamp() WHERE id IN ($1,$2,$3,$4)", masked, narrow, first, second)
	assert.Equal(t, []prefixReviewRow{lone}, review())
	exec("UPDATE hosts SET ip_address='198.51.100.1' WHERE id=$1", single)
	assert.Empty(t, review())
	_, err = database.ExecContext(ctx, "INSERT INTO hosts(ip_address) VALUES ($1)", ip)
	assertIPConstraint(t, err, "idx_hosts_current_ip_address")
}
