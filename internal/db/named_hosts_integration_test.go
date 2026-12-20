//go:build integration

package db

import (
	"context"
	"strconv"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const namedHostInsert = `INSERT INTO hosts (ip_address, mac_address, custom_name, mdns_name, hostname)
 VALUES ($1, $2, $3, $4, $5) RETURNING id`

type namedHost struct {
	ip, mac, custom, mdns, snmp, hostname string
}

func insertNamedHost(t *testing.T, database *DB, h namedHost) uuid.UUID {
	t.Helper()
	null := func(s string) any {
		if s == "" {
			return nil
		}
		return s
	}
	id := inventoryExec(t, database, namedHostInsert, h.ip, null(h.mac), null(h.custom), null(h.mdns), null(h.hostname))
	if h.snmp != "" {
		_, err := database.ExecContext(t.Context(),
			"INSERT INTO host_snmp_data (host_id, sys_name) VALUES ($1, $2)", id, h.snmp)
		require.NoError(t, err)
	}
	return id
}

// namedHostDevice returns the device and its name a host is attached to, or "" when unassigned.
func namedHostDevice(t *testing.T, database *DB, host uuid.UUID) (uuid.UUID, string) {
	t.Helper()
	var row struct {
		ID   uuid.NullUUID `db:"id"`
		Name *string       `db:"name"`
	}
	require.NoError(t, database.GetContext(t.Context(), &row,
		"SELECT h.device_id AS id, d.name FROM hosts h LEFT JOIN devices d ON d.id=h.device_id WHERE h.id=$1", host))
	if !row.ID.Valid {
		return uuid.Nil, ""
	}
	return row.ID.UUID, *row.Name
}

func namedCount(t *testing.T, database *DB, query string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, database.GetContext(t.Context(), &n, query, args...))
	return n
}

func TestCreateNamedDevices(t *testing.T) {
	ctx := t.Context()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	repo := NewDeviceRepository(database)

	custom := insertNamedHost(t, database, namedHost{ip: "192.0.2.1", mac: "02:00:00:00:00:01",
		custom: "  Office   Printer ", mdns: "printer.local", snmp: "PRN-1", hostname: "prn1.example.net"})
	mdns := insertNamedHost(t, database, namedHost{ip: "192.0.2.2", mdns: "nas.local", snmp: "NAS", hostname: "nas"})
	snmp := insertNamedHost(t, database, namedHost{ip: "192.0.2.3", custom: "unknown", snmp: "core-sw", hostname: "sw"})
	hostname := insertNamedHost(t, database, namedHost{ip: "192.0.2.4", hostname: "laptop.example.net"})
	dupA := insertNamedHost(t, database, namedHost{ip: "192.0.2.5", mac: "02:00:00:00:00:05", hostname: "camera"})
	dupB := insertNamedHost(t, database, namedHost{ip: "2001:db8::5", mac: "02:00:00:00:00:05", hostname: "camera"})
	ipOnly := insertNamedHost(t, database, namedHost{ip: "192.0.2.6", hostname: "ip-192-0-2-6.example.net"})
	unnamed := insertNamedHost(t, database, namedHost{ip: "192.0.2.7"})
	retired := insertNamedHost(t, database, namedHost{ip: "192.0.2.8", hostname: "old-box"})
	prefix := insertNamedHost(t, database, namedHost{ip: "198.51.100.0/24", hostname: "subnet-gw"})
	_, err := database.ExecContext(ctx, "UPDATE hosts SET retired_at=now() WHERE id=$1", retired)
	require.NoError(t, err)

	owner, err := repo.CreateDevice(ctx, CreateDeviceInput{Name: "Existing"})
	require.NoError(t, err)
	assigned := insertNamedHost(t, database, namedHost{ip: "192.0.2.9", hostname: "assigned"})
	require.NoError(t, repo.AttachHost(ctx, owner.ID, assigned))

	created, err := repo.CreateNamedDevices(ctx)
	require.NoError(t, err)
	assert.Equal(t, 6, created)

	for host, want := range map[uuid.UUID]string{
		custom: "Office Printer", mdns: "nas.local", snmp: "core-sw", hostname: "laptop.example.net",
		dupA: "camera", dupB: "camera", assigned: "Existing",
	} {
		_, name := namedHostDevice(t, database, host)
		assert.Equal(t, want, name, "host %s", host)
	}
	devA, _ := namedHostDevice(t, database, dupA)
	devB, _ := namedHostDevice(t, database, dupB)
	assert.NotEqual(t, devA, devB, "duplicate names get separate devices")
	for _, host := range []uuid.UUID{ipOnly, unnamed, retired, prefix} {
		dev, _ := namedHostDevice(t, database, host)
		assert.Equal(t, uuid.Nil, dev, "host %s stays unassigned", host)
	}

	assert.Zero(t, namedCount(t, database, "SELECT count(*) FROM device_known_macs"), "no MAC claims")
	assert.Equal(t, 6, namedCount(t, database, `SELECT count(*) FROM host_device_decisions d
		JOIN hosts h ON h.id=d.host_id AND h.device_id=d.device_id
		JOIN devices v ON v.id=d.device_id AND v.name=d.device_name
		WHERE d.actor_kind='system' AND d.created_device AND d.ip_address=h.ip_address
		AND d.api_key_id IS NULL AND d.oidc_issuer IS NULL AND d.oidc_subject IS NULL`))
	assert.Equal(t, 6, namedCount(t, database, "SELECT count(*) FROM host_device_decisions"))

	again, err := repo.CreateNamedDevices(ctx)
	require.NoError(t, err)
	assert.Zero(t, again, "rerun is idempotent")

	// Sticky: an operator undoing an automatic device is not overridden.
	require.NoError(t, repo.DetachHost(ctx, devA, dupA))
	require.NoError(t, repo.DeleteDevice(ctx, devB))
	again, err = repo.CreateNamedDevices(ctx)
	require.NoError(t, err)
	assert.Zero(t, again)
	for _, host := range []uuid.UUID{dupA, dupB} {
		dev, _ := namedHostDevice(t, database, host)
		assert.Equal(t, uuid.Nil, dev, "host %s stays unassigned", host)
	}
	assert.Equal(t, 6, namedCount(t, database, "SELECT count(*) FROM host_device_decisions"))
}

func TestCreateNamedDevicesConcurrent(t *testing.T) {
	ctx := t.Context()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	repo := NewDeviceRepository(database)

	const hosts = 20
	for i := range hosts {
		insertNamedHost(t, database, namedHost{
			ip: "192.0.2." + strconv.Itoa(i+1), mac: "02:00:00:00:00:01", hostname: "sensor",
		})
	}

	var wg sync.WaitGroup
	results := make([]int, concurrentStarts)
	errs := make([]error, concurrentStarts)
	start := make(chan struct{})
	for i := range concurrentStarts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			results[i], errs[i] = repo.CreateNamedDevices(context.WithoutCancel(ctx))
		}()
	}
	close(start)
	wg.Wait()

	total := 0
	for i := range concurrentStarts {
		require.NoError(t, errs[i])
		total += results[i]
	}
	assert.Equal(t, hosts, total, "each host gets exactly one device")
	assert.Equal(t, hosts, namedCount(t, database, "SELECT count(*) FROM devices WHERE name='sensor'"))
	assert.Equal(t, hosts, namedCount(t, database,
		"SELECT count(DISTINCT device_id) FROM hosts WHERE device_id IS NOT NULL"))
	assert.Equal(t, hosts, namedCount(t, database,
		"SELECT count(*) FROM host_device_decisions WHERE actor_kind='system'"))
	assert.Zero(t, namedCount(t, database, "SELECT count(*) FROM device_known_macs"))
}

func TestCreateNamedDevicesHoldsConflict(t *testing.T) {
	f := newDiscoveryInventoryFixture(t)
	first := f.localResult(t, discoveryInventoryMAC)
	host := f.recordLocal(t, first).HostID
	f.finishRun(t, first.RunID)
	f.exec(t, "UPDATE hosts SET hostname='Laptop' WHERE id=$1", host)
	held := f.recordLocal(t, f.localResult(t, discoveryInventoryOther))
	require.Equal(t, inventoryHeld, held.Outcome)
	before := hostHistorySnapshot(f.ctx, t, f.database, host)
	n, err := NewDeviceRepository(f.database).CreateNamedDevices(f.ctx)
	require.NoError(t, err)
	require.Zero(t, n)
	require.Equal(t, before, hostHistorySnapshot(f.ctx, t, f.database, host))
}

func TestCreateNamedDevicesRollbackAndPagination(t *testing.T) {
	ctx := t.Context()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	repo := NewDeviceRepository(database)
	_, err := database.ExecContext(ctx, `INSERT INTO hosts(ip_address,hostname)
 SELECT '192.0.2.0'::inet+n,'printer' FROM generate_series(1,$1) n`, namedHostBatch+1)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `ALTER TABLE host_device_decisions ADD CONSTRAINT fail_auto
 CHECK (ip_address <> '192.0.2.1'::inet)`)
	require.NoError(t, err)
	n, err := repo.CreateNamedDevices(ctx)
	require.Error(t, err)
	require.Equal(t, namedHostBatch, n)
	var count int
	require.NoError(t, database.GetContext(ctx, &count, "SELECT count(*) FROM devices"))
	require.Equal(t, namedHostBatch, count)
	_, err = database.ExecContext(ctx, `ALTER TABLE host_device_decisions DROP CONSTRAINT fail_auto`)
	require.NoError(t, err)
	n, err = repo.CreateNamedDevices(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
}
